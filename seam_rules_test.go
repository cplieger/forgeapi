package forgeapi_test

import (
	"go/ast"
	"go/constant"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/cplieger/forgeapi/v4"
	"github.com/cplieger/forgeapi/v4/internal/codes"
	"github.com/cplieger/forgeapi/v4/internal/spec"
)

const linkPath = modulePath + "/internal/link"

// forges are the directories an extension package lives under.
var forges = []string{"github", "gitlab", "gitea"}

// unit is one type-checked package: its import path, its path under the
// module and its files.
type unit struct {
	fset        *token.FileSet
	info        *types.Info
	path, rel   string
	files       []*ast.File
	imports     []string
	underForges bool
}

func typeCheck(t *testing.T, imp types.Importer, path string, names []string) *unit {
	t.Helper()
	u := &unit{fset: token.NewFileSet(), path: path, rel: strings.TrimPrefix(strings.TrimPrefix(path, modulePath), "/")}
	for _, name := range names {
		f, err := parser.ParseFile(u.fset, name, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatalf("Setup: parsing %s: %v", name, err)
		}
		u.files = append(u.files, f)
	}
	u.info = &types.Info{
		Types:      map[ast.Expr]types.TypeAndValue{},
		Defs:       map[*ast.Ident]types.Object{},
		Uses:       map[*ast.Ident]types.Object{},
		Selections: map[*ast.SelectorExpr]*types.Selection{},
	}
	if _, err := (&types.Config{Importer: imp}).Check(path, u.fset, u.files, u.info); err != nil {
		t.Fatalf("Setup: type-checking %s: %v", path, err)
	}
	first, _, _ := strings.Cut(u.rel, "/")
	u.underForges = slices.Contains(forges, first) && strings.Contains(u.rel, "/")
	return u
}

// loaded is [moduleUnits]' answer, read-only once built.
var loaded struct {
	units []*unit
	mu    sync.Mutex
}

// moduleUnits is every package of the module, type-checked from its
// production files once per test binary.
func moduleUnits(t *testing.T) []*unit {
	t.Helper()
	loaded.mu.Lock()
	defer loaded.mu.Unlock()
	if loaded.units != nil {
		return loaded.units
	}
	imp := moduleImporter(t)
	var out []*unit
	for _, line := range run(t, "go", "list", "-f", `{{.ImportPath}}{{"\t"}}{{.Dir}}{{"\t"}}{{join .GoFiles " "}}{{"\t"}}{{join .Imports " "}}`, "./...") {
		fields := append(strings.Split(line, "\t"), "", "")
		var names []string
		for name := range strings.FieldsSeq(fields[2]) {
			names = append(names, filepath.Join(fields[1], name))
		}
		u := typeCheck(t, imp, fields[0], names)
		u.imports = strings.Fields(fields[3])
		out = append(out, u)
	}
	loaded.units = out
	return out
}

// probeUnit type-checks sources, file name to text, as the package path.
func probeUnit(t *testing.T, path string, sources map[string]string) *unit {
	t.Helper()
	dir := t.TempDir()
	var names []string
	for name, text := range sources {
		file := filepath.Join(dir, name)
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatalf("Setup: writing %s: %v", name, err)
		}
		names = append(names, file)
	}
	slices.Sort(names)
	return typeCheck(t, moduleImporter(t), path, names)
}

func (u *unit) at(n ast.Node) string { return u.fset.Position(n.Pos()).String() }

// reachFindings is each import of the forge-directory package path from this
// module other than the root, internal/seam or its own forge's internal tree.
func reachFindings(path string, imports []string) []string {
	rel := strings.TrimPrefix(path, modulePath+"/")
	forge, _, _ := strings.Cut(rel, "/")
	var out []string
	for _, dep := range imports {
		if !ownPackage(dep) || dep == modulePath || dep == seamPath || strings.HasPrefix(dep, modulePath+"/"+forge+"/internal/") {
			continue
		}
		out = append(out, path+" imports "+dep+"; an extension reaches the base only through the root and internal/seam")
	}
	return out
}

