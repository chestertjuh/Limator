// dedupe_chain.go removes what a rename made repeat in a chain: a comparison in an || chain and a member of a
// union of string literals.

package main

import (
	"regexp"
	"strings"
)

var (
	comparison = regexp.MustCompile(`[\w$.]+\s*===?\s*["'][\w-]+["']`)
	orJoin     = regexp.MustCompile(`^\s*\|\|\s*$`)
	unionPart  = regexp.MustCompile(`["'][\w-]+["']`)
	unionJoin  = regexp.MustCompile(`^\s*\|\s*$`)
)

// repeatedInChains covers each repeated comparison of an || chain and each repeated member of a string union,
// with the operator before it. Only an operand that names a value counts, so other chains stay as written.
func repeatedInChains(src []byte, values map[string]bool) []span {
	cuts := chainRepeats(src, comparison, orJoin, values)
	return append(cuts, chainRepeats(src, unionPart, unionJoin, values)...)
}

func chainRepeats(src []byte, operand, join *regexp.Regexp, values map[string]bool) []span {
	var cuts []span
	var seen map[string]bool
	prevEnd := -1
	for _, m := range operand.FindAllIndex(src, -1) {
		text := strings.Join(strings.Fields(string(src[m[0]:m[1]])), "")
		if prevEnd < 0 || !join.Match(src[prevEnd:m[0]]) {
			seen = map[string]bool{}
		} else if seen[text] && namesValue(text, values) {
			cuts = append(cuts, span{prevEnd, m[1]})
			prevEnd = m[1]
			continue
		}
		seen[text] = true
		prevEnd = m[1]
	}
	return cuts
}
