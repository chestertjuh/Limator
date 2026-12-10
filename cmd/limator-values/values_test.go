// values_test.go checks each rewrite next to a counter-example that must stay as it is.

package main

import (
	"regexp"
	"strings"
	"testing"
)

var testMap = map[string]string{"hoog": "high", "laag": "low"}

func TestGoLiteralsChangeAndCommentsStay(t *testing.T) {
	src := "package p\n\n// hoog stays in a comment\nvar a = \"hoog\"\nvar b = `json:\"laag,omitempty\"`\n" +
		"var c = \"SELECT 1 WHERE s IN ('hoog','laag')\"\nvar d = \"sev.hoog\"\nvar e = \"Hoog\"\nvar f = \"hoogte\"\n" +
		"var g = \"{\\\"s\\\":\\\"laag\\\"}\"\nvar h = \"het is hoog\"\n"
	edits, err := rewriteGo([]byte(src), testMap, modeCode)
	if err != nil {
		t.Fatal(err)
	}
	out, changes := applyEdits([]byte(src), edits)
	got := string(out)
	for _, want := range []string{`var a = "high"`, "`json:\"low,omitempty\"`", `('high','low')`, `"sev.high"`, `{\"s\":\"low\"}`} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %s in:\n%s", want, got)
		}
	}
	for _, keep := range []string{"// hoog stays", `"Hoog"`, `"hoogte"`, `"het is hoog"`} {
		if !strings.Contains(got, keep) {
			t.Errorf("%s was changed:\n%s", keep, got)
		}
	}
	if len(changes) < 5 {
		t.Errorf("%d changes, want at least 5", len(changes))
	}
}

func TestGoInvalidSourceIsRefused(t *testing.T) {
	if _, err := rewriteGo([]byte("package p\nvar a = \"open"), testMap, modeCode); err == nil {
		t.Error("an unterminated literal was accepted")
	}
}

func TestScriptLiteralsPropertiesAndCounterExamples(t *testing.T) {
	src := "// hoog in a comment\nconst a = 'hoog';\nconst b = x.hoog + y?.laag;\nconst c = { hoog: 1, laag?: 2 };\n" +
		"const d = ok ? hoog : laag;\nconst e = `level ${'hoog'} is ${v}`;\nconst f = `laag`;\nconst g = /hoog'/.test(s);\n" +
		"const h = t(\"sev.\" + s) + t(\"sev.laag\");\nswitch (s) { case hoog: break }\nconst hoog = 3;\nconst i = n / 2 / hoog;\nfunction j(n: number, hoog: number) { return hoog }\n"
	out, _ := applyEdits([]byte(src), rewriteScript([]byte(src), testMap, modeCode))
	got := string(out)
	for _, want := range []string{"const a = 'high'", "x.high + y?.low", "{ high: 1, low?: 2 }", "${'high'}", "const f = `low`", `t("sev.low")`} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %s in:\n%s", want, got)
		}
	}
	for _, keep := range []string{"// hoog in", "ok ? hoog : laag", "/hoog'/", "case hoog:", "const hoog = 3", "/ 2 / hoog", "n: number, hoog: number) { return hoog }"} {
		if !strings.Contains(got, keep) {
			t.Errorf("%s was changed:\n%s", keep, got)
		}
	}
}

func TestTranslationTablesOnlyGetTheirKeysRenamed(t *testing.T) {
	src := "export const W = {\n  \"sev.hoog\": [\"hoog\", \"high\", \"hoch\", \"haut\"],\n  \"a.b\": [\"laag\", \"low\", \"niedrig\", \"bas\"],\n};\n"
	out, _ := applyEdits([]byte(src), rewriteScript([]byte(src), testMap, modeKeys))
	got := string(out)
	if !strings.Contains(got, `"sev.high": ["hoog", "high"`) {
		t.Errorf("key not renamed or word changed:\n%s", got)
	}
	if !strings.Contains(got, `["laag", "low"`) {
		t.Errorf("a translated word was changed:\n%s", got)
	}
}

func TestMapRefusesQuotingCharacters(t *testing.T) {
	for _, bad := range []string{"a'b", `a"b`, "a b", ""} {
		if isWord(bad) {
			t.Errorf("%q accepted as a word", bad)
		}
	}
}

func TestAmbiguousWordNeedsACompanionAndKeysFollowTheirTable(t *testing.T) {
	sev := []byte("const levels = ['hoog', 'laag'];\nconst w = t(\"sev.laag\");\n")
	layer := []byte("type Lock = { laag: string };\n\n\n\n\n\n\n\n\nconst u = lock.laag;\nconst v = t(\"sev.laag\");\n")
	results := []fileResult{
		{rel: "sev.ts", src: sev, edits: rewriteScript(sev, testMap, modeCode)},
		{rel: "layer.ts", src: layer, edits: rewriteScript(layer, testMap, modeCode)},
	}
	settle(results, testMap, []string{"laag"}, nil, 3, nil)
	out, _ := applyEdits(sev, results[0].edits)
	if !strings.Contains(string(out), "['high', 'low']") {
		t.Errorf("a value next to its companion was held:\n%s", out)
	}
	out, changes := applyEdits(layer, results[1].edits)
	got := string(out)
	if !strings.Contains(got, "{ laag: string }") || !strings.Contains(got, "lock.laag") {
		t.Errorf("a lone ambiguous property was changed:\n%s", got)
	}
	if !strings.Contains(got, `t("sev.low")`) {
		t.Errorf("a key that qualified elsewhere did not follow:\n%s", got)
	}
	held := 0
	for _, c := range changes {
		if strings.HasPrefix(c.Kind, "held-") {
			held++
		}
	}
	if held != 2 {
		t.Errorf("%d held, want the two layer properties", held)
	}
}