func TestExtensionsReachTheBaseOnlyThroughTheSeam(t *testing.T) {
	checked := 0
	for _, pkg := range run(t, "go", "list", "-f", `{{.ImportPath}}{{"\t"}}{{join .Imports " "}}`, "./...") {
		path, imports, _ := strings.Cut(pkg, "\t")
		first, _, _ := strings.Cut(strings.TrimPrefix(path, modulePath+"/"), "/")
		if path == modulePath || !slices.Contains(forges, first) {
			continue
		}
		checked++
		for _, finding := range reachFindings(path, strings.Fields(imports)) {
			t.Error(finding)
		}
	}
	if checked == 0 {
		t.Fatal("Setup: go list named no package under a forge directory")
	}
	t.Run("the_rule_on_a_probe", func(t *testing.T) {
		got := reachFindings(modulePath+"/github/probe", []string{
			modulePath, seamPath, modulePath + "/github/internal/wire", "net/http",
			transportPath, linkPath, specPath, modulePath + "/gitlab/internal/wire", modulePath + "/github/apps",
		})
		if len(got) != 5 {
			t.Errorf("findings = %q, want transport, link, spec, another forge's internals and another extension", got)
		}
	})
}

// ownRequest reports an object an extension uses to build or send a request
// of its own.
func ownRequest(obj types.Object) bool {
	if obj == nil || obj.Pkg() == nil || obj.Parent() != obj.Pkg().Scope() {
		return false
	}
	name := obj.Name()
	switch obj.Pkg().Path() {
	case "net/http":
		return slices.Contains([]string{"Client", "Transport", "Get", "Post", "PostForm", "Head", "DefaultClient", "DefaultTransport"}, name) ||
			strings.HasPrefix(name, "NewRequest")
	case "net":
		return strings.HasPrefix(name, "Dial")
	case "crypto/tls":
		return strings.HasPrefix(name, "Dial") || name == "Config"
	}
	return false
}

func ownRequestFindings(u *unit) []string {
	var out []string
	for id, obj := range u.info.Uses {
		if ownRequest(obj) {
			out = append(out, u.at(id)+": "+u.path+" uses "+obj.Pkg().Path()+"."+obj.Name()+"; an extension sends only through internal/seam")
		}
	}
	slices.Sort(out)
	return out
}

func TestNoExtensionBuildsItsOwnRequest(t *testing.T) {
	for _, u := range moduleUnits(t) {
		if !u.underForges {
			continue
		}
		for _, finding := range ownRequestFindings(u) {
			t.Error(finding)
		}
	}
	t.Run("the_rule_on_a_probe", func(t *testing.T) {
		u := probeUnit(t, modulePath+"/github/probe", map[string]string{"probe.go": `package probe

import (
	"crypto/tls"
	"net"
	"net/http"
)

func probe() (any, error) {
	_ = http.StatusOK
	_ = http.Header{}
	_, _ = http.NewRequest(http.MethodGet, "/", nil)
	_ = &http.Client{}
	_ = http.DefaultClient
	_ = &tls.Config{}
	return net.Dial("tcp", "x")
}
`})
		if got := ownRequestFindings(u); len(got) != 5 {
			t.Errorf("findings = %q, want NewRequest, Client, DefaultClient, tls.Config and net.Dial", got)
		}
	})
}

// linkFindings is each assignment of link.ConnOf or link.ErrorOf in u, which
// only the root's init may make; on the root, each of the two its init does
// not set.
func linkFindings(u *unit, root bool) []string {
	var out []string
	set := map[string]bool{}
	for _, f := range u.files {
		for _, decl := range f.Decls {
			fd, isFunc := decl.(*ast.FuncDecl)
			inInit := isFunc && fd.Recv == nil && fd.Name.Name == "init"
			ast.Inspect(decl, func(n ast.Node) bool {
				as, ok := n.(*ast.AssignStmt)
				if !ok {
					return true
				}
				for _, lhs := range as.Lhs {
					sel, ok := ast.Unparen(lhs).(*ast.SelectorExpr)
					if !ok {
						continue
					}
					obj := u.info.Uses[sel.Sel]
					if obj == nil || obj.Pkg() == nil || obj.Pkg().Path() != linkPath {
						continue
					}
					if root && inInit {
						set[obj.Name()] = true
						continue
					}
					out = append(out, u.at(lhs)+": "+u.path+" assigns link."+obj.Name()+"; only the root's init sets the link")
				}
				return true
			})
		}
	}
	if root {
		for _, name := range []string{"ConnOf", "ErrorOf"} {
			if !set[name] {
				out = append(out, u.path+" sets link."+name+" in no init function")
			}
		}
	}
	return out
}

