// dedupe_script.go removes the keys a rename made repeat in a TypeScript, JavaScript or JSON object.

package main

import (
	"sort"
	"strings"
)

// member is one key of an object or type literal; sep is the comma or semicolon after it, or -1 for the last.
type member struct {
	name              string
	start, colon, sep int
}

// frame is one brace or bracket pair while it is scanned. An object or type literal keeps its members; an array
// keeps the offsets of the commas between its elements.
type frame struct {
	level, open, close int
	array              bool
	members            []member
	seps               []int
}

type span struct{ start, end int }

func (lx *lexer) top() *frame {
	if !lx.collect || len(lx.frames) == 0 {
		return nil
	}
	if f := lx.frames[len(lx.frames)-1]; f.level == len(lx.open) {
		return f
	}
	return nil
}

func (lx *lexer) member(name string, start, after int) {
	if f := lx.top(); f != nil && lx.isMember(after) {
		f.members = append(f.members, member{name: name, start: start, colon: lx.colonAfter(after), sep: -1})
	}
}

func (lx *lexer) separator(i int) {
	f := lx.top()
	if f != nil && f.array && lx.src[i] == ',' {
		f.seps = append(f.seps, i)
		return
	}
	if f != nil && len(f.members) > 0 && f.members[len(f.members)-1].sep < 0 {
		f.members[len(f.members)-1].sep = i
	}
}

func (lx *lexer) closeFrame(i int) {
	if f := lx.top(); f != nil {
		f.close = i
		lx.objects = append(lx.objects, f)
		lx.frames = lx.frames[:len(lx.frames)-1]
	}
}

// dedupeScript drops a member whose key now repeats an earlier key of the same object with the same value, and
// a table row, a comparison in an || chain or a union member that now repeats an earlier one and names a value. A key repeated with another value stays
// and its line is returned, since only a person can choose between the two.
func dedupeScript(src []byte, values map[string]bool, jsx bool) ([]byte, int, []int) {
	lx := &lexer{src: src, m: map[string]string{}, mode: modeKeys, jsx: jsx, collect: true}
	lx.code(0, false)
	var cuts []span
	var conflicts []int
	for _, f := range lx.objects {
		if f.array {
			cuts = append(cuts, repeatedElements(src, f, values)...)
			continue
		}
		seen := map[string]int{}
		for k, mb := range f.members {
			first, ok := seen[mb.name]
			if !ok {
				seen[mb.name] = k
				continue
			}
			if !renamedKey(mb.name, values) {
				continue
			}
			if memberValue(src, f, first) != memberValue(src, f, k) {
				conflicts = append(conflicts, lineOf(src, mb.start))
				continue
			}
			cuts = append(cuts, memberSpan(src, f, k))
		}
	}
	cuts = append(cuts, repeatedInChains(src, values)...)
	out, n := cutSpans(src, cuts)
	return out, n, conflicts
}

// repeatedElements covers each row of a table, an array or object literal inside an array, that repeats an
// earlier row, with the comma before it. A repeated plain element is often meant, as in an expected result.
func repeatedElements(src []byte, f *frame, values map[string]bool) []span {
	var cuts []span
	seen := map[string]bool{}
	start := f.open + 1
	for k := 0; k <= len(f.seps); k++ {
		end := f.close
		if k < len(f.seps) {
			end = f.seps[k]
		}
		text := strings.TrimSpace(string(src[start:end]))
		row := strings.HasPrefix(text, "[") || strings.HasPrefix(text, "{")
		if row && seen[text] && namesValue(text, values) {
			cuts = append(cuts, span{f.seps[k-1], end})
		}
		seen[text] = true
		start = end + 1
	}
	return cuts
}

func namesValue(text string, values map[string]bool) bool {
	for v := range values {
		if strings.Contains(text, `"`+v+`"`) || strings.Contains(text, "'"+v+"'") {
			return true
		}
	}
	return false
}

func renamedKey(name string, values map[string]bool) bool {
	for _, seg := range strings.Split(name, ".") {
		if values[seg] || values[strings.TrimRight(seg, "0123456789")] {
			return true
		}
	}
	return false
}

func memberValue(src []byte, f *frame, k int) string {
	mb := f.members[k]
	end := mb.sep
	if end < 0 {
		end = f.close
	}
	return strings.TrimSpace(string(src[mb.colon+1 : end]))
}

// memberSpan covers a member with its separator, and its whole line when nothing else stands on it; the last
// member takes the separator before it instead.
func memberSpan(src []byte, f *frame, k int) span {
	mb := f.members[k]
	if mb.sep < 0 {
		end := f.close
		prev := f.members[k-1].sep
		for end > prev+1 && strings.IndexByte(" \t\r\n", src[end-1]) >= 0 {
			end--
		}
		return span{prev, end}
	}
	start := mb.start
	ls := start
	for ls > 0 && (src[ls-1] == ' ' || src[ls-1] == '\t') {
		ls--
	}
	own := ls == 0 || src[ls-1] == '\n'
	if own {
		start = ls
	}
	end := mb.sep + 1
	for end < len(src) && (src[end] == ' ' || src[end] == '\t') {
		end++
	}
	if own && end < len(src) && src[end] == '\r' {
		end++
	}
	if own && end < len(src) && src[end] == '\n' {
		end++
	}
	return span{start, end}
}

// cutSpans removes the spans; one that overlaps an earlier span is left, so a cut never eats a kept member.
func cutSpans(src []byte, cuts []span) ([]byte, int) {
	sort.Slice(cuts, func(a, b int) bool { return cuts[a].start < cuts[b].start })
	var out strings.Builder
	last, n := 0, 0
	for _, c := range cuts {
		if c.start < last {
			continue
		}
		out.Write(src[last:c.start])
		last = c.end
		n++
	}
	out.Write(src[last:])
	return []byte(out.String()), n
}
