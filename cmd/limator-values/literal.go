// literal.go decides how the text inside one string literal changes, and writes the plan of every change.

package main

import (
	"fmt"
	"os"
	"regexp"
	"runtime"
	"sort"
	"strings"
)

type rewriteMode int

const (
	modeCode rewriteMode = iota
	modeKeys
)

// edit is one planned replacement in a file; held edits are reported but not written.
type edit struct {
	start, end int
	text       string
	kind       string
	words      []string
	key        string
	held       bool
}

type change struct {
	File   string
	Line   int
	Kind   string
	Before string
	After  string
}

var dottedKey = regexp.MustCompile(`^[A-Za-z0-9_-]+(\.[A-Za-z0-9_-]+)+$`)

// rewriteInner plans the new text of a literal body; quote is the delimiter, so a body can only contain
// its own delimiter escaped and the matching inner form is chosen per delimiter.
func rewriteInner(body string, m map[string]string, mode rewriteMode, quote byte, whole bool, start, end int) (edit, bool) {
	e := edit{start: start, end: end}
	if whole {
		if v, ok := m[body]; ok && mode == modeCode {
			e.text, e.kind, e.words = v, "value", []string{body}
			return e, true
		}
		if dottedKey.MatchString(body) {
			if next, words := renameSegments(body, m); len(words) > 0 {
				e.text, e.kind, e.words, e.key = next, "key", words, body
				return e, true
			}
		}
	}
	if mode != modeCode {
		return e, false
	}
	out := body
	for _, old := range sortedKeys(m) {
		forms := []string{"'" + old + "'", `\"` + old + `\"`}
		if quote != '"' {
			forms = append(forms, `"`+old+`"`, `:"`+old+`,`)
		}
		for _, f := range forms {
			if strings.Contains(out, f) {
				out = strings.ReplaceAll(out, f, strings.Replace(f, old, m[old], 1))
				e.words = append(e.words, old)
			}
		}
	}
	e.text, e.kind = out, "inner"
	return e, out != body
}

// renameSegments renames every segment of a dotted key after the first, which names the namespace. A segment
// can carry a digit suffix ("critical1" for a numbered variant), which stays.
func renameSegments(key string, m map[string]string) (string, []string) {
	segs := strings.Split(key, ".")
	var words []string
	for i := 1; i < len(segs); i++ {
		base := strings.TrimRight(segs[i], "0123456789")
		if v, ok := m[base]; ok {
			segs[i] = v + segs[i][len(base):]
			words = append(words, base)
		}
	}
	return strings.Join(segs, "."), words
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// applyEdits writes the edits that are not held and lists every edit as a change.
func applyEdits(src []byte, edits []edit) ([]byte, []change) {
	var out strings.Builder
	var changes []change
	last := 0
	for _, e := range edits {
		kind := e.kind
		if e.held {
			kind = "held-" + kind
		} else {
			out.Write(src[last:e.start])
			out.WriteString(e.text)
			last = e.end
		}
		changes = append(changes, change{Line: lineOf(src, e.start), Kind: kind, Before: string(src[e.start:e.end]), After: e.text})
	}
	out.Write(src[last:])
	return []byte(out.String()), changes
}

func workers() int {
	if n := runtime.NumCPU(); n > 1 {
		return n
	}
	return 1
}

func lineOf(src []byte, off int) int {
	return 1 + strings.Count(string(src[:off]), "\n")
}

func short(s string) string {
	s = strings.NewReplacer("\t", " ", "\n", " ", "\r", " ").Replace(s)
	if len(s) > 160 {
		return s[:157] + "..."
	}
	return s
}

func writePlan(path string, plan []change, scanned int) error {
	sort.SliceStable(plan, func(i, j int) bool {
		if plan[i].File != plan[j].File {
			return plan[i].File < plan[j].File
		}
		return plan[i].Line < plan[j].Line
	})
	files := map[string]bool{}
	kinds := map[string]int{}
	held := 0
	var b strings.Builder
	b.WriteString("file\tline\tkind\tbefore\tafter\n")
	for _, c := range plan {
		if strings.HasPrefix(c.Kind, "held-") {
			held++
		} else {
			files[c.File] = true
		}
		kinds[c.Kind]++
		fmt.Fprintf(&b, "%s\t%d\t%s\t%s\t%s\n", c.File, c.Line, c.Kind, short(c.Before), short(c.After))
	}
	fmt.Printf("scanned %d files, %d changed, %d changes (value %d, key %d, inner %d, property %d), %d held for review\n",
		scanned, len(files), len(plan)-held, kinds["value"], kinds["key"], kinds["inner"], kinds["property"], held)
	if path == "" {
		return nil
	}
	return os.WriteFile(path, []byte(b.String()), 0o644)
}
