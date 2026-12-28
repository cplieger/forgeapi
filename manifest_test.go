package forgeapi_test

import (
	"bytes"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3/internal/surface"
)

const manifestPath = "api/manifest.txt"

// manifestSubjects are the packages whose names the manifest holds: the root
// and the packages this tag ships beside it.
var manifestSubjects = []string{
	modulePath, modulePath + "/creds", modulePath + "/gitcred",
	modulePath + "/github/owners", modulePath + "/github/actions", modulePath + "/github/apps", modulePath + "/github/merge",
	modulePath + "/gitlab/merge", modulePath + "/github/security", modulePath + "/github/attestations", modulePath + "/gitlab/security",
}

// TestManifestNamesAUseForEveryName renders each exported name of the
// manifest's packages, and each of their unexported functions a test calls, with the
// first declaration using it, and fails on a name nothing uses: an exported
// name only its own declaration names, or a helper only a test keeps.
func TestManifestNamesAUseForEveryName(t *testing.T) {
	l := newModuleLoader(t)
	got, unused := surface.Manifest(l.fset, manifestSubjects, l.prodUnits(), l.units)
	for _, name := range unused {
		t.Errorf("the manifest names %s, and no operation or test of this tag uses it", name)
	}
	if os.Getenv("UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(manifestPath, got, 0o600); err != nil {
			t.Fatalf("Setup: writing %s: %v", manifestPath, err)
		}
		t.Fatalf("regenerated %s, %d bytes: review the diff and re-run without UPDATE_GOLDEN", manifestPath, len(got))
	}
	want, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatalf("Setup: reading %s (regenerate with UPDATE_GOLDEN=1 go test . -run TestManifestNamesAUseForEveryName): %v", manifestPath, err)
	}
	want = presentSections(want, modulePath)
	if !bytes.Equal(got, want) {
		line, g, w := firstDifference(string(got), string(want))
		t.Errorf("the manifest differs from %s at line %d:\n  got:  %s\n  want: %s\nregenerate with: UPDATE_GOLDEN=1 go test . -run TestManifestNamesAUseForEveryName", manifestPath, line, g, w)
	}
}

// presentSections drops each "## package" section of a golden whose package
// directory is absent, so the slice, which ships without its extensions, gates
// what it holds. module maps a section's import path to its directory; a
// section headed by a relative path (./dir) is read as one already.
func presentSections(golden []byte, module string) []byte {
	parts := bytes.Split(golden, []byte("\n## package "))
	out := [][]byte{parts[0]}
	for _, part := range parts[1:] {
		head, _, _ := bytes.Cut(part, []byte("\n"))
		_, path, _ := bytes.Cut(head, []byte(" ("))
		dir := strings.TrimSuffix(string(path), ")")
		if rest, ok := strings.CutPrefix(dir, module); ok {
			dir = "." + rest
		}
		if packagePresent(dir) {
			out = append(out, part)
		}
	}
	return bytes.Join(out, []byte("\n## package "))
}

// packagePresent reports whether a package directory, relative to the module
// root, is in this tree: the slice ships the base without its extensions, and
// a rule over an extension holds only where the extension is.
func packagePresent(dir string) bool {
	_, err := os.Stat(dir)
	return err == nil
}

// listedPackage is one module package as go list reports it.
type listedPackage struct {
	dir                  string
	files, tests, xtests []string
	deps                 []string
}

// moduleLoader type-checks the module's packages from source, each production
// variant once and each test variant with every module package depending on
// it re-checked against it, as go test builds them. Every file is parsed once
// on one FileSet.
type moduleLoader struct {
	t       *testing.T
	fset    *token.FileSet
	ext     types.Importer
	pkgs    map[string]*listedPackage
	parsed  map[string]*ast.File
	checked map[string]*types.Package
	prod    map[string]surface.Unit
	units   []surface.Unit
}

