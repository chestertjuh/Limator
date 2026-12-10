// script.go rewrites TypeScript, JavaScript and JSON: string and template literals, and properties named after a value.

package main

import "strings"

type lexer struct {
	src     []byte
	m       map[string]string
	mode    rewriteMode
	edits   []edit
	prev    byte
	word    string
	open    []byte
	jsx     bool
	collect bool
	frames  []*frame
	objects []*frame
}

func rewriteScript(src []byte, m map[string]string, mode rewriteMode) []edit {
	lx := &lexer{src: src, m: m, mode: mode}
	lx.code(0, false)
	return lx.edits
}

// rewriteJSX also renames JSX attributes, which name the same property as the component's props type.
func rewriteJSX(src []byte, m map[string]string, mode rewriteMode) []edit {
	lx := &lexer{src: src, m: m, mode: mode, jsx: true}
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
			start := i
			i = lx.quoted(i, c)
			if i > start+1 {
				lx.member(string(lx.src[start+1:i-1]), start, i)
			}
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
		case c == '<' && lx.jsx && i+1 < len(lx.src) && isIdentStart(lx.src[i+1]) && lx.regexAllowed():
			i = lx.tag(i)
			continue
		case isIdentStart(c):
			i = lx.ident(i)
			continue
		case c == '{':
			depth++
			lx.open = append(lx.open, c)
			if lx.collect {
				lx.frames = append(lx.frames, &frame{level: len(lx.open)})
			}
		case c == '}':
			if inBrace && depth == 0 {
				return i + 1
			}
			lx.closeFrame(i)
			depth--
			lx.pop()
		case c == '(':
			lx.open = append(lx.open, c)
		case c == '[':
			lx.open = append(lx.open, c)
			if lx.collect {
				lx.frames = append(lx.frames, &frame{level: len(lx.open), array: true, open: i})
			}
		case c == ']':
			lx.closeFrame(i)
			lx.pop()
		case c == ')':
			lx.pop()
		case c == ',' || c == ';':
			lx.separator(i)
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

// expr scans an embedded expression up to its closing brace with fresh nesting, so a brace in a template or
// JSX attribute never closes the object around it.
func (lx *lexer) expr(i int) int {
	saved, open, frames := lx.prev, lx.open, lx.frames
	lx.mark('{', "")
	lx.open, lx.frames = nil, nil
	end := lx.code(i, true)
	lx.mark(saved, "")
	lx.open, lx.frames = open, frames
	return end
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
				start = lx.expr(j + 2)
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
	dot := lx.prev == '.' && lx.word == "" && !spread(lx.src, i)
	if next, ok := lx.m[word]; ok && lx.mode == modeCode && (dot || lx.isMember(j)) {
		lx.edits = append(lx.edits, edit{start: i, end: j, text: next, kind: "property", words: []string{word}})
	}
	if !dot {
		lx.member(word, i, j)
	}
	lx.mark('a', word)
	return j
}

// spread tells "...name" from a member access: the name is a variable, not a property.
func spread(src []byte, i int) bool {
	k := i - 1
	for k >= 0 && (src[k] == ' ' || src[k] == '\t' || src[k] == '\n' || src[k] == '\r') {
		k--
	}
	return k >= 2 && src[k] == '.' && src[k-1] == '.' && src[k-2] == '.'
}

// isMember tells a key in an object or type literal from any other name: it opens a member and a colon follows.
func (lx *lexer) isMember(after int) bool {
	if lx.word != "" || strings.IndexByte("{,;", lx.prev) < 0 || len(lx.open) == 0 || lx.open[len(lx.open)-1] != '{' {
		return false
	}
	return lx.colonAfter(after) >= 0
}

func (lx *lexer) colonAfter(k int) int {
	for k < len(lx.src) && (lx.src[k] == ' ' || lx.src[k] == '\t') {
		k++
	}
	if k < len(lx.src) && lx.src[k] == '?' {
		k++
	}
	if k < len(lx.src) && lx.src[k] == ':' {
		return k
	}
	return -1
}

func isIdentStart(c byte) bool {
	return c == '_' || c == '$' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

func isIdentPart(c byte) bool {
	return isIdentStart(c) || c >= '0' && c <= '9'
}
