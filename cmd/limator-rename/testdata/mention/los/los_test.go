package los

import "testing"

// TestKolommen holds "klem" as a column alias in fake rows; kern.klem is not meant.
func TestKolommen(t *testing.T) {
	kolommen := []string{"id", "klem"}
	if len(kolommen) != Aantal() {
		t.Fatalf("kolommen = %v", kolommen)
	}
}
