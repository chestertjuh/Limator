// analyze.go records, per declaration, what it would become and where it is used.

package main

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"path/filepath"
	"strings"
)

func (s *renameState) keyOf(fset *token.FileSet, pos token.Pos) (string, string, int, bool) {
	if !pos.IsValid() {
		return "", "", 0, false
	}
	p := fset.Position(pos)
	rel, err := filepath.Rel(s.opts.Root, p.Filename)
	if err != nil || strings.HasPrefix(rel, "..") || !strings.HasSuffix(rel, ".go") {
		return "", "", 0, false
	}
	rel = filepath.ToSlash(rel)
	for _, ex := range s.opts.Exclude {
		if rel == ex || strings.HasPrefix(rel, ex+"/") {
			return "", "", 0, false
		}
	}
	return fmt.Sprintf("%s:%d", rel, p.Offset), rel, p.Offset, true
}

func (s *renameState) noteOcc(key, file string, offset int, old string) {
	if s.occ[key] == nil {
		s.occ[key] = map[occurrence]bool{}
	}
	s.occ[key][occurrence{file, offset, old}] = true
}

func (s *renameState) drop(key, reason string) {
	if _, ok := s.conflict[key]; !ok {
		s.conflict[key] = reason
	}
}

func scopeKey(fset *token.FileSet, sc *types.Scope, pkg *types.Package) string {
	if sc == pkg.Scope() {
		return fmt.Sprintf("%p|pkg", pkg)
	}
	p := fset.Position(sc.Pos())
	return fmt.Sprintf("%p|%s:%d:%d", pkg, filepath.ToSlash(p.Filename), p.Offset, fset.Position(sc.End()).Offset)
}

// analyze records candidates and occurrences of one checked package and the checks that keep a rename from changing meaning.
func (s *renameState) analyze(fset *token.FileSet, cp *checkedPackage, guard map[string]uint8, idx *buildIndex) {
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
	candidate := func(o types.Object, key string) {
		if _, seen := s.old[key]; seen {
			return
		}
		s.old[key] = o.Name()
		if s.opts.Mention {
			s.declPkg[key] = strings.TrimSuffix(o.Pkg().Path(), "_test")
			s.declKind[key] = declKindOf(o)
		}
		if s.opts.Only != nil && !s.opts.Only[key[:strings.LastIndex(key, ":")]+"\t"+o.Name()] {
			return
		}
		if s.opts.Skip[o.Name()] {
			s.drop(key, "on the skip list")
			return
		}
		choices, why := s.opts.nameChoices(o.Name())
		if len(choices) == 0 {
			if why != "" {
				s.drop(key, why)
			}
			return
		}
		i := s.opts.Choice[key]
		if i >= len(choices) {
			i = len(choices) - 1
		}
		next := choices[i]
		s.choiceCount[key] = len(choices)
		if s.opts.Mention {
			// The mentions are judged after every build is checked (classifyMentions), when it is known which
			// packages import the declaration.
			s.target[key] = next
			return
		}
		kind := guard[o.Name()]
		if why := s.textReason(o, kind); why != "" {
			switch {
			case !s.opts.TestRewrite || kind != mentionTestCode:
				s.drop(key, why)
			case s.tests.unsafe[o.Name()]:
				s.drop(key, "a test names it in a literal that reads as prose or uses escapes, so it is not rewritten")
			default:
				// Only tests name it, as code: it is renamed and those test literals follow (resolveWithTests).
				s.testNamed[key] = true
			}
		}
		s.target[key] = next
	}
	register := func(o types.Object, key string) {
		if next, ok := s.target[key]; ok {
			idx.add(fset, pkg, o, key, next)
		}
	}
	for id, o := range info.Defs {
		k, file, off, ok := s.keyOf(fset, id.Pos())
		if !ok {
			continue
		}
		if o == nil {
			s.noteOcc(k, file, off, id.Name)
			continue
		}
		key, ok := keyOfObj(o)
		if !ok {
			continue
		}
		s.noteOcc(key, file, off, id.Name)
		if v, isVar := o.(*types.Var); isVar && v.Embedded() {
			if tn := embeddedTypeName(v.Type()); tn != nil {
				if tk, ok := keyOfObj(tn); ok {
					s.old[key] = o.Name()
					s.embedded[key] = tk
					addTo(s.links, key, tk)
					addTo(s.links, tk, key)
				}
			}
			continue
		}
		candidate(o, key)
		register(o, key)
	}
	for n, o := range info.Implicits {
		if _, ok := n.(*ast.CaseClause); !ok {
			continue
		}
		if key, ok := keyOfObj(o); ok {
			candidate(o, key)
			register(o, key)
		}
	}
	for id, o := range info.Uses {
		key, ok := keyOfObj(o)
		if !ok {
			continue
		}
		if _, file, off, ok := s.keyOf(fset, id.Pos()); ok {
			s.noteOcc(key, file, off, id.Name)
		}
	}
	s.linkConversions(cp, keyOfObj)
	if s.opts.Mention {
		s.noteTyped(fset, cp, keyOfObj)
	}
}

