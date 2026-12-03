// wireflow.go follows values to an encoder, so a struct that reaches encoding/json through helpers, interface
// methods, wrappers like map[string]any or a field of type any is still seen as part of a wire format.

package main

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
)

// A node is a place a value of any type can pass through: a parameter of dynamic type ("P|<func>#<index>") or a
// struct field of dynamic type ("F|<field>"). Once a node reaches an encoder, everything that flows into it does.
type wireIn struct {
	cp  *checkedPackage
	ctx *funcCtx
	e   ast.Expr
}

// funcCtx is what a flow inside one top-level declaration needs: its parameters of dynamic type and every value
// assigned to each of its local variables.
type funcCtx struct {
	key     string
	params  map[types.Object]int
	assigns map[types.Object][]ast.Expr
}

type wireItem struct {
	node   string
	format uint8
}

type wireSeen struct {
	t      types.Type
	format uint8
}

type wireFlow struct {
	s           *renameState
	fset        *token.FileSet
	inflows     map[string][]wireIn
	reach       map[string]uint8
	queue       []wireItem
	methodName  map[string]string
	ifaceByName map[string][]string
	seenType    map[wireSeen]bool
	seenExpr    map[ast.Expr]uint8
	structs     []wireStruct
	identical   map[string][]*types.Struct
	jsonSeeds   []types.Type
}

// wireStruct is a struct type written in the source: a named type's struct or an anonymous one.
type wireStruct struct {
	id   string
	t    *types.Struct
	anon bool
}

// findWire marks, for one build, every struct of the module whose values reach an encoder. It iterates to a fixed
// point over every package of the build: a parameter that reaches an encoder makes the arguments of every call to
// it reach one, however many helpers deep and in whichever package of the module.
func (s *renameState) findWire(fset *token.FileSet, all []*checkedPackage) {
	w := &wireFlow{s: s, fset: fset, inflows: map[string][]wireIn{}, reach: map[string]uint8{},
		methodName: map[string]string{}, ifaceByName: map[string][]string{},
		seenType: map[wireSeen]bool{}, seenExpr: map[ast.Expr]uint8{}, identical: map[string][]*types.Struct{}}
	type sink struct {
		in     wireIn
		format uint8
	}
	var sinks []sink
	named := map[*ast.StructType]bool{}
	for _, cp := range all {
		w.indexMethods(cp)
		for _, f := range cp.files {
			for _, d := range f.Decls {
				ctx := w.newCtx(cp, d)
				ast.Inspect(d, func(n ast.Node) bool {
					switch x := n.(type) {
					case *ast.TypeSpec:
						if st, ok := x.Type.(*ast.StructType); ok {
							named[st] = true
						}
					case *ast.StructType:
						w.noteStruct(cp, x, !named[x])
					case *ast.AssignStmt:
						w.noteAssign(cp, ctx, x.Lhs, x.Rhs)
					case *ast.ValueSpec:
						lhs := make([]ast.Expr, len(x.Names))
						for i, id := range x.Names {
							lhs[i] = id
						}
						w.noteAssign(cp, ctx, lhs, x.Values)
					case *ast.CompositeLit:
						w.noteLiteral(cp, ctx, x)
					case *ast.CallExpr:
						fn := calleeOf(cp.info, x)
						if fn == nil {
							return true
						}
						if i, format := sinkArg(fn); i >= 0 {
							if i < len(x.Args) {
								sinks = append(sinks, sink{wireIn{cp, ctx, x.Args[i]}, format})
							}
							return true
						}
						w.noteCall(cp, ctx, fn, x)
					}
					return true
				})
			}
		}
	}
	w.linkIdentical()
	for _, t := range w.jsonSeeds {
		w.markType(t, wireJSON)
	}
	for _, sk := range sinks {
		w.flow(sk.in, sk.format)
	}
	for len(w.queue) > 0 {
		it := w.queue[0]
		w.queue = w.queue[1:]
		for _, in := range w.inflows[it.node] {
			w.flow(in, it.format)
		}
		w.toInterfaces(it)
	}
}

func (w *wireFlow) key(pos token.Pos) (string, bool) {
	k, _, _, ok := w.s.keyOf(w.fset, pos)
	return k, ok
}

func (w *wireFlow) newCtx(cp *checkedPackage, d ast.Decl) *funcCtx {
	ctx := &funcCtx{params: map[types.Object]int{}, assigns: map[types.Object][]ast.Expr{}}
	fd, ok := d.(*ast.FuncDecl)
	if !ok {
		return ctx
	}
	fo, ok := cp.info.Defs[fd.Name].(*types.Func)
	if !ok {
		return ctx
	}
	ctx.key, _ = w.key(fo.Pos())
	sig := fo.Type().(*types.Signature)
	for i := 0; i < sig.Params().Len(); i++ {
		if p := sig.Params().At(i); isDynamic(p.Type()) {
			ctx.params[p] = i
		}
	}
	return ctx
}

