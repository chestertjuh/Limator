// dedupe.go removes the second of two equal values that a rename leaves behind where code accepted both spellings.

package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"sort"
	"strconv"
)

type cut struct{ from, to int }

// dedupeGo drops a repeated string in a case list or a slice literal, and a repeated map key whose value is the
// same text; a repeated key with a different value is left for the compiler to report.
func dedupeGo(src []byte, values map[string]bool) ([]byte, int, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "", src, parser.ParseComments)
	if err != nil {
		return nil, 0, err
	}
	off := func(p token.Pos) int { return fset.Position(p).Offset }
	var cuts []cut
	ast.Inspect(f, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.CaseClause:
			cuts = append(cuts, repeated(x.List, src, off, values)...)
		case *ast.BinaryExpr:
			if c, ok := repeatedOperand(x, src, off, values); ok {
				cuts = append(cuts, c)
			}
		case *ast.CompositeLit:
			if isListLiteral(x) {
				cuts = append(cuts, repeated(x.Elts, src, off, values)...)
			}
		}
		return true
	})
	if len(cuts) == 0 {
		return src, 0, nil
	}
	sort.Slice(cuts, func(i, j int) bool { return cuts[i].from > cuts[j].from })
	out := append([]byte(nil), src...)
	for _, c := range cuts {
		out = append(out[:c.from], out[c.to:]...)
	}
	return out, len(cuts), nil
}

// repeatedOperand drops the right side of a || or && chain when the same comparison already stands on its left.
func repeatedOperand(x *ast.BinaryExpr, src []byte, off func(token.Pos) int, values map[string]bool) (cut, bool) {
	if x.Op != token.LOR && x.Op != token.LAND {
		return cut{}, false
	}
	right := string(src[off(x.Y.Pos()):off(x.Y.End())])
	if !mentionsValue(x.Y, values) {
		return cut{}, false
	}
	for _, left := range operands(x.X, x.Op) {
		if string(src[off(left.Pos()):off(left.End())]) == right {
			return cut{off(x.X.End()), off(x.Y.End())}, true
		}
	}
	return cut{}, false
}

func operands(e ast.Expr, op token.Token) []ast.Expr {
	if b, ok := e.(*ast.BinaryExpr); ok && b.Op == op {
		return append(operands(b.X, op), b.Y)
	}
	if p, ok := e.(*ast.ParenExpr); ok {
		return operands(p.X, op)
	}
	return []ast.Expr{e}
}

func mentionsValue(e ast.Expr, values map[string]bool) bool {
	found := false
	ast.Inspect(e, func(n ast.Node) bool {
		if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING && values[unquote(lit.Value)] {
			found = true
		}
		return !found
	})
	return found
}

// isListLiteral keeps struct literals out: their positions are fields, so two equal strings are two fields.
func isListLiteral(x *ast.CompositeLit) bool {
	switch x.Type.(type) {
	case *ast.ArrayType, *ast.MapType:
		return true
	case nil:
		for _, e := range x.Elts {
			if lit, ok := e.(*ast.BasicLit); !ok || lit.Kind != token.STRING {
				return false
			}
		}
		return true
	}
	return false
}

// repeated only looks at the new values, so a list that repeats something on purpose keeps its shape.
func repeated(list []ast.Expr, src []byte, off func(token.Pos) int, values map[string]bool) []cut {
	seen := map[string]bool{}
	var cuts []cut
	for i, e := range list {
		id, ok := identity(e, src, off, values)
		if !ok {
			continue
		}
		if seen[id] && i > 0 {
			cuts = append(cuts, cut{off(list[i-1].End()), off(e.End())})
			continue
		}
		seen[id] = true
	}
	return cuts
}

// identity is the text that makes two elements the same: a string literal, or a string key with its value.
func identity(e ast.Expr, src []byte, off func(token.Pos) int, values map[string]bool) (string, bool) {
	switch x := e.(type) {
	case *ast.BasicLit:
		if x.Kind == token.STRING && values[unquote(x.Value)] {
			return x.Value, true
		}
	case *ast.KeyValueExpr:
		if k, ok := x.Key.(*ast.BasicLit); ok && k.Kind == token.STRING && values[unquote(k.Value)] {
			return k.Value + "\x00" + string(src[off(x.Value.Pos()):off(x.Value.End())]), true
		}
	}
	return "", false
}

func unquote(lit string) string {
	if s, err := strconv.Unquote(lit); err == nil {
		return s
	}
	return lit
}
