// rename_test.go tests the type-checked rename on a small module, including the cases it must leave alone.

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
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

// wireSource holds one case per struct: what a template, reflection, a label, an encoder or a helper does to a field.
const wireSource = `package wire

import (
	"encoding/gob"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"text/template"
)

type Pagina struct {
	Titel string ` + "`json:\"titel\"`" + `
	Kop   string ` + "`json:\"kop\"`" + `
}

var pagina = template.Must(template.New("p").Parse("<h1>{{ $.Titel }}</h1>"))

type Artikel struct {
	Prijs   int ` + "`json:\"prijs\"`" + `
	Gewicht int ` + "`json:\"gewicht\"`" + `
}

func Lees(a Artikel) int64 { return reflect.ValueOf(a).FieldByName("Prijs").Int() }

type Klant struct {
	Naam string ` + "`json:\"naam\"`" + `
}

var label = "Naam"

type Bestelling struct {
	Nummer int ` + "`json:\"nummer\"`" + `
}

var soortnaam = "Bestelling"

type Bericht struct {
	Inhoud    string
	Afzender  string ` + "`json:\",omitempty\"`" + `
	Ontvanger string ` + "`json:\"ontvanger,omitempty\"`" + `
	Onderwerp string ` + "`db:\"onderwerp\"`" + `
}

func Verpak(b Bericht) ([]byte, error) { return json.Marshal(b) }

type Antwoord struct {
	Uitslag string
}

func schrijf(w io.Writer, v any) error { return json.NewEncoder(w).Encode(v) }

func Stuur(w io.Writer) error { return schrijf(w, &Antwoord{Uitslag: "goed"}) }

type Teller struct {
	Waarde int
}

func Tel(t *Teller) { t.Waarde++; fmt.Println(t) }

type Archief struct {
	Datum string ` + "`json:\"datum\"`" + `
}

func Bewaar(w io.Writer, a Archief) error { return gob.NewEncoder(w).Encode(a) }

type Afspraak struct {
	Datum string ` + "`json:\"datum\"`" + `
}

type Profiel struct {
	Naam   string ` + "`json:\"naam\"`" + `
	Plaats string
}
`

// wireTestSource checks the encoded form; it passes before the rename, so passing after it shows the bytes stayed.
const wireTestSource = `package wire

import (
	"bytes"
	"testing"
)

func TestVorm(t *testing.T) {
	b, err := Verpak(Bericht{Inhoud: "a", Afzender: "b", Ontvanger: "c", Onderwerp: "d"})
	if err != nil || string(b) != ` + "`" + `{"Inhoud":"a","Afzender":"b","ontvanger":"c","Onderwerp":"d"}` + "`" + ` {
		t.Fatalf("%s %v", b, err)
	}
	var w bytes.Buffer
	if err := Stuur(&w); err != nil || w.String() != ` + "`" + `{"Uitslag":"goed"}` + "`" + `+"\n" {
		t.Fatalf("%q %v", w.String(), err)
	}
}
`

const wireWords = "pagina\tpage\ntitel\ttitle\nkop\theading\nartikel\tarticle\nprijs\tprice\ngewicht\tweight\nlees\tread\n" +
	"klant\tcustomer\nnaam\tname\nbestelling\torder\nnummer\tnumber\nbericht\tmessage\ninhoud\tcontent\nafzender\tsender\n" +
	"ontvanger\trecipient\nonderwerp\tsubject\nverpak\tpack\nantwoord\tanswer\nuitslag\tresult\nschrijf\twrite\nstuur\tsend\n" +
	"teller\tcounter\nwaarde\tvalue\ntel\tcount\narchief\tarchive\ndatum\tdate\nbewaar\tstore\nafspraak\tappointment\n" +
	"profiel\tprofile\nplaats\tcity\n"

var spaces = regexp.MustCompile(`(\S)[ \t]+`)

