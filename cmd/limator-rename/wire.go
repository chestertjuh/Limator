// wire.go finds the structs whose field names are a wire format, and writes the json tag that keeps such a name
// on the wire when the field itself is renamed.

package main

import (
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

// isDynamic says whether a value of type t can hold values of other types: an interface, or a pointer, slice,
// array or map of one (v ...any, map[string]any). Only through such a value can a struct travel unseen by its type.
func isDynamic(t types.Type) bool {
	for depth := 0; depth < 8 && t != nil; depth++ {
		switch u := t.Underlying().(type) {
		case *types.Interface:
			return true
		case *types.Pointer:
			t = u.Elem()
		case *types.Slice:
			t = u.Elem()
		case *types.Array:
			t = u.Elem()
		case *types.Map:
			t = u.Elem()
		default:
			return false
		}
	}
	return false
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
