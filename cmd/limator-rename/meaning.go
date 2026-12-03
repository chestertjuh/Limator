// meaning.go drops a rename when the new name would collide with, shadow or capture another name.

package main

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
)

type indexed struct {
	key string
	obj types.Object
}

// buildIndex holds, for one build, the candidates by the name they would get, so a check can see what a new name would collide with.
type buildIndex struct {
	mu       sync.Mutex
	scopeNew map[string]map[string][]indexed
	fieldNew map[string][]indexed
}

func newBuildIndex() *buildIndex {
	return &buildIndex{scopeNew: map[string]map[string][]indexed{}, fieldNew: map[string][]indexed{}}
}

func (b *buildIndex) add(fset *token.FileSet, pkg *types.Package, o types.Object, key, next string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if o.Parent() == nil {
		b.fieldNew[next] = append(b.fieldNew[next], indexed{key, o})
		return
	}
	sk := scopeKey(fset, o.Parent(), pkg)
	if b.scopeNew[sk] == nil {
		b.scopeNew[sk] = map[string][]indexed{}
	}
	b.scopeNew[sk][next] = append(b.scopeNew[sk][next], indexed{key, o})
}

// jsonName returns the name a raw struct tag gives the field in encoding/json, "" when it gives none. A tag of
// only options (json:",omitempty") gives none: the field is encoded under its Go name, so a rename changes the wire.
func jsonName(raw string) string {
	if raw == "" {
		return ""
	}
	v, err := strconv.Unquote(raw)
	if err != nil {
		if strings.Contains(raw, `json:"`) {
			return "?"
		}
		return ""
	}
	val, _ := reflect.StructTag(v).Lookup("json")
	name, _, _ := strings.Cut(val, ",")
	return name
}

// hasJSONKey says whether a raw struct tag has a json key at all, also one with only options.
func hasJSONKey(raw string) bool {
	v, err := strconv.Unquote(raw)
	if err != nil {
		return strings.Contains(raw, `json:"`)
	}
	_, ok := reflect.StructTag(v).Lookup("json")
	return ok
}

