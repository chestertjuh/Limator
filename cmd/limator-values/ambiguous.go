// ambiguous.go holds back edits of a word that also has another meaning, unless another value stands close by.

package main

import (
	"regexp"
	"strings"
)

// settle marks edits of an ambiguous word as held. A dotted key is one name across the whole tree, so it changes
// everywhere as soon as one use qualifies; any other edit is judged where it stands.
func settle(results []fileResult, m map[string]string, ambiguous, extra []string, window int, context *regexp.Regexp) {
	if len(ambiguous) == 0 {
		return
	}
	near := map[string]*regexp.Regexp{}
	for _, w := range ambiguous {
		if _, ok := m[w]; ok {
			near[w] = companions(m, w, extra)
		}
	}
	keyOK := map[string]bool{}
	for _, r := range results {
		lines := strings.Split(string(r.src), "\n")
		for i := range r.edits {
			e := &r.edits[i]
			if !isAmbiguous(e, near) {
				continue
			}
			if qualifies(e, lines, lineOf(r.src, e.start), near, window) || byContext(e, r.src, context) {
				if e.key != "" {
					keyOK[e.key] = true
				}
				continue
			}
			e.held = true
		}
	}
	for _, r := range results {
		for i := range r.edits {
			if e := &r.edits[i]; e.held && e.key != "" && keyOK[e.key] {
				e.held = false
			}
		}
	}
}

func isAmbiguous(e *edit, near map[string]*regexp.Regexp) bool {
	for _, w := range e.words {
		if near[w] != nil {
			return true
		}
	}
	return false
}

// byContext lets the code before a value on its line vouch for it, such as a severity field it is assigned to.
// A literal with the value inside is never vouched for this way: the line says nothing about each occurrence.
func byContext(e *edit, src []byte, context *regexp.Regexp) bool {
	if context == nil || e.kind == "inner" {
		return false
	}
	from := strings.LastIndexByte(string(src[:e.start]), '\n') + 1
	end := e.start
	if end > from && (src[end-1] == '"' || src[end-1] == '\'' || src[end-1] == '`') {
		end--
	}
	return context.Match(src[from:end])
}

func qualifies(e *edit, lines []string, line int, near map[string]*regexp.Regexp, window int) bool {
	from, to := max(line-1-window, 0), min(line+window, len(lines))
	text := strings.Join(lines[from:to], "\n")
	for _, w := range e.words {
		if re := near[w]; re != nil && !re.MatchString(text) {
			return false
		}
	}
	return true
}

// companions matches every other old or new value of the map, and every extra word, as a whole word. Without any
// such word nothing can vouch for an edit, so the pattern never matches.
func companions(m map[string]string, word string, extra []string) *regexp.Regexp {
	var alts []string
	for _, w := range extra {
		alts = append(alts, regexp.QuoteMeta(w))
	}
	for old, next := range m {
		if old != word {
			alts = append(alts, regexp.QuoteMeta(old), regexp.QuoteMeta(next))
		}
	}
	if len(alts) == 0 {
		return regexp.MustCompile(`[^\s\S]`)
	}
	return regexp.MustCompile(`\b(` + strings.Join(alts, "|") + `)\b`)
}
