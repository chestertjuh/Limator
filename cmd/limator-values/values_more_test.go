// values_more_test.go checks key segments, repeated keys, JSX attributes and Python, each with a counter-example.

package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func checkText(t *testing.T, got string, want, keep []string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Errorf("missing %s in:\n%s", w, got)
		}
	}
	for _, k := range keep {
		if !strings.Contains(got, k) {
			t.Errorf("%s was changed:\n%s", k, got)
		}
	}
}

func TestKeySegmentsInTheMiddleAndWithADigitFollow(t *testing.T) {
	src := "t('cc.nd.hoog.title'); t('cc.nd.hoog1'); t('hoog.x.y'); t('cc.hoogte.x');\n"
	out, _ := applyEdits([]byte(src), rewriteScript([]byte(src), testMap, modeKeys))
	checkText(t, string(out), []string{"'cc.nd.high.title'", "'cc.nd.high1'"}, []string{"'hoog.x.y'", "'cc.hoogte.x'"})
}

func TestRepeatedKeysAfterTheRenameAreDropped(t *testing.T) {
	src := "const c = {\n  hoog: 'red',\n  high: 'red',\n};\nconst d = { \"x.hoog\": 1, \"x.high\": 2 };\n" +
		"const e = { other: 1, other: 1 };\nconst f = { high: 1, hoog: 1 };\n"
	after, _ := applyEdits([]byte(src), rewriteScript([]byte(src), testMap, modeCode))
	out, n, conflicts := dedupeScript(after, newValues(testMap), false)
	got := string(out)
	if n != 2 || len(conflicts) != 1 || conflicts[0] != 5 {
		t.Errorf("want 2 drops and a conflict on line 5, got %d and %v:\n%s", n, conflicts, got)
	}
	checkText(t, got, []string{"const c = {\n  high: 'red',\n};", "const f = { high: 1 };"},
		[]string{`{ "x.high": 1, "x.high": 2 }`, "{ other: 1, other: 1 }"})
}

func TestJSXAttributesFollowTheirProperty(t *testing.T) {
	src := "const a = <Badge hoog={x.laag} laag level=\"hoog\" data-hoog=\"1\" />;\nconst b = x < hoog;\n" +
		"const c = <div>{y.hoog}</div>;\nconst d = n<hoog>(v);\n"
	out, _ := applyEdits([]byte(src), rewriteJSX([]byte(src), testMap, modeCode))
	checkText(t, string(out), []string{`<Badge high={x.low} low level="high" data-hoog="1" />`, "{y.high}"},
		[]string{"x < hoog;", "n<hoog>(v)"})
	plain, _ := applyEdits([]byte(src), rewriteScript([]byte(src), testMap, modeCode))
	checkText(t, string(plain), nil, []string{"<Badge hoog="})
}

func TestPythonStringsChangeAndNamesStay(t *testing.T) {
	src := "# hoog\nlevel = 'hoog'\nhoog = 1\nq = \"WHERE s = 'laag'\"\nr = f\"{x} is hoog\"\nt = f\"{d['hoog']} x\"\n" +
		"u = rb'laag'\nv = \"\"\"hoog\"\"\"\nw = \"\"\"say \"laag\" \"\"\"\nk = 'sev.hoog'\n"
	out, _ := applyEdits([]byte(src), rewritePython([]byte(src), testMap, modeCode))
	checkText(t, string(out), []string{"level = 'high'", "s = 'low'", "d['high']", "rb'low'", `"""high"""`, `say "low"`, "'sev.high'"},
		[]string{"# hoog", "hoog = 1", "is hoog\""})
}

func TestKeepLeavesTheListedTextsAndChangesTheRest(t *testing.T) {
	src := []byte("t('rap.avg.hoog'); const s = 'hoog';\n")
	results := []fileResult{{rel: "a.ts", src: src, edits: rewriteScript(src, testMap, modeCode)}}
	dropKept(results, regexp.MustCompile(`^rap\.avg\.`))
	out, _ := applyEdits(src, results[0].edits)
	checkText(t, string(out), []string{"const s = 'high'"}, []string{"'rap.avg.hoog'"})
}

func TestOnlyLimitsTheRunToTheMatchedFiles(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"a/rules.ts", "b/report.ts"} {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	files, err := sourceFiles(dir, nil, []string{"a"})
	if err != nil || len(files) != 1 || files[0] != "a/rules.ts" {
		t.Errorf("want only a/rules.ts, got %v (%v)", files, err)
	}
}

func TestRepeatedArrayElementsAfterTheRenameAreDropped(t *testing.T) {
	src := "const r = [\n  [\"hoog\", \"h\"],\n  [\"high\", \"h\"],\n  [\"laag\", \"l\"],\n];\nconst k = [1, 1];\nconst z = [\"other\", \"other\"];\nconst q = [[\"high\", \"high\"], \"low\", \"low\"];\n"
	after, _ := applyEdits([]byte(src), rewriteScript([]byte(src), testMap, modeCode))
	out, n, _ := dedupeScript(after, newValues(testMap), false)
	if n != 1 {
		t.Errorf("want 1 drop, got %d:\n%s", n, out)
	}
	checkText(t, string(out), []string{"const r = [\n  [\"high\", \"h\"],\n  [\"low\", \"l\"],\n];"},
		[]string{"const k = [1, 1];", `["other", "other"]`, `[["high", "high"], "low", "low"]`})
}

func TestRepeatedComparisonsAndUnionMembersAreDropped(t *testing.T) {
	src := "if (l === 'hoog' || l === 'high' || l === 'warn') x();\ntype S = \"laag\" | \"low\" | \"info\";\n" +
		"if (a === 'x' || a === 'x') y();\nconst c = l === 'high' && l === 'high';\n"
	after, _ := applyEdits([]byte(src), rewriteScript([]byte(src), testMap, modeCode))
	out, n, _ := dedupeScript(after, newValues(testMap), false)
	if n != 2 {
		t.Errorf("want 2 drops, got %d:\n%s", n, out)
	}
	checkText(t, string(out), []string{"if (l === 'high' || l === 'warn') x();", `type S = "low" | "info";`},
		[]string{"a === 'x' || a === 'x'", "l === 'high' && l === 'high'"})
}

func TestASpreadNameIsAVariableNotAProperty(t *testing.T) {
	src := "const a = { id, ...hoog };\nconst b = <X {...laag} />;\nconst c = x.hoog;\n"
	out, _ := applyEdits([]byte(src), rewriteScript([]byte(src), testMap, modeCode))
	want := "const a = { id, ...hoog };\nconst b = <X {...laag} />;\nconst c = x.high;\n"
	if string(out) != want {
		t.Errorf("got:\n%s", out)
	}
}
