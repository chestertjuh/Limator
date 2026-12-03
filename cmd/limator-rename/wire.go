// wire.go finds the structs whose field names are a wire format, and writes the json tag that keeps such a name
// on the wire when the field itself is renamed.

package main

import (
	"go/ast"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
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

// source returns the text of a file of the module, read once.
func (s *renameState) source(rel string) ([]byte, error) {
	if b, ok := s.sources[rel]; ok {
		return b, nil
	}
	b, err := os.ReadFile(filepath.Join(s.opts.Root, filepath.FromSlash(rel)))
	if err == nil {
		s.sources[rel] = b
	}
	return b, err
}

// planSplit turns a field line with several names that needs a json tag (Groen, Totaal int) into one field per
// name, each with its own tag. It copies the type text once per name, so it only does so when no identifier in the
// type can be renamed itself; otherwise it reports false and the names keep theirs. The names of the line are
// linked: a split that is only partly applied would leave one tag on several names.
func (s *renameState) planSplit(fset *token.FileSet, info *types.Info, fl *ast.Field) bool {
	copyable := true
	ast.Inspect(fl.Type, func(n ast.Node) bool {
		id, ok := n.(*ast.Ident)
		if !ok || !copyable {
			return copyable
		}
		o := info.Uses[id]
		if o == nil {
			copyable = false
			return false
		}
		if _, isPkg := o.(*types.PkgName); isPkg {
			return true
		}
		if _, _, _, ours := s.keyOf(fset, o.Pos()); ours {
			copyable = false
		}
		return copyable
	})
	if !copyable {
		return false
	}
	_, file, typeStart, ok1 := s.keyOf(fset, fl.Type.Pos())
	_, _, typeEnd, ok2 := s.keyOf(fset, fl.Type.End())
	if !ok1 || !ok2 {
		return false
	}
	src, err := s.source(file)
	if err != nil || typeEnd > len(src) {
		return false
	}
	typeText := string(src[typeStart:typeEnd])
	tagFor := func(name string, exported bool) (string, bool) {
		value := ""
		if fl.Tag != nil {
			v, err := strconv.Unquote(fl.Tag.Value)
			if err != nil {
				return "", false
			}
			value = v
		}
		if !exported {
			if fl.Tag == nil {
				return "", true
			}
			return fl.Tag.Value, true
		}
		next, ok := withJSONName(value, name)
		if !ok {
			return "", false
		}
		if fl.Tag == nil || strings.HasPrefix(fl.Tag.Value, "`") {
			if !strings.Contains(next, "`") {
				return "`" + next + "`", true
			}
		}
		return strconv.Quote(next), true
	}
	keys := make([]string, len(fl.Names))
	edits := map[string]tagEdit{}
	for i, id := range fl.Names {
		o := info.Defs[id]
		if o == nil {
			return false
		}
		k, _, _, ok := s.keyOf(fset, o.Pos())
		if !ok {
			return false
		}
		keys[i] = k
		tag, ok := tagFor(id.Name, id.IsExported())
		if !ok {
			return false
		}
		if i < len(fl.Names)-1 {
			_, _, from, _ := s.keyOf(fset, id.End())
			_, _, to, _ := s.keyOf(fset, fl.Names[i+1].Pos())
			next := " " + typeText
			if tag != "" {
				next += " " + tag
			}
			edits[k] = tagEdit{file, from, string(src[from:to]), next + "\n"}
			continue
		}
		switch {
		case fl.Tag != nil && tag != fl.Tag.Value:
			_, _, off, _ := s.keyOf(fset, fl.Tag.Pos())
			edits[k] = tagEdit{file, off, fl.Tag.Value, tag}
		case fl.Tag == nil && tag != "":
			edits[k] = tagEdit{file, typeEnd, "", " " + tag}
		}
	}
	for k, e := range edits {
		s.tags[k] = e
	}
	for _, a := range keys {
		for _, b := range keys {
			if a != b {
				addTo(s.links, a, b)
			}
		}
	}
	return true
}
