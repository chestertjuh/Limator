// mentionscan.go finds the mentions for -guard mention: where each literal stands, which test functions read Go
// source, and what the type check says about calls, struct tags and imports.

package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

// walkSources calls fn for every .go, .tmpl and .gohtml file under root, outside .git, node_modules, vendor and
// the excluded folders.
func walkSources(root string, exclude []string, fn func(rel, abs string, data []byte) error) error {
	return filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if d.Name() == ".git" || d.Name() == "node_modules" || d.Name() == "vendor" {
				return filepath.SkipDir
			}
			return nil
		}
		for _, ex := range exclude {
			if rel == ex || strings.HasPrefix(rel, ex+"/") {
				return nil
			}
		}
		ext := filepath.Ext(p)
		if ext != ".go" && ext != ".tmpl" && ext != ".gohtml" {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return fn(rel, p, data)
	})
}

// dirSource holds, for the tests of one folder, the functions that read Go source and the names they use; a
// package-level value counts as source context only when such a function uses it.
type dirSource struct {
	funcs  map[string]bool
	idents map[string]bool
}

var goFileLit = regexp.MustCompile(`\.go(\W|$)`)

// findSourceReaders marks the test functions that read Go source: a function reads when it calls a reader
// (os.ReadFile, filepath.WalkDir, parser.ParseFile, ... or a helper whose name matches readernames) or a function of
// the same folder that reads; it reads Go source when it, or what it calls, also names a .go file or uses go/parser
// or go/ast. A test that reads a JSON fixture is not a source-reading test.
func findSourceReaders(root string, exclude []string, rules *mentionRules) (map[string]*dirSource, error) {
	type fnInfo struct {
		calls        map[string]bool
		idents       map[string]bool
		reads, goish bool
	}
	per := map[string]map[string]*fnInfo{}
	err := walkSources(root, exclude, func(rel, abs string, data []byte) error {
		if !strings.HasSuffix(rel, "_test.go") {
			return nil
		}
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, abs, data, parser.SkipObjectResolution)
		if err != nil {
			return nil
		}
		imports := map[string]bool{}
		for _, im := range f.Imports {
			p := strings.Trim(im.Path.Value, "\"`")
			name := path.Base(p)
			if im.Name != nil {
				name = im.Name.Name
			}
			imports[name] = true
		}
		dir := path.Dir(rel)
		if per[dir] == nil {
			per[dir] = map[string]*fnInfo{}
		}
		for _, d := range f.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil {
				continue
			}
			g := per[dir][fd.Name.Name]
			if g == nil {
				g = &fnInfo{calls: map[string]bool{}, idents: map[string]bool{}}
				per[dir][fd.Name.Name] = g
			}
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.CallExpr:
					if rules.reader.MatchString(types.ExprString(x.Fun)) {
						g.reads = true
					}
					var name string
					switch fn := x.Fun.(type) {
					case *ast.Ident:
						name = fn.Name
					case *ast.SelectorExpr:
						if id, ok := fn.X.(*ast.Ident); !ok || !imports[id.Name] {
							name = fn.Sel.Name
						}
					}
					if name != "" {
						g.calls[name] = true
						if rules.readerName.MatchString(name) {
							g.reads = true
						}
					}
				case *ast.SelectorExpr:
					if id, ok := x.X.(*ast.Ident); ok && (id.Name == "parser" || id.Name == "ast") && imports[id.Name] {
						g.goish = true
					}
				case *ast.BasicLit:
					if x.Kind == token.STRING && goFileLit.MatchString(x.Value) {
						g.goish = true
					}
				case *ast.Ident:
					g.idents[x.Name] = true
				}
				return true
			})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	out := map[string]*dirSource{}
	for dir, fns := range per {
		for changed := true; changed; {
			changed = false
			for _, f := range fns {
				for c := range f.calls {
					g := fns[c]
					if g == nil || g == f {
						continue
					}
					if g.reads && !f.reads {
						f.reads, changed = true, true
					}
					if g.goish && !f.goish {
						f.goish, changed = true, true
					}
				}
			}
		}
		ds := &dirSource{funcs: map[string]bool{}, idents: map[string]bool{}}
		for name, f := range fns {
			if f.reads && f.goish {
				ds.funcs[name] = true
				for id := range f.idents {
					ds.idents[id] = true
				}
			}
		}
		if len(ds.funcs) > 0 {
			out[dir] = ds
		}
	}
	return out, nil
}

