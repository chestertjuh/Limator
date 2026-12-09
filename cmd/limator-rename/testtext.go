// testtext.go finds where tests name declarations as code inside string literals, and rewrites those mentions
// along with a rename (-testtext rewrite), so tests that read source files keep finding what they look for.

package main

import (
	"strconv"
	"strings"
	"unicode/utf8"
)

// testMention is one code-like mention of a name in a string literal of a test file: the file and the byte offset
// of the name in it.
type testMention struct {
	file   string
	offset int
}

// testText holds, per name, its code-like mentions in test literals, and the names that also have a mention that
// cannot be rewritten safely (prose, or the name written with escapes); those keep their declaration.
type testText struct {
	mentions map[string][]testMention
	unsafe   map[string]bool
}

func newTestText() *testText {
	return &testText{mentions: map[string][]testMention{}, unsafe: map[string]bool{}}
}

type codeMention struct {
	name  string
	start int
	prose bool
	shape uint8
	// extra: a form only -guard mention looks at ("func Name" without a bracket, "Name\(" in a regular
	// expression); the older rules skip it, so their results stay as they were.
	extra bool
}

func isIdentByte(c byte) bool {
	return c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= utf8.RuneSelf
}

// codeMentions returns the names a literal value names as code: ".Name" (preceded by a dot), "Name(", "Name:"
// followed by a blank or the end (not ":="), or a value that is exactly the name. A "Name:" in a literal without
// any of { ( . or an indented line, and not followed by something that starts a Go value, reads as prose for a
// person ("Probeer: opnieuw"); it is marked so, and such a mention is never rewritten.
func codeMentions(v string) []codeMention {
	if identLike.MatchString(v) {
		// A literal that is exactly a capitalized name is as often data (a map key, a field name compared
		// with input) as a reference to code; rewriting those produced duplicate map keys and switch cases in
		// a real module, so it keeps the declaration. A lower-case name in a test literal is almost always a
		// function that a source-reading test lists ("requireScope"); that one is rewritten.
		first := v[0]
		return []codeMention{{v, 0, first >= 'A' && first <= 'Z', shapeWhole, false}}
	}
	prose := !strings.ContainsAny(v, "{(.") && !strings.Contains(v, "\n\t") && !strings.Contains(v, "\n ")
	var out []codeMention
	for i := 0; i < len(v); {
		if !isIdentByte(v[i]) {
			i++
			continue
		}
		s := i
		for i < len(v) && isIdentByte(v[i]) {
			i++
		}
		name := v[s:i]
		if !identLike.MatchString(name) {
			continue
		}
		decl := strings.HasSuffix(v[:s], "func ") || strings.HasSuffix(v[:s], "type ")
		switch {
		case s > 0 && v[s-1] == '.':
			out = append(out, codeMention{name, s, false, shapeDot, false})
		case i < len(v) && v[i] == '(':
			shape := shapeCall
			if decl {
				shape = shapeDecl
			}
			out = append(out, codeMention{name, s, false, shape, false})
		case i < len(v) && v[i] == ':' && (i+1 == len(v) || v[i+1] == ' ' || v[i+1] == '\t'):
			p := prose && !codeFollows(v[i+1:])
			shape := shapeColon
			if p {
				shape = shapeProse
			}
			out = append(out, codeMention{name, s, p, shape, false})
		case i+1 < len(v) && v[i] == '\\' && v[i+1] == '(':
			out = append(out, codeMention{name, s, false, shapeCall, true})
		case decl && (i == len(v) || v[i] == '[' || (strings.HasSuffix(v[:s], "type ") && v[i] == ' ')):
			// "func Name" at the end, "func Name[T", "type Name struct"; not "func x := 1".
			out = append(out, codeMention{name, s, false, shapeDecl, true})
		}
	}
	return out
}

