// kinds.go drops edits of kinds the run does not want, such as properties when the word is also a field name.

package main

// keepKinds removes every edit whose kind is not listed. An empty list keeps everything.
func keepKinds(results []fileResult, kinds []string) {
	if len(kinds) == 0 {
		return
	}
	want := map[string]bool{}
	for _, k := range kinds {
		want[k] = true
	}
	for i := range results {
		kept := results[i].edits[:0]
		for _, e := range results[i].edits {
			if want[e.kind] {
				kept = append(kept, e)
			}
		}
		results[i].edits = kept
	}
}
