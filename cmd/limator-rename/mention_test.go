package main

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// mentionFiles reads the module in testdata/mention; go.mod is stored as go.mod.txt so the go tool does not see a
// module inside this one.
func mentionFiles(t *testing.T) map[string]string {
	t.Helper()
	root := filepath.Join("testdata", "mention")
	files := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		rel = strings.TrimSuffix(filepath.ToSlash(rel), ".txt")
		files[rel] = string(data)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

const mentionWords = "klant\tcustomer\nnaam\tname|title\nadres\taddress\nstatus\tstate\nkleur\tcolor\nbereken\tcompute\n" +
	"totaal\ttotal\nklem\tclamp\nveld\tfield\nsleutel\tkey\nkolom\tcolumn\ntoon\tshow\nbewaar\tstore\ntint\tshade\n" +
	"verf\tpaint\nmeng\tmix\nplaats\tcity\nkop\theader\n"

func readIn(t *testing.T, dir, rel string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return spaces.ReplaceAllString(string(data), "$1 ")
}

// TestMentionModuleBeforeRename is the counter-proof of the module: its tests pass before any rename.
func TestMentionModuleBeforeRename(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go is not installed")
	}
	goIn(t, writeModule(t, mentionFiles(t)), "test", "./...")
}

// TestRenameGuardMention: each mention is judged on its own. A map key and a sentence no longer keep a field; the
// wire name of an untagged field, a reflection lookup and a bare returned name still do; a source-reading test's
// code mentions follow the rename; a column alias in a package that does not import the declaration is left alone.
func TestRenameGuardMention(t *testing.T) {
	opts := map[string]string{"-guard": "mention", "-testtext": "rewrite", "-wiretag": "yes"}
	src, plan, _, dir := runModule(t, mentionFiles(t), mentionWords, opts, "kern/kern.go")
	wantIn(t, "source", src,
		"type Customer struct {\n\tName string `json:\"naam\"`", // map key "Naam" and "Naam: verkeerd" no longer keep it
		"\tAdres string\n",                  // counter-proof: "Adres" is exactly the wire name of the untagged field
		"\tStatus string `json:\"status\"`", // counter-proof: FieldByName("Status")
		"\tKleur string `json:\"kleur\"`",   // counter-proof: return "Kleur" is doubt
		"func computeTotal(a, b int) int { return clamp(a + b) }",
		"func Compute() int { return computeTotal(1, 2) }",
		"\tCity string `json:\"plaats\"`", // a header handed to strings.Join and t.Errorf("Plaats(%d) ...") do not keep it
	)
	wantIn(t, "test", readIn(t, dir, "kern/kern_test.go"), `"computeTotal(", "func Compute"`, `rows["Naam"]`, `"Naam: verkeerd"`)
	wantIn(t, "foreign test", readIn(t, dir, "los/los_test.go"), `[]string{"id", "klem"}`)
	wantIn(t, "plan", plan, "a text mention keeps it: wire", "a text mention keeps it: reflect",
		"a text mention keeps it: doubt", "\tberekenTotaal\tcomputeTotal\ttest-literal\t")
	mentions, err := os.ReadFile(strings.TrimSuffix(lastPlanFile, ".tsv") + ".mentions.tsv")
	if err != nil {
		t.Fatal(err)
	}
	wantIn(t, "mention plan", string(mentions), "\tignore\tforeign", "\tignore\tdata", "\tignore\tprose",
		"\trewrite\tsource-code", "\tblock\twire", "los/los_test.go:")
	goIn(t, dir, "vet", "./...")
	goIn(t, dir, "test", "./...")
}

