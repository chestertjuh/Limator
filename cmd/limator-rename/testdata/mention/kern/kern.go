package kern

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
)

type Klant struct {
	Naam   string `json:"naam"`
	Adres  string
	Status string `json:"status"`
	Kleur  string `json:"kleur"`
	Plaats string `json:"plaats"`
}

// Kop hands its names straight to an outside call: a header, data.
func Kop() string { return strings.Join([]string{"Naam", "Plaats"}, ";") }

// Labels has "Naam" as a map key: data, it neither keeps nor follows the field.
var Labels = map[string]string{"Naam": "naam van de klant"}

func Toon(k Klant) string { return fmt.Sprintf("Naam: %s", k.Naam) }

func Veld(k Klant) string { return reflect.ValueOf(k).FieldByName("Status").String() }

// Sleutel uses "Adres" as a key, which is exactly the wire name of the untagged field.
func Sleutel() map[string]int { return map[string]int{"Adres": 1} }

// KolomNaam returns a bare field name: it could reach reflection elsewhere, so it is doubt.
func KolomNaam() string { return "Kleur" }

func Bewaar(k Klant) ([]byte, error) { return json.Marshal(k) }

func klem(x int) int {
	if x > 10 {
		return 10
	}
	return x
}

func berekenTotaal(a, b int) int { return klem(a + b) }

func Bereken() int { return berekenTotaal(1, 2) }

type Product struct {
	Name string `json:"name"`
	Naam string `json:"naam"`
}

type Verf struct {
	Shade string `json:"s"`
	Tint  string `json:"t"`
}

func Meng(v Verf) string { return v.Shade + v.Tint }
