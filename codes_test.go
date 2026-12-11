package forgeapi_test

import (
	"go/ast"
	"go/constant"
	"go/parser"
	"go/token"
	"go/types"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3"
)

// TestCodes_ListsTheBlock type-checks the root and reads each exported Code*
// constant's resolved value, so CodeTLSRefused = codes.TLSRefused reads as
// "tls_refused". Codes must equal those values in declaration order, and the
// root's set must equal every code internal/codes declares, both ways.
func TestCodes_ListsTheBlock(t *testing.T) {
	imp := moduleImporter(t)
	declared := rootCodes(t, imp)
	if len(declared) == 0 {
		t.Fatal("found no Code constants in the root package")
	}
	if got := forgeapi.Codes(); !slices.Equal(got, declared) {
		t.Errorf("Codes() = %v\nthe root declares %v", got, declared)
	}
	if c := forgeapi.Codes(); len(slices.Compact(slices.Sorted(slices.Values(c)))) != len(c) {
		t.Errorf("Codes() repeats a spelling: %v", c)
	}

	internal, err := imp.Import(modulePath + "/internal/codes")
	if err != nil {
		t.Fatalf("Setup: importing internal/codes: %v", err)
	}
	inCodes := map[string]bool{}
	scope := internal.Scope()
	for _, name := range scope.Names() {
		c, ok := scope.Lookup(name).(*types.Const)
		if ok && c.Val().Kind() == constant.String {
			inCodes[constant.StringVal(c.Val())] = true
		}
	}
	inRoot := map[string]bool{}
	for _, v := range declared {
		inRoot[v] = true
	}
	for _, v := range slices.Sorted(maps.Keys(inCodes)) {
		if !inRoot[v] {
			t.Errorf("internal/codes declares %q and the root has no Code constant for it", v)
		}
	}
	for _, v := range slices.Sorted(maps.Keys(inRoot)) {
		if !inCodes[v] {
			t.Errorf("the root declares %q and internal/codes does not", v)
		}
	}
}

// rootCodes answers the resolved value of every exported untyped Code*
// constant of the root package, in declaration order.
func rootCodes(t *testing.T, imp types.Importer) []string {
	t.Helper()
	names, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("Setup: listing the root's files: %v", err)
	}
	fset := token.NewFileSet()
	var files []*ast.File
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatalf("Setup: parsing %s: %v", name, err)
		}
		files = append(files, f)
	}
	info := &types.Info{Defs: map[*ast.Ident]types.Object{}}
	pkg, err := (&types.Config{Importer: imp}).Check(modulePath, fset, files, info)
	if err != nil {
		t.Fatalf("Setup: type-checking the root: %v", err)
	}
	var consts []*types.Const
	for _, obj := range info.Defs {
		c, ok := obj.(*types.Const)
		if !ok || c.Parent() != pkg.Scope() || !c.Exported() || !strings.HasPrefix(c.Name(), "Code") {
			continue
		}
		// A member of a named type, such as the Instance Codeberg, is no code.
		if _, named := c.Type().(*types.Named); !named {
			consts = append(consts, c)
		}
	}
	slices.SortFunc(consts, func(a, b *types.Const) int {
		pa, pb := fset.Position(a.Pos()), fset.Position(b.Pos())
		if pa.Filename != pb.Filename {
			return strings.Compare(pa.Filename, pb.Filename)
		}
		return pa.Offset - pb.Offset
	})
	values := make([]string, 0, len(consts))
	for _, c := range consts {
		if c.Val().Kind() != constant.String {
			t.Fatalf("%s is not a string constant", c.Name())
		}
		values = append(values, constant.StringVal(c.Val()))
	}
	return values
}

// The credential codes are listed with the spellings their godoc publishes, so
// a consumer source answering one keeps its code through the client.
func TestCodesListsTheCredentialCodes(t *testing.T) {
	listed := forgeapi.Codes()
	for code, want := range map[string]string{
		forgeapi.CodeStoreFailed:       "store_failed",
		forgeapi.CodeCredentialChanged: "credential_changed",
		forgeapi.CodeGrantUnsupported:  "grant_unsupported",
		forgeapi.CodeGrantConsumed:     "grant_consumed",
		forgeapi.CodeGrantDenied:       "grant_denied",
		forgeapi.CodeGrantExpired:      "grant_expired",
		forgeapi.CodeAppKeyInvalid:     "app_key_invalid",
		forgeapi.CodeAppGrantInvalid:   "app_grant_invalid",
	} {
		if code != want {
			t.Errorf("a credential code spells %q, want %q", code, want)
		}
		if !slices.Contains(listed, code) {
			t.Errorf("Codes() does not list %q", code)
		}
	}
}