// litContext says where a literal stands, from the stack of its parents.
func litContext(stack []ast.Node, lit ast.Node, logCall *regexp.Regexp) (ctx uint8, callee string, logArg, typeCmp bool) {
	i := len(stack) - 1
	child := lit
	for i >= 0 {
		if _, ok := stack[i].(*ast.ParenExpr); !ok {
			break
		}
		child = stack[i]
		i--
	}
	if i < 0 {
		return ctxOther, "", false, false
	}
	typeish := func(e ast.Expr) bool {
		t := types.ExprString(e)
		return strings.Contains(t, "Name()") || strings.Contains(t, "TypeOf") || strings.Contains(t, "%T")
	}
	switch p := stack[i].(type) {
	case *ast.KeyValueExpr:
		if p.Key == child {
			return ctxMapKey, "", false, false
		}
		return ctxFieldValue, "", false, false
	case *ast.IndexExpr:
		if p.Index == child {
			return ctxMapKey, "", false, false
		}
	case *ast.BinaryExpr:
		if p.Op == token.EQL || p.Op == token.NEQ {
			other := p.X
			if other == child {
				other = p.Y
			}
			return ctxCompare, "", false, typeish(other)
		}
	case *ast.CaseClause:
		if i >= 2 {
			if sw, ok := stack[i-2].(*ast.SwitchStmt); ok && sw.Tag != nil {
				typeCmp = typeish(sw.Tag)
			}
		}
		return ctxCompare, "", false, typeCmp
	case *ast.CompositeLit:
		// An element of a literal handed straight to a call takes that call: w.Write([]string{"Name", ...}) is a
		// CSV header, t.Errorf(..., []string{"Name"}) text for a person.
		if i >= 1 {
			if call, ok := stack[i-1].(*ast.CallExpr); ok && call.Fun != stack[i] {
				callee = types.ExprString(call.Fun)
				return ctxElement, callee, logCall.MatchString(callee), false
			}
		}
		return ctxElement, "", false, false
	case *ast.CallExpr:
		if p.Fun != child {
			callee = types.ExprString(p.Fun)
			return ctxCallArg, callee, logCall.MatchString(callee), false
		}
	case *ast.AssignStmt, *ast.ValueSpec, *ast.ReturnStmt:
		return ctxAssign, "", false, false
	}
	return ctxOther, "", false, false
}

// noteLiteral records the mentions one string literal makes.
func noteLiteral(add func(*textMention), base textMention, raw, v string) {
	if identLike.MatchString(v) {
		m := base
		m.name, m.shape, m.offset = v, shapeWhole, -1
		if len(raw) == len(v)+2 && raw[1:len(raw)-1] == v {
			m.offset = base.lit + 1
		}
		add(&m)
	} else if base.test {
		data := isDataLike(v)
		vv, off, ok := valueOffsets(raw)
		for _, cm := range codeMentions(v) {
			m := base
			m.name, m.shape, m.data, m.exact, m.offset = cm.name, cm.shape, data, exactPattern(v, cm.name), -1
			if ok && vv == v && cm.start < len(off) {
				if at := off[cm.start]; at+len(cm.name) <= len(raw) && raw[at:at+len(cm.name)] == cm.name {
					m.offset = base.lit + at
				}
			}
			add(&m)
		}
	}
	for _, name := range templateNames(v) {
		m := base
		m.name, m.shape, m.offset = name, shapeTemplate, -1
		add(&m)
	}
}

func declKindOf(o types.Object) uint8 {
	if isMember(o) {
		if _, ok := o.(*types.Var); ok {
			return kindField
		}
		return kindMethod
	}
	if _, ok := o.(*types.TypeName); ok {
		return kindType
	}
	if o.Parent() != nil && o.Pkg() != nil && o.Parent() != o.Pkg().Scope() {
		return kindLocal
	}
	return kindOther
}