// runWire renames a fresh copy of the wire module with the given options and returns the source (runs of blanks
// made single, so gofmt alignment does not matter), the plan and the folder.
func runWire(t *testing.T, extra map[string]string) (string, string, string) {
	t.Helper()
	files := map[string]string{"go.mod": "module wire\n\ngo 1.22\n", "wire.go": wireSource, "wire_test.go": wireTestSource}
	src, plan, _, dir := runModule(t, files, wireWords, extra, "wire.go")
	return src, plan, dir
}

func writeModule(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// runModule renames a fresh copy of a module and returns the source of one file (blanks made single), the plan,
// the list of fields renamed without a tag (plan.untagged.tsv, empty when absent) and the folder.
func runModule(t *testing.T, files map[string]string, wordList string, extra map[string]string, show string) (string, string, string, string) {
	t.Helper()
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go is not installed")
	}
	dir := writeModule(t, files)
	words := filepath.Join(t.TempDir(), "words.tsv")
	if err := os.WriteFile(words, []byte(wordList), 0o644); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	cacheHome = func() (string, error) { return home, nil }
	t.Cleanup(func() { cacheHome = os.UserCacheDir })
	plan := filepath.Join(t.TempDir(), "plan.tsv")
	lastPlanFile = plan
	opt := map[string]string{"-words": words, "-o": plan}
	for k, v := range extra {
		opt[k] = v
	}
	if err := renameCommand(dir, opt); err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(show)))
	if err != nil {
		t.Fatal(err)
	}
	p, _ := os.ReadFile(plan)
	u, _ := os.ReadFile(strings.TrimSuffix(plan, ".tsv") + ".untagged.tsv")
	return spaces.ReplaceAllString(string(src), "$1 "), string(p), string(u), dir
}

// lastPlanFile is the plan of the latest runModule, for the files written next to it.
var lastPlanFile string

func goIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOFLAGS=-mod=mod")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

func wantIn(t *testing.T, what, text string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(text, w) {
			t.Errorf("%s lacks %q:\n%s", what, w, text)
		}
	}
}

func wantNotIn(t *testing.T, what, text string, bad ...string) {
	t.Helper()
	for _, b := range bad {
		if strings.Contains(text, b) {
			t.Errorf("%s still has %q:\n%s", what, b, text)
		}
	}
}

// TestRenameTextGuardPrecise: a template action and FieldByName keep a field, a plain label does not, a type named
// in a literal stays kept, and -guard all brings back the old rule.
func TestRenameTextGuardPrecise(t *testing.T) {
	src, plan, dir := runWire(t, nil)
	wantIn(t, "source", src,
		"Titel string `json:\"titel\"`",                            // template {{ $.Titel }} keeps
		"Heading string `json:\"kop\"`",                            // counter-proof: its neighbour without a template mention is renamed
		"Prijs int `json:\"prijs\"`",                               // FieldByName("Prijs") keeps
		"Weight int `json:\"gewicht\"`",                            // counter-proof
		"type Customer struct {\n\tName string `json:\"naam\"`",    // the label "Naam" no longer keeps the field
		"type Bestelling struct",                                   // counter-proof: a type named in a literal stays kept
		"Archive struct {\n\tDatum string `json:\"datum\"`",        // gob keeps, even with a json tag
		"Appointment struct {\n\tDate string `json:\"datum\"`",     // counter-proof: the same field outside gob
		"Inhoud string\n", "Afzender string `json:\",omitempty\"`", // without -wiretag: untagged or unnamed stays
		"Recipient string `json:\"ontvanger,omitempty\"`",
	)
	wantIn(t, "plan", plan, "used as a field in a template", "looked up by reflection",
		"reaches encoding/gob", "exported field without a json tag")
	wantNotIn(t, "plan", plan, "renamed+tag")
	goIn(t, dir, "vet", ".")

	all, plan, _ := runWire(t, map[string]string{"-guard": "all"})
	wantIn(t, "source with -guard all", all, "type Customer struct {\n\tNaam string `json:\"naam\"`")
	wantIn(t, "plan with -guard all", plan, "the name also appears as text")
}

