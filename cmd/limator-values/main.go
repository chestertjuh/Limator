// main.go is the command line of limator-values, which renames stored enum values across Go, TypeScript and JSON sources.

package main

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
)

func usage() {
	fmt.Fprintln(os.Stderr, `usage:
  limator-values <dir> -map values.tsv [-text glob;glob] [-exclude dir;dir] [-ambiguous word;word] [-window 6]
                 [-companions word;word] [-kinds kind;kind] [-context regexp|@file] [-n yes] [-o plan.tsv]

values.tsv holds "old<TAB>new" per line. A string literal that is exactly old becomes new, the last segment of a
dotted key ("sev.old") follows, and inside a literal 'old' (SQL), "old" (JSON, struct tags) and \"old\" follow too.
In TypeScript a property named old (x.old, { old: 1 }, type { old?: T }) is renamed as well.
Files matched by -text (translation tables) and every .json file only get their dotted keys renamed, so a
translated word that happens to equal a value stays as it is. A word listed in -ambiguous also means something
else (Dutch "laag" is both low and layer): it changes only where another value of the map stands within -window
lines (or a word from -companions, for values a previous run already changed) or -context matches the code
before it on its line (the field it is assigned to or compared with), a dotted
key changes everywhere once one of its uses qualifies, and the rest is held for review.
-kinds keeps only edits of the listed kinds (value, key, inner, property), for a word that is also a field name.
-n yes writes the plan without changing a file.
Changed files can be taken back with: limator undo <dir>`)
	os.Exit(2)
}

func main() {
	if len(os.Args) < 2 || len(os.Args)%2 != 0 {
		usage()
	}
	opt := map[string]string{}
	for i := 2; i < len(os.Args); i += 2 {
		opt[os.Args[i]] = os.Args[i+1]
	}
	if err := run(os.Args[1], opt); err != nil {
		fmt.Fprintln(os.Stderr, "limator-values:", err)
		os.Exit(1)
	}
}

func run(dir string, opt map[string]string) error {
	if opt["-map"] == "" {
		usage()
	}
	root, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	m, err := loadMap(opt["-map"])
	if err != nil {
		return err
	}
	files, err := sourceFiles(root, splitList(opt["-exclude"]))
	if err != nil {
		return err
	}
	results := rewriteAll(root, files, m, splitList(opt["-text"]))
	keepKinds(results, splitList(opt["-kinds"]))
	window, err := strconv.Atoi(orDefault(opt["-window"], "6"))
	if err != nil || window < 0 {
		return fmt.Errorf("-window %q is not a number of lines", opt["-window"])
	}
	var context *regexp.Regexp
	if pattern, err := fromFileOrText(opt["-context"]); err != nil {
		return err
	} else if pattern != "" {
		if context, err = regexp.Compile(pattern); err != nil {
			return fmt.Errorf("-context: %w", err)
		}
	}
	settle(results, m, splitList(opt["-ambiguous"]), splitList(opt["-companions"]), window, context)
	var undo *undoSet
	if opt["-n"] != "yes" {
		if undo, err = newUndo(root); err != nil {
			return err
		}
	}
	var plan []change
	for _, r := range results {
		if r.err != nil {
			return fmt.Errorf("%s: %w", r.rel, r.err)
		}
		if len(r.edits) == 0 {
			continue
		}
		after, changes := applyEdits(r.src, r.edits)
		if strings.HasSuffix(r.rel, ".go") && string(after) != string(r.src) {
			deduped, n, err := dedupeGo(after, newValues(m))
			if err != nil {
				return fmt.Errorf("%s after the rename: %w", r.rel, err)
			}
			if n > 0 {
				after = deduped
				changes = append(changes, change{Kind: "dedupe", Before: fmt.Sprintf("%d repeated value(s)", n)})
			}
		}
		for i := range changes {
			changes[i].File = r.rel
		}
		plan = append(plan, changes...)
		if undo != nil && string(after) != string(r.src) {
			if err := undo.replace(r.rel, filepath.Join(root, filepath.FromSlash(r.rel)), r.src, after); err != nil {
				return err
			}
		}
	}
	if undo != nil {
		if err := undo.save(); err != nil {
			return err
		}
	}
	return writePlan(opt["-o"], plan, len(files))
}

// fromFileOrText reads "@file" so a pattern with quotes needs no shell quoting.
func fromFileOrText(s string) (string, error) {
	if !strings.HasPrefix(s, "@") {
		return s, nil
	}
	data, err := os.ReadFile(s[1:])
	return strings.TrimSpace(string(data)), err
}

func newValues(m map[string]string) map[string]bool {
	out := map[string]bool{}
	for _, v := range m {
		out[v] = true
	}
	return out
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ";") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, filepath.ToSlash(p))
		}
	}
	return out
}

func loadMap(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	m := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		old, next, ok := strings.Cut(line, "\t")
		if !ok || !isWord(old) || !isWord(next) {
			return nil, fmt.Errorf("%s: %q is not \"old<TAB>new\" with two plain words", path, line)
		}
		m[old] = next
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if len(m) == 0 {
		return nil, errors.New("the map is empty")
	}
	return m, nil
}

// isWord keeps the map to plain identifiers, so a value can never reach into quoting or escapes.
func isWord(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !(r == '_' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}

var sourceExt = map[string]bool{".go": true, ".ts": true, ".tsx": true, ".mts": true, ".js": true, ".mjs": true, ".jsx": true, ".json": true}

func sourceFiles(root string, exclude []string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			name := d.Name()
			if rel != "." && (strings.HasPrefix(name, ".") || name == "node_modules" || name == "vendor" || matchAny(rel, exclude)) {
				return filepath.SkipDir
			}
			return nil
		}
		if sourceExt[filepath.Ext(path)] && !matchAny(rel, exclude) && !strings.HasSuffix(rel, ".min.js") {
			files = append(files, rel)
		}
		return nil
	})
	sort.Strings(files)
	return files, err
}

func matchAny(rel string, globs []string) bool {
	for _, g := range globs {
		if rel == g || strings.HasPrefix(rel, strings.TrimSuffix(g, "/")+"/") {
			return true
		}
		if ok, _ := filepath.Match(g, rel); ok {
			return true
		}
		if ok, _ := filepath.Match(g, filepath.Base(rel)); ok && !strings.Contains(g, "/") {
			return true
		}
	}
	return false
}

type fileResult struct {
	rel   string
	src   []byte
	edits []edit
	err   error
}

func rewriteAll(root string, files []string, m map[string]string, text []string) []fileResult {
	out := make([]fileResult, len(files))
	jobs := make(chan int)
	var wg sync.WaitGroup
	for w := 0; w < workers(); w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				out[i] = rewriteFile(root, files[i], m, text)
			}
		}()
	}
	for i := range files {
		jobs <- i
	}
	close(jobs)
	wg.Wait()
	return out
}

func rewriteFile(root, rel string, m map[string]string, text []string) fileResult {
	r := fileResult{rel: rel}
	src, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		r.err = err
		return r
	}
	mode := modeCode
	if strings.HasSuffix(rel, ".json") || matchAny(rel, text) {
		mode = modeKeys
	}
	r.src = src
	if strings.HasSuffix(rel, ".go") {
		r.edits, r.err = rewriteGo(src, m, mode)
	} else {
		r.edits = rewriteScript(src, m, mode)
	}
	return r
}
