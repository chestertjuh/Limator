// mention.go judges every mention of a name as text on its own (-guard mention). The older rules kept a declaration
// as soon as its name appeared as text anywhere: in a large module that kept thousands, mostly struct fields whose
// name was also a label, a map key or a column alias. Here each mention gets a rule from where it stands, and the
// rule says whether the mention is rewritten along with the rename, ignored, or keeps the declaration.

package main

import (
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"
)

// The shape of a mention: how the name sits in the literal.
const (
	shapeWhole    uint8 = iota + 1 // the literal is exactly the name
	shapeDot                       // .Name
	shapeCall                      // Name( or, in a regular expression, Name\(
	shapeDecl                      // func Name or type Name
	shapeColon                     // Name: followed by a Go value
	shapeProse                     // Name: in a sentence
	shapeTemplate                  // {{ .Name }}
	shapeReflect                   // FieldByName("Name") or MethodByName("Name")
)

// Where the literal stands in the code.
const (
	ctxOther      uint8 = iota
	ctxMapKey           // a key in a composite literal or an index: m["Name"]
	ctxFieldValue       // the value after a key: Label: "Name"
	ctxCompare          // x == "Name", case "Name":
	ctxElement          // an element of a slice or array literal
	ctxCallArg          // an argument of a call
	ctxAssign           // the right side of an assignment, a var or a return
)

// The kind of the declaration a mention may mean.
const (
	kindOther  uint8 = iota // a package-level function, variable or constant
	kindLocal               // a name declared inside a function
	kindField               // a struct field
	kindMethod              // a method
	kindType                // a type name
)

type textMention struct {
	name    string
	file    string // relative to the root, with slashes
	dir     string
	offset  int // byte offset of the name in the file; -1 when it cannot be rewritten in place
	lit     int // byte offset of the literal
	test    bool
	shape   uint8
	ctx     uint8
	callee  string // the called function, as written, for an argument
	source  bool   // in a test function that reads Go source, or a value such a function uses
	data    bool   // the literal reads as SQL, JSON or YAML
	exact   bool   // the literal is nothing but a code fragment for the name: "func Name", "x.Name(", ".Name"
	typeCmp bool   // compared with a type name (reflect Name(), %T)
	logArg  bool   // an argument of a log, print or error call
}

func (m *textMention) pos() string { return fmt.Sprintf("%s:%d", m.file, m.lit) }

// mentionRules says, per rule, what a mention under that rule does, and holds the patterns the rules use.
type mentionRules struct {
	action     map[string]string
	logCall    *regexp.Regexp
	reader     *regexp.Regexp
	readerName *regexp.Regexp
}

// defaultRules is also the documentation of the rules: every rule a mention can get, with what it does by default.
// A rules file (-rules) holds "rule<TAB>rewrite|ignore|block" lines to change them, and "logcalls", "readers" or
// "readernames" with a regular expression.
var defaultRules = [][2]string{
	{"reflect", "block"},         // FieldByName, MethodByName or another reflect call names it
	{"template", "block"},        // a template action reaches the field or method
	{"unreachable", "ignore"},    // Go cannot reach a function, variable, constant or local by a string at run time
	{"foreign", "ignore"},        // the package of the mention does not import the declaration's package
	{"foreign-source", "block"},  // ... but a test there reads source and names it as code
	{"wire", "block"},            // the literal is exactly the wire name of the field (json name, or Go name without one)
	{"typename", "block"},        // compared with a type name taken from reflect or %T
	{"log", "ignore"},            // an argument of a log, print or error call: text for a person
	{"data", "ignore"},           // a map key, a field value, a comparison, an argument of an outside package, SQL/JSON/YAML
	{"doubt", "block"},           // outside tests, anything else: it could reach reflection
	{"source-code", "rewrite"},   // a source-reading test names it as code: .Name, Name(, func Name, Name: value
	{"source-name", "rewrite"},   // a source-reading test lists the bare name
	{"source-prose", "block"},    // a source-reading test has it in a sentence
	{"source-doubt", "block"},    // a source-reading test has the bare name as a map key, field value or comparison
	{"exact-pattern", "rewrite"}, // a test literal that is only a code fragment for it
	{"test-code", "block"},       // a test that reads no source names it as code inside other text
	{"test-doubt", "block"},      // a test that reads no source has the bare name elsewhere
	{"prose", "ignore"},          // a sentence in a test that reads no source
}

