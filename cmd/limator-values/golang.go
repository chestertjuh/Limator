// golang.go finds the string literals of a Go file with the standard scanner, so comments stay untouched.

package main

import (
	"fmt"
	"go/scanner"
	"go/token"
)

func rewriteGo(src []byte, m map[string]string, mode rewriteMode) ([]edit, error) {
	fset := token.NewFileSet()
	file := fset.AddFile("", fset.Base(), len(src))
	var errs scanner.ErrorList
	var s scanner.Scanner
	s.Init(file, src, func(pos token.Position, msg string) { errs.Add(pos, msg) }, 0)
	var edits []edit
	for {
		pos, tok, lit := s.Scan()
		if tok == token.EOF {
			break
		}
		if tok != token.STRING || len(lit) < 2 {
			continue
		}
		off := file.Offset(pos)
		if e, ok := rewriteInner(lit[1:len(lit)-1], m, mode, lit[0], true, off+1, off+len(lit)-1); ok {
			edits = append(edits, e)
		}
	}
	if errs.Len() > 0 {
		return nil, fmt.Errorf("not valid Go: %w", errs.Err())
	}
	return edits, nil
}
