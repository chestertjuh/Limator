// undo.go keeps the old content of every changed file in limator's own undo layout, so "limator undo" restores a run.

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
