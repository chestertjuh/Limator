// text_test.go tests finding and replacing foreign string literals.

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTextFindAndApply(t *testing.T) {
	words := map[string]bool{"het": true, "bestand": true, "ontbreekt": true, "niet": true}
	if !isForeignText("het bestand ontbreekt", words) {
		t.Error("a sentence of listed words is foreign")
	}
	if isForeignText("bestand", words) || isForeignText("the file is missing", words) {
		t.Error("a single word or an English sentence is not foreign")
	}
	dir := t.TempDir()
	src := "package x\n\nimport \"fmt\"\n\ntype T struct {\n\tA string `json:\"het bestand ontbreekt\"`\n}\n\n" +
		"func f() error { return fmt.Errorf(\"het bestand ontbreekt: %w\", nil) }\n\nvar raw = `het bestand ontbreekt niet`\n\n" +
		"func g(s string) bool { return s == \"het bestand ontbreekt niet\" }\n"
	if err := os.WriteFile(filepath.Join(dir, "x.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "texts.json")
	if err := findTexts(dir, Config{}, words, out); err != nil {
		t.Fatal(err)
	}
	found, _ := os.ReadFile(out)
	if strings.Contains(string(found), `"het bestand ontbreekt"`) {
		t.Error("a struct tag was listed as text")
	}
	if !strings.Contains(string(found), "het bestand ontbreekt: %w") {
		t.Errorf("the error text was not found:\n%s", found)
	}
	table := filepath.Join(t.TempDir(), "table.json")
	os.WriteFile(table, []byte(`{"het bestand ontbreekt: %w": "the file is missing: %w", "het bestand ontbreekt niet": "the file is not missing"}`), 0o644)
	m, err := readTranslations(table)
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	cacheHome = func() (string, error) { return home, nil }
	defer func() { cacheHome = os.UserCacheDir }()
	if err := applyTexts(dir, Config{}, m, false, ""); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(filepath.Join(dir, "x.go"))
	for _, want := range []string{`fmt.Errorf("the file is missing: %w", nil)`, "`the file is not missing`", "`json:\"het bestand ontbreekt\"`",
		`s == "het bestand ontbreekt niet"`} {
		if !strings.Contains(string(got), want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if err := undoLast(dir); err != nil {
		t.Fatal(err)
	}
	back, _ := os.ReadFile(filepath.Join(dir, "x.go"))
	if string(back) != src {
		t.Error("undo did not restore the file")
	}
}

func TestApplyProducedFollowsOwnTextOnly(t *testing.T) {
	dir := t.TempDir()
	src := "package x\n\nimport \"strings\"\n\nvar msg = \"de taak is mislukt\"\n\n" +
		"func own(s string) bool { return s == \"de taak is mislukt\" }\n\n" +
		"func outside(s string) bool { return strings.Contains(s, \"bedreiging gevonden\") }\n"
	if err := os.WriteFile(filepath.Join(dir, "x.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	m := map[string]string{"de taak is mislukt": "the task failed", "bedreiging gevonden": "threat found"}
	home := t.TempDir()
	cacheHome = func() (string, error) { return home, nil }
	defer func() { cacheHome = os.UserCacheDir }()
	if err := applyTexts(dir, Config{}, m, false, "produced"); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(filepath.Join(dir, "x.go"))
	if !strings.Contains(string(got), `s == "the task failed"`) {
		t.Errorf("a comparison with our own message did not follow it:\n%s", got)
	}
	// Counter-check: nothing in the code makes "bedreiging gevonden", so it is input from outside.
	if !strings.Contains(string(got), `"bedreiging gevonden"`) {
		t.Errorf("a comparison with outside input was translated:\n%s", got)
	}
}
