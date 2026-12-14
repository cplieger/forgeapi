package forgeapi_test

import (
	"go/constant"
	"go/types"
	"slices"
	"strings"
	"testing"
)

// namedUnknowns are the enumerations, by package path and type name, whose
// unknown member carries its domain's word for not knowing: no version read
// yet, no known instance, no account known yet, a request that may have left,
// no mark recorded on a stored credential; and an output-only reason whose
// zero is its "not ended" answer, never a decoded field.
var namedUnknowns = map[string]string{
	modulePath + ".VersionState":    "VersionUnread",
	modulePath + ".Instance":        "InstanceOther",
	modulePath + ".QuotaKind":       "QuotaPending",
	modulePath + ".Dispatch":        "DispatchPossible",
	modulePath + "/creds.Usability": "UsabilityUnmarked",
	modulePath + "/creds.EndReason": "EndNone",
}

// zeroRequests are the enumerations whose zero member is the request a
// caller makes most, so an unset field asks for it: a merge as the
// repository is configured.
var zeroRequests = map[string]string{
	modulePath + ".MergeIntent": "IntentDefault",
}

// TestEnumZeroIsUnknown type-checks every non-internal package and holds that
// each exported integer enumeration (a named integer type with constants of
// its own) declares its unknown member first, at zero and alone there, so a
// field the decoder never set reads as unknown, never as a fact.
func TestEnumZeroIsUnknown(t *testing.T) {
	imp := moduleImporter(t)
	seen := 0
	for _, path := range run(t, "go", "list", "./...") {
		if strings.Contains(path+"/", "/internal/") {
			continue
		}
		pkg, err := imp.Import(path)
		if err != nil {
			t.Fatalf("Setup: importing %s: %v", path, err)
		}
		for typ, members := range enumerations(pkg) {
			seen++
			name := path + "." + typ.Obj().Name()
			first := members[0]
			isUnknown := strings.HasSuffix(first.Name(), "Unknown")
			if named, ok := namedUnknowns[name]; ok {
				isUnknown = first.Name() == named
			}
			if named, ok := zeroRequests[name]; ok {
				isUnknown = first.Name() == named
			}
			if v, ok := constant.Int64Val(first.Val()); !ok || v != 0 || !isUnknown {
				t.Errorf("%s declares %s = %s first, want its unknown member at zero first", name, first.Name(), first.Val())
			}
			for _, m := range members[1:] {
				if v, ok := constant.Int64Val(m.Val()); ok && v == 0 {
					t.Errorf("%s.%s is zero beside %s: the zero value is the unknown member alone", name, m.Name(), first.Name())
				}
			}
		}
	}
	if seen == 0 {
		t.Fatal("found no enumeration, so the walk reads nothing")
	}
}

// enumerations is each exported named integer type of pkg with the exported
// constants of that type pkg declares, in source order.
func enumerations(pkg *types.Package) map[*types.Named][]*types.Const {
	out := map[*types.Named][]*types.Const{}
	for _, name := range pkg.Scope().Names() {
		c, ok := pkg.Scope().Lookup(name).(*types.Const)
		if !ok || !c.Exported() {
			continue
		}
		typ, ok := c.Type().(*types.Named)
		if !ok || typ.Obj().Pkg() != pkg || !typ.Obj().Exported() {
			continue
		}
		if b, ok := typ.Underlying().(*types.Basic); !ok || b.Info()&types.IsInteger == 0 {
			continue
		}
		out[typ] = append(out[typ], c)
	}
	for _, members := range out {
		slices.SortFunc(members, func(a, b *types.Const) int { return int(a.Pos() - b.Pos()) })
	}
	return out
}