// TestRenameWireTag: with -wiretag yes an untagged field that reaches encoding/json, directly or through a helper
// with an any parameter, is renamed and keeps its old name in a json tag; the encoded bytes stay the same.
func TestRenameWireTag(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go is not installed")
	}
	src, plan, dir := runWire(t, map[string]string{"-wiretag": "yes"})
	wantIn(t, "source", src,
		"Content string `json:\"Inhoud\"`",                     // json.Marshal: tag added
		"Sender string `json:\"Afzender,omitempty\"`",          // omitempty-only tag completed
		"Recipient string `json:\"ontvanger,omitempty\"`",      // counter-proof: a named tag is not touched
		"Subject string `db:\"onderwerp\" json:\"Onderwerp\"`", // other keys stay, json is added
		"Result string `json:\"Uitslag\"`",                     // through the helper write(w, v any)
		"type Counter struct {\n\tValue int\n}",                // counter-proof: fmt.Println is no encoder
		"City string `json:\"Plaats\"`",                        // mixed struct: a sibling has a json name
		"Datum string `json:\"datum\"`",                        // gob still keeps
	)
	wantNotIn(t, "source", src, "json:\"Waarde\"")
	wantIn(t, "plan", plan, "\trenamed+tag\t")
	goIn(t, dir, "vet", ".")
	goIn(t, dir, "test", ".")
}

// TestWireModuleEncodesAsExpected is the counter-proof of the byte check above: the module's own test passes before
// any rename, so its expected bytes are the original encoding.
func TestWireModuleEncodesAsExpected(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go is not installed")
	}
	dir := t.TempDir()
	for name, body := range map[string]string{"go.mod": "module wire\n\ngo 1.22\n", "wire.go": wireSource, "wire_test.go": wireTestSource} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	goIn(t, dir, "test", ".")
}