// checkMeaning drops candidates whose new name would collide with, shadow or capture another name in this build.
func (s *renameState) checkMeaning(fset *token.FileSet, cp *checkedPackage, idx *buildIndex) {
	s.mu.Lock()
	defer s.mu.Unlock()
	info, pkg := cp.info, cp.pkg
	objKeys := map[types.Object]string{}
	keyOfObj := func(o types.Object) (string, bool) {
		if o == nil || o.Pkg() == nil {
			return "", false
		}
		if _, ok := o.(*types.PkgName); ok {
			return "", false
		}
		if k, seen := objKeys[o]; seen {
			return k, k != ""
		}
		k, _, _, _ := s.keyOf(fset, o.Pos())
		objKeys[o] = k
		return k, k != ""
	}
	live := func(key string) (string, bool) {
		next, ok := s.target[key]
		if !ok {
			return "", false
		}
		_, bad := s.conflict[key]
		return next, !bad
	}
	blockedBy := func(key string, other types.Object, why string) {
		if otherKey, ours := keyOfObj(other); ours {
			if _, renamed := s.target[otherKey]; renamed {
				addTo(s.needs, key, otherKey)
				return
			}
		}
		s.drop(key, why)
	}

	structName := map[*ast.StructType]string{}
	for _, f := range cp.files {
		ast.Inspect(f, func(n ast.Node) bool {
			if ts, ok := n.(*ast.TypeSpec); ok {
				if st, ok := ts.Type.(*ast.StructType); ok {
					structName[st] = ts.Name.Name
				}
				return true
			}
			st, ok := n.(*ast.StructType)
			if !ok {
				return true
			}
			names := map[string]types.Object{}
			for _, fl := range st.Fields.List {
				if len(fl.Names) == 0 {
					if o := info.Defs[embeddedIdent(fl.Type)]; o != nil {
						names[o.Name()] = o
					}
				}
				for _, id := range fl.Names {
					names[id.Name] = info.Defs[id]
				}
			}
			sp := fset.Position(st.Pos())
			var sid string
			if tv, ok := info.Types[st]; ok {
				if stT, ok := tv.Type.(*types.Struct); ok {
					sid, _ = s.structID(fset, stT)
				}
			}
			wire := s.wire[sid]
			mixed := false
			for _, fl := range st.Fields.List {
				if fl.Tag != nil && jsonName(fl.Tag.Value) != "" {
					mixed = true
				}
			}
			for _, fl := range st.Fields.List {
				tag := ""
				if fl.Tag != nil {
					tag = fl.Tag.Value
				}
				for _, id := range fl.Names {
					o := info.Defs[id]
					key, ok := keyOfObj(o)
					if !ok {
						continue
					}
					next, ok := live(key)
					if !ok {
						continue
					}
					if id.IsExported() && wire&^wireJSON != 0 {
						s.drop(key, "the struct reaches "+wireFormatName(wire&^wireJSON)+", where the field name is the wire format")
						continue
					}
					if id.IsExported() && jsonName(tag) == "" {
						switch {
						case !s.opts.WireTag:
							s.drop(key, "exported field without a json tag; its name may be part of a wire format")
							continue
						case wire&wireJSON == 0 && !mixed && !hasJSONKey(tag):
							// No path to encoding/json was found, no sibling has a json name and the field itself
							// carries no json options: an internal struct. Listed for review, since a path the analysis
							// misses would change the encoded form.
							name := structName[st]
							if name == "" {
								name = "(anonymous)"
							}
							s.untagged[key] = name
						case len(fl.Names) > 1:
							if !s.planSplit(fset, info, fl) {
								s.drop(key, "the field shares its line with another name and its type cannot be copied, so one json tag cannot keep both names")
								continue
							}
						case !s.planTag(fset, fl, key, o.Name()):
							s.drop(key, "the struct tag of the field cannot be read, so no json tag can be added")
							continue
						}
					}
					if other, clash := names[next]; clash && other != o {
						blockedBy(key, other, "another field of the struct is called "+next)
					}
					addTo(s.slots, fmt.Sprintf("F|%s:%d|%s", filepath.ToSlash(sp.Filename), sp.Offset, next), key)
				}
			}
			return true
		})
	}

	var fileScopes []*types.Scope
	for _, f := range cp.files {
		if fs := info.Scopes[f]; fs != nil {
			fileScopes = append(fileScopes, fs)
		}
	}
	for id, o := range info.Defs {
		if o == nil {
			continue
		}
		key, ok := keyOfObj(o)
		if !ok {
			continue
		}
		next, ok := live(key)
		if !ok || o.Name() != id.Name {
			continue
		}
		if fn, isFunc := o.(*types.Func); isFunc {
			if recv := fn.Type().(*types.Signature).Recv(); recv != nil {
				addTo(s.methods, o.Name(), key)
				t := recv.Type()
				if p, ok := t.(*types.Pointer); ok {
					t = p.Elem()
				}
				if found, _, _ := types.LookupFieldOrMethod(t, true, pkg, next); found != nil && found != o {
					blockedBy(key, found, "the type already has "+next)
				}
				if tn := embeddedTypeName(t); tn != nil {
					if tk, ok := keyOfObj(tn); ok {
						addTo(s.slots, "M|"+tk+"|"+next, key)
					}
				}
				continue
			}
		}
		sc := o.Parent()
		if sc == nil {
			continue
		}
		if other := sc.Lookup(next); other != nil && other != o {
			blockedBy(key, other, "the scope already has "+next)
		}
		addTo(s.slots, "S|"+scopeKey(fset, sc, pkg)+"|"+next, key)
		if sc == pkg.Scope() {
			for _, fs := range fileScopes {
				if imp := fs.Lookup(next); imp != nil {
					s.drop(key, "an import is called "+next)
				}
			}
		}
	}
	s.checkUses(fset, cp, idx, keyOfObj, live, blockedBy)
}

func embeddedIdent(e ast.Expr) *ast.Ident {
	for {
		switch x := e.(type) {
		case *ast.StarExpr:
			e = x.X
		case *ast.SelectorExpr:
			return x.Sel
		case *ast.IndexExpr:
			e = x.X
		case *ast.IndexListExpr:
			e = x.X
		case *ast.Ident:
			return x
		default:
			return nil
		}
	}
}