const (
	defaultLogCalls    = `(^|\.)(Error|Errorf|Fatal|Fatalf|Log|Logf|Skip|Skipf|Print|Printf|Println|Sprint|Sprintf|Sprintln|Fprint|Fprintf|Fprintln|Info|Infof|Warn|Warnf|Warning|Debug|Debugf|Panic|Panicf|Wrap|Wrapf)$|^errors\.New$|^panic$|^http\.Error$`
	defaultReaders     = `^(os\.(ReadFile|Open|ReadDir)|ioutil\.(ReadFile|ReadDir)|filepath\.(Walk|WalkDir|Glob)|fs\.(WalkDir|ReadFile|ReadDir|Glob)|parser\.Parse(File|Dir))$`
	defaultReaderNames = `(?i)(read|load|parse).*(source|src|code)`
)

func newMentionRules(path string) (*mentionRules, error) {
	r := &mentionRules{action: map[string]string{}}
	for _, d := range defaultRules {
		r.action[d[0]] = d[1]
	}
	pats := map[string]string{"logcalls": defaultLogCalls, "readers": defaultReaders, "readernames": defaultReaderNames}
	if path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		for i, line := range strings.Split(string(data), "\n") {
			line = strings.TrimSpace(strings.TrimPrefix(line, "\ufeff"))
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			k, v, ok := strings.Cut(line, "\t")
			k, v = strings.TrimSpace(k), strings.TrimSpace(v)
			if _, isPat := pats[k]; isPat && ok {
				pats[k] = v
				continue
			}
			if _, known := r.action[k]; !known || !ok || (v != "rewrite" && v != "ignore" && v != "block") {
				return nil, fmt.Errorf("%s:%d: want rule<TAB>rewrite|ignore|block with a known rule, or logcalls/readers/readernames<TAB>regexp", path, i+1)
			}
			r.action[k] = v
		}
	}
	var err error
	if r.logCall, err = regexp.Compile(pats["logcalls"]); err != nil {
		return nil, err
	}
	if r.reader, err = regexp.Compile(pats["readers"]); err != nil {
		return nil, err
	}
	if r.readerName, err = regexp.Compile(pats["readernames"]); err != nil {
		return nil, err
	}
	return r, nil
}

var (
	sqlLike  = regexp.MustCompile(`(?i)\b(select|insert\s+into|update\s+\w+\s+set|delete\s+from|create\s+(table|index)|alter\s+table|where|join|values|order\s+by|group\s+by)\b`)
	yamlLine = regexp.MustCompile(`(?m)^\s*[A-Za-z_][\w-]*:(\s|$)`)
)

// isDataLike says whether a literal value reads as SQL, JSON or YAML rather than as Go.
func isDataLike(v string) bool {
	t := strings.TrimSpace(v)
	if t == "" {
		return false
	}
	if (t[0] == '{' || t[0] == '[') && strings.Contains(t, `":`) {
		return true
	}
	goish := strings.Contains(t, "func") || strings.Contains(t, ":=") || strings.Contains(t, "(")
	if !goish && strings.Count(t, "\n") > 0 && len(yamlLine.FindAllString(t, 3)) >= 2 {
		return true
	}
	return sqlLike.MatchString(t) && !strings.Contains(t, "func ") && !strings.Contains(t, ":=")
}

// exactPattern says whether a literal is nothing but a code fragment for name: "func Name", "type Name",
// "x.Name(", ".Name", "Name()". A bare name is not a fragment.
func exactPattern(v, name string) bool {
	if v == name {
		return false
	}
	re := `^(func |type |\.|([A-Za-z_][A-Za-z0-9_]*\.)+)?` + regexp.QuoteMeta(name) + `(\(\)?|\\\()?$`
	ok, _ := regexp.MatchString(re, strings.TrimSpace(v))
	return ok
}

// uses says whether the package of the mention can reach the declaration through its imports (transitively), or is
// its own package. A file outside every build counts as using it, so it is judged and not skipped.
func (s *renameState) uses(m *textMention, key string) bool {
	dp := s.declPkg[key]
	mp, known := s.dirPkg[m.dir]
	if !known || dp == "" || mp == dp {
		return true
	}
	return s.dirUses[m.dir][dp]
}

