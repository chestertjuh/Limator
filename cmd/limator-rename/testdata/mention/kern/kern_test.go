package kern

import (
	"os"
	"strings"
	"testing"
)

func leesBron(t *testing.T, naam string) string {
	t.Helper()
	data, err := os.ReadFile(naam)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// TestBron reads the source of the package and looks for code by name.
func TestBron(t *testing.T) {
	src := leesBron(t, "kern.go")
	for _, want := range []string{"berekenTotaal(", "func Bereken"} {
		if !strings.Contains(src, want) {
			t.Errorf("source lacks %q", want)
		}
	}
}

// TestGegevens reads no source: its "Naam" literals are data and a sentence.
func TestGegevens(t *testing.T) {
	rows := map[string]string{"Naam": "x"}
	if rows["Naam"] == "" {
		t.Fatal("leeg")
	}
	k := Klant{Naam: "a"}
	if k.Naam != "a" {
		t.Errorf("Naam: verkeerd")
	}
	if Bereken() != 3 {
		t.Errorf("Bereken: verkeerd")
	}
	if Kop() == "" {
		t.Errorf("Plaats(%d) ontbreekt in de kop", 1)
	}
}
