// python.go rewrites Python string literals, the text of f-strings included; names and comments stay as they are.

package main

import "strings"

type pyLexer struct {
	src   []byte
	m     map[string]string
	mode  rewriteMode
	edits []edit
}

var pyPrefix = map[string]bool{"r": true, "u": true, "b": true, "f": true, "rb": true, "br": true, "fr": true, "rf": true}

func rewritePython(src []byte, m map[string]string, mode rewriteMode) []edit {
	p := &pyLexer{src: src, m: m, mode: mode}
	p.code(0, false)
	return p.edits
}

// code scans until the end, or with inBrace until the brace that closes an f-string expression.
func (p *pyLexer) code(i int, inBrace bool) int {
	depth := 0
	for i < len(p.src) {
		c := p.src[i]
		switch {
		case c == '#':
			for i < len(p.src) && p.src[i] != '\n' {
				i++
			}
			continue
		case c == '\'' || c == '"':
			i = p.str(i, "")
			continue
		case isIdentStart(c):
			j := i
			for j < len(p.src) && isIdentPart(p.src[j]) {
				j++
			}
			prefix := strings.ToLower(string(p.src[i:j]))
			if j < len(p.src) && (p.src[j] == '\'' || p.src[j] == '"') && pyPrefix[prefix] {
				j = p.str(j, prefix)
			}
			i = j
			continue
		case c == '{':
			depth++
		case c == '}':
			if inBrace && depth == 0 {
				return i + 1
			}
			depth--
		}
		i++
	}
	return i
}

// str scans one literal from its opening quote and returns the offset after it. Only a literal without
// f-string expressions can match a value as a whole; a triple-quoted one takes both inner quote forms.
func (p *pyLexer) str(i int, prefix string) int {
	q := p.src[i]
	delim := 1
	if i+2 < len(p.src) && p.src[i+1] == q && p.src[i+2] == q {
		delim = 3
	}
	inner := q
	if delim == 3 {
		inner = 0
	}
	format := strings.Contains(prefix, "f")
	start, whole := i+delim, true
	for j := start; j < len(p.src); j++ {
		c := p.src[j]
		switch {
		case c == '\\':
			j++
		case c == '\n' && delim == 1:
			return j
		case c == q && (delim == 1 || j+2 < len(p.src) && p.src[j+1] == q && p.src[j+2] == q):
			p.literal(start, j, inner, whole)
			return j + delim
		case format && c == '{' && j+1 < len(p.src) && p.src[j+1] == '{':
			j++
		case format && c == '{':
			p.literal(start, j, inner, false)
			whole = false
			start = p.code(j+1, true)
			j = start - 1
		}
	}
	return len(p.src)
}

func (p *pyLexer) literal(start, end int, q byte, whole bool) {
	if e, ok := rewriteInner(string(p.src[start:end]), p.m, p.mode, q, whole, start, end); ok {
		p.edits = append(p.edits, e)
	}
}
