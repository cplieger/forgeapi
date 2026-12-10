package forgeapi_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// builders is the one root function allowed to build each root type the
// transport's answers become, by type name.
var builders = map[string]string{
	"Error":  "errorOf",
	"Answer": "answerOf",
}

// TestOnlyErrorOfBuildsAnErrorFromTheTransport type-checks every package of
// this module and fails on each Error or Answer composite literal, and each
// write to one's field or whole value, outside the root's errorOf and answerOf,
// so every Error carries a transport Failure's quoted text and every Answer the
// transport's quoted pool.
func TestOnlyErrorOfBuildsAnErrorFromTheTransport(t *testing.T) {
	imp := moduleImporter(t)
	checked := 0
	for _, pkg := range run(t, "go", "list", "-f", `{{.ImportPath}}{{"\t"}}{{.Dir}}{{"\t"}}{{join .GoFiles " "}}`, "./...") {
		path, rest, _ := strings.Cut(pkg, "\t")
		dir, names, _ := strings.Cut(rest, "\t")
		var files []string
		for name := range strings.FieldsSeq(names) {
			files = append(files, filepath.Join(dir, name))
		}
		for _, finding := range outsideBuilders(t, imp, path, files) {
			t.Error(finding)
		}
		checked++
	}
	if checked < 8 {
		t.Fatalf("Setup: checked %d packages, want every package of the module", checked)
	}
}

// TestTheBuilderCheckRefusesEveryOtherBuilder holds the check above to its rule
// on a probe package: a literal, a field write, a nested field write and a whole
// value write of an Error or Answer are each refused, a function merely named
// errorOf outside the root included, and a read is admitted.
func TestTheBuilderCheckRefusesEveryOtherBuilder(t *testing.T) {
	const probe = `package probe

import "github.com/cplieger/forgeapi/v3"

func errorOf() *forgeapi.Error { return &forgeapi.Error{Code: forgeapi.CodeValidation} }

func answer() forgeapi.Answer { return forgeapi.Answer{Status: 200} }

func set(fe *forgeapi.Error, ans *forgeapi.Answer, other forgeapi.Error) string {
	fe.Message = "edited"
	ans.Limit.Pool = "core"
	*fe = other
	return fe.Message + ans.Limit.Pool
}
`
	file := filepath.Join(t.TempDir(), "probe.go")
	if err := os.WriteFile(file, []byte(probe), 0o600); err != nil {
		t.Fatalf("Setup: writing the probe: %v", err)
	}
	got := outsideBuilders(t, moduleImporter(t), "probe", []string{file})
	want := []string{
		"a forgeapi.Error literal is built outside errorOf",
		"a forgeapi.Answer literal is built outside answerOf",
		"fe.Message writes a forgeapi.Error outside errorOf",
		"ans.Limit.Pool writes a forgeapi.Answer outside answerOf",
		"*fe writes a forgeapi.Error outside errorOf",
	}
	for _, w := range want {
		if !slices.ContainsFunc(got, func(f string) bool { return strings.Contains(f, w) }) {
			t.Errorf("the check over the probe reported no finding containing %q; it reported %q", w, got)
		}
	}
	if len(got) != len(want) {
		t.Errorf("the check over the probe reported %d findings, want %d: %q", len(got), len(want), got)
	}
}

// outsideBuilders type-checks files as the package path and names each Error or
// Answer it builds or writes outside that type's [builders] function.
func outsideBuilders(t *testing.T, imp types.Importer, path string, names []string) []string {
	t.Helper()
	fset, files, info := typeChecked(t, imp, path, names)
	var findings []string
	for _, f := range files {
		for _, decl := range f.Decls {
			fd, _ := decl.(*ast.FuncDecl)
			within := func(name string) bool {
				return path == modulePath && fd != nil && fd.Recv == nil && fd.Name.Name == builders[name]
			}
			ast.Inspect(decl, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.CompositeLit:
					if name := rootTypeName(info.TypeOf(n)); builders[name] != "" && !within(name) {
						findings = append(findings, fset.Position(n.Pos()).String()+": a forgeapi."+name+" literal is built outside "+builders[name])
					}
				case *ast.AssignStmt:
					for _, lhs := range n.Lhs {
						if name := writtenType(info, lhs); name != "" && !within(name) {
							findings = append(findings, fset.Position(lhs.Pos()).String()+": "+types.ExprString(lhs)+" writes a forgeapi."+name+" outside "+builders[name])
						}
					}
				}
				return true
			})
		}
	}
	return findings
}

// writtenType is the [builders] type lhs writes through a field selector chain
// or a dereference, empty where it writes none.
func writtenType(info *types.Info, lhs ast.Expr) string {
	for {
		switch e := ast.Unparen(lhs).(type) {
		case *ast.StarExpr:
			if name := rootTypeName(info.TypeOf(e)); builders[name] != "" {
				return name
			}
			return ""
		case *ast.SelectorExpr:
			sel := info.Selections[e]
			if sel == nil || sel.Kind() != types.FieldVal {
				return ""
			}
			if name := rootTypeName(sel.Recv()); builders[name] != "" {
				return name
			}
			lhs = e.X
		default:
			return ""
		}
	}
}

// typeChecked parses and type-checks files as the package path.
func typeChecked(t *testing.T, imp types.Importer, path string, names []string) (*token.FileSet, []*ast.File, *types.Info) {
	t.Helper()
	fset := token.NewFileSet()
	var files []*ast.File
	for _, name := range names {
		f, err := parser.ParseFile(fset, name, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatalf("Setup: parsing %s: %v", name, err)
		}
		files = append(files, f)
	}
	info := &types.Info{
		Types:      map[ast.Expr]types.TypeAndValue{},
		Defs:       map[*ast.Ident]types.Object{},
		Uses:       map[*ast.Ident]types.Object{},
		Selections: map[*ast.SelectorExpr]*types.Selection{},
	}
	if _, err := (&types.Config{Importer: imp}).Check(path, fset, files, info); err != nil {
		t.Fatalf("Setup: type-checking %s: %v", path, err)
	}
	return fset, files, info
}
