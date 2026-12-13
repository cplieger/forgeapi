package connect_test

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestConnectImportsNoExtension holds every non-test file of the module to
// the base's own packages: connect serves every forge alike, so it imports
// no forge's extension package.
func TestConnectImportsNoExtension(t *testing.T) {
	const base = "github.com/cplieger/forgeapi/v3/"
	checked := 0
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		checked++
		for _, imp := range f.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			for _, ext := range []string{"github", "gitlab", "gitea"} {
				if p == base+ext || strings.HasPrefix(p, base+ext+"/") {
					t.Errorf("%s imports %s, an extension package", path, p)
				}
			}
		}
		return nil
	})
	if err != nil || checked == 0 {
		t.Fatalf("walking the module = %v after %d file(s)", err, checked)
	}
}