func TestOnlyTheRootSetsTheLink(t *testing.T) {
	for _, u := range moduleUnits(t) {
		for _, finding := range linkFindings(u, u.path == modulePath) {
			t.Error(finding)
		}
	}
	t.Run("the_rule_on_a_probe", func(t *testing.T) {
		u := probeUnit(t, modulePath+"/github/probe", map[string]string{"probe.go": `package probe

import "github.com/cplieger/forgeapi/v4/internal/link"

func init() { link.ErrorOf = nil }

func later() { link.ConnOf = nil }
`})
		if got := linkFindings(u, false); len(got) != 2 {
			t.Errorf("findings as an extension = %q, want both assignments", got)
		}
		if got := linkFindings(u, true); len(got) != 2 {
			t.Errorf("findings as the root = %q, want ConnOf's assignment outside init and ConnOf set at no init", got)
		}
	})
}

// seamCallee is the seam function or method call calls, nil for another.
func seamCallee(u *unit, call *ast.CallExpr) *types.Func {
	var id *ast.Ident
	switch fun := ast.Unparen(call.Fun).(type) {
	case *ast.Ident:
		id = fun
	case *ast.SelectorExpr:
		id = fun.Sel
	}
	if id == nil {
		return nil
	}
	fn, ok := u.info.Uses[id].(*types.Func)
	if !ok || fn.Pkg() == nil || fn.Pkg().Path() != seamPath {
		return nil
	}
	return fn
}

// seamMethod reports fn a method of the seam's type named recv.
func seamMethod(fn *types.Func, recv string) bool {
	sig, ok := fn.Type().(*types.Signature)
	return ok && sig.Recv() != nil && strings.TrimPrefix(types.TypeString(sig.Recv().Type(), nil), "*") == seamPath+"."+recv
}

func isOp(t types.Type) bool { return types.TypeString(t, nil) == seamPath+".Op" }

// calls is every call expression of u's files, with the file holding it.
func calls(u *unit, visit func(file string, call *ast.CallExpr)) {
	for _, f := range u.files {
		file := filepath.Base(u.fset.Position(f.Pos()).Filename)
		ast.Inspect(f, func(n ast.Node) bool {
			if call, ok := n.(*ast.CallExpr); ok {
				visit(file, call)
			}
			return true
		})
	}
}

// opVars is each package variable u's zz_ops.go gives seam.Lookup's answer,
// with the method name it looks up.
func opVars(u *unit) map[types.Object]string {
	out := map[types.Object]string{}
	for _, f := range u.files {
		if filepath.Base(u.fset.Position(f.Pos()).Filename) != "zz_ops.go" {
			continue
		}
		for _, decl := range f.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.VAR {
				continue
			}
			for _, s := range gd.Specs {
				vs := s.(*ast.ValueSpec)
				for i, value := range vs.Values {
					call, ok := value.(*ast.CallExpr)
					if !ok || i >= len(vs.Names) || len(call.Args) != 1 {
						continue
					}
					if fn := seamCallee(u, call); fn != nil && fn.Name() == "Lookup" {
						if tv := u.info.Types[call.Args[0]]; tv.Value != nil && tv.Value.Kind() == constant.String {
							out[u.info.Defs[vs.Names[i]]] = constant.StringVal(tv.Value)
						}
					}
				}
			}
		}
	}
	return out
}

// entryPackage is the Package of the extension entry named method, false
// where table holds none.
func entryPackage(table []spec.Entry, method string) (string, bool) {
	for i := range table {
		if table[i].Method == method && table[i].Package != "" {
			return table[i].Package, true
		}
	}
	return "", false
}

