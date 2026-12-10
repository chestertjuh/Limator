// kinds.go drops edits the run does not want: kinds such as properties when the word is also a field name, and
// texts listed to keep, such as a key where the word has another meaning.

package main

import "regexp"

// keepKinds removes every edit whose kind is not listed. An empty list keeps everything.
func keepKinds(results []fileResult, kinds []string) {
	if len(kinds) == 0 {
		return
	}
	want := map[string]bool{}
	for _, k := range kinds {
		want[k] = true
	}
	filterEdits(results, func(_ fileResult, e edit) bool { return want[e.kind] })
}

// dropKept removes every edit whose original text matches keep.
func dropKept(results []fileResult, keep *regexp.Regexp) {
	if keep == nil {
		return
	}
	filterEdits(results, func(r fileResult, e edit) bool { return !keep.Match(r.src[e.start:e.end]) })
}

func filterEdits(results []fileResult, ok func(fileResult, edit) bool) {
	for i := range results {
		kept := results[i].edits[:0]
		for _, e := range results[i].edits {
			if ok(results[i], e) {
				kept = append(kept, e)
			}
		}
		results[i].edits = kept
	}
}
