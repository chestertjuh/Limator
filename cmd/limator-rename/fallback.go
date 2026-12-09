// fallback.go gives a declaration further names to try when its first translation collides with a name that is
// already there: the next choices of the word list ("woord<TAB>first|second") and, if asked, a prefix or suffix
// (-fallback "suffix:value;prefix:the"). A collision found in one round moves the declaration to its next name in
// the following round, since only a full type check can tell whether the next name collides as well.

package main

import (
	"fmt"
	"sort"
	"strings"
)

type affix struct {
	prefix bool
	word   string
}

// parseFallback reads -fallback: entries separated by ';', each "alt" (the word list choices, always on),
// "prefix:word" or "suffix:word".
func parseFallback(spec string) ([]affix, error) {
	var out []affix
	for _, part := range strings.Split(spec, ";") {
		part = strings.TrimSpace(part)
		if part == "" || part == "alt" {
			continue
		}
		kind, word, ok := strings.Cut(part, ":")
		word = strings.ToLower(strings.TrimSpace(word))
		if !ok || (kind != "prefix" && kind != "suffix") || word == "" {
			return nil, fmt.Errorf("-fallback takes alt, prefix:word or suffix:word, separated by ';' (got %q)", part)
		}
		for _, r := range word {
			if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9') {
				return nil, fmt.Errorf("-fallback word %q may only hold a-z and 0-9", word)
			}
		}
		out = append(out, affix{kind == "prefix", word})
	}
	return out, nil
}

func capital(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// withAffix puts the word of a before or after next, keeping the exported state of next.
func withAffix(next string, a affix) string {
	if !a.prefix {
		return next + capital(a.word)
	}
	if next != "" && next[0] >= 'A' && next[0] <= 'Z' {
		return capital(a.word) + next
	}
	return a.word + capital(next)
}

// nameChoices returns the names name may get, best first, or none with the reason the first choice gave.
func (o *renameOptions) nameChoices(name string) ([]string, string) {
	if vs, ok := o.variants[name]; ok {
		return vs, ""
	}
	first, why := translateIdent(name, o.Words, o.Known)
	seen := map[string]bool{name: true}
	var out []string
	add := func(v string) {
		if v != "" && !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	add(first)
	if len(o.Alt) > 0 && (first != "" || why != "") {
		lower := strings.ToLower(name)
		keys := make([]string, 0, len(o.Alt))
		for k := range o.Alt {
			w := strings.TrimPrefix(k, "=")
			if f := strings.Fields(w); len(f) > 0 && strings.Contains(lower, f[0]) {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		for _, k := range keys {
			for _, a := range o.Alt[k] {
				v, _ := translateWith(name, func(x string) (string, bool) {
					if x == k {
						return a, true
					}
					t, ok := o.Words[x]
					return t, ok
				}, o.Known)
				add(v)
			}
		}
	}
	if first != "" {
		for _, a := range o.Affixes {
			v, _ := validNext(name, withAffix(first, a))
			add(v)
		}
	}
	if o.variants == nil {
		o.variants = map[string][]string{}
	}
	if len(out) == 0 {
		return nil, why
	}
	o.variants[name] = out
	return out, ""
}

// collisionPrefixes are the starts of the reasons that say the new name meets a name that is already there; only
// those move a declaration to its next name. Reasons about wire formats, text mentions or links do not.
var collisionPrefixes = []string{
	"another field of the struct is called", "the type already has", "the scope already has", "an import is called",
	"a use would resolve to another", "a closer declaration would also become", "a use of the existing",
	"the selector ", "another field or method reachable", "the existing ", "two declarations would get the same name",
}

func isCollision(reason string) bool {
	for _, p := range collisionPrefixes {
		if strings.HasPrefix(reason, p) {
			return true
		}
	}
	return false
}

// nextChoices moves every declaration that was kept for a collision to its next name, and reports how many moved.
// Of declarations that would get the same name, the first (by position) keeps its name, so they do not all move on
// together and meet again.
func (s *renameState) nextChoices() int {
	moved := 0
	for k, why := range s.conflict {
		if !isCollision(why) || s.slotKeep[k] {
			continue
		}
		vs, _ := s.opts.nameChoices(s.old[k])
		if i := s.opts.Choice[k]; i+1 < len(vs) {
			s.opts.Choice[k] = i + 1
			moved++
		}
	}
	return moved
}

// fallbackCount counts the renames that use a name other than the first choice.
func (s *renameState) fallbackCount(final map[string]string) int {
	n := 0
	for k := range final {
		if s.opts.Choice[k] > 0 {
			n++
		}
	}
	return n
}