func (s *renameState) isWire(m *textMention, key string) bool {
	if m.shape != shapeWhole || s.declKind[key] != kindField {
		return false
	}
	w, ok := s.fieldWire[key]
	return ok && w != "" && w == m.name
}

func (s *renameState) calleeKind(m *textMention) byte {
	return s.litCallee[fmt.Sprintf("%s:%d", m.file, m.lit)]
}

// classify returns the rule for one mention of the declaration key.
func (s *renameState) classify(m *textMention, key string) string {
	kind := s.declKind[key]
	member := kind == kindField || kind == kindMethod
	switch m.shape {
	case shapeReflect:
		if member || kind == kindType {
			return "reflect"
		}
		return "unreachable"
	case shapeTemplate:
		if member {
			return "template"
		}
		return "unreachable"
	}
	if !m.test {
		if kind == kindOther || kind == kindLocal {
			return "unreachable"
		}
		if !s.uses(m, key) {
			return "foreign"
		}
		if s.isWire(m, key) {
			return "wire"
		}
		if m.typeCmp {
			return "typename"
		}
		if m.logArg {
			return "log"
		}
		switch m.ctx {
		case ctxMapKey, ctxFieldValue, ctxCompare:
			return "data"
		case ctxCallArg, ctxElement:
			switch s.calleeKind(m) {
			case 'e':
				return "data"
			case 'r':
				return "reflect"
			}
		}
		return "doubt"
	}
	codeShape := m.shape == shapeDot || m.shape == shapeCall || m.shape == shapeDecl || m.shape == shapeColon
	if !s.uses(m, key) {
		if m.source && !m.data && m.shape != shapeProse {
			return "foreign-source"
		}
		return "foreign"
	}
	if m.data {
		if s.isWire(m, key) {
			return "wire"
		}
		return "data"
	}
	if m.source {
		switch {
		case codeShape:
			return "source-code"
		case m.shape == shapeProse:
			return "source-prose"
		case m.logArg:
			return "log"
		case m.ctx == ctxMapKey || m.ctx == ctxCompare || m.ctx == ctxFieldValue:
			return "source-doubt"
		}
		return "source-name"
	}
	if m.exact {
		return "exact-pattern"
	}
	if kind == kindOther || kind == kindLocal {
		return "unreachable"
	}
	switch {
	case m.shape == shapeProse:
		return "prose"
	case codeShape && m.logArg:
		// t.Errorf("Klanten(A): %v") in a test that reads no source: a message for a person.
		return "log"
	case codeShape:
		return "test-code"
	case s.isWire(m, key):
		return "wire"
	case m.typeCmp:
		return "typename"
	case m.logArg:
		return "log"
	}
	switch m.ctx {
	case ctxMapKey, ctxFieldValue, ctxCompare:
		return "data"
	case ctxCallArg, ctxElement:
		switch s.calleeKind(m) {
		case 'e':
			return "data"
		case 'r':
			return "reflect"
		}
	}
	return "test-doubt"
}

// mentionVerdict is one line of the mention plan.
type mentionVerdict struct {
	m      *textMention
	key    string
	rule   string
	action string
}