func newModuleLoader(t *testing.T) *moduleLoader {
	t.Helper()
	l := &moduleLoader{
		t: t, fset: token.NewFileSet(), pkgs: map[string]*listedPackage{},
		parsed: map[string]*ast.File{}, checked: map[string]*types.Package{}, prod: map[string]surface.Unit{},
	}
	exports := map[string]string{}
	for _, line := range run(t, "go", "list", "-export", "-deps", "-test", "-f", `{{.ImportPath}}{{"\t"}}{{.Export}}`, "./...") {
		path, export, _ := strings.Cut(line, "\t")
		if !strings.Contains(path, " ") && !ownPackage(path) {
			exports[path] = export
		}
	}
	l.ext = importer.ForCompiler(l.fset, "gc", func(path string) (io.ReadCloser, error) {
		return os.Open(exports[path])
	})
	var paths []string
	for _, line := range run(t, "go", "list", "-f", `{{.ImportPath}}{{"\t"}}{{.Dir}}{{"\t"}}{{join .GoFiles " "}}{{"\t"}}{{join .TestGoFiles " "}}{{"\t"}}{{join .XTestGoFiles " "}}{{"\t"}}{{join .Deps " "}}`, "./...") {
		f := append(strings.Split(line, "\t"), "", "", "", "", "")
		l.pkgs[f[0]] = &listedPackage{dir: f[1], files: strings.Fields(f[2]), tests: strings.Fields(f[3]), xtests: strings.Fields(f[4]), deps: strings.Fields(f[5])}
		paths = append(paths, f[0])
	}
	for _, path := range paths {
		p := l.pkgs[path]
		// A package of tests alone is in no build and the base ships without
		// it, so a use there would make the golden differ with it absent.
		if len(p.files) == 0 {
			continue
		}
		l.pkg(path, "")
		if len(p.tests) > 0 {
			l.pkg(path, path)
		}
		if len(p.xtests) > 0 {
			l.check(path+"_test", p.dir, p.xtests, path)
		}
	}
	return l
}

// pkg answers path's package as the test binary of mode sees it: mode's own
// test variant, a re-check of a package depending on mode, else the production
// variant ("" is production).
func (l *moduleLoader) pkg(path, mode string) *types.Package {
	p, own := l.pkgs[path]
	if !own {
		pkg, err := l.ext.Import(path)
		if err != nil {
			l.t.Fatalf("Setup: importing %s: %v", path, err)
		}
		return pkg
	}
	if mode != path && !slices.Contains(p.deps, mode) {
		mode = ""
	}
	key := mode + "|" + path
	if pkg, ok := l.checked[key]; ok {
		return pkg
	}
	files := p.files
	if mode == path {
		files = append(slices.Clip(files), p.tests...)
	}
	pkg := l.check(path, p.dir, files, mode)
	l.checked[key] = pkg
	return pkg
}

// check type-checks names in dir as path, importing module packages as mode's
// test binary does, and keeps the unit unless it is a re-check, whose uses are
// the production variant's.
func (l *moduleLoader) check(path, dir string, names []string, mode string) *types.Package {
	var files []*ast.File
	for _, name := range names {
		file := filepath.Join(dir, name)
		f, ok := l.parsed[file]
		if !ok {
			var err error
			if f, err = parser.ParseFile(l.fset, file, nil, parser.SkipObjectResolution); err != nil {
				l.t.Fatalf("Setup: parsing %s: %v", file, err)
			}
			l.parsed[file] = f
		}
		files = append(files, f)
	}
	info := &types.Info{Uses: map[*ast.Ident]types.Object{}, Defs: map[*ast.Ident]types.Object{}, Types: map[ast.Expr]types.TypeAndValue{}}
	conf := types.Config{Importer: importerFunc(func(dep string) (*types.Package, error) { return l.pkg(dep, mode), nil })}
	pkg, err := conf.Check(path, l.fset, files, info)
	if err != nil {
		l.t.Fatalf("Setup: type-checking %s for %q: %v", path, mode, err)
	}
	unit := surface.Unit{Pkg: pkg, Info: info, Files: files}
	switch {
	case mode == "":
		l.prod[path] = unit
		l.units = append(l.units, unit)
	case mode == path || strings.HasSuffix(path, "_test"):
		l.units = append(l.units, unit)
	}
	return pkg
}

func (l *moduleLoader) prodUnits() []surface.Unit {
	out := make([]surface.Unit, 0, len(l.prod))
	for _, path := range slices.Sorted(func(yield func(string) bool) {
		for path := range l.prod {
			if !yield(path) {
				return
			}
		}
	}) {
		out = append(out, l.prod[path])
	}
	return out
}

type importerFunc func(string) (*types.Package, error)

func (f importerFunc) Import(path string) (*types.Package, error) { return f(path) }