// opFindings is each seam.Lookup outside u's zz_ops.go or naming no entry of
// u's own, and each seam.Op argument that is not a variable u's zz_ops.go
// declares.
func opFindings(u *unit, table []spec.Entry) []string {
	vars := opVars(u)
	var out []string
	calls(u, func(file string, call *ast.CallExpr) {
		fn := seamCallee(u, call)
		if fn == nil {
			return
		}
		if fn.Name() == "Lookup" && fn.Type().(*types.Signature).Recv() == nil {
			tv := u.info.Types[call.Args[0]]
			if file != "zz_ops.go" || tv.Value == nil {
				out = append(out, u.at(call)+": seam.Lookup outside a generated zz_ops.go or with no constant name")
				return
			}
			if pkg, ok := entryPackage(table, constant.StringVal(tv.Value)); !ok || pkg != u.rel {
				out = append(out, u.at(call)+": seam.Lookup names "+tv.Value.String()+", which is no row of "+u.rel)
			}
			return
		}
		for _, arg := range call.Args {
			if !isOp(u.info.TypeOf(arg)) {
				continue
			}
			id, ok := ast.Unparen(arg).(*ast.Ident)
			if _, own := vars[u.info.Uses[id]]; !ok || !own {
				out = append(out, u.at(arg)+": "+types.ExprString(arg)+" is no op this package's zz_ops.go declares")
			}
		}
	})
	return out
}

// opsProbe is an extension package's two files breaking each rule of its
// ops once beside one use of each the rules admit.
var opsProbe = map[string]string{
	"zz_ops.go": `package probe

import "github.com/cplieger/forgeapi/v4/internal/seam"

var (
	opRead   = seam.Lookup("probe.Read")
	opUnused = seam.Lookup("probe.Unused")
	opOther  = seam.Lookup("other.Read")
)
`,
	"probe.go": `package probe

import (
	"context"

	"github.com/cplieger/forgeapi/v4"
	"github.com/cplieger/forgeapi/v4/internal/seam"
)

type record struct {
	Name   string ` + "`json:\"name\"`" + `
	Secret string ` + "`json:\"client_secret\"`" + `
	Nested struct{ Token string } ` + "`json:\"nested\"`" + `
}

var stray = seam.Lookup("probe.Read")

const notACode = "gone"

func Read(ctx context.Context, c *forgeapi.Client) error {
	x := seam.Of(c)
	var r record
	a, err := x.Read(ctx, opRead, seam.Call{}, &r)
	if err != nil {
		return err
	}
	if a.Status == 404 {
		return a.Refuse(forgeapi.CodeOwnerUnresolved, seam.Say("absent"))
	}
	if a.Status == 409 {
		return a.Refuse(notACode, seam.Say("taken"))
	}
	if a.Status == 410 {
		return a.Refuse(forgeapi.CodeValidation, seam.Say("gone"))
	}
	return other(ctx, x)
}

func other(ctx context.Context, x *seam.Conn) error {
	local := seam.Lookup("probe.Read")
	_, err := x.Read(ctx, local, seam.Call{}, nil)
	_, _ = x.Read(ctx, stray, seam.Call{}, nil)
	_, _ = x.Read(ctx, opOther, seam.Call{}, nil)
	return err
}

func unreached(ctx context.Context, x *seam.Conn) error {
	_, err := x.Read(ctx, opUnused, seam.Call{}, nil)
	return err
}
`,
}

// probeTable is the probe's rows: Read drops client_secret and token.
var probeTable = []spec.Entry{
	{Method: "probe.Read", Package: "github/probe", Product: spec.GitHub, Rows: []spec.Row{{Name: "GET /x", Dropped: []string{"client_secret", "Token"}}}},
	{Method: "probe.Unused", Package: "github/probe", Product: spec.GitHub},
	{Method: "other.Read", Package: "github/other", Product: spec.GitHub},
	{Method: "probe.Absent", Package: "github/absent", Product: spec.GitHub},
}

func TestEachPackagePassesOnlyItsOwnOps(t *testing.T) {
	for _, u := range moduleUnits(t) {
		if u.underForges {
			for _, finding := range opFindings(u, spec.Table) {
				t.Error(finding)
			}
		}
	}
	t.Run("the_rule_on_a_probe", func(t *testing.T) {
		got := opFindings(probeUnit(t, modulePath+"/github/probe", opsProbe), probeTable)
		want := []string{
			`seam.Lookup names "other.Read", which is no row of github/probe`,
			"seam.Lookup outside a generated zz_ops.go",
			"seam.Lookup outside a generated zz_ops.go",
			"local is no op",
			"stray is no op",
		}
		checkFindings(t, got, want)
	})
}

