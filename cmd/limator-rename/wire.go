// wire.go finds the structs whose field names are a wire format, and writes the json tag that keeps such a name
// on the wire when the field itself is renamed.

package main

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"strconv"
	"strings"
)

// Formats a struct can reach. Only json can keep its wire name through a tag that limator-rename writes; for the
// others the field keeps its name, since their tag rules differ and guessing them would change the encoded form.
const (
	wireJSON uint8 = 1 << iota
	wireGob
	wireXML
	wireYAML
)

func wireFormatName(f uint8) string {
	switch {
	case f&wireGob != 0:
		return "encoding/gob"
	case f&wireXML != 0:
		return "encoding/xml"
	case f&wireYAML != 0:
		return "yaml"
	}
	return "encoding/json"
}

// tagEdit replaces the struct tag of a field (old is the raw literal) or inserts one after its type (old is "").
type tagEdit struct {
	file   string
	offset int
	old    string
	next   string
}

// sinkArg says which argument of a call to fn is encoded or decoded and in which format; -1 when fn is no encoder.
func sinkArg(fn *types.Func) (int, uint8) {
	if fn.Pkg() == nil {
		return -1, 0
	}
	path := fn.Pkg().Path()
	var format uint8
	switch {
	case path == "encoding/json":
		format = wireJSON
	case path == "encoding/gob":
		format = wireGob
	case path == "encoding/xml":
		format = wireXML
	case path == "yaml" || strings.HasSuffix(path, "/yaml") || strings.HasSuffix(path, "-yaml") || strings.Contains(path, "/yaml.v"):
		format = wireYAML
	default:
		return -1, 0
	}
	switch fn.Name() {
	case "Marshal", "MarshalIndent", "Encode", "Decode", "EncodeElement", "DecodeElement":
		return 0, format
	case "Unmarshal":
		return 1, format
	}
	return -1, 0
}

func calleeOf(info *types.Info, call *ast.CallExpr) *types.Func {
	var fn *types.Func
	switch x := ast.Unparen(call.Fun).(type) {
	case *ast.Ident:
		fn, _ = info.Uses[x].(*types.Func)
	case *ast.SelectorExpr:
		fn, _ = info.Uses[x.Sel].(*types.Func)
	}
	if fn != nil {
		fn = fn.Origin()
	}
	return fn
}

func isEmptyInterface(t types.Type) bool {
	i, ok := t.Underlying().(*types.Interface)
	return ok && i.Empty()
}

// findWire marks, for one build, every struct of the module whose values reach an encoder: passed straight to one,
// or to an any parameter of a function in the module that passes that parameter on to one (writeJSON(w, v any)).
// One level of helper is followed; a value that reaches an encoder through deeper indirection is not seen.
func (s *renameState) findWire(fset *token.FileSet, all []*checkedPackage) {
	type seed struct {
		t      types.Type
		format uint8
	}
	var seeds []seed
	helpers := map[string]uint8{}
	for _, cp := range all {
		info := cp.info
		for _, f := range cp.files {
			for _, d := range f.Decls {
				params := map[types.Object]int{}
				fnKey := ""
				if fd, ok := d.(*ast.FuncDecl); ok {
					if fo, ok := info.Defs[fd.Name].(*types.Func); ok {
						fnKey, _, _, _ = s.keyOf(fset, fo.Pos())
						sig := fo.Type().(*types.Signature)
						for i := 0; i < sig.Params().Len(); i++ {
							if p := sig.Params().At(i); isEmptyInterface(p.Type()) && !(sig.Variadic() && i == sig.Params().Len()-1) {
								params[p] = i
							}
						}
					}
				}
				ast.Inspect(d, func(n ast.Node) bool {
					call, ok := n.(*ast.CallExpr)
					if !ok {
						return true
					}
					fn := calleeOf(info, call)
					if fn == nil {
						return true
					}
					i, format := sinkArg(fn)
					if i < 0 || i >= len(call.Args) {
						return true
					}
					arg := ast.Unparen(call.Args[i])
					if t := info.TypeOf(arg); t != nil {
						seeds = append(seeds, seed{t, format})
					}
					if id, ok := arg.(*ast.Ident); ok && fnKey != "" {
						if pi, ok := params[info.Uses[id]]; ok {
							helpers[fmt.Sprintf("%s#%d", fnKey, pi)] |= format
						}
					}
					return true
				})
			}
		}
	}
	if len(helpers) > 0 {
		for _, cp := range all {
			for _, f := range cp.files {
				ast.Inspect(f, func(n ast.Node) bool {
					call, ok := n.(*ast.CallExpr)
					if !ok {
						return true
					}
					fn := calleeOf(cp.info, call)
					if fn == nil {
						return true
					}
					k, _, _, ok := s.keyOf(fset, fn.Pos())
					if !ok {
						return true
					}
					for i, a := range call.Args {
						if format := helpers[fmt.Sprintf("%s#%d", k, i)]; format != 0 {
							if t := cp.info.TypeOf(a); t != nil {
								seeds = append(seeds, seed{t, format})
							}
						}
					}
					return true
				})
			}
		}
	}
	seen := map[wireSeen]bool{}
	for _, sd := range seeds {
		s.markWire(fset, sd.t, sd.format, seen)
	}
}