// indexMethods records which declarations are methods of concrete types and which are interface methods, by name.
func (w *wireFlow) indexMethods(cp *checkedPackage) {
	for _, o := range cp.info.Defs {
		fn, ok := o.(*types.Func)
		if !ok {
			continue
		}
		recv := fn.Type().(*types.Signature).Recv()
		if recv == nil {
			continue
		}
		k, ok := w.key(fn.Pos())
		if !ok {
			continue
		}
		if _, isIface := recv.Type().Underlying().(*types.Interface); isIface {
			w.ifaceByName[fn.Name()] = append(w.ifaceByName[fn.Name()], k)
		} else {
			w.methodName[k] = fn.Name()
		}
	}
}

func objOfIdent(info *types.Info, e ast.Expr) types.Object {
	id, ok := ast.Unparen(e).(*ast.Ident)
	if !ok {
		return nil
	}
	if o := info.Defs[id]; o != nil {
		return o
	}
	return info.Uses[id]
}

// noteAssign records x = v for local variables, and v as a value stored in a field of dynamic type for x.F = v.
func (w *wireFlow) noteAssign(cp *checkedPackage, ctx *funcCtx, lhs, rhs []ast.Expr) {
	if len(lhs) != len(rhs) {
		return
	}
	for i, l := range lhs {
		if sel, ok := ast.Unparen(l).(*ast.SelectorExpr); ok {
			if v, ok := cp.info.Uses[sel.Sel].(*types.Var); ok && v.IsField() && isDynamic(v.Type()) {
				if k, ok := w.key(v.Pos()); ok {
					w.inflows["F|"+k] = append(w.inflows["F|"+k], wireIn{cp, ctx, rhs[i]})
				}
			}
			continue
		}
		if v, ok := objOfIdent(cp.info, l).(*types.Var); ok && !v.IsField() {
			ctx.assigns[v] = append(ctx.assigns[v], rhs[i])
		}
	}
}

// noteLiteral records the values a struct literal stores in fields of dynamic type (envelope{Data: x}).
func (w *wireFlow) noteLiteral(cp *checkedPackage, ctx *funcCtx, lit *ast.CompositeLit) {
	t := cp.info.TypeOf(lit)
	if t == nil {
		return
	}
	if p, ok := t.Underlying().(*types.Pointer); ok {
		t = p.Elem()
	}
	st, ok := t.Underlying().(*types.Struct)
	if !ok {
		return
	}
	for i, el := range lit.Elts {
		var field *types.Var
		value := el
		if kv, ok := el.(*ast.KeyValueExpr); ok {
			if id, ok := kv.Key.(*ast.Ident); ok {
				field, _ = cp.info.Uses[id].(*types.Var)
			}
			value = kv.Value
		} else if i < st.NumFields() {
			field = st.Field(i)
		}
		if field == nil || !isDynamic(field.Type()) {
			continue
		}
		if k, ok := w.key(field.Pos()); ok {
			w.inflows["F|"+k] = append(w.inflows["F|"+k], wireIn{cp, ctx, value})
		}
	}
}

// noteCall records each argument handed to a parameter of dynamic type of a function or method of the module,
// interface methods included.
func (w *wireFlow) noteCall(cp *checkedPackage, ctx *funcCtx, fn *types.Func, call *ast.CallExpr) {
	k, ok := w.key(fn.Pos())
	if !ok {
		return
	}
	sig := fn.Type().(*types.Signature)
	n := sig.Params().Len()
	for i, a := range call.Args {
		idx := i
		if sig.Variadic() && idx >= n-1 {
			idx = n - 1
		}
		if idx >= n || !isDynamic(sig.Params().At(idx).Type()) {
			continue
		}
		node := fmt.Sprintf("P|%s#%d", k, idx)
		w.inflows[node] = append(w.inflows[node], wireIn{cp, ctx, a})
	}
}

func (w *wireFlow) activate(node string, format uint8) {
	add := format &^ w.reach[node]
	if add == 0 {
		return
	}
	w.reach[node] |= add
	w.queue = append(w.queue, wireItem{node, add})
}

// toInterfaces carries a reaching parameter of a concrete method to the interface methods of the same name, so a
// call through the interface counts too. Matching by name is wider than matching by implementation, which only
// adds json tags that keep the encoded form, never removes one.
func (w *wireFlow) toInterfaces(it wireItem) {
	if len(it.node) < 2 || it.node[:2] != "P|" {
		return
	}
	rest := it.node[2:]
	hash := len(rest) - 1
	for hash >= 0 && rest[hash] != '#' {
		hash--
	}
	if hash < 0 {
		return
	}
	name, ok := w.methodName[rest[:hash]]
	if !ok {
		return
	}
	for _, ik := range w.ifaceByName[name] {
		w.activate("P|"+ik+rest[hash:], it.format)
	}
}