func TestSecondRunNeedsCompanionsFromTheFirst(t *testing.T) {
	one := map[string]string{"middel": "medium"}
	src := []byte("const levels = ['low', 'middel', 'high'];\nconst sizes = ['klein', 'middel', 'groot'];\n")
	results := []fileResult{{rel: "a.ts", src: src, edits: rewriteScript(src, one, modeCode)}}
	settle(results, one, []string{"middel"}, nil, 0, nil)
	if out, _ := applyEdits(src, results[0].edits); string(out) != string(src) {
		t.Errorf("a one-word map vouched for itself:\n%s", out)
	}
	results = []fileResult{{rel: "a.ts", src: src, edits: rewriteScript(src, one, modeCode)}}
	settle(results, one, []string{"middel"}, []string{"low", "high"}, 0, nil)
	out, _ := applyEdits(src, results[0].edits)
	if !strings.Contains(string(out), "['low', 'medium', 'high']") || !strings.Contains(string(out), "['klein', 'middel', 'groot']") {
		t.Errorf("companions judged wrong:\n%s", out)
	}
}

func TestKindsKeepsValuesAndLeavesFieldNames(t *testing.T) {
	src := []byte("const a = r.laag;\nconst b = 'laag';\n")
	results := []fileResult{{rel: "a.ts", src: src, edits: rewriteScript(src, testMap, modeCode)}}
	keepKinds(results, []string{"value"})
	out, _ := applyEdits(src, results[0].edits)
	if string(out) != "const a = r.laag;\nconst b = 'low';\n" {
		t.Errorf("kinds filtered wrong:\n%s", out)
	}
	results = []fileResult{{rel: "a.ts", src: src, edits: rewriteScript(src, testMap, modeCode)}}
	keepKinds(results, nil)
	if out, _ := applyEdits(src, results[0].edits); string(out) != "const a = r.low;\nconst b = 'low';\n" {
		t.Errorf("an empty kinds list dropped edits:\n%s", out)
	}
}

func TestContextVouchesForAFieldButNotForAPosition(t *testing.T) {
	src := []byte("package p\n\nvar a = f{Severity: \"laag\"}\nvar b = f{Position: \"laag\"}\n")
	edits, err := rewriteGo(src, testMap, modeCode)
	if err != nil {
		t.Fatal(err)
	}
	results := []fileResult{{rel: "p.go", src: src, edits: edits}}
	settle(results, testMap, []string{"laag"}, nil, 0, regexp.MustCompile(`(?i)severity\w*\s*:\s*$`))
	out, _ := applyEdits(src, results[0].edits)
	if !strings.Contains(string(out), `Severity: "low"`) || !strings.Contains(string(out), `Position: "laag"`) {
		t.Errorf("context judged wrong:\n%s", out)
	}
}

func TestDedupeDropsWhatTheRenameRepeatedAndKeepsDeliberateRepeats(t *testing.T) {
	src := []byte("package p\n\nfunc f(s string) int {\n\tswitch s {\n\tcase \"high\", \"high\":\n\t\treturn 1\n\t}\n" +
		"\tm := map[string]int{\"low\": 1, \"low\": 1}\n\t_ = m\n\tx := []string{\"a\", \"a\", \"low\"}\n\t_ = x\n\treturn 0\n}\n")
	out, n, err := dedupeGo(src, map[string]bool{"high": true, "low": true})
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if n != 2 || !strings.Contains(got, "case \"high\":") || !strings.Contains(got, "{\"low\": 1}") {
		t.Errorf("%d cut, got:\n%s", n, got)
	}
	if !strings.Contains(got, "{\"a\", \"a\", \"low\"}") {
		t.Errorf("a deliberate repeat was removed:\n%s", got)
	}
}

func TestDedupeLeavesStructFieldsAlone(t *testing.T) {
	src := []byte("package p\n\ntype f struct{ a, b string; c bool }\n\nvar v = f{\"high\", \"high\", false}\n")
	out, n, err := dedupeGo(src, map[string]bool{"high": true})
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 || string(out) != string(src) {
		t.Errorf("a struct literal lost a field:\n%s", out)
	}
}

func TestDedupeDropsARepeatedComparison(t *testing.T) {
	src := []byte("package p\n\nfunc f(s, t string) bool {\n\treturn s == \"high\" || t == \"x\" || s == \"high\" || t == \"x\"\n}\n")
	out, n, err := dedupeGo(src, map[string]bool{"high": true})
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 || !strings.Contains(string(out), "return s == \"high\" || t == \"x\" || t == \"x\"") {
		t.Errorf("%d cut, got:\n%s", n, out)
	}
}

func TestDedupeLeavesElidedTableRowsAlone(t *testing.T) {
	src := []byte("package p\n\nvar v = []struct{ a, b, c string }{\n\t{\"high\", \"high\", \"high\"},\n}\n\nvar w = []string{\"high\", \"low\", \"high\"}\n")
	out, n, err := dedupeGo(src, map[string]bool{"high": true})
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 || !strings.Contains(string(out), "{\"high\", \"high\", \"high\"}") || strings.Count(string(out), "\"high\"") != 4 {
		t.Errorf("%d cut, want only the repeat in the plain list:\n%s", n, out)
	}
}