// jsonNames is every JSON member name a decode into t can fill, at any
// depth, lowercased since Go's decoder matches names case-folded.
func jsonNames(t types.Type, seen map[types.Type]bool, out map[string]bool) {
	if seen[t] {
		return
	}
	seen[t] = true
	switch u := t.Underlying().(type) {
	case *types.Pointer:
		jsonNames(u.Elem(), seen, out)
	case *types.Slice:
		jsonNames(u.Elem(), seen, out)
	case *types.Array:
		jsonNames(u.Elem(), seen, out)
	case *types.Map:
		jsonNames(u.Elem(), seen, out)
	case *types.Struct:
		for i := range u.NumFields() {
			field := u.Field(i)
			name, _, _ := strings.Cut(reflect.StructTag(u.Tag(i)).Get("json"), ",")
			if name == "-" || !field.Exported() {
				continue
			}
			if name == "" && !field.Embedded() {
				name = field.Name()
			}
			if name != "" {
				out[strings.ToLower(name)] = true
			}
			jsonNames(field.Type(), seen, out)
		}
	}
}

// decoderFindings is each dropped field of a row a seam Read's decode type
// names.
func decoderFindings(u *unit, table []spec.Entry) []string {
	vars := opVars(u)
	var out []string
	calls(u, func(_ string, call *ast.CallExpr) {
		fn := seamCallee(u, call)
		if fn == nil || fn.Name() != "Read" || !seamMethod(fn, "Conn") || len(call.Args) != 4 {
			return
		}
		id, _ := ast.Unparen(call.Args[1]).(*ast.Ident)
		method, ok := vars[u.info.Uses[id]]
		if !ok {
			return
		}
		names := map[string]bool{}
		jsonNames(u.info.TypeOf(call.Args[3]), map[types.Type]bool{}, names)
		for i := range table {
			if table[i].Method != method {
				continue
			}
			for _, row := range table[i].Rows {
				for _, dropped := range row.Dropped {
					if names[strings.ToLower(dropped)] {
						out = append(out, u.at(call.Args[3])+": "+types.ExprString(call.Args[3])+" decodes "+dropped+", which "+row.Name+" drops")
					}
				}
			}
		}
	})
	return out
}

func TestNoDecoderReadsADroppedOrSecretField(t *testing.T) {
	for _, u := range moduleUnits(t) {
		if u.underForges {
			for _, finding := range decoderFindings(u, spec.Table) {
				t.Error(finding)
			}
		}
	}
	t.Run("the_rule_on_a_probe", func(t *testing.T) {
		got := decoderFindings(probeUnit(t, modulePath+"/github/probe", opsProbe), probeTable)
		checkFindings(t, got, []string{"&r decodes client_secret", "&r decodes Token"})
	})
}

// reached is every package object u's exported functions and methods reach
// through the package's own functions.
func reached(u *unit) map[types.Object]bool {
	bodies := map[types.Object]*ast.FuncDecl{}
	var queue []types.Object
	for _, f := range u.files {
		for _, decl := range f.Decls {
			if fd, ok := decl.(*ast.FuncDecl); ok {
				obj := u.info.Defs[fd.Name]
				bodies[obj] = fd
				if fd.Name.IsExported() {
					queue = append(queue, obj)
				}
			}
		}
	}
	seen := map[types.Object]bool{}
	for len(queue) > 0 {
		obj := queue[0]
		queue = queue[1:]
		if seen[obj] {
			continue
		}
		seen[obj] = true
		if fd := bodies[obj]; fd != nil && fd.Body != nil {
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				if id, ok := n.(*ast.Ident); ok && u.info.Uses[id] != nil && u.info.Uses[id].Pkg() == u.info.Defs[fd.Name].Pkg() {
					queue = append(queue, u.info.Uses[id])
				}
				return true
			})
		}
	}
	return seen
}