// TestRenameGuardMentionCounterProofs: the same module without the parts that let it through.
func TestRenameGuardMentionCounterProofs(t *testing.T) {
	// The older rule with -testtext rewrite rewrites "klem" in a package that does not import kern.
	_, _, _, dir := runModule(t, mentionFiles(t), mentionWords, map[string]string{"-testtext": "rewrite", "-wiretag": "yes"}, "kern/kern.go")
	wantIn(t, "foreign test under the older rule", readIn(t, dir, "los/los_test.go"), `"clamp"`)

	// Without -testtext rewrite the source-reading test keeps the function.
	_, plan, _, _ := runModule(t, mentionFiles(t), mentionWords, map[string]string{"-guard": "mention", "-wiretag": "yes"}, "kern/kern.go")
	if !regexp.MustCompile(`\tberekenTotaal\tcomputeTotal\tkept\ta text mention keeps it: source-code \(-testtext keep\)`).MatchString(plan) {
		t.Errorf("without -testtext berekenTotaal is not kept by its source mention:\n%s", plan)
	}

	// A rules file turns data into a blocking rule.
	rules := filepath.Join(t.TempDir(), "rules.tsv")
	if err := os.WriteFile(rules, []byte("# data keeps\ndata\tblock\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	src, plan, _, _ := runModule(t, mentionFiles(t), mentionWords,
		map[string]string{"-guard": "mention", "-testtext": "rewrite", "-wiretag": "yes", "-rules": rules}, "kern/kern.go")
	wantIn(t, "source with data blocking", src, "type Customer struct {\n\tNaam string", "\tPlaats string")
	wantIn(t, "plan with data blocking", plan, "a text mention keeps it: data")
	if err := os.WriteFile(rules, []byte("log\tblock\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, plan, _, _ = runModule(t, mentionFiles(t), mentionWords,
		map[string]string{"-guard": "mention", "-testtext": "rewrite", "-wiretag": "yes", "-rules": rules}, "kern/kern.go")
	wantIn(t, "plan with log blocking", plan, "\tPlaats\tCity\tkept\ta text mention keeps it: log")
}

// TestRenameFallback: a collision moves a declaration to the next choice of the word list, or, with -fallback, to
// a suffix; without either it stays and the plan says why.
func TestRenameFallback(t *testing.T) {
	opts := map[string]string{"-guard": "mention", "-testtext": "rewrite", "-wiretag": "yes"}
	src, plan, _, dir := runModule(t, mentionFiles(t), mentionWords, opts, "kern/kern.go")
	wantIn(t, "source", src, "type Product struct {\n\tName string `json:\"name\"`\n\tTitle string `json:\"naam\"`",
		"\tTint string `json:\"t\"`") // counter-proof: no second choice for tint and no -fallback
	wantIn(t, "plan", plan, "fallback 2 of 2 after a collision", "another field of the struct is called Shade")
	goIn(t, dir, "vet", "./...")

	opts["-fallback"] = "alt;suffix:value"
	src, plan, _, dir = runModule(t, mentionFiles(t), mentionWords, opts, "kern/kern.go")
	wantIn(t, "source with a suffix", src, "\tShadeValue string `json:\"t\"`", "return v.Shade + v.ShadeValue")
	goIn(t, dir, "test", "./...")

	// Counter-proof: one round only, so the collision is found but no second name is tried.
	opts = map[string]string{"-guard": "mention", "-testtext": "rewrite", "-wiretag": "yes", "-rounds": "1"}
	src, _, _, _ = runModule(t, mentionFiles(t), mentionWords, opts, "kern/kern.go")
	wantIn(t, "source with one round", src, "\tNaam string `json:\"naam\"`\n}")
}

// TestRenameProbeGuardMention runs the source-reading probe module under -guard mention: the code mentions of the
// source-reading test follow, an ambiguous literal keeps the method, and a sentence outside a source-reading test no
// longer keeps a field.
func TestRenameProbeGuardMention(t *testing.T) {
	opts := map[string]string{"-guard": "mention", "-testtext": "rewrite", "-wiretag": "yes"}
	src, plan, _, dir := runModule(t, probeFiles(), probeWords, opts, "probe.go")
	wantIn(t, "source", src, "func (g *Guide) check() bool", "Try: func() bool { return g.check() }",
		`var notice = "gebruik Wacht( niet"`, "func Wait() {}",
		"func (Work) Klaar() bool", // counter-proof: "w.Klaar()" may mean the gob field, which keeps its name
		"Repeat func()",            // "Herhaal: opnieuw" is a sentence outside a source-reading test
	)
	wantIn(t, "test", readIn(t, dir, "probe_test.go"), `"g.check("`, `"Try: func"`, `"w.Klaar()"`, `"Herhaal: opnieuw"`)
	wantIn(t, "plan", plan, "not every declaration that mention can mean gets the same new name")
	goIn(t, dir, "vet", ".")
	goIn(t, dir, "test", ".")
}

func TestMentionShapes(t *testing.T) {
	cases := []struct {
		v     string
		name  string
		shape uint8
	}{
		{"func Bereken", "Bereken", shapeDecl},
		{"type Klant struct", "Klant", shapeDecl},
		{`^Naam\(`, "Naam", shapeCall},
		{`\.Naam\(`, "Naam", shapeDot},
		{"x.Naam", "Naam", shapeDot},
		{"Naam: opnieuw", "Naam", shapeProse},
	}
	for _, c := range cases {
		ms := codeMentions(c.v)
		if len(ms) == 0 || ms[len(ms)-1].name != c.name || ms[len(ms)-1].shape != c.shape {
			t.Errorf("%q: %+v", c.v, ms)
		}
	}
	if !exactPattern("func Bereken", "Bereken") || !exactPattern("w.Klaar()", "Klaar") || exactPattern("Klaar", "Klaar") ||
		exactPattern("roep w.Klaar() aan", "Klaar") {
		t.Error("exactPattern")
	}
	if !isDataLike("select k.naam as klem from klant where id = $1") || !isDataLike(`{"naam": "x"}`) || isDataLike("x.Naam(") {
		t.Error("isDataLike")
	}
}
