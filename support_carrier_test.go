package forgeapi_test

import (
	"go/constant"
	"go/types"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3"
)

// TestEverySupportAnswerCarriesEvidence type-checks the module and holds the
// carrier: every support answer is exactly (Support, Evidence), the re-run
// scope (RerunScope, Evidence), Support an integer, no exported field or
// method of the three scopes a map, a Support or an Evidence of its own, and
// each scope's list exactly its own key type's constants. Every exported
// Offered and the seam's Conn.Support, wherever a package declares them, are
// held to the same pair.
func TestEverySupportAnswerCarriesEvidence(t *testing.T) {
	imp := moduleImporter(t)
	root, err := imp.Import(modulePath)
	if err != nil {
		t.Fatalf("Setup: importing the root: %v", err)
	}
	named := func(name string) *types.Named {
		obj := root.Scope().Lookup(name)
		if obj == nil {
			t.Fatalf("the root declares no %s", name)
		}
		return obj.Type().(*types.Named)
	}
	support, evidence, rerun := named("Support"), named("Evidence"), named("RerunScope")
	if b, ok := support.Underlying().(*types.Basic); !ok || b.Info()&types.IsInteger == 0 {
		t.Errorf("Support's underlying type = %v, want an integer, so == compiles", support.Underlying())
	}
	pair := func(first *types.Named) string { return "(" + first.String() + ", " + evidence.String() + ")" }

	carriers := map[string]map[string]*types.Named{
		"ConnectionCaps":  {"Field": support, "Support": support, "RerunScope": rerun},
		"GrantCaps":       {"Support": support, "Reaches": support, "Holds": support},
		"RepoAffordances": {"Support": support},
	}
	for scope, methods := range carriers {
		typ := named(scope)
		st := typ.Underlying().(*types.Struct)
		for f := range st.Fields() {
			if f.Exported() && carriesSupport(f.Type(), support, evidence) {
				t.Errorf("%s.%s is %v: a support answer is a method's two results, never a field", scope, f.Name(), f.Type())
			}
		}
		mset := types.NewMethodSet(typ)
		for sel := range mset.Methods() {
			m := sel.Obj().(*types.Func)
			if !m.Exported() {
				continue
			}
			results := m.Type().(*types.Signature).Results()
			want, isCarrier := methods[m.Name()]
			got := results.String()
			switch {
			case isCarrier && got != pair(want):
				t.Errorf("%s.%s returns %s, want %s", scope, m.Name(), got, pair(want))
			case !isCarrier && tupleCarries(results, support, evidence):
				t.Errorf("%s.%s returns %s: only a declared carrier answers Support or Evidence", scope, m.Name(), got)
			}
			delete(methods, m.Name())
		}
		for name := range methods {
			t.Errorf("%s declares no %s method", scope, name)
		}
	}

	for keyType, list := range map[string][]string{
		"ConnectionCap": stringsOf(forgeapi.ConnectionCapabilities()),
		"GrantCap":      stringsOf(forgeapi.GrantCapabilities()),
		"RepoCap":       stringsOf(forgeapi.RepoCapabilities()),
		"Field":         stringsOf(forgeapi.Fields()),
	} {
		if got, want := list, declaredKeys(root, named(keyType)); !slices.Equal(got, want) {
			t.Errorf("the %s list = %v, want the type's own constants in declaration order %v", keyType, got, want)
		}
	}

	for _, line := range run(t, "go", "list", "-f", `{{.ImportPath}}{{"\t"}}{{len .GoFiles}}`, "./...") {
		path, files, _ := strings.Cut(line, "\t")
		// A package of tests alone has no export data and no surface.
		if files == "0" {
			continue
		}
		pkg, err := imp.Import(path)
		if err != nil {
			t.Fatalf("Setup: importing %s: %v", path, err)
		}
		if f, ok := pkg.Scope().Lookup("Offered").(*types.Func); ok && f.Exported() {
			if got := f.Type().(*types.Signature).Results().String(); got != pair(support) {
				t.Errorf("%s.Offered returns %s, want %s", path, got, pair(support))
			}
		}
		if strings.HasSuffix(path, "/internal/seam") {
			conn, ok := pkg.Scope().Lookup("Conn").(*types.TypeName)
			if !ok {
				t.Errorf("%s declares no Conn", path)
				continue
			}
			m, _, _ := types.LookupFieldOrMethod(conn.Type(), true, pkg, "Support")
			fn, ok := m.(*types.Func)
			if !ok {
				t.Errorf("%s.Conn declares no Support method", path)
				continue
			}
			if got := fn.Type().(*types.Signature).Results().String(); got != pair(support) {
				t.Errorf("%s.Conn.Support returns %s, want %s", path, got, pair(support))
			}
		}
	}
}

// carriesSupport reports whether t is a map, a Support or an Evidence.
func carriesSupport(t types.Type, support, evidence *types.Named) bool {
	if _, ok := t.Underlying().(*types.Map); ok {
		return true
	}
	return types.Identical(t, support) || types.Identical(t, evidence)
}

func tupleCarries(results *types.Tuple, support, evidence *types.Named) bool {
	for v := range results.Variables() {
		if carriesSupport(v.Type(), support, evidence) {
			return true
		}
	}
	return false
}

// declaredKeys is every constant of keyType the root declares, in source
// order.
func declaredKeys(root *types.Package, keyType *types.Named) []string {
	var consts []*types.Const
	for _, name := range root.Scope().Names() {
		if c, ok := root.Scope().Lookup(name).(*types.Const); ok && types.Identical(c.Type(), keyType) {
			consts = append(consts, c)
		}
	}
	slices.SortFunc(consts, func(a, b *types.Const) int { return int(a.Pos() - b.Pos()) })
	out := make([]string, 0, len(consts))
	for _, c := range consts {
		out = append(out, constant.StringVal(c.Val()))
	}
	return out
}

func stringsOf[K ~string](keys []K) []string {
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, string(k))
	}
	return out
}
