// load.go loads the packages of every build and type-checks the module's own code from source.

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
)

func listPackages(root string, patterns []string, b renameBuild) ([]*listedPackage, error) {
	args := []string{"list", "-e", "-export", "-deps", "-test",
		"-json=ImportPath,Dir,Name,GoFiles,TestGoFiles,XTestGoFiles,Imports,TestImports,XTestImports,ImportMap,Export,ForTest,Module,DepOnly,Error"}
	if b.Tags != "" {
		args = append(args, "-tags", b.Tags)
	}
	args = append(args, patterns...)
	cmd := exec.Command("go", args...)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GOOS="+b.GOOS, "CGO_ENABLED=0", "GOFLAGS=-mod=mod")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go list (%s %s): %v: %s", b.GOOS, b.Tags, err, firstLines(stderr.String(), 5))
	}
	var pkgs []*listedPackage
	dec := json.NewDecoder(bytes.NewReader(out))
	for {
		p := &listedPackage{}
		if err := dec.Decode(p); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return nil, err
		}
		pkgs = append(pkgs, p)
	}
	return pkgs, nil
}

func firstLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[:n]
	}
	return strings.Join(lines, " | ")
}

// buildChecker type-checks the module's own packages from source and everything else from export data.
type buildChecker struct {
	fset     *token.FileSet
	scope    string
	build    renameBuild
	listed   map[string]*listedPackage
	export   map[string]string
	gc       types.ImporterFrom
	mu       sync.Mutex
	done     map[string]*checkedPackage
	inflight map[string]*sync.WaitGroup
}

type checkedPackage struct {
	pkg   *types.Package
	info  *types.Info
	files []*ast.File
	err   error
}

func newBuildChecker(pkgs []*listedPackage, b renameBuild, scope string) *buildChecker {
	c := &buildChecker{
		scope:    scope,
		fset:     token.NewFileSet(),
		build:    b,
		listed:   map[string]*listedPackage{},
		export:   map[string]string{},
		done:     map[string]*checkedPackage{},
		inflight: map[string]*sync.WaitGroup{},
	}
	for _, p := range pkgs {
		if p.ForTest == "" && !strings.Contains(p.ImportPath, " ") && !strings.HasSuffix(p.ImportPath, ".test") {
			c.listed[p.ImportPath] = p
		}
		if p.Export != "" {
			if _, ok := c.export[p.ImportPath]; !ok || p.ForTest == "" {
				c.export[p.ImportPath] = p.Export
			}
		}
	}
	lookup := func(path string) (io.ReadCloser, error) {
		f, ok := c.export[path]
		if !ok {
			return nil, fmt.Errorf("no export data for %s", path)
		}
		return os.Open(f)
	}
	c.gc = importer.ForCompiler(c.fset, "gc", lookup).(types.ImporterFrom)
	return c
}

// isMain says whether a package lives inside the scope, so it is checked from source and its names may change.
func (c *buildChecker) isMain(path string) bool {
	p, ok := c.listed[path]
	if !ok || p.Module == nil {
		return false
	}
	rel, err := filepath.Rel(c.scope, p.Dir)
	return err == nil && !strings.HasPrefix(rel, "..")
}

type checkerImporter struct {
	c      *buildChecker
	self   string
	selfAs *types.Package
	remap  map[string]string
}

func (im checkerImporter) Import(path string) (*types.Package, error) {
	return im.ImportFrom(path, "", 0)
}

func (im checkerImporter) ImportFrom(path, dir string, mode types.ImportMode) (*types.Package, error) {
	if to, ok := im.remap[path]; ok {
		path = to
	}
	if path == "unsafe" {
		return types.Unsafe, nil
	}
	if im.selfAs != nil && path == im.self {
		return im.selfAs, nil
	}
	if im.c.isMain(path) {
		cp := im.c.check(path)
		if cp.err != nil {
			return nil, cp.err
		}
		return cp.pkg, nil
	}
	im.c.mu.Lock()
	defer im.c.mu.Unlock()
	return im.c.gc.ImportFrom(path, dir, mode)
}

func (c *buildChecker) check(path string) *checkedPackage {
	c.mu.Lock()
	if cp, ok := c.done[path]; ok {
		c.mu.Unlock()
		return cp
	}
	if wg, ok := c.inflight[path]; ok {
		c.mu.Unlock()
		wg.Wait()
		c.mu.Lock()
		cp := c.done[path]
		c.mu.Unlock()
		return cp
	}
	wg := &sync.WaitGroup{}
	wg.Add(1)
	c.inflight[path] = wg
	c.mu.Unlock()

	p := c.listed[path]
	cp := c.checkFiles(path, p.Name, p.Dir, p.GoFiles, p.ImportMap, nil)

	c.mu.Lock()
	c.done[path] = cp
	delete(c.inflight, path)
	c.mu.Unlock()
	wg.Done()
	return cp
}

func (c *buildChecker) checkFiles(path, name, dir string, names []string, remap map[string]string, self *types.Package) *checkedPackage {
	cp := &checkedPackage{}
	for _, n := range names {
		f, err := parser.ParseFile(c.fset, filepath.Join(dir, n), nil, parser.SkipObjectResolution)
		if err != nil {
			cp.err = err
			return cp
		}
		cp.files = append(cp.files, f)
	}
	cp.info = &types.Info{
		Defs:       map[*ast.Ident]types.Object{},
		Uses:       map[*ast.Ident]types.Object{},
		Implicits:  map[ast.Node]types.Object{},
		Scopes:     map[ast.Node]*types.Scope{},
		Selections: map[*ast.SelectorExpr]*types.Selection{},
		// Types gives the type of any argument handed to an encoder (&T{}, a call, a conversion), not only of a name.
		Types: map[ast.Expr]types.TypeAndValue{},
	}
	var errs []string
	conf := types.Config{
		Importer: checkerImporter{c: c, self: strings.TrimSuffix(path, "_test"), selfAs: self, remap: remap},
		Error: func(err error) {
			if len(errs) < 3 {
				errs = append(errs, err.Error())
			}
		},
		GoVersion: "",
	}
	cp.pkg, _ = conf.Check(path, c.fset, cp.files, cp.info)
	if len(errs) > 0 {
		cp.err = fmt.Errorf("type errors in %s (%s %s): %s", path, c.build.GOOS, c.build.Tags, strings.Join(errs, "; "))
	}
	return cp
}

// checkTests checks the package together with its _test.go files, and the external test package against that.
func (c *buildChecker) checkTests(path string) []*checkedPackage {
	p := c.listed[path]
	var out []*checkedPackage
	var inner *types.Package
	if len(p.TestGoFiles) > 0 || len(p.XTestGoFiles) > 0 {
		files := append(append([]string{}, p.GoFiles...), p.TestGoFiles...)
		cp := c.checkFiles(path, p.Name, p.Dir, files, p.ImportMap, nil)
		if len(p.TestGoFiles) > 0 {
			out = append(out, cp)
		}
		inner = cp.pkg
		if cp.err != nil {
			return []*checkedPackage{cp}
		}
	}
	if len(p.XTestGoFiles) > 0 {
		out = append(out, c.checkFiles(path+"_test", p.Name+"_test", p.Dir, p.XTestGoFiles, p.ImportMap, inner))
	}
	return out
}