// codeFollows says whether the text after "Name:" starts like a Go value: nothing, a keyword that starts a value
// (func, struct, map, chan, interface, true, false, nil) or a quote, digit, bracket, & or *. "Probeer: func" is a
// composite-literal field; "Probeer: opnieuw" is a sentence.
func codeFollows(rest string) bool {
	rest = strings.TrimLeft(rest, " \t")
	if rest == "" {
		return true
	}
	if strings.ContainsRune("\"'`0123456789[{(&*-", rune(rest[0])) {
		return true
	}
	word := rest
	for i := 0; i < len(rest); i++ {
		if !isIdentByte(rest[i]) {
			word = rest[:i]
			break
		}
	}
	switch word {
	case "func", "struct", "map", "chan", "interface", "true", "false", "nil":
		return true
	}
	return false
}

// valueOffsets decodes a raw string literal and returns, per byte of its value, the offset in raw where that byte
// comes from, so a match in the value can be found back in the source.
func valueOffsets(raw string) (string, []int, bool) {
	if len(raw) < 2 {
		return "", nil, false
	}
	var b []byte
	var off []int
	if raw[0] == '`' {
		for i := 1; i < len(raw)-1; i++ {
			if raw[i] != '\r' {
				b = append(b, raw[i])
				off = append(off, i)
			}
		}
		return string(b), off, true
	}
	body := raw[1 : len(raw)-1]
	for i := 0; i < len(body); {
		r, multi, tail, err := strconv.UnquoteChar(body[i:], raw[0])
		if err != nil {
			return "", nil, false
		}
		var enc []byte
		if multi {
			enc = utf8.AppendRune(nil, r)
		} else {
			enc = []byte{byte(r)}
		}
		for range enc {
			off = append(off, 1+i)
		}
		b = append(b, enc...)
		i = len(body) - len(tail)
	}
	return string(b), off, true
}

// note records the code-like mentions of one literal of a test file and marks their names as named by a test.
func (t *testText) note(file string, litOffset int, raw, value string, guard map[string]uint8) {
	ms := codeMentions(value)
	if len(ms) == 0 {
		return
	}
	v, off, ok := valueOffsets(raw)
	for _, m := range ms {
		if m.extra {
			continue
		}
		guard[m.name] |= mentionTestCode
		if m.prose || !ok || v != value || m.start >= len(off) {
			t.unsafe[m.name] = true
			continue
		}
		at := off[m.start]
		if at+len(m.name) > len(raw) || raw[at:at+len(m.name)] != m.name {
			t.unsafe[m.name] = true
			continue
		}
		t.mentions[m.name] = append(t.mentions[m.name], testMention{file, litOffset + at})
	}
}

// testEdit is one rewrite of a name inside a test literal.
type testEdit struct {
	file   string
	offset int
	old    string
	next   string
}

// resolveWithTests settles the renames like resolve, and for -testtext rewrite keeps every declaration that only a
// test names as code whose old name would not get one and the same new name everywhere in the run: a rewritten
// "g.check(" must mean the same declaration afterwards. It repeats until nothing more is kept, then lists the test
// literal edits for the renames that stay.
func (s *renameState) resolveWithTests() map[string]string {
	final := s.resolve()
	if !s.opts.TestRewrite {
		return final
	}
	for {
		need := map[string]bool{}
		for k := range s.testNamed {
			if _, ok := final[k]; ok {
				need[s.old[k]] = true
			}
		}
		next := map[string]string{}
		bad := map[string]bool{}
		for k, old := range s.old {
			if !need[old] {
				continue
			}
			n := final[k]
			if prev, seen := next[old]; n == "" || (seen && prev != n) {
				bad[old] = true
			}
			next[old] = n
		}
		dropped := false
		for k := range s.testNamed {
			if _, ok := final[k]; ok && bad[s.old[k]] {
				s.drop(k, "a test names it as code and the new name is not unique")
				dropped = true
			}
		}
		if dropped {
			final = s.resolve()
			continue
		}
		s.testEdits = nil
		for old := range need {
			for _, m := range s.tests.mentions[old] {
				s.testEdits = append(s.testEdits, testEdit{m.file, m.offset, old, next[old]})
			}
		}
		return final
	}
}