// noteTyped records, from one checked package, the wire name of every struct field (its json name, or its Go name
// without one; "" when it is not on the wire) and, per string literal handed to a call, whether the callee is outside
// the module ('e'), in reflect ('r') or inside the module ('m').
func (s *renameState) noteTyped(fset *token.FileSet, cp *checkedPackage, keyOfObj func(types.Object) (string, bool)) {
	info := cp.info
	for _, f := range cp.files {
		ast.Inspect(f, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.StructType:
				for _, fl := range x.Fields.List {
					tag := ""
					if fl.Tag != nil {
						tag = fl.Tag.Value
					}
					for _, id := range fl.Names {
						key, ok := keyOfObj(info.Defs[id])
						if !ok {
							continue
						}
						wire := ""
						if id.IsExported() {
							switch j := jsonName(tag); j {
							case "", "?":
								wire = id.Name
							case "-":
							default:
								wire = j
							}
						}
						s.fieldWire[key] = wire
					}
				}
			case *ast.CallExpr:
				kind := byte('m')
				if fn := calleeOf(info, x); fn != nil && fn.Pkg() != nil {
					// Only these look a name up; reflect.DeepEqual and the rest take values.
					if n := fn.Name(); fn.Pkg().Path() == "reflect" && (n == "FieldByName" || n == "MethodByName") {
						kind = 'r'
					} else if _, _, _, ours := s.keyOf(fset, fn.Pos()); !ours {
						kind = 'e'
					}
				} else if tv, ok := info.Types[x.Fun]; ok && tv.IsType() {
					kind = 'e'
				}
				note := func(e ast.Expr) {
					if lit, ok := ast.Unparen(e).(*ast.BasicLit); ok && lit.Kind == token.STRING {
						if _, file, off, ok := s.keyOf(fset, lit.Pos()); ok {
							k := file + ":" + itoa(off)
							if prev := s.litCallee[k]; prev == 0 || prev == 'e' {
								s.litCallee[k] = kind
							}
						}
					}
				}
				for _, a := range x.Args {
					note(a)
					// The elements of a literal handed straight to the call (see litContext).
					if cl, ok := ast.Unparen(a).(*ast.CompositeLit); ok {
						for _, el := range cl.Elts {
							if _, kv := el.(*ast.KeyValueExpr); !kv {
								note(el)
							}
						}
					}
				}
			}
			return true
		})
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

// noteImports records, for every folder of the module in this build, its package and the module packages its code
// and tests import, directly or through others.
func (s *renameState) noteImports(c *buildChecker) {
	memo := map[string]map[string]bool{}
	var closure func(string) map[string]bool
	closure = func(p string) map[string]bool {
		if m, ok := memo[p]; ok {
			return m
		}
		m := map[string]bool{}
		memo[p] = m
		lp := c.listed[p]
		if lp == nil {
			return m
		}
		for _, imp := range lp.Imports {
			if to, ok := lp.ImportMap[imp]; ok {
				imp = to
			}
			if !c.isMain(imp) {
				continue
			}
			m[imp] = true
			for k := range closure(imp) {
				m[k] = true
			}
		}
		return m
	}
	for p, lp := range c.listed {
		if !c.isMain(p) {
			continue
		}
		rel, err := filepath.Rel(s.opts.Root, lp.Dir)
		if err != nil {
			continue
		}
		rel = filepath.ToSlash(rel)
		s.dirPkg[rel] = p
		u := s.dirUses[rel]
		if u == nil {
			u = map[string]bool{}
			s.dirUses[rel] = u
		}
		for k := range closure(p) {
			u[k] = true
		}
		for _, imp := range append(append([]string{}, lp.TestImports...), lp.XTestImports...) {
			if !c.isMain(imp) {
				continue
			}
			u[imp] = true
			for k := range closure(imp) {
				u[k] = true
			}
		}
	}
}
