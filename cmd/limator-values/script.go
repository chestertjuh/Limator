// script.go rewrites TypeScript, JavaScript and JSON: string and template literals, and properties named after a value.

package main

import "strings"

type lexer struct {
	src   []byte
	m     map[string]string
	mode  rewriteMode
	edits []edit
	prev  byte
	word  string
	open  []byte
}

func rewriteScript(src []byte, m map[string]string, mode rewriteMode) []edit {
	lx := &lexer{src: src, m: m, mode: mode}
	lx.code(0, false)
	return lx.edits
}

// code scans until the end, or with inBrace until the brace that closes a template expression, and returns
// the offset after it.
func (lx *lexer) code(i int, inBrace bool) int {
	depth := 0
	for i < len(lx.src) {
		c := lx.src[i]
		switch {
		case c == '/' && i+1 < len(lx.src) && lx.src[i+1] == '/':
			for i < len(lx.src) && lx.src[i] != '\n' {
				i++
			}
			continue
		case c == '/' && i+1 < len(lx.src) && lx.src[i+1] == '*':
			end := strings.Index(string(lx.src[i+2:]), "*/")
			if end < 0 {
				return len(lx.src)
			}
			i += end + 4
			continue
		case c == '\'' || c == '"':
			i = lx.quoted(i, c)
			lx.mark('"', "")
			continue
		case c == '`':
			i = lx.template(i)
			lx.mark('"', "")
			continue
		case c == '/' && lx.regexAllowed():
			i = lx.regex(i)
			lx.mark('"', "")
			continue
		case isIdentStart(c):
			i = lx.ident(i)
			continue
		case c == '{':
			depth++
			lx.open = append(lx.open, c)
		case c == '}':
			if inBrace && depth == 0 {
				return i + 1
			}
			depth--
			lx.pop()
		case c == '(' || c == '[':
			lx.open = append(lx.open, c)
		case c == ')' || c == ']':
			lx.pop()
		}
		if c != ' ' && c != '\t' && c != '\n' && c != '\r' {
			lx.mark(c, "")
		}
		i++
	}
	return i
}

func (lx *lexer) pop() {
	if len(lx.open) > 0 {
		lx.open = lx.open[:len(lx.open)-1]
	}
}

func (lx *lexer) mark(c byte, word string) {
	lx.prev, lx.word = c, word
}

// regexAllowed tells a regular expression from a division by what stands before the slash.
func (lx *lexer) regexAllowed() bool {
	switch lx.word {
	case "return", "typeof", "case", "do", "else", "in", "of", "new", "delete", "void", "throw", "yield", "await":
		return true
	case "":
	default:
		return false
	}
	return lx.prev == 0 || strings.IndexByte("(,=:[!&|?{};+-*%<>~^", lx.prev) >= 0
}

func (lx *lexer) regex(i int) int {
	inClass := false
	for j := i + 1; j < len(lx.src); j++ {
		switch c := lx.src[j]; {
		case c == '\\':
			j++
		case c == '\n':
			return j
		case c == '[':
			inClass = true
		case c == ']':
			inClass = false
		case c == '/' && !inClass:
			j++
			for j < len(lx.src) && isIdentPart(lx.src[j]) {
				j++
			}
			return j
		}
	}
	return len(lx.src)
}

func (lx *lexer) quoted(i int, q byte) int {
	j := i + 1
	for j < len(lx.src) && lx.src[j] != q && lx.src[j] != '\n' {
		if lx.src[j] == '\\' {
			j++
		}
		j++
	}
	if j >= len(lx.src) || lx.src[j] != q {
		return j
	}
	lx.literal(i+1, j, q, true)
	return j + 1
}

// template rewrites the text parts of a template literal; the expressions inside are scanned as code, and only
// a template without expressions can match a value as a whole.
func (lx *lexer) template(i int) int {
	start := i + 1
	whole := true
	for j := start; j < len(lx.src); j++ {
		switch lx.src[j] {
		case '\\':
			j++
		case '`':
			lx.literal(start, j, '`', whole)
			return j + 1
		case '$':
			if j+1 < len(lx.src) && lx.src[j+1] == '{' {
				lx.literal(start, j, '`', false)
				whole = false
				saved, open := lx.prev, lx.open
				lx.mark('{', "")
				lx.open = nil
				start = lx.code(j+2, true)
				lx.mark(saved, "")
				lx.open = open
				j = start - 1
			}
		}
	}
	return len(lx.src)
}

func (lx *lexer) literal(start, end int, q byte, whole bool) {
	if e, ok := rewriteInner(string(lx.src[start:end]), lx.m, lx.mode, q, whole, start, end); ok {
		lx.edits = append(lx.edits, e)
	}
}

// ident renames a property that carries a value's name: after a dot, or as a key before a colon in an object
// or type literal. A ternary branch, a case label and a plain variable keep their name.
func (lx *lexer) ident(i int) int {
	j := i
	for j < len(lx.src) && isIdentPart(lx.src[j]) {
		j++
	}
	word := string(lx.src[i:j])
	if next, ok := lx.m[word]; ok && lx.mode == modeCode && lx.isProperty(j) {
		lx.edits = append(lx.edits, edit{start: i, end: j, text: next, kind: "property", words: []string{word}})
	}
	lx.mark('a', word)
	return j
}

func (lx *lexer) isProperty(after int) bool {
	if lx.prev == '.' && lx.word == "" {
		return true
	}
	if lx.word != "" || strings.IndexByte("{,;", lx.prev) < 0 || len(lx.open) == 0 || lx.open[len(lx.open)-1] != '{' {
		return false
	}
	k := after
	for k < len(lx.src) && (lx.src[k] == ' ' || lx.src[k] == '\t') {
		k++
	}
	if k < len(lx.src) && lx.src[k] == '?' {
		k++
	}
	return k < len(lx.src) && lx.src[k] == ':'
}

func isIdentStart(c byte) bool {
	return c == '_' || c == '$' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

func isIdentPart(c byte) bool {
	return isIdentStart(c) || c >= '0' && c <= '9'
}
