// rename.go renames identifiers in a Go module from a word list, with the type checker deciding which uses belong to which declaration.

package main

import (
	"fmt"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

type renameBuild struct {
	GOOS string
	Tags string
}

type renameOptions struct {
	Root        string
	ListDir     string
	Patterns    []string
	Words       map[string]string
	Known       map[string]bool
	Skip        map[string]bool
	Only        map[string]bool
	Exclude     []string
	Builds      []renameBuild
	DryRun      bool
	PlanFile    string
	GuardAll    bool
	WireTag     bool
	WireAnon    bool
	TestRewrite bool
	// Mention: -guard mention, every text mention of a name is judged on its own by Rules.
	Mention bool
	Rules   *mentionRules
	// Alt holds the further translations of a word ("woord<TAB>first|second"); Affixes the -fallback
	// prefix and suffix strategies. Both are tried, in that order, when the first name collides.
	Alt     map[string][]string
	Affixes []affix
	Rounds  int
	// Choice is, per declaration, which of its names the current round uses; it survives the rounds.
	Choice   map[string]int
	variants map[string][]string
}

type listedPackage struct {
	ImportPath   string
	Dir          string
	Name         string
	GoFiles      []string
	TestGoFiles  []string
	XTestGoFiles []string
	Imports      []string
	TestImports  []string
	XTestImports []string
	ImportMap    map[string]string
	Export       string
	ForTest      string
	Module       *struct{ Main bool }
	DepOnly      bool
	Error        *struct{ Err string }
}

type occurrence struct {
	file   string
	offset int
	old    string
}

// renameState gathers, over every build, what each declaration (keyed by file and offset) would become and why it might not.
type renameState struct {
	mu        sync.Mutex
	opts      *renameOptions
	target    map[string]string
	old       map[string]string
	conflict  map[string]string
	needs     map[string]map[string]bool
	links     map[string]map[string]bool
	slots     map[string]map[string]bool
	occ       map[string]map[occurrence]bool
	methods   map[string]map[string]bool
	embedded  map[string]string
	wire      map[string]uint8
	tags      map[string]tagEdit
	untagged  map[string]string
	sources   map[string][]byte
	tests     *testText
	testNamed map[string]bool
	testEdits []testEdit
	warnings  []string

	// For -guard mention: the mentions by name, and what the type check tells about declarations and literals.
	mentions    map[string][]*textMention
	declPkg     map[string]string
	declKind    map[string]uint8
	fieldWire   map[string]string
	litCallee   map[string]byte
	dirPkg      map[string]string
	dirUses     map[string]map[string]bool
	mentionKeys map[*textMention][]string
	verdicts    []mentionVerdict
	blockRule   map[string]string
	rewritten   map[*textMention]string
	// slotKeep marks, of declarations that would get the same name, the one that keeps it for the next round.
	slotKeep    map[string]bool
	choiceCount map[string]int
}

func newRenameState(opts *renameOptions) *renameState {
	return &renameState{
		opts:      opts,
		target:    map[string]string{},
		old:       map[string]string{},
		conflict:  map[string]string{},
		needs:     map[string]map[string]bool{},
		links:     map[string]map[string]bool{},
		slots:     map[string]map[string]bool{},
		occ:       map[string]map[occurrence]bool{},
		methods:   map[string]map[string]bool{},
		embedded:  map[string]string{},
		wire:      map[string]uint8{},
		tags:      map[string]tagEdit{},
		untagged:  map[string]string{},
		sources:   map[string][]byte{},
		tests:     newTestText(),
		testNamed: map[string]bool{},

		declPkg:     map[string]string{},
		declKind:    map[string]uint8{},
		fieldWire:   map[string]string{},
		litCallee:   map[string]byte{},
		dirPkg:      map[string]string{},
		dirUses:     map[string]map[string]bool{},
		blockRule:   map[string]string{},
		rewritten:   map[*textMention]string{},
		slotKeep:    map[string]bool{},
		choiceCount: map[string]int{},
	}
}

func addTo(m map[string]map[string]bool, k, v string) {
	if m[k] == nil {
		m[k] = map[string]bool{}
	}
	m[k][v] = true
}

func readWordFile(path string) (map[string]string, error) {
	out, _, err := readWordFileAlt(path)
	return out, err
}

// readWordFileAlt reads the word list; a translation may name further choices after a bar ("first|second"),
// which are used only when the first choice collides with a name that is already there.
func readWordFileAlt(path string) (map[string]string, map[string][]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	out := map[string]string{}
	alt := map[string][]string{}
	for i, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(strings.TrimPrefix(line, "\ufeff"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.SplitN(line, "\t", 2)
		if len(parts) != 2 {
			return nil, nil, fmt.Errorf("%s:%d: want word<TAB>translation", path, i+1)
		}
		from := strings.ToLower(strings.TrimSpace(parts[0]))
		var choices []string
		for _, c := range strings.Split(strings.ToLower(parts[1]), "|") {
			if c = strings.TrimSpace(c); c != "" && c != "?" {
				choices = append(choices, c)
			}
		}
		if from == "" || len(choices) == 0 {
			continue
		}
		for _, to := range choices {
			for _, r := range to {
				if !(r == ' ' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9') {
					return nil, nil, fmt.Errorf("%s:%d: translation %q may only hold a-z, 0-9 and spaces", path, i+1, to)
				}
			}
		}
		out[from] = choices[0]
		if len(choices) > 1 {
			alt[from] = choices[1:]
		}
	}
	return out, alt, nil
}

func readNameSet(path string) (map[string]bool, error) {
	out := map[string]bool{}
	if path == "" {
		return out, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(strings.TrimPrefix(line, "\ufeff"))
		if line != "" && !strings.HasPrefix(line, "#") {
			out[strings.Fields(line)[0]] = true
		}
	}
	return out, nil
}

// readOnlyList reads "file<TAB>name" lines: only those declarations may change.
func readOnlyList(path string) (map[string]bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(strings.TrimPrefix(line, "\ufeff"))
		if f := strings.Split(line, "\t"); len(f) == 2 && f[0] != "" && f[1] != "" {
			out[filepath.ToSlash(f[0])+"\t"+f[1]] = true
		}
	}
	return out, nil
}

func splitIdent(name string) []string {
	rs := []rune(name)
	var words []string
	start := 0
	for i := 1; i <= len(rs); i++ {
		if i == len(rs) {
			words = append(words, string(rs[start:i]))
			break
		}
		prev, cur := rs[i-1], rs[i]
		cut := false
		switch {
		case cur == '_' || prev == '_':
			cut = true
		case unicode.IsDigit(cur) != unicode.IsDigit(prev):
			cut = true
		case unicode.IsLower(prev) && unicode.IsUpper(cur):
			cut = true
		case unicode.IsUpper(prev) && unicode.IsUpper(cur) && i+1 < len(rs) && unicode.IsLower(rs[i+1]):
			cut = true
		}
		if cut {
			words = append(words, string(rs[start:i]))
			start = i
		}
	}
	return words
}

// translateIdent returns the new name, or "" with a reason when the name stays as it is.
func translateIdent(name string, words map[string]string, known map[string]bool) (string, string) {
	return translateWith(name, func(k string) (string, bool) { t, ok := words[k]; return t, ok }, known)
}

// translateWith is translateIdent with the word list behind a lookup, so a fallback can swap one word's
// translation for its next choice without copying the list.
func translateWith(name string, lookup func(string) (string, bool), known map[string]bool) (string, string) {
	if whole, ok := lookup("=" + strings.ToLower(name)); ok {
		parts := strings.Fields(whole)
		for i := range parts {
			if i > 0 || token.IsExported(name) {
				parts[i] = strings.ToUpper(parts[i][:1]) + parts[i][1:]
			}
		}
		if next := strings.Join(parts, ""); next != name {
			return next, ""
		}
		return "", ""
	}
	parts := splitIdent(name)
	var out strings.Builder
	changed := false
	for i := 0; i < len(parts); i++ {
		p, first := parts[i], i
		lower := strings.ToLower(p)
		to, ok := lookup(lower)
		for n := 3; n > 1; n-- {
			if i+n > len(parts) || !isPlainWord(parts[i:i+n]) {
				continue
			}
			phrase := strings.ToLower(strings.Join(parts[i:i+n], " "))
			if t, hit := lookup(phrase); hit {
				to, ok, lower = t, true, strings.ReplaceAll(phrase, " ", "")
				i += n - 1
				break
			}
		}
		if !ok || p == "_" || isAllDigits(p) {
			if known[lower] {
				return "", "no translation for " + lower
			}
			out.WriteString(p)
			continue
		}
		allUpper := len(p) > 1 && strings.ToUpper(p) == p
		if allUpper {
			if known[lower] {
				return "", "upper-case word " + p
			}
			out.WriteString(p)
			continue
		}
		upper := unicode.IsUpper([]rune(p)[0])
		for j, w := range strings.Fields(to) {
			if j == 0 && !upper && (first == 0 || parts[first-1] == "_") {
				out.WriteString(w)
			} else {
				out.WriteString(strings.ToUpper(w[:1]) + w[1:])
			}
		}
		changed = changed || !strings.EqualFold(strings.ReplaceAll(to, " ", ""), lower)
	}
	if !changed {
		return "", ""
	}
	return validNext(name, out.String())
}

// validNext returns next when it can replace name, or "" with a reason.
func validNext(name, next string) (string, string) {
	if next == name || next == "" {
		return "", ""
	}
	if token.IsKeyword(next) || types.Universe.Lookup(next) != nil {
		return "", "would become the reserved name " + next
	}
	if r, _ := utf8.DecodeRuneInString(next); unicode.IsDigit(r) {
		return "", "would start with a digit"
	}
	if token.IsExported(name) != token.IsExported(next) {
		return "", "would change exported state"
	}
	return next, ""
}

func isPlainWord(parts []string) bool {
	for _, p := range parts {
		if p == "" || p == "_" || isAllDigits(p) || (len(p) > 1 && strings.ToUpper(p) == p) {
			return false
		}
	}
	return true
}

func isAllDigits(s string) bool {
	for _, r := range s {
		if !unicode.IsDigit(r) {
			return false
		}
	}
	return s != ""
}
