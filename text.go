// text.go finds string literals written in another language and replaces them from a translation table.

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

type textHit struct {
	Text  string   `json:"text"`
	Count int      `json:"count"`
	Where []string `json:"where"`
	Tests bool     `json:"tests_only"`
}

func readWordList(path string) (map[string]bool, error) {
	if path == "" {
		return nil, errors.New("text needs -words file (one word of the source language per line)")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, f := range strings.Fields(string(data)) {
		out[strings.ToLower(f)] = true
	}
	return out, nil
}

// foreignShare returns how many words of s are in the list and how many words s has.
func foreignShare(s string, words map[string]bool) (int, int) {
	hit, all := 0, 0
	for _, w := range strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) }) {
		if len([]rune(w)) < 2 {
			continue
		}
		all++
		if words[strings.ToLower(w)] {
			hit++
		}
	}
	return hit, all
}

func isForeignText(s string, words map[string]bool) bool {
	if !strings.ContainsAny(s, " ") {
		return false
	}
	hit, all := foreignShare(s, words)
	return hit >= 1 && all >= 2 && hit*10 >= all*3
}

type literalSite struct {
	lit   *ast.BasicLit
	value string
	match bool
}

// matchFuncs take text to compare with, not text to show: a literal there may have to equal input from outside.
var matchFuncs = map[string]bool{
	"strings.HasPrefix": true, "strings.HasSuffix": true, "strings.Contains": true, "strings.ContainsAny": true,
	"strings.EqualFold": true, "strings.Index": true, "strings.LastIndex": true, "strings.TrimPrefix": true,
	"strings.TrimSuffix": true, "strings.Cut": true, "strings.CutPrefix": true, "strings.CutSuffix": true,
	"strings.Split": true, "strings.SplitN": true, "strings.Replace": true, "strings.ReplaceAll": true,
	"strings.Count": true, "bytes.HasPrefix": true, "bytes.Contains": true, "bytes.Index": true,
	"regexp.MustCompile": true, "regexp.Compile": true, "regexp.MatchString": true,
}

func markMatch(e ast.Expr, m map[*ast.BasicLit]bool) {
	if b, ok := e.(*ast.BasicLit); ok {
		m[b] = true
	}
}

// stringLiterals lists the literals of a file that hold text, leaving out struct tags and import paths.
// A literal that is compared with something (==, case, map key, strings.HasPrefix and the like) is marked as a match.
func stringLiterals(f *ast.File) []literalSite {
	skip := map[*ast.BasicLit]bool{}
	match := map[*ast.BasicLit]bool{}
	ast.Inspect(f, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.Field:
			if x.Tag != nil {
				skip[x.Tag] = true
			}
		case *ast.ImportSpec:
			skip[x.Path] = true
		case *ast.BinaryExpr:
			if x.Op == token.EQL || x.Op == token.NEQ {
				markMatch(x.X, match)
				markMatch(x.Y, match)
			}
		case *ast.CaseClause:
			for _, e := range x.List {
				markMatch(e, match)
			}
		case *ast.CompositeLit:
			if _, isMap := x.Type.(*ast.MapType); isMap {
				for _, el := range x.Elts {
					if kv, ok := el.(*ast.KeyValueExpr); ok {
						markMatch(kv.Key, match)
					}
				}
			}
		case *ast.CallExpr:
			if sel, ok := x.Fun.(*ast.SelectorExpr); ok {
				if id, ok := sel.X.(*ast.Ident); ok && matchFuncs[id.Name+"."+sel.Sel.Name] {
					for _, a := range x.Args {
						markMatch(a, match)
					}
				}
			}
		}
		return true
	})
	var out []literalSite
	ast.Inspect(f, func(n ast.Node) bool {
		if x, ok := n.(*ast.BasicLit); ok && x.Kind == token.STRING && !skip[x] {
			if v, err := strconv.Unquote(x.Value); err == nil {
				out = append(out, literalSite{x, v, match[x]})
			}
		}
		return true
	})
	return out
}

func goEntries(root string, cfg Config) ([]entry, error) {
	return listTree(root, cfg, func(name string) bool { return filepath.Ext(name) == ".go" })
}

type fileTexts struct {
	rel   string
	test  bool
	sites []struct {
		line int
		text string
	}
	err error
}

// findTexts lists every foreign string literal once, with how often and where it occurs.
func findTexts(root string, cfg Config, words map[string]bool, out string) error {
	entries, err := goEntries(root, cfg)
	if err != nil {
		return err
	}
	results, err := mapFiles(entries, func(_ int, e entry, src []byte) fileTexts {
		r := fileTexts{rel: e.rel, test: strings.HasSuffix(e.rel, "_test.go")}
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, e.abs, src, parser.SkipObjectResolution)
		if err != nil {
			r.err = err
			return r
		}
		for _, s := range stringLiterals(f) {
			if isForeignText(s.value, words) {
				r.sites = append(r.sites, struct {
					line int
					text string
				}{fset.Position(s.lit.Pos()).Line, s.value})
			}
		}
		return r
	})
	if err != nil {
		return err
	}
	hits := map[string]*textHit{}
	for _, r := range results {
		for _, s := range r.sites {
			h := hits[s.text]
			if h == nil {
				h = &textHit{Text: s.text, Tests: true}
				hits[s.text] = h
			}
			h.Count++
			h.Tests = h.Tests && r.test
			if len(h.Where) < 3 {
				h.Where = append(h.Where, fmt.Sprintf("%s:%d", r.rel, s.line))
			}
		}
	}
	list := make([]*textHit, 0, len(hits))
	for _, h := range hits {
		list = append(list, h)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].Tests != list[j].Tests {
			return !list[i].Tests
		}
		if list[i].Count != list[j].Count {
			return list[i].Count > list[j].Count
		}
		return list[i].Text < list[j].Text
	})
	data, err := json.MarshalIndent(list, "", " ")
	if err != nil {
		return err
	}
	fmt.Printf("text: %d different foreign texts, %d outside tests\n", len(list), countWhere(list, func(h *textHit) bool { return !h.Tests }))
	return os.WriteFile(out, data, 0o644)
}