// classifyMentions judges every mention of every declaration. A blocking mention keeps a declaration that is still
// to be renamed; a rewriting mention is remembered per mention with every declaration it may mean, so it is
// rewritten only when all of those get one and the same new name (resolveMentions).
func (s *renameState) classifyMentions() {
	s.mentionKeys = map[*textMention][]string{}
	s.verdicts = nil
	keys := make([]string, 0, len(s.old))
	for k := range s.old {
		if _, emb := s.embedded[k]; !emb && len(s.mentions[s.old[k]]) > 0 {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		_, candidate := s.target[k]
		_, gone := s.conflict[k]
		var block *mentionVerdict
		for _, m := range s.mentions[s.old[k]] {
			rule := s.classify(m, k)
			act := s.opts.Rules.action[rule]
			if act == "rewrite" {
				switch {
				case !m.test:
					act, rule = "block", rule+" (only test literals are rewritten)"
				case !s.opts.TestRewrite:
					act, rule = "block", rule+" (-testtext keep)"
				case m.offset < 0:
					act, rule = "block", rule+" (the literal uses escapes)"
				}
			}
			v := mentionVerdict{m, k, rule, act}
			if candidate {
				s.verdicts = append(s.verdicts, v)
			}
			switch act {
			case "rewrite":
				s.mentionKeys[m] = append(s.mentionKeys[m], k)
			case "block":
				if block == nil {
					block = &v
				}
			}
		}
		if block != nil && candidate && !gone {
			s.drop(k, fmt.Sprintf("a text mention keeps it: %s at %s", block.rule, block.m.pos()))
			s.blockRule[k] = strings.Fields(block.rule)[0]
		}
	}
}

// resolveMentions settles the renames and then the test literals: a rewritten mention must mean the same
// declaration afterwards, so every declaration a mention may mean has to get the same new name, or the renamed ones
// among them are kept. It repeats until nothing more is kept.
func (s *renameState) resolveMentions() map[string]string {
	s.classifyMentions()
	final := s.resolve()
	for {
		dropped := false
		for m, keys := range s.mentionKeys {
			next, same, any := "", true, false
			for i, k := range keys {
				n, in := final[k]
				if in {
					any = true
				}
				if !in || (i > 0 && n != next) {
					same = false
				}
				next = n
			}
			if any && !same {
				for _, k := range keys {
					if _, in := final[k]; in {
						s.drop(k, "a test names it as code at "+m.pos()+" and not every declaration that mention can mean gets the same new name")
						dropped = true
					}
				}
			}
		}
		if dropped {
			final = s.resolve()
			continue
		}
		break
	}
	s.testEdits = nil
	for m, keys := range s.mentionKeys {
		if n, in := final[keys[0]]; in {
			s.testEdits = append(s.testEdits, testEdit{m.file, m.offset, m.name, n})
			s.rewritten[m] = n
		}
	}
	return final
}

// writeMentions writes <plan>.mentions.tsv: per mention of a declaration that was to be renamed, what happened to it
// and under which rule, so a person can check the plan.
func (s *renameState) writeMentions(final map[string]string) (string, error) {
	if s.opts.PlanFile == "" {
		return "", nil
	}
	vs := append([]mentionVerdict(nil), s.verdicts...)
	sort.Slice(vs, func(i, j int) bool {
		if vs[i].m.file != vs[j].m.file {
			return vs[i].m.file < vs[j].m.file
		}
		if vs[i].m.lit != vs[j].m.lit {
			return vs[i].m.lit < vs[j].m.lit
		}
		return vs[i].key < vs[j].key
	})
	var b strings.Builder
	b.WriteString("position\tname\tdeclaration\tnew\taction\trule\n")
	for _, v := range vs {
		act := v.action
		if act == "rewrite" {
			if _, done := s.rewritten[v.m]; !done {
				act = "rewrite-not-needed"
				if _, in := final[v.key]; in {
					act = "rewrite-withheld"
				}
			}
		}
		next := final[v.key]
		if next == "" {
			next = s.target[v.key]
		}
		fmt.Fprintf(&b, "%s\t%s\t%s\t%s\t%s\t%s\n", v.m.pos(), v.m.name, v.key, next, act, v.rule)
	}
	file := strings.TrimSuffix(s.opts.PlanFile, ".tsv") + ".mentions.tsv"
	return file, os.WriteFile(file, []byte(b.String()), 0o644)
}

// printMentionSummary prints how the mentions were judged and, per rule, how many declarations a mention kept.
func (s *renameState) printMentionSummary(final map[string]string, file string) {
	acts := map[string]int{}
	for _, v := range s.verdicts {
		acts[v.action]++
	}
	kept := map[string]int{}
	for k, rule := range s.blockRule {
		if _, renamed := final[k]; !renamed && strings.HasPrefix(s.conflict[k], "a text mention keeps it") {
			kept[rule]++
		}
	}
	rules := make([]string, 0, len(kept))
	for r := range kept {
		rules = append(rules, r)
	}
	sort.Slice(rules, func(i, j int) bool {
		return kept[rules[i]] > kept[rules[j]] || kept[rules[i]] == kept[rules[j]] && rules[i] < rules[j]
	})
	var parts []string
	for _, r := range rules {
		parts = append(parts, fmt.Sprintf("%s=%d", r, kept[r]))
	}
	where := ""
	if file != "" {
		where = " (per mention in " + file + ")"
	}
	fmt.Printf("rename: mentions %d rewrite, %d ignore, %d block%s\n", acts["rewrite"], acts["ignore"], acts["block"], where)
	fmt.Printf("rename: declarations kept by a mention, per rule: %s\n", strings.Join(parts, " "))
}
