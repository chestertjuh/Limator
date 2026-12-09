// main.go is the command line of limator-rename, the only part besides the updater that starts another program (go list).

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

func usage() {
	fmt.Fprintln(os.Stderr, `usage:
  limator-rename <dir> -words words.tsv [-known words.txt] [-skip names.txt] [-exclude dir;dir]
                 [-builds goos[:tag+tag];...] [-guard all|precise|mention] [-rules rules.tsv]
                 [-wiretag yes|anon] [-testtext rewrite] [-fallback alt;prefix:w;suffix:w] [-rounds 3] [-n yes] [-o plan.tsv]

words.tsv holds "word<TAB>translation" per line; a key may be two or three words, and "=name" replaces a whole identifier.
A translation may list further choices, "word<TAB>first|second": when the first collides with a name already there,
the next round tries the next choice, then each -fallback prefix or suffix, for at most -rounds rounds.
-guard mention judges every mention of a name as text on its own: rewritten (a source-reading test in a package that
imports the declaration names it as code), ignored (data, struct tags, log and user text, a package that does not
import it) or keeping the declaration (reflection, templates, the exact wire name of a field, anything in doubt).
-rules changes what each rule does ("rule<TAB>rewrite|ignore|block", or logcalls/readers/readernames<TAB>regexp); the
judgement of every mention is written to <plan>.mentions.tsv.
-known lists words that must be translated: a name with such a word and no translation keeps its name.
-guard all keeps every exported name that appears as text anywhere; by default a field or method is kept only
when a template action or FieldByName/MethodByName names it.
-wiretag yes renames an exported field without a json name too, and writes json:"OldName" on it when its struct
reaches encoding/json, so the encoded form stays the same; fields renamed without a tag are listed in
<plan>.untagged.tsv for review. -wiretag anon also tags every renamed exported field of an anonymous struct.
-testtext rewrite renames a declaration that only tests name as code in a string literal (.Name, Name(, Name:)
and rewrites those test literals to the new name; the plan lists each rewrite as test-literal.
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
	if err := renameCommand(os.Args[1], opt); err != nil {
		fmt.Fprintln(os.Stderr, "limator-rename:", err)
		os.Exit(1)
	}
}

// The undo set below uses the same layout as limator's own, so "limator undo" restores a rename.

type undoFile struct {
	Rel   string `json:"rel"`
	After string `json:"after"`
}

type undoSet struct {
	Root  string     `json:"root"`
	Files []undoFile `json:"files"`
	dir   string
}

var cacheHome = os.UserCacheDir

func sumOf(data []byte) string {
	s := sha256.Sum256(data)
	return hex.EncodeToString(s[:])
}

func newUndo(root string) (*undoSet, error) {
	home, err := cacheHome()
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(home, "limator", "undo", sumOf([]byte(root))[:16], time.Now().UTC().Format("20060102T150405.000"))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return &undoSet{Root: root, dir: dir}, nil
}

func (u *undoSet) replace(rel, abs string, old, next []byte) error {
	keep := filepath.Join(u.dir, "files", filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(keep), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(keep, old, 0o600); err != nil {
		return err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return err
	}
	if err := writeAtomic(abs, next, info.Mode().Perm()); err != nil {
		return err
	}
	u.Files = append(u.Files, undoFile{rel, sumOf(next)})
	return nil
}

func (u *undoSet) save() error {
	data, err := json.MarshalIndent(u, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(u.dir, "undo.json"), data, 0o600)
}

func writeAtomic(path string, data []byte, perm fs.FileMode) error {
	tmp := path + ".limator-tmp"
	if err := os.WriteFile(tmp, data, perm); err != nil {
		return err
	}
	var err error
	for try := 0; try < 6; try++ {
		if err = os.Rename(tmp, path); err == nil {
			return nil
		}
		time.Sleep(time.Duration(try+1) * 50 * time.Millisecond)
	}
	if gone := os.Remove(tmp); gone != nil {
		return fmt.Errorf("%w; the temporary file %s is still there", err, tmp)
	}
	return os.WriteFile(path, data, perm)
}