func countWhere(list []*textHit, keep func(*textHit) bool) int {
	n := 0
	for _, h := range list {
		if keep(h) {
			n++
		}
	}
	return n
}

// readTranslations reads a JSON object from source text to translated text.
func readTranslations(path string) (map[string]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var m map[string]string
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("%s: want a JSON object {\"source text\": \"translation\"}: %w", path, err)
	}
	for k, v := range m {
		if v == "" || v == k {
			delete(m, k)
		}
	}
	return m, nil
}

func quoteLike(orig, value string) string {
	if strings.HasPrefix(orig, "`") && !strings.Contains(value, "`") && !strings.Contains(value, "\r") {
		return "`" + value + "`"
	}
	return strconv.Quote(value)
}

// producedTexts lists the literals that code outside tests uses as text, not to compare with.
func producedTexts(entries []entry) (map[string]bool, error) {
	sets, err := mapFiles(entries, func(_ int, e entry, src []byte) []string {
		if strings.HasSuffix(e.rel, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(token.NewFileSet(), e.abs, src, parser.SkipObjectResolution)
		if err != nil {
			return nil
		}
		var out []string
		for _, s := range stringLiterals(f) {
			if !s.match {
				out = append(out, s.value)
			}
		}
		return out
	})
	if err != nil {
		return nil, err
	}
	p := map[string]bool{}
	for _, s := range sets {
		for _, v := range s {
			p[v] = true
		}
	}
	return p, nil
}

// applyTexts replaces each literal whose whole value is in the table, in every Go file under root.
// A literal that is compared with something stays, because it may have to equal input from
// outside. With all "yes" it is replaced anyway; with all "produced" only when its translation
// is text the code itself makes, so a comparison with our own message follows the message.
func applyTexts(root string, cfg Config, table map[string]string, dry bool, all string) error {
	entries, err := goEntries(root, cfg)
	if err != nil {
		return err
	}
	var produced map[string]bool
	if all == "produced" {
		if produced, err = producedTexts(entries); err != nil {
			return err
		}
	}
	type change struct {
		rel, abs  string
		old, next []byte
		n         int
		err       error
	}
	results, err := mapFiles(entries, func(_ int, e entry, src []byte) change {
		c := change{rel: e.rel, abs: e.abs, old: src}
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, e.abs, src, parser.SkipObjectResolution)
		if err != nil {
			return c
		}
		type edit struct {
			from, to int
			text     string
		}
		var edits []edit
		for _, s := range stringLiterals(f) {
			to, ok := table[s.value]
			if !ok {
				continue
			}
			if s.match && all != "yes" && !(all == "produced" && (produced[to] || produced[s.value])) {
				continue
			}
			a, b := fset.Position(s.lit.Pos()).Offset, fset.Position(s.lit.End()).Offset
			edits = append(edits, edit{a, b, quoteLike(s.lit.Value, to)})
		}
		if len(edits) == 0 {
			return c
		}
		sort.Slice(edits, func(i, j int) bool { return edits[i].from > edits[j].from })
		next := append([]byte{}, src...)
		for _, ed := range edits {
			next = append(next[:ed.from], append([]byte(ed.text), next[ed.to:]...)...)
		}
		if _, err := parser.ParseFile(token.NewFileSet(), e.abs, next, parser.SkipObjectResolution); err != nil {
			c.err = fmt.Errorf("%s would not parse after the change: %w", e.rel, err)
			return c
		}
		c.next, c.n = next, len(edits)
		return c
	})
	if err != nil {
		return err
	}
	var bad []string
	files, total := 0, 0
	for _, c := range results {
		if c.err != nil {
			bad = append(bad, c.err.Error())
		}
		if c.next != nil {
			files++
			total += c.n
		}
	}
	fmt.Printf("text: %d literals in %d files\n", total, files)
	if len(bad) > 0 {
		return fmt.Errorf("nothing written:\n  %s", strings.Join(bad, "\n  "))
	}
	if dry {
		return nil
	}
	u, err := newUndo(root)
	if err != nil {
		return err
	}
	for _, c := range results {
		if c.next == nil {
			continue
		}
		if err := u.replace(c.rel, c.abs, c.old, c.next); err != nil {
			return err
		}
	}
	return u.save()
}

func textCommand(root string, cfg Config, opt map[string]string) error {
	if table := opt["-apply"]; table != "" {
		m, err := readTranslations(table)
		if err != nil {
			return err
		}
		all := opt["-all"]
		if all != "" && all != "yes" && all != "produced" {
			return errors.New("-all takes yes or produced")
		}
		return applyTexts(root, cfg, m, opt["-n"] != "", all)
	}
	words, err := readWordList(opt["-words"])
	if err != nil {
		return err
	}
	if opt["-o"] == "" {
		return errors.New("text needs -o texts.json, or -apply table.json")
	}
	return findTexts(root, cfg, words, opt["-o"])
}