// flow follows one expression that reaches an encoder: its static type is walked, and a value of dynamic type is
// traced back through literals, local variables, parameters and fields of dynamic type.
func (w *wireFlow) flow(in wireIn, format uint8) {
	e := ast.Unparen(in.e)
	if w.seenExpr[e]&format == format {
		return
	}
	w.seenExpr[e] |= format
	info := in.cp.info
	if t := info.TypeOf(e); t != nil {
		w.markType(t, format)
	}
	next := func(x ast.Expr) { w.flow(wireIn{in.cp, in.ctx, x}, format) }
	switch x := e.(type) {
	case *ast.CompositeLit:
		for _, el := range x.Elts {
			if kv, ok := el.(*ast.KeyValueExpr); ok {
				next(kv.Value)
			} else {
				next(el)
			}
		}
	case *ast.UnaryExpr:
		if x.Op == token.AND {
			next(x.X)
		}
	case *ast.StarExpr:
		next(x.X)
	case *ast.Ident:
		o := info.Uses[x]
		if o == nil || in.ctx == nil {
			return
		}
		if i, ok := in.ctx.params[o]; ok && in.ctx.key != "" {
			w.activate(fmt.Sprintf("P|%s#%d", in.ctx.key, i), format)
		}
		for _, r := range in.ctx.assigns[o] {
			next(r)
		}
	case *ast.SelectorExpr:
		if v, ok := info.Uses[x.Sel].(*types.Var); ok && v.IsField() && isDynamic(v.Type()) {
			if k, ok := w.key(v.Pos()); ok {
				w.activate("F|"+k, format)
			}
		}
	case *ast.CallExpr:
		if tv, ok := info.Types[x.Fun]; ok && tv.IsType() && len(x.Args) == 1 {
			next(x.Args[0])
		}
	}
}

// markType marks every struct of the module that a value of type t carries, through pointers, slices, arrays, maps
// and the fields of other structs, as the encoder walks them. A field of dynamic type becomes a node, so what is
// stored in it (envelope{Data: x}) reaches the encoder as well.
func (w *wireFlow) markType(t types.Type, format uint8) {
	for t != nil {
		if w.seenType[wireSeen{t, format}] {
			return
		}
		w.seenType[wireSeen{t, format}] = true
		switch x := t.(type) {
		case *types.Pointer:
			t = x.Elem()
		case *types.Slice:
			t = x.Elem()
		case *types.Array:
			t = x.Elem()
		case *types.Map:
			w.markType(x.Key(), format)
			t = x.Elem()
		case *types.Alias:
			t = types.Unalias(x)
		case *types.Named:
			t = x.Underlying()
		case *types.Struct:
			id, ours := w.s.structID(w.fset, x)
			if !ours {
				return
			}
			w.s.wire[id] |= format
			for _, same := range w.identical[id] {
				w.markType(same, format)
			}
			for i := 0; i < x.NumFields(); i++ {
				f := x.Field(i)
				if isDynamic(f.Type()) {
					if k, ok := w.key(f.Pos()); ok {
						w.activate("F|"+k, format)
					}
				}
				w.markType(f.Type(), format)
			}
			return
		default:
			return
		}
	}
}

// noteStruct records a struct type written in the source. A struct with a json key in any field tag is a json
// payload by its own declaration, so it and every struct it carries count as reaching encoding/json even when the
// path to the encoder is not seen. With -wiretag anon every anonymous struct counts as one too.
func (w *wireFlow) noteStruct(cp *checkedPackage, st *ast.StructType, anon bool) {
	t, ok := cp.info.TypeOf(st).(*types.Struct)
	if !ok {
		return
	}
	id, ok := w.s.structID(w.fset, t)
	if !ok {
		return
	}
	w.structs = append(w.structs, wireStruct{id, t, anon})
	if anon && w.s.opts.WireAnon {
		w.jsonSeeds = append(w.jsonSeeds, t)
		return
	}
	for _, fl := range st.Fields.List {
		if fl.Tag != nil && hasJSONKey(fl.Tag.Value) {
			w.jsonSeeds = append(w.jsonSeeds, t)
			return
		}
	}
}

// linkIdentical ties the fields of an anonymous struct type to those of every identical struct type, named or
// not. A value of one is assigned to the other (b.Insurance = &struct{...}{}), which only compiles while names and
// tags stay the same on both sides: they are renamed together or not at all, and reach the same encoders.
func (w *wireFlow) linkIdentical() {
	type shape struct {
		n     int
		first string
	}
	byShape := map[shape][]wireStruct{}
	for _, ws := range w.structs {
		sh := shape{ws.t.NumFields(), ws.t.Field(0).Name()}
		byShape[sh] = append(byShape[sh], ws)
	}
	for _, group := range byShape {
		for i, a := range group {
			for _, b := range group[i+1:] {
				if a.id == b.id || !(a.anon || b.anon) || !types.Identical(a.t, b.t) {
					continue
				}
				w.identical[a.id] = append(w.identical[a.id], b.t)
				w.identical[b.id] = append(w.identical[b.id], a.t)
				for f := 0; f < a.t.NumFields(); f++ {
					ka, okA := w.key(a.t.Field(f).Pos())
					kb, okB := w.key(b.t.Field(f).Pos())
					if okA && okB && ka != kb {
						addTo(w.s.links, ka, kb)
						addTo(w.s.links, kb, ka)
					}
				}
			}
		}
	}
}
