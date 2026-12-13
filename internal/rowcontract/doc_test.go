// Package rowcontract holds the row each pair of extensions that do one job
// promises: github/security and gitlab/security a findings row, github/merge
// and gitlab/merge a merge row. It is tests only, so no build of the module
// compiles it, and it may import every package of both pairs.
package rowcontract

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// root is the module's directory, from this package's.
const root = "../.."

// named is one enumeration member's name and the row value it maps to.
type named struct{ name, row string }

// enum is one exported enumeration of a package and its mapper's table,
// keyed by the member's value.
type enum struct {
	members map[int]named
	column  string
	forge   string
	// dir is the package's directory under the module and typ the
	// enumeration's type name.
	dir string
	typ string
}

// table is m keyed by each member's integer value.
func table[M ~int](m map[M]named) map[int]named {
	out := make(map[int]named, len(m))
	for k, v := range m {
		out[int(k)] = v
	}
	return out
}

// declared is the constants of type typ the non-test Go files in dir
// declare, by value: every one is in an iota block, which the enumeration
// rule requires, so its value is its place in the block.
func declared(t *testing.T, dir, typ string) map[int]string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(root, dir))
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	out := map[int]string{}
	fset := token.NewFileSet()
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, filepath.Join(root, dir, name), nil, 0)
		if err != nil {
			t.Fatalf("Setup: %v", err)
		}
		for _, d := range file.Decls {
			g, ok := d.(*ast.GenDecl)
			if !ok || g.Tok != token.CONST {
				continue
			}
			current, iota := "", false
			for i, s := range g.Specs {
				v := s.(*ast.ValueSpec)
				if v.Type != nil {
					current = typeName(v.Type)
				}
				if len(v.Values) > 0 {
					id, isIdent := v.Values[0].(*ast.Ident)
					iota = isIdent && id.Name == "iota"
					if v.Type == nil {
						current = ""
					}
				}
				if current != typ {
					continue
				}
				if !iota {
					t.Fatalf("%s.%s declares %s outside an iota block", dir, typ, v.Names[0].Name)
				}
				out[i] = v.Names[0].Name
			}
		}
	}
	if len(out) == 0 {
		t.Fatalf("Setup: %s declares no member of %s", dir, typ)
	}
	return out
}

func typeName(e ast.Expr) string {
	if id, ok := e.(*ast.Ident); ok {
		return id.Name
	}
	return ""
}