// linkConversions ties the fields of two struct types converted into each other, since a conversion needs the same field names on both sides.
func (s *renameState) linkConversions(cp *checkedPackage, keyOfObj func(types.Object) (string, bool)) {
	info := cp.info
	objOf := func(e ast.Expr) types.Object {
		switch x := e.(type) {
		case *ast.Ident:
			return info.Uses[x]
		case *ast.SelectorExpr:
			return info.Uses[x.Sel]
		case *ast.ParenExpr:
			if id, ok := x.X.(*ast.Ident); ok {
				return info.Uses[id]
			}
		}
		return nil
	}
	for _, f := range cp.files {
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) != 1 {
				return true
			}
			tn, ok := objOf(call.Fun).(*types.TypeName)
			if !ok {
				return true
			}
			arg := objOf(call.Args[0])
			if arg == nil {
				return true
			}
			if _, isVar := arg.(*types.Var); !isVar {
				return true
			}
			to, ok1 := tn.Type().Underlying().(*types.Struct)
			from, ok2 := arg.Type().Underlying().(*types.Struct)
			if !ok1 || !ok2 || to.NumFields() != from.NumFields() {
				return true
			}
			for i := 0; i < to.NumFields(); i++ {
				a, okA := keyOfObj(to.Field(i))
				b, okB := keyOfObj(from.Field(i))
				if okA && okB && a != b {
					addTo(s.links, a, b)
					addTo(s.links, b, a)
				}
			}
			return true
		})
	}
}

// How a string literal mentions a name. Only a template action or a reflection lookup can reach a field or a method;
// a literal that merely equals the name (a label, a log message) cannot.
const (
	mentionText uint8 = 1 << iota
	mentionTemplate
	mentionReflect
	// mentionTestCode: a string literal in a _test.go file names it as code ("g.check(", ".Field", "Field: "
	// or the bare name; see codeMentions). Tests that read source files look for such fragments; renaming the declaration turns them red, or,
	// for a test that asserts absence, makes them silently pass.
	mentionTestCode
)

// textReason says why a mention as text keeps o, or "" when it does not. Fields and methods are kept only for a
// template or reflection mention; a field called Name was kept before because some label said "Name", which kept
// thousands of declarations in a real module. Types, functions and other exported names keep the old rule, since
// tests and type-name comparisons list them by plain text. -guard all brings the old rule back for everything.
func (s *renameState) textReason(o types.Object, kind uint8) string {
	if kind == 0 {
		return ""
	}
	if s.opts.GuardAll || !isMember(o) {
		if guarded(o) {
			return "the name also appears as text (string literal or template)"
		}
		return ""
	}
	switch {
	case kind&mentionTestCode != 0:
		return "a test names it as code (a source-reading test would no longer find it)"
	case kind&mentionReflect != 0:
		return "the name is looked up by reflection (FieldByName or MethodByName)"
	case kind&mentionTemplate != 0:
		return "the name is used as a field in a template"
	}
	return ""
}

// isMember says whether o is a struct field or a method.
func isMember(o types.Object) bool {
	switch x := o.(type) {
	case *types.Var:
		return x.IsField()
	case *types.Func:
		sig, ok := x.Type().(*types.Signature)
		return ok && sig.Recv() != nil
	}
	return false
}

// guarded says whether a name could be looked up as text: exported names through reflection or templates, and functions and types that tests list by name.
func guarded(o types.Object) bool {
	if o.Exported() {
		return true
	}
	switch o.(type) {
	case *types.Func, *types.TypeName:
		return o.Parent() == nil || o.Parent() == o.Pkg().Scope()
	}
	return false
}

func embeddedTypeName(t types.Type) *types.TypeName {
	if p, ok := t.(*types.Pointer); ok {
		t = p.Elem()
	}
	switch n := t.(type) {
	case *types.Named:
		return n.Obj()
	case *types.Alias:
		return n.Obj()
	}
	return nil
}