func (s *renameState) checkUses(fset *token.FileSet, cp *checkedPackage, idx *buildIndex,
	keyOfObj func(types.Object) (string, bool), live func(string) (string, bool), blockedBy func(string, types.Object, string)) {
	info, pkg := cp.info, cp.pkg
	scopeKeys := map[*types.Scope]string{}
	sk := func(sc *types.Scope) string {
		k, ok := scopeKeys[sc]
		if !ok {
			k = scopeKey(fset, sc, pkg)
			scopeKeys[sc] = k
		}
		return k
	}
	fileScope := map[*token.File]*types.Scope{}
	for _, f := range cp.files {
		fileScope[fset.File(f.Pos())] = info.Scopes[f]
	}
	before := func(sc *types.Scope, decl, use token.Pos) bool {
		return sc == pkg.Scope() || sc.Parent() == types.Universe || decl < use
	}
	for id, x := range info.Uses {
		if x == nil {
			continue
		}
		unqualified := x.Pkg() == nil || x.Pkg() == pkg || x.Parent() == nil
		if _, isPkg := x.(*types.PkgName); isPkg {
			unqualified = true
		}
		if x.Parent() == nil || !unqualified {
			continue
		}
		fs := fileScope[fset.File(id.Pos())]
		if fs == nil {
			continue
		}
		inner := fs.Innermost(id.Pos())
		if inner == nil {
			continue
		}
		xKey, xOurs := keyOfObj(x)
		if xOurs {
			if next, ok := live(xKey); ok {
				if _, found := inner.LookupParent(next, id.Pos()); found != nil && found != x {
					blockedBy(xKey, found, "a use would resolve to another "+next)
				}
				for sc := inner; sc != nil && sc != x.Parent(); sc = sc.Parent() {
					for _, c := range idx.scopeNew[sk(sc)][next] {
						if c.key != xKey && before(sc, c.obj.Pos(), id.Pos()) {
							s.drop(xKey, "a closer declaration would also become "+next)
						}
					}
				}
			}
		}
		for sc := inner; sc != nil && sc != x.Parent(); sc = sc.Parent() {
			for _, c := range idx.scopeNew[sk(sc)][id.Name] {
				if (xOurs && c.key == xKey) || c.obj == x || !before(sc, c.obj.Pos(), id.Pos()) {
					continue
				}
				if _, renamed := s.target[xKey]; xOurs && renamed {
					addTo(s.needs, c.key, xKey)
				} else {
					s.drop(c.key, "a use of the existing "+id.Name+" would move to it")
				}
			}
		}
	}
	for sel, selection := range info.Selections {
		o := selection.Obj()
		recv := selection.Recv()
		key, ours := keyOfObj(o)
		if ours {
			if next, ok := live(key); ok {
				if found, _, _ := types.LookupFieldOrMethod(recv, true, pkg, next); found != nil && found != o {
					blockedBy(key, found, "the selector "+sel.Sel.Name+" would reach another "+next)
				}
				for _, c := range idx.fieldNew[next] {
					if c.key == key {
						continue
					}
					if f2, _, _ := types.LookupFieldOrMethod(recv, true, c.obj.Pkg(), c.obj.Name()); f2 == c.obj {
						s.drop(key, "another field or method reachable from the same value would also become "+next)
						s.drop(c.key, "another field or method reachable from the same value would also become "+next)
					}
				}
			}
		}
		for _, c := range idx.fieldNew[o.Name()] {
			if c.obj == o || (ours && c.key == key) {
				continue
			}
			if f2, _, _ := types.LookupFieldOrMethod(recv, true, c.obj.Pkg(), c.obj.Name()); f2 == c.obj {
				if _, renamed := s.target[key]; ours && renamed {
					addTo(s.needs, c.key, key)
				} else {
					s.drop(c.key, "the existing "+o.Name()+" reachable from the same value would be shadowed")
				}
			}
		}
	}
}