type wireSeen struct {
	t      types.Type
	format uint8
}

// markWire marks every struct of the module that a value of type t carries: through pointers, slices, arrays, maps
// and the fields of other structs, as the encoder walks them.
func (s *renameState) markWire(fset *token.FileSet, t types.Type, format uint8, seen map[wireSeen]bool) {
	for t != nil {
		if seen[wireSeen{t, format}] {
			return
		}
		seen[wireSeen{t, format}] = true
		switch x := t.(type) {
		case *types.Pointer:
			t = x.Elem()
		case *types.Slice:
			t = x.Elem()
		case *types.Array:
			t = x.Elem()
		case *types.Map:
			s.markWire(fset, x.Key(), format, seen)
			t = x.Elem()
		case *types.Alias:
			t = types.Unalias(x)
		case *types.Named:
			t = x.Underlying()
		case *types.Struct:
			id, ours := s.structID(fset, x)
			if !ours {
				return
			}
			s.wire[id] |= format
			for i := 0; i < x.NumFields(); i++ {
				s.markWire(fset, x.Field(i).Type(), format, seen)
			}
			return
		default:
			return
		}
	}
}

// structID names a struct type by the position of its first field, which is the same in every build, in every
// instantiation of a generic type and for the syntax and the checked type alike.
func (s *renameState) structID(fset *token.FileSet, st *types.Struct) (string, bool) {
	if st.NumFields() == 0 {
		return "", false
	}
	k, _, _, ok := s.keyOf(fset, st.Field(0).Pos())
	return k, ok
}

// planTag records the json tag that keeps the old name of the field key on the wire. It reports false when the
// existing tag cannot be read.
func (s *renameState) planTag(fset *token.FileSet, fl *ast.Field, key, old string) bool {
	if fl.Tag == nil {
		_, file, off, ok := s.keyOf(fset, fl.Type.End())
		if !ok {
			return false
		}
		s.tags[key] = tagEdit{file, off, "", " `json:\"" + old + "\"`"}
		return true
	}
	raw := fl.Tag.Value
	value, err := strconv.Unquote(raw)
	if err != nil {
		return false
	}
	nextValue, ok := withJSONName(value, old)
	if !ok {
		return false
	}
	next := strconv.Quote(nextValue)
	if strings.HasPrefix(raw, "`") && !strings.Contains(nextValue, "`") {
		next = "`" + nextValue + "`"
	}
	_, file, off, ok := s.keyOf(fset, fl.Tag.Pos())
	if !ok {
		return false
	}
	s.tags[key] = tagEdit{file, off, raw, next}
	return true
}

// withJSONName puts name into the json key of a struct tag that has no name there: json:",omitempty" becomes
// json:"Name,omitempty", and a tag without a json key gets one at the end. Other keys stay as they are.
func withJSONName(tag, name string) (string, bool) {
	for from := 0; ; {
		i := strings.Index(tag[from:], `json:"`)
		if i < 0 {
			break
		}
		i += from
		if i > 0 && tag[i-1] != ' ' {
			from = i + 1
			continue
		}
		start := i + len(`json:"`)
		end := strings.IndexByte(tag[start:], '"')
		if end < 0 {
			return "", false
		}
		if cur := tag[start : start+end]; cur != "" && cur[0] != ',' {
			return "", false
		}
		return tag[:start] + name + tag[start:], true
	}
	if strings.TrimSpace(tag) == "" {
		return `json:"` + name + `"`, true
	}
	return strings.TrimRight(tag, " ") + ` json:"` + name + `"`, true
}