func TestWithJSONName(t *testing.T) {
	for in, want := range map[string]string{
		``:                         `json:"Old"`,
		`json:",omitempty"`:        `json:"Old,omitempty"`,
		`json:""`:                  `json:"Old"`,
		`db:"x"`:                   `db:"x" json:"Old"`,
		`xjson:"a" json:",string"`: `xjson:"a" json:"Old,string"`,
	} {
		if got, ok := withJSONName(in, "Old"); !ok || got != want {
			t.Errorf("withJSONName(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
	if _, ok := withJSONName(`json:"name"`, "Old"); ok {
		t.Error("an existing json name must never be changed")
	}
}

func TestTemplateNames(t *testing.T) {
	got := strings.Join(templateNames(`Name: {{.Name}} {{ $.Owner.City }} {{ len .items }} e.g. Other`), ",")
	if got != "Name,Owner,City" {
		t.Errorf("templateNames = %q", got)
	}
	if n := templateNames("Name and .Name outside braces"); len(n) != 0 {
		t.Errorf("text outside an action counted: %v", n)
	}
}

// flowSource pairs each path to encoding/json with the same path ending in fmt, which encodes nothing.
const flowSource = `package flow

import (
	"encoding/json"
	"fmt"
	"io"

	"flow/out"
)

func stap2(v any) ([]byte, error) { return json.Marshal(v) }

func stap1(v any) ([]byte, error) {
	x := v
	return stap2(x)
}

type Keten struct {
	Schakel string
}

func Ketting() ([]byte, error) { return stap1(Keten{Schakel: "a"}) }

func logStap2(v any) { fmt.Println(v) }

func logStap1(v any) { logStap2(v) }

type Spoor struct {
	Punt int
}

func Volg() { logStap1(Spoor{Punt: 1}) }

type Pakket struct {
	Gewicht int
}

func Verstuur(w io.Writer) error { return out.Schrijf(w, &Pakket{Gewicht: 1}) }

type Doos struct {
	Breedte int
}

func Toon() { out.Druk(Doos{Breedte: 2}) }

type Regel struct {
	Tekst string
}

func Kaart() ([]byte, error) { return json.Marshal(map[string]any{"regel": Regel{Tekst: "x"}}) }

type Notitie struct {
	Zin string
}

func LogKaart() { fmt.Println(map[string]any{"n": Notitie{Zin: "y"}}) }

type omslag struct {
	Data any ` + "`json:\"data\"`" + `
}

type Inhoud struct {
	Waarde int
}

func Envelop() ([]byte, error) { return json.Marshal(omslag{Data: Inhoud{Waarde: 2}}) }

type hoes struct {
	Data any
}

type Kern struct {
	Getal int
}

func LogHoes() { fmt.Println(hoes{Data: Kern{Getal: 1}}) }

type Schrijver interface{ Leg(v any) error }

type jsonSchrijver struct{ w io.Writer }

func (j jsonSchrijver) Leg(v any) error { return json.NewEncoder(j.w).Encode(v) }

type Melding struct {
	Niveau int
}

func Meld(s Schrijver) error { return s.Leg(Melding{Niveau: 3}) }

type Noteerder interface{ Noteer(v any) }

type fmtNoteerder struct{}

func (fmtNoteerder) Noteer(v any) { fmt.Println(v) }

type Krabbel struct {
	Lijn int
}

func Krabbel1(n Noteerder) { n.Noteer(Krabbel{Lijn: 4}) }
`

const flowOutSource = `package out

import (
	"encoding/json"
	"fmt"
	"io"
)

func Schrijf(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	return enc.Encode(v)
}

func Druk(v any) { fmt.Println(v) }
`

const flowTestSource = `package flow

import (
	"bytes"
	"testing"
)

func TestVorm(t *testing.T) {
	check := func(b []byte, err error, want string) {
		t.Helper()
		if err != nil || string(b) != want {
			t.Fatalf("%s %v, want %s", b, err, want)
		}
	}
	b, err := Ketting()
	check(b, err, ` + "`" + `{"Schakel":"a"}` + "`" + `)
	b, err = Kaart()
	check(b, err, ` + "`" + `{"regel":{"Tekst":"x"}}` + "`" + `)
	b, err = Envelop()
	check(b, err, ` + "`" + `{"data":{"Waarde":2}}` + "`" + `)
	var w bytes.Buffer
	err = Verstuur(&w)
	check(w.Bytes(), err, ` + "`" + `{"Gewicht":1}` + "`" + `+"\n")
	w.Reset()
	err = Meld(jsonSchrijver{&w})
	check(w.Bytes(), err, ` + "`" + `{"Niveau":3}` + "`" + `+"\n")
}
`

const flowWords = "keten\tchain\nschakel\tlink\nspoor\ttrack\npunt\tpoint\npakket\tparcel\ngewicht\tweight\ndoos\tbox\n" +
	"breedte\twidth\nregel\trule\ntekst\ttext\nnotitie\tnote\nzin\tsentence\ninhoud\tcontent\nwaarde\tvalue\nkern\tcore\n" +
	"getal\tnumber\nmelding\tnotice\nniveau\tlevel\nkrabbel\tscribble\nlijn\tline\n"

func flowFiles() map[string]string {
	return map[string]string{"go.mod": "module flow\n\ngo 1.22\n", "flow.go": flowSource, "flow_test.go": flowTestSource,
		"out/out.go": flowOutSource}
}

// TestRenameWireFlow: a struct reaches encoding/json through a two-level helper chain with a local variable, a
// helper in another package that encodes through a variable, a map[string]any wrapper, an envelope with Data any and
// an interface method. Each gets its tag; the same shape ending in fmt.Println is renamed without one and listed.
func TestRenameWireFlow(t *testing.T) {
	src, plan, untagged, dir := runModule(t, flowFiles(), flowWords, map[string]string{"-wiretag": "yes"}, "flow.go")
	wantIn(t, "source", src,
		"Link string `json:\"Schakel\"`",           // two-level chain
		"Weight int `json:\"Gewicht\"`",            // helper in another package
		"Text string `json:\"Tekst\"`",             // map[string]any wrapper
		"Value int `json:\"Waarde\"`",              // envelope with Data any
		"Level int `json:\"Niveau\"`",              // interface method
		"type Track struct {\n\tPoint int\n}",      // counter-proof: chain ending in fmt
		"type Box struct {\n\tWidth int\n}",        // counter-proof: other package, fmt
		"type Note struct {\n\tSentence string\n}", // counter-proof: map wrapper printed
		"type Core struct {\n\tNumber int\n}",      // counter-proof: envelope printed
		"type Scribble struct {\n\tLine int\n}",    // counter-proof: interface method that prints
	)
	wantIn(t, "plan", plan, "\trenamed+tag\t")
	wantIn(t, "untagged list", untagged, "position\tstruct\tfield\tnew\n",
		"\tSpoor\tPunt\tPoint\n", "\tDoos\tBreedte\tWidth\n", "\tNotitie\tZin\tSentence\n", "\tKern\tGetal\tNumber\n", "\tKrabbel\tLijn\tLine\n")
	wantNotIn(t, "untagged list", untagged, "Schakel", "Gewicht", "Tekst", "Waarde", "Niveau")
	if n := strings.Count(untagged, "\n"); n != 6 {
		t.Errorf("untagged list has %d lines, want a header and 5:\n%s", n, untagged)
	}
	goIn(t, dir, "vet", "./...")
	goIn(t, dir, "test", "./...")
}

// TestFlowModuleEncodesAsExpected is the counter-proof of the byte check: the module's own test passes unrenamed.
func TestFlowModuleEncodesAsExpected(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go is not installed")
	}
	goIn(t, writeModule(t, flowFiles()), "test", "./...")
}

// anonSource: a named payload with fields of anonymous struct type, one of them filled from a literal of the
// identical anonymous type, multi-name lines, and anonymous and named structs that never reach an encoder.
const anonSource = `package anon

import "encoding/json"

type Moment int

type bundel struct {
	Meld        struct{ Openstaand, Klokken int }
	Verzekering *struct {
		Klaar         bool
		Groen, Totaal int
		Gaten         []string
	} ` + "`json:\"verzekering,omitempty\"`" + `
	Begin, Einde Moment
}

func vul(b *bundel) {
	v := &struct {
		Klaar         bool
		Groen, Totaal int
		Gaten         []string
	}{Klaar: true}
	b.Verzekering = v
}

func Bundel() ([]byte, error) {
	var b bundel
	b.Meld.Openstaand = 1
	vul(&b)
	return json.Marshal(&b)
}

func Intern() int {
	t := struct{ Teller int }{Teller: 1}
	return t.Teller
}

type Stapel struct {
	Hoogte int
}

func Hoog(s Stapel) int { return s.Hoogte }

type rapport struct {
	Stand struct{ Gereed bool }
	Code  string ` + "`json:\"code\"`" + `
}

var _ = rapport{}
`

const anonTestSource = `package anon

import "testing"

func TestVorm(t *testing.T) {
	b, err := Bundel()
	want := ` + "`" + `{"Meld":{"Openstaand":1,"Klokken":0},"verzekering":{"Klaar":true,"Groen":0,"Totaal":0,"Gaten":null},"Begin":0,"Einde":0}` + "`" + `
	if err != nil || string(b) != want {
		t.Fatalf("%s %v, want %s", b, err, want)
	}
}
`

const anonWords = "meld\treport\nopenstaand\tpending\nklokken\tbells\nverzekering\tinsurance\nklaar\tready\ngroen\tgreen\n" +
	"totaal\ttotal\ngaten\tgaps\nbegin\tstart\neinde\tend\nteller\tcounter\nstapel\tstack\nhoogte\theight\n" +
	"stand\tstate\ngereed\tdone\n"

func anonFiles() map[string]string {
	return map[string]string{"go.mod": "module anon\n\ngo 1.22\n", "anon.go": anonSource, "anon_test.go": anonTestSource}
}

// TestRenameWireAnonymousNested: fields of anonymous struct types inside a payload reach json and get tags; the
// identical anonymous literal that is assigned to the field gets the same names and tags (the module still
// builds); a multi-name line is split into one tagged field per name, unless its type is a module type.
func TestRenameWireAnonymousNested(t *testing.T) {
	src, plan, untagged, dir := runModule(t, anonFiles(), anonWords, map[string]string{"-wiretag": "yes"}, "anon.go")
	wantIn(t, "source", src,
		"Report struct {\n\t\tPending int `json:\"Openstaand\"`\n\t\tBells int `json:\"Klokken\"`\n\t} `json:\"Meld\"`",
		"Insurance *struct {\n\t\tReady bool `json:\"Klaar\"`\n\t\tGreen int `json:\"Groen\"`\n\t\tTotal int `json:\"Totaal\"`\n\t\tGaps []string `json:\"Gaten\"`\n\t} `json:\"verzekering,omitempty\"`",
		"v := &struct {\n\t\tReady bool `json:\"Klaar\"`\n\t\tGreen int `json:\"Groen\"`\n\t\tTotal int `json:\"Totaal\"`\n\t\tGaps []string `json:\"Gaten\"`\n\t}{Ready: true}",
		"Begin, Einde Moment",                    // counter-proof: a module type is not copied, the line keeps its names
		"t := struct{ Counter int }{Counter: 1}", // counter-proof: an anonymous struct outside any payload, no tag
		"type Stack struct {\n\tHeight int\n}",
		// a struct with a json key is a payload by declaration, so its nested anonymous struct is one too
		"State struct {\n\t\tDone bool `json:\"Gereed\"`\n\t} `json:\"Stand\"`",
	)
	wantIn(t, "plan", plan, "its type cannot be copied")
	wantIn(t, "untagged list", untagged, "\t(anonymous)\tTeller\tCounter\n", "\tStapel\tHoogte\tHeight\n")
	wantNotIn(t, "untagged list", untagged, "Klaar", "Groen", "Totaal", "Gaten", "Openstaand", "Klokken", "Gereed")
	goIn(t, dir, "vet", ".")
	goIn(t, dir, "test", ".")
}

// TestRenameWireTagAnon: -wiretag anon tags every renamed exported field of an anonymous struct, also one that
// reaches no encoder; a named struct that reaches none still gets no tag.
func TestRenameWireTagAnon(t *testing.T) {
	src, _, untagged, dir := runModule(t, anonFiles(), anonWords, map[string]string{"-wiretag": "anon"}, "anon.go")
	wantIn(t, "source", src,
		"t := struct {\n\t\tCounter int `json:\"Teller\"`\n\t}{Counter: 1}",
		"type Stack struct {\n\tHeight int\n}", // counter-proof: named, no path, no tag
	)
	wantIn(t, "untagged list", untagged, "\tStapel\tHoogte\tHeight\n")
	wantNotIn(t, "untagged list", untagged, "Teller")
	goIn(t, dir, "vet", ".")
	goIn(t, dir, "test", ".")
}

// TestAnonModuleEncodesAsExpected is the counter-proof of the byte check: the module's own test passes unrenamed.
func TestAnonModuleEncodesAsExpected(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go is not installed")
	}
	goIn(t, writeModule(t, anonFiles()), "test", "./...")
}

// probeSource is read by its own test as text: the test looks for "g.controleer(" and "Probeer: func".
const probeSource = `package probe

import (
	"encoding/gob"
	"io"
)

type Gids struct {
	Teller int
}

func (g *Gids) controleer() bool { return g.Teller > 0 }

type Stap struct {
	Probeer func() bool
}

func Nieuw(g *Gids) Stap {
	return Stap{
		Probeer: func() bool { return g.controleer() },
	}
}

var melding = "gebruik Wacht( niet"

func Wacht() {}

type Taak struct {
	Klaar bool
}

func Bewaar(w io.Writer, t Taak) error { return gob.NewEncoder(w).Encode(t) }

type Werk struct{}

func (Werk) Klaar() bool { return true }

type Poging struct {
	Herhaal func()
}
`

const probeTestSource = `package probe

import (
	"os"
	"strings"
	"testing"
)

var (
	ambigu = "w.Klaar()"
	proza  = "Herhaal: opnieuw"
)

func TestBronLeest(t *testing.T) {
	data, err := os.ReadFile("probe.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(data)
	for _, want := range []string{"g.controleer(", "Probeer: func"} {
		if !strings.Contains(src, want) {
			t.Errorf("source lacks %q", want)
		}
	}
}
`

const probeWords = "gids\tguide\nteller\tcounter\ncontroleer\tcheck\nstap\tstep\nprobeer\ttry\nnieuw\tnew\nwacht\twait\n" +
	"taak\ttask\nklaar\tdone\nwerk\twork\nherhaal\trepeat\npoging\tattempt\nbewaar\tstore\nmelding\tnotice\n"

func probeFiles() map[string]string {
	return map[string]string{"go.mod": "module probe\n\ngo 1.22\n", "probe.go": probeSource, "probe_test.go": probeTestSource}
}

// TestRenameTestTextRewrite: with -testtext rewrite a declaration that only a test names as code is renamed and the
// test literal follows, so the source-reading test still passes. A non-test literal is not touched, a name whose
// declarations do not all get the same new name is kept, and a prose literal keeps its declaration.
func TestRenameTestTextRewrite(t *testing.T) {
	opts := map[string]string{"-testtext": "rewrite", "-wiretag": "yes"}
	src, plan, _, dir := runModule(t, probeFiles(), probeWords, opts, "probe.go")
	tst, err := os.ReadFile(filepath.Join(dir, "probe_test.go"))
	if err != nil {
		t.Fatal(err)
	}
	wantIn(t, "source", src, "func (g *Guide) check() bool", "Try: func() bool { return g.check() }",
		`var notice = "gebruik Wacht( niet"`, // counter-proof: a non-test literal stays as it is
		"func Wait() {}",
		"func (Work) Klaar() bool", // counter-proof: Klaar of Taak stays (gob), so the method's new name is not unique
		"Herhaal func()",           // counter-proof: the only test mention is prose
	)
	wantIn(t, "test", string(tst), `"g.check("`, `"Try: func"`, `"w.Klaar()"`, `"Herhaal: opnieuw"`)
	wantIn(t, "plan", plan, "\ttest-literal\t", "\tcontroleer\tcheck\ttest-literal\t", "\tProbeer\tTry\ttest-literal\t",
		"the new name is not unique", "reads as prose")
	goIn(t, dir, "vet", ".")
	goIn(t, dir, "test", ".")

	// Counter-proof without the option: the new "Name:" form is detected and keeps Probeer, as "name(" keeps controleer.
	_, plan, _, _ = runModule(t, probeFiles(), probeWords, map[string]string{"-wiretag": "yes"}, "probe.go")
	for _, name := range []string{"Probeer", "controleer"} {
		if !regexp.MustCompile(`\t` + name + `\t\w+\tkept\ta test names it as code`).MatchString(plan) {
			t.Errorf("without -testtext %s is not kept as named by a test:\n%s", name, plan)
		}
	}
	wantNotIn(t, "plan without -testtext", plan, "test-literal")
}

// TestProbeModuleReadsItself is the counter-proof of the source-reading test: it passes before any rename.
func TestProbeModuleReadsItself(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go is not installed")
	}
	goIn(t, writeModule(t, probeFiles()), "test", ".")
}

func TestCodeMentions(t *testing.T) {
	var got []string
	for _, m := range codeMentions("g.check( Probeer: func x := 1 a:=b Leeg:") {
		got = append(got, m.name)
	}
	if strings.Join(got, ",") != "check,Probeer,Leeg" {
		t.Errorf("codeMentions = %v", got)
	}
	if ms := codeMentions("Probeer: opnieuw"); len(ms) != 1 || !ms[0].prose {
		t.Errorf("prose not marked: %+v", ms)
	}
	for _, code := range []string{"Probeer: func() {", "Probeer: func", "Probeer: 3", "Probeer:"} {
		if ms := codeMentions(code); len(ms) == 0 || ms[0].name != "Probeer" || ms[0].prose {
			t.Errorf("%q: code marked as prose: %+v", code, ms)
		}
	}
	v, off, ok := valueOffsets(`"\tx.Naam("`)
	if !ok || v != "\tx.Naam(" || off[3] != 5 {
		t.Errorf("valueOffsets = %q %v %v", v, off, ok)
	}
}
