// apply.go settles the final renames, writes the plan and changes the files.

package main

import (
	"errors"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// resolve settles the final set: a rename stays only if nothing it depends on or shares a slot with was dropped.
func (s *renameState) resolve() map[string]string {
	byPos := map[occurrence][]string{}
	for k, occs := range s.occ {
		if _, has := s.old[k]; !has {
			continue
		}
		for o := range occs {
			byPos[o] = append(byPos[o], k)
		}
	}
	for _, keys := range byPos {
		for _, a := range keys[1:] {
			addTo(s.links, keys[0], a)
			addTo(s.links, a, keys[0])
		}
	}
	for ek, tk := range s.embedded {
		if next, ok := s.target[tk]; ok {
			s.target[ek] = next
		} else {
			s.drop(ek, "embedded type keeps its name")
		}
	}
	for changed := true; changed; {
		changed = false
		dropAll := func(keys map[string]bool, why string) {
			for k := range keys {
				if _, gone := s.conflict[k]; !gone {
					if _, has := s.target[k]; has {
						s.conflict[k] = why
						changed = true
					}
				}
			}
		}
		for k, others := range s.links {
			if _, gone := s.conflict[k]; gone || s.target[k] == "" {
				dropAll(others, "linked declaration keeps its name")
			}
		}
		for name, keys := range s.methods {
			for k := range keys {
				if _, gone := s.conflict[k]; gone {
					dropAll(keys, "another method called "+name+" keeps its name")
					break
				}
			}
		}
		for slot, keys := range s.slots {
			liveKeys := map[string]bool{}
			for k := range keys {
				if _, gone := s.conflict[k]; !gone {
					liveKeys[k] = true
				}
			}
			if len(liveKeys) > 1 {
				first := ""
				for k := range liveKeys {
					if first == "" || k < first {
						first = k
					}
				}
				s.slotKeep[first] = true
				dropAll(liveKeys, "two declarations would get the same name ("+slot[strings.LastIndex(slot, "|")+1:]+")")
			}
		}
		for k, needs := range s.needs {
			if _, gone := s.conflict[k]; gone {
				continue
			}
			for n := range needs {
				if _, gone := s.conflict[n]; gone {
					dropAll(map[string]bool{k: true}, "it needs "+s.old[n]+" to be renamed, which is not possible")
					break
				}
			}
		}
	}
	final := map[string]string{}
	for k, next := range s.target {
		if _, gone := s.conflict[k]; !gone {
			final[k] = next
		}
	}
	return final
}

type renameEdit struct {
	offset int
	old    string
	next   string
}

func (s *renameState) edits(final map[string]string) (map[string][]renameEdit, error) {
	perFile := map[string]map[int]renameEdit{}
	for k, next := range final {
		for o := range s.occ[k] {
			if perFile[o.file] == nil {
				perFile[o.file] = map[int]renameEdit{}
			}
			e := renameEdit{o.offset, o.old, next}
			if prev, ok := perFile[o.file][o.offset]; ok && prev != e {
				return nil, fmt.Errorf("%s:%d: two renames for one position (%s and %s)", o.file, o.offset, prev.next, next)
			}
			perFile[o.file][o.offset] = e
		}
		if t, ok := s.tags[k]; ok {
			if perFile[t.file] == nil {
				perFile[t.file] = map[int]renameEdit{}
			}
			e := renameEdit{t.offset, t.old, t.next}
			if prev, ok := perFile[t.file][t.offset]; ok && prev != e {
				return nil, fmt.Errorf("%s:%d: a json tag and a rename at one position (%s and %s)", t.file, t.offset, prev.next, t.next)
			}
			perFile[t.file][t.offset] = e
		}
	}
	for _, t := range s.testEdits {
		if perFile[t.file] == nil {
			perFile[t.file] = map[int]renameEdit{}
		}
		e := renameEdit{t.offset, t.old, t.next}
		if prev, ok := perFile[t.file][t.offset]; ok && prev != e {
			return nil, fmt.Errorf("%s:%d: a test literal and a rename at one position (%s and %s)", t.file, t.offset, prev.next, t.next)
		}
		perFile[t.file][t.offset] = e
	}
	out := map[string][]renameEdit{}
	for f, m := range perFile {
		for _, e := range m {
			out[f] = append(out[f], e)
		}
		sort.Slice(out[f], func(i, j int) bool { return out[f][i].offset > out[f][j].offset })
	}
	return out, nil
}

func applyEdits(src []byte, list []renameEdit) ([]byte, error) {
	out := append([]byte{}, src...)
	for _, e := range list {
		end := e.offset + len(e.old)
		if end > len(out) || string(out[e.offset:end]) != e.old {
			return nil, fmt.Errorf("offset %d does not hold %s", e.offset, e.old)
		}
		out = append(out[:e.offset], append([]byte(e.next), out[end:]...)...)
	}
	return format.Source(out)
}

// textGuard lists names that occur as text, with how they occur: a whole string literal in Go code, a field in a
// template action (a template file or a Go literal with {{ }}), or a literal handed to FieldByName or MethodByName.
// It also returns, per name, where tests name it as code inside a string literal, for -testtext rewrite, and, with
// rules (-guard mention), every mention on its own with where it stands.
func textGuard(root string, exclude []string, rules *mentionRules) (map[string]uint8, *testText, map[string][]*textMention, error) {
	guard := map[string]uint8{}
	tests := newTestText()
	mentions := map[string][]*textMention{}
	var readers map[string]*dirSource
	if rules != nil {
		var err error
		if readers, err = findSourceReaders(root, exclude, rules); err != nil {
			return nil, nil, nil, err
		}
	}
	add := func(m *textMention) { mentions[m.name] = append(mentions[m.name], m) }
	err := walkSources(root, exclude, func(rel, p string, data []byte) error {
		dir := path.Dir(rel)
		if filepath.Ext(p) != ".go" {
			for _, name := range templateNames(string(data)) {
				guard[name] |= mentionTemplate
				if rules != nil {
					add(&textMention{name: name, file: rel, dir: dir, offset: -1, shape: shapeTemplate})
				}
			}
			return nil
		}
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, p, data, parser.SkipObjectResolution)
		if err != nil {
			return nil
		}
		skip := map[*ast.BasicLit]bool{}
		testFile := strings.HasSuffix(p, "_test.go")
		ds := readers[dir]
		var stack []ast.Node
		inSource := false
		visit := func(n ast.Node) bool {
			if n == nil {
				stack = stack[:len(stack)-1]
				return true
			}
			switch x := n.(type) {
			case *ast.Field:
				if x.Tag != nil {
					skip[x.Tag] = true
				}
			case *ast.ImportSpec:
				skip[x.Path] = true
			case *ast.CallExpr:
				if sel, ok := x.Fun.(*ast.SelectorExpr); ok && (sel.Sel.Name == "FieldByName" || sel.Sel.Name == "MethodByName") {
					for _, a := range x.Args {
						if lit, ok := ast.Unparen(a).(*ast.BasicLit); ok && lit.Kind == token.STRING {
							if v, err := strconv.Unquote(lit.Value); err == nil && identLike.MatchString(v) {
								guard[v] |= mentionReflect
							}
						}
					}
				}
			case *ast.BasicLit:
				if x.Kind == token.STRING && !skip[x] {
					v, err := strconv.Unquote(x.Value)
					if err != nil {
						break
					}
					litOff := fset.Position(x.Pos()).Offset
					// In a test file a whole-literal name counts as a test naming it as code and nothing else, so a
					// declaration whose only mentions are in tests can be told apart for -testtext rewrite.
					if identLike.MatchString(v) && !testFile {
						guard[v] |= mentionText
					}
					if testFile {
						tests.note(rel, litOff, x.Value, v, guard)
					}
					for _, name := range templateNames(v) {
						guard[name] |= mentionTemplate
					}
					if rules != nil {
						ctx, callee, logArg, typeCmp := litContext(stack, x, rules.logCall)
						base := textMention{file: rel, dir: dir, lit: litOff, test: testFile, ctx: ctx, callee: callee,
							logArg: logArg, typeCmp: typeCmp, source: testFile && inSource}
						noteLiteral(add, base, x.Value, v)
					}
				}
			}
			stack = append(stack, n)
			return true
		}
		for _, d := range f.Decls {
			inSource = false
			if testFile && ds != nil {
				switch d := d.(type) {
				case *ast.FuncDecl:
					inSource = ds.funcs[d.Name.Name]
				case *ast.GenDecl:
					for _, sp := range d.Specs {
						if vs, ok := sp.(*ast.ValueSpec); ok {
							for _, id := range vs.Names {
								inSource = inSource || ds.idents[id.Name]
							}
						}
					}
				}
			}
			stack = stack[:0]
			ast.Inspect(d, visit)
		}
		return nil
	})
	return guard, tests, mentions, err
}

