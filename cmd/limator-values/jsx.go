// jsx.go renames the attributes of a JSX opening tag, so a renamed props member and its uses stay one name.

package main

// tag scans a JSX opening tag from its '<' and returns the offset after it; attribute values are scanned as a
// string or as an embedded expression.
func (lx *lexer) tag(i int) int {
	j := i + 1
	for j < len(lx.src) && (isIdentPart(lx.src[j]) || lx.src[j] == '.' || lx.src[j] == '-' || lx.src[j] == ':') {
		j++
	}
	for j < len(lx.src) {
		switch c := lx.src[j]; {
		case c == '>':
			lx.mark('>', "")
			return j + 1
		case c == '{':
			j = lx.expr(j + 1)
		case isIdentStart(c):
			j = lx.attribute(j)
		default:
			j++
		}
	}
	return j
}

func (lx *lexer) attribute(i int) int {
	j := i
	plain := true
	for j < len(lx.src) && (isIdentPart(lx.src[j]) || lx.src[j] == '-' || lx.src[j] == ':') {
		if !isIdentPart(lx.src[j]) {
			plain = false
		}
		j++
	}
	name := string(lx.src[i:j])
	if next, ok := lx.m[name]; ok && plain && lx.mode == modeCode {
		lx.edits = append(lx.edits, edit{start: i, end: j, text: next, kind: "attribute", words: []string{name}})
	}
	k := skipBlank(lx.src, j)
	if k >= len(lx.src) || lx.src[k] != '=' {
		return j
	}
	k = skipBlank(lx.src, k+1)
	if k >= len(lx.src) {
		return k
	}
	switch q := lx.src[k]; q {
	case '"', '\'':
		return lx.quoted(k, q)
	case '{':
		return lx.expr(k + 1)
	}
	return k
}

func skipBlank(src []byte, k int) int {
	for k < len(src) && (src[k] == ' ' || src[k] == '\t' || src[k] == '\n' || src[k] == '\r') {
		k++
	}
	return k
}