// rowFindings is each extension entry of table whose package is absent,
// declares no op for it, or reaches that op from no exported function.
func rowFindings(units []*unit, table []spec.Entry) []string {
	var out []string
	checked := map[string]bool{}
	for i := range table {
		e := &table[i]
		if e.Package == "" || checked[e.Method] {
			continue
		}
		checked[e.Method] = true
		idx := slices.IndexFunc(units, func(u *unit) bool { return u.rel == e.Package })
		if idx < 0 {
			out = append(out, e.Method+"'s package "+e.Package+" is not in the module")
			continue
		}
		u := units[idx]
		hit := false
		reach := reached(u)
		for obj, method := range opVars(u) {
			hit = hit || method == e.Method && reach[obj]
		}
		if !hit {
			out = append(out, e.Method+" is reached by no exported function of "+e.Package)
		}
	}
	return out
}

func TestEveryOpHasARowAndEveryRowAnOp(t *testing.T) {
	units := moduleUnits(t)
	var table []spec.Entry
	for _, e := range spec.Table {
		if e.Package == "" || packagePresent(e.Package) {
			table = append(table, e)
		}
	}
	for _, finding := range rowFindings(units, table) {
		t.Error(finding)
	}
	t.Run("the_rule_on_a_probe", func(t *testing.T) {
		got := rowFindings([]*unit{probeUnit(t, modulePath+"/github/probe", opsProbe)}, probeTable)
		checkFindings(t, got, []string{
			"probe.Unused is reached by no exported function",
			"other.Read's package github/other is not in the module",
			"probe.Absent's package github/absent is not in the module",
		})
	})
}

// refuseFindings is each seam.Answer.Refuse call whose code is not a root
// Code* constant named directly, listed by Codes and given a kind.
func refuseFindings(u *unit) []string {
	listed := forgeapi.Codes()
	var out []string
	calls(u, func(_ string, call *ast.CallExpr) {
		fn := seamCallee(u, call)
		if fn == nil || fn.Name() != "Refuse" || !seamMethod(fn, "Answer") || len(call.Args) == 0 {
			return
		}
		arg := call.Args[0]
		sel, ok := ast.Unparen(arg).(*ast.SelectorExpr)
		var c *types.Const
		if ok {
			if x, isIdent := sel.X.(*ast.Ident); isIdent {
				if pkg, isPkg := u.info.Uses[x].(*types.PkgName); isPkg && pkg.Imported().Path() == modulePath {
					c, _ = u.info.Uses[sel.Sel].(*types.Const)
				}
			}
		}
		if c == nil || !strings.HasPrefix(c.Name(), "Code") {
			out = append(out, u.at(arg)+": Refuse's code "+types.ExprString(arg)+" is not a root Code* constant named directly")
			return
		}
		code := constant.StringVal(c.Val())
		if _, kind := codes.Answered[code]; !kind || !slices.Contains(listed, code) {
			out = append(out, u.at(arg)+": Refuse's code "+types.ExprString(arg)+" is not one an extension answers with")
		}
	})
	return out
}

func TestRefuseTakesOnlyABaseCode(t *testing.T) {
	for _, u := range moduleUnits(t) {
		if u.underForges {
			for _, finding := range refuseFindings(u) {
				t.Error(finding)
			}
		}
	}
	for code := range codes.Answered {
		if !slices.Contains(forgeapi.Codes(), code) {
			t.Errorf("codes.Answered names %q, which Codes does not list", code)
		}
	}
	t.Run("the_rule_on_a_probe", func(t *testing.T) {
		got := refuseFindings(probeUnit(t, modulePath+"/github/probe", opsProbe))
		checkFindings(t, got, []string{
			"Refuse's code notACode is not a root Code* constant",
			"Refuse's code forgeapi.CodeValidation is not one an extension answers with",
		})
	})
}

// checkFindings holds got to one finding containing each of want, in any
// order, and no other.
func checkFindings(t *testing.T, got, want []string) {
	t.Helper()
	rest := slices.Clone(got)
	for _, w := range want {
		i := slices.IndexFunc(rest, func(f string) bool { return strings.Contains(f, w) })
		if i < 0 {
			t.Errorf("no finding contains %q; findings: %q", w, got)
			continue
		}
		rest = slices.Delete(rest, i, i+1)
	}
	if len(rest) > 0 {
		t.Errorf("unexpected findings %q", rest)
	}
}