// templateNames returns the exported names reached with a dot inside template actions: .Name, $.Name, .X.Name.
// Text outside {{ }} is not looked at, so "e.g. Name" in the page itself keeps nothing.
func templateNames(text string) []string {
	var out []string
	for {
		i := strings.Index(text, "{{")
		if i < 0 {
			return out
		}
		text = text[i+2:]
		action := text
		if j := strings.Index(text, "}}"); j >= 0 {
			action, text = text[:j], text[j+2:]
		} else {
			text = ""
		}
		for _, m := range templateField.FindAllStringSubmatch(action, -1) {
			out = append(out, m[1])
		}
	}
}

func parseBuilds(spec string) []renameBuild {
	if strings.TrimSpace(spec) == "" {
		return []renameBuild{{GOOS: runtime.GOOS}}
	}
	var out []renameBuild
	for _, part := range strings.Split(spec, ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		goos, tags, _ := strings.Cut(part, ":")
		out = append(out, renameBuild{GOOS: goos, Tags: strings.ReplaceAll(tags, "+", ",")})
	}
	return out
}

func (s *renameState) runBuild(b renameBuild, guard map[string]uint8) error {
	pkgs, err := listPackages(s.opts.ListDir, s.opts.Patterns, b)
	if err != nil {
		return err
	}
	c := newBuildChecker(pkgs, b, s.opts.Root)
	if s.opts.Mention {
		s.noteImports(c)
	}
	var mains []string
	for path := range c.listed {
		if c.isMain(path) && !c.listed[path].DepOnly {
			if p := c.listed[path]; p.Error != nil && len(p.GoFiles) == 0 && len(p.TestGoFiles) == 0 {
				continue
			}
			mains = append(mains, path)
		}
	}
	sort.Strings(mains)
	var mu sync.Mutex
	var all []*checkedPackage
	var hard []string
	var wg sync.WaitGroup
	for _, path := range mains {
		wg.Add(1)
		go func(path string) {
			defer wg.Done()
			var got []*checkedPackage
			if len(c.listed[path].GoFiles) > 0 {
				cp := c.check(path)
				if cp.err != nil {
					mu.Lock()
					hard = append(hard, cp.err.Error())
					mu.Unlock()
					return
				}
				got = append(got, cp)
			}
			for _, tp := range c.checkTests(path) {
				if tp.err != nil {
					mu.Lock()
					s.warnings = append(s.warnings, tp.err.Error())
					mu.Unlock()
				}
				if tp.pkg != nil {
					got = append(got, tp)
				}
			}
			mu.Lock()
			all = append(all, got...)
			mu.Unlock()
		}(path)
	}
	wg.Wait()
	if len(hard) > 0 {
		sort.Strings(hard)
		return fmt.Errorf("build %s %s does not type-check; leave it out or fix it first:\n  %s", b.GOOS, b.Tags, strings.Join(hard, "\n  "))
	}
	idx := newBuildIndex()
	for _, cp := range all {
		s.analyze(c.fset, cp, guard, idx)
	}
	s.findWire(c.fset, all)
	for _, cp := range all {
		s.checkMeaning(c.fset, cp, idx)
	}
	return nil
}

