// rename_test.go tests the type-checked rename on a small module, including the cases it must leave alone.

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const renameSource = `package demo

import "strings"

type Klant struct {
	Naam     string ` + "`json:\"naam\"`" + `
	Leeftijd int
	geheim   string
}

func (k Klant) Groet() string { return "hallo " + k.Naam + k.geheim }

type Groeter interface{ Groet() string }

var tekst = strings.ToUpper("x")

var soort = 1

func Maak(naam string) Klant {
	lengte := len(naam)
	_ = lengte
	return Klant{Naam: naam}
}

func Gebruik() string {
	var g Groeter = Maak("a")
	return g.Groet() + tekst
}

func Schaduw() int {
	waarde := 1
	{
		getal := 2
		_ = getal
		return waarde
	}
}

func Botsing(naam string) string {
	name := "x"
	return naam + name
}
`

const renameWords = "klant\ttenant\nnaam\tname\nleeftijd\tage\ngeheim\tsecret\ngroet\tgreet\ngroeter\tgreeter\n" +
	"schaduw\tshadow\nwaarde\tvalue\ngetal\tvalue\nmaak\tmake\nlengte\tlength\ntekst\ttext\ngebruik\tuse\nbotsing\tcollision\nsoort\ttype\n"

func TestRenameModule(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go is not installed")
	}
	dir := t.TempDir()
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module demo\n\ngo 1.22\n")
	write("demo.go", renameSource)
	words := filepath.Join(t.TempDir(), "words.tsv")
	if err := os.WriteFile(words, []byte(renameWords), 0o644); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	cacheHome = func() (string, error) { return home, nil }
	defer func() { cacheHome = os.UserCacheDir }()
	plan := filepath.Join(t.TempDir(), "plan.tsv")
	if err := renameCommand(dir, map[string]string{"-words": words, "-o": plan}); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "demo.go"))
	if err != nil {
		t.Fatal(err)
	}
	src := string(got)
	for _, want := range []string{
		"type Tenant struct", "Name     string", "Leeftijd int", "secret   string",
		"func (k Tenant) Greet() string", "type Greeter interface{ Greet() string }",
		"var text = strings.ToUpper", "var soort = 1", "func Make(name string) Tenant",
		"length := len(name)", "func Use() string", "func Collision(naam string) string", `"hallo "`, "func Shadow() int",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("missing %q in:\n%s", want, src)
		}
	}
	cmd := exec.Command("go", "vet", ".")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("renamed module does not vet: %v\n%s\n%s", err, out, src)
	}
	p, _ := os.ReadFile(plan)
	for _, want := range []string{"exported field without a json tag", "reserved name", "the scope already has name", "would also become value"} {
		if !strings.Contains(string(p), want) {
			t.Errorf("plan does not explain %q:\n%s", want, p)
		}
	}
}