var (
	identLike     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	templateField = regexp.MustCompile(`\.([A-Z][A-Za-z0-9_]*)`)
)

func renameCommand(root string, opt map[string]string) error {
	if opt["-words"] == "" {
		return errors.New("rename needs -words file (word<TAB>translation per line)")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	opts := &renameOptions{Root: abs, ListDir: abs, Builds: parseBuilds(opt["-builds"]), DryRun: opt["-n"] != "", PlanFile: opt["-o"]}
	if opt["-scope"] != "" {
		if opts.Root, err = filepath.Abs(opt["-scope"]); err != nil {
			return err
		}
		if rel, err := filepath.Rel(opts.Root, abs); err != nil || strings.HasPrefix(rel, "..") {
			return errors.New("-scope must contain the module folder")
		}
	}
	switch opt["-guard"] {
	case "", "precise":
	case "all":
		opts.GuardAll = true
	case "mention":
		opts.Mention = true
	default:
		return errors.New("-guard takes all, precise or mention")
	}
	if opt["-rules"] != "" && !opts.Mention {
		return errors.New("-rules needs -guard mention")
	}
	if opts.Mention {
		if opts.Rules, err = newMentionRules(opt["-rules"]); err != nil {
			return err
		}
	}
	if opts.Affixes, err = parseFallback(opt["-fallback"]); err != nil {
		return err
	}
	opts.Rounds = 3
	if r := opt["-rounds"]; r != "" {
		if opts.Rounds, err = strconv.Atoi(r); err != nil || opts.Rounds < 1 {
			return errors.New("-rounds takes a number of 1 or more")
		}
	}
	opts.Choice = map[string]int{}
	switch opt["-wiretag"] {
	case "", "no":
	case "yes":
		opts.WireTag = true
	case "anon":
		opts.WireTag, opts.WireAnon = true, true
	default:
		return errors.New("-wiretag takes yes, anon or no")
	}
	switch opt["-testtext"] {
	case "", "keep":
	case "rewrite":
		opts.TestRewrite = true
	default:
		return errors.New("-testtext takes keep or rewrite")
	}
	opts.Patterns = strings.Fields(strings.ReplaceAll(opt["-patterns"], ";", " "))
	if len(opts.Patterns) == 0 {
		opts.Patterns = []string{"./..."}
	}
	if opts.Words, opts.Alt, err = readWordFileAlt(opt["-words"]); err != nil {
		return err
	}
	if opts.Known, err = readNameSet(opt["-known"]); err != nil {
		return err
	}
	if opt["-only"] != "" {
		if opts.Only, err = readOnlyList(opt["-only"]); err != nil {
			return err
		}
	}
	if opts.Skip, err = readNameSet(opt["-skip"]); err != nil {
		return err
	}
	for _, ex := range strings.Split(opt["-exclude"], ";") {
		if ex = strings.Trim(filepath.ToSlash(strings.TrimSpace(ex)), "/"); ex != "" {
			opts.Exclude = append(opts.Exclude, ex)
		}
	}
	guard, tests, mentions, err := textGuard(opts.Root, opts.Exclude, opts.Rules)
	if err != nil {
		return err
	}
	var s *renameState
	var final map[string]string
	for round := 1; ; round++ {
		s = newRenameState(opts)
		s.tests = tests
		s.mentions = mentions
		for _, b := range opts.Builds {
			if err := s.runBuild(b, guard); err != nil {
				return err
			}
			fmt.Fprintf(os.Stderr, "build %s %s: %d candidates so far\n", b.GOOS, b.Tags, len(s.target))
		}
		if opts.Mention {
			final = s.resolveMentions()
		} else {
			final = s.resolveWithTests()
		}
		if round >= opts.Rounds {
			break
		}
		moved := s.nextChoices()
		if moved == 0 {
			break
		}
		fmt.Fprintf(os.Stderr, "round %d: %d renamed; %d declarations move to their next name after a collision\n", round, len(final), moved)
	}
	if err := s.writePlan(final); err != nil {
		return err
	}
	mentionFile := ""
	if opts.Mention {
		if mentionFile, err = s.writeMentions(final); err != nil {
			return err
		}
	}
	edits, err := s.edits(final)
	if err != nil {
		return err
	}
	results := map[string][]byte{}
	originals := map[string][]byte{}
	var bad []string
	for rel, list := range edits {
		src, err := os.ReadFile(filepath.Join(opts.Root, filepath.FromSlash(rel)))
		if err != nil {
			return err
		}
		next, err := applyEdits(src, list)
		if err != nil {
			bad = append(bad, rel+": "+err.Error())
			continue
		}
		originals[rel], results[rel] = src, next
	}
	sort.Strings(bad)
	positions := 0
	for _, l := range edits {
		positions += len(l)
	}
	tagged := 0
	for k := range final {
		if _, ok := s.tags[k]; ok {
			tagged++
		}
	}
	fmt.Printf("rename: %d declarations renamed (%d with a json tag added), %d kept with a reason, %d positions in %d files\n",
		len(final), tagged, len(s.conflict), positions, len(edits))
	if opts.TestRewrite {
		names := map[string]bool{}
		for _, t := range s.testEdits {
			names[t.old] = true
		}
		fmt.Printf("rename: %d mentions in test literals rewritten for %d names (state test-literal in the plan)\n", len(s.testEdits), len(names))
	}
	if opts.Mention {
		s.printMentionSummary(final, mentionFile)
	}
	if fb := s.fallbackCount(final); fb > 0 {
		fmt.Printf("rename: %d declarations renamed to a fallback name after a collision (reason fallback in the plan)\n", fb)
	}
	if opts.WireTag {
		n, file, err := s.writeUntagged(final)
		if err != nil {
			return err
		}
		fmt.Printf("rename: %d exported fields without a json name renamed WITHOUT a tag, because no path to encoding/json was found; review them%s\n", n, file)
	}
	if len(s.warnings) > 0 {
		fmt.Printf("rename: %d test packages had type errors; their uses are counted, check with go vet\n", len(s.warnings))
	}
	if len(bad) > 0 {
		return fmt.Errorf("nothing written, %d files would not stay valid:\n  %s", len(bad), strings.Join(bad, "\n  "))
	}
	if opts.DryRun {
		return nil
	}
	u, err := newUndo(opts.Root)
	if err != nil {
		return err
	}
	names := make([]string, 0, len(results))
	for rel := range results {
		names = append(names, rel)
	}
	sort.Strings(names)
	for _, rel := range names {
		if err := u.replace(rel, filepath.Join(opts.Root, filepath.FromSlash(rel)), originals[rel], results[rel]); err != nil {
			return err
		}
	}
	return u.save()
}

func (s *renameState) writePlan(final map[string]string) error {
	if s.opts.PlanFile == "" {
		return nil
	}
	keys := make([]string, 0, len(s.old))
	for k := range s.old {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString("position\told\tnew\tstate\treason\n")
	for _, k := range keys {
		next, kept := final[k], ""
		state := "renamed"
		if _, tagged := s.tags[k]; tagged && next != "" {
			state = "renamed+tag"
		}
		if next == "" {
			next = s.target[k]
			state, kept = "kept", s.conflict[k]
			if kept == "" {
				continue
			}
			if n := s.choiceCount[k]; n > 1 && isCollision(kept) && s.opts.Choice[k] == n-1 {
				kept += fmt.Sprintf("; collides with every one of its %d names", n)
			}
		} else if i := s.opts.Choice[k]; i > 0 {
			kept = fmt.Sprintf("fallback %d of %d after a collision", i+1, s.choiceCount[k])
		}
		fmt.Fprintf(&b, "%s\t%s\t%s\t%s\t%s\n", k, s.old[k], next, state, kept)
	}
	tes := append([]testEdit(nil), s.testEdits...)
	sort.Slice(tes, func(i, j int) bool {
		if tes[i].file != tes[j].file {
			return tes[i].file < tes[j].file
		}
		return tes[i].offset < tes[j].offset
	})
	for _, t := range tes {
		fmt.Fprintf(&b, "%s:%d\t%s\t%s\ttest-literal\t\n", t.file, t.offset, t.old, t.next)
	}
	for _, w := range s.warnings {
		fmt.Fprintf(&b, "#warning\t%s\n", strings.ReplaceAll(w, "\n", " "))
	}
	return os.WriteFile(s.opts.PlanFile, []byte(b.String()), 0o644)
}

// writeUntagged lists the fields -wiretag renamed without a tag, next to the plan as <plan>.untagged.tsv. These are
// the renames that rest on the analysis finding no path to an encoder, so a person should look them over.
func (s *renameState) writeUntagged(final map[string]string) (int, string, error) {
	var keys []string
	for k := range s.untagged {
		if _, renamed := final[k]; !renamed {
			continue
		}
		if _, tagged := s.tags[k]; tagged {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if s.opts.PlanFile == "" {
		return len(keys), "", nil
	}
	file := strings.TrimSuffix(s.opts.PlanFile, ".tsv") + ".untagged.tsv"
	var b strings.Builder
	b.WriteString("position\tstruct\tfield\tnew\n")
	for _, k := range keys {
		fmt.Fprintf(&b, "%s\t%s\t%s\t%s\n", k, s.untagged[k], s.old[k], final[k])
	}
	return len(keys), " in " + file, os.WriteFile(file, []byte(b.String()), 0o644)
}
