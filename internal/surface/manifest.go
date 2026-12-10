package surface

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"slices"
	"strings"
)

// ManifestHeader is the first line of the rendered manifest.
const ManifestHeader = "# forgeapi manifest: each name with the first declaration using it, rendered by internal/surface. Regenerate with:\n" +
	"#   UPDATE_GOLDEN=1 go test . -run TestManifestNamesAUseForEveryName\n"

// Unit is one type-checked package variant. Every Unit of one manifest shares
// one token.FileSet and parses each file once, so a declaration has the same
// position in every variant that holds it: positions are what join a use in a
// test variant to the declaration in the production one.
type Unit struct {
	Pkg   *types.Package
	Info  *types.Info
	Files []*ast.File
}

// implicit are the methods the standard library calls through an interface the
// module never names (fmt's verbs, errors' tree walk, slog's values), so a type
// in use uses them.
var implicit = []string{"As", "Error", "Format", "GoString", "Is", "LogValue", "MarshalJSON", "MarshalText", "String", "UnmarshalJSON", "UnmarshalText", "Unwrap"}

type subject struct {
	pkg    *types.Package
	method *types.Func
	name   string
	prod   []string
	tests  []string
	helper bool
}

// manifest is one rendering's state: each subject by its declaration's
// position, and each interface method name the module calls with its
// interfaces.
type manifest struct {
	byPos    map[token.Pos]*subject
	declared map[token.Pos]types.Object
	ifaces   map[string][]*types.Interface
	order    []*subject
}

// Manifest renders, for every exported name of the subject packages (each
// type, function, constant, variable, exported method and exported field) and
// every unexported function or method of theirs that a test file calls, the
// first declaration that uses it: a production one where there is one, else a
// test, marked "(test)". It returns the exported names nothing but their own
// declaration uses.
//
// prod holds each module package's production variant, the subjects among
// them; all holds every variant whose uses count, test variants included.
func Manifest(fset *token.FileSet, subjects []string, prod, all []Unit) (text []byte, unused []string) {
	m := &manifest{byPos: map[token.Pos]*subject{}, declared: map[token.Pos]types.Object{}, ifaces: map[string][]*types.Interface{}}
	for _, u := range prod {
		for _, obj := range u.Info.Defs {
			if obj != nil {
				m.declared[obj.Pos()] = obj
			}
		}
		if slices.Contains(subjects, u.Pkg.Path()) {
			m.collect(u.Pkg)
		}
	}
	for _, u := range all {
		for _, f := range u.Files {
			test := strings.HasSuffix(fset.Position(f.Pos()).Filename, "_test.go")
			for _, d := range f.Decls {
				m.uses(u, d, test)
			}
		}
	}
	return m.render()
}

// uses notes every use declaration d of u makes.
func (m *manifest) uses(u Unit, d ast.Decl, test bool) {
	user := declLabel(u.Pkg, d)
	ast.Inspect(d, func(n ast.Node) bool {
		for _, field := range impliedFields(u.Info, n) {
			m.note(field, user, test)
		}
		if id, ok := n.(*ast.Ident); ok {
			if obj := u.Info.Uses[id]; obj != nil {
				m.note(obj, user, test)
				m.noteInterface(obj)
			}
		}
		return true
	})
}

func (m *manifest) note(obj types.Object, user string, test bool) {
	if s := m.byPos[obj.Pos()]; s != nil {
		s.note(user, test)
	}
}

// noteInterface records a call of an interface method, which reaches every
// method of that name whose receiver implements the interface.
func (m *manifest) noteInterface(obj types.Object) {
	fn, ok := obj.(*types.Func)
	if !ok || fn.Signature().Recv() == nil {
		return
	}
	if iface, ok := ifaceOf(fn, m.declared); ok {
		m.ifaces[fn.Name()] = append(m.ifaces[fn.Name()], iface)
	}
}

func (m *manifest) render() (text []byte, unused []string) {
	var buf bytes.Buffer
	buf.WriteString(ManifestHeader)
	var section string
	slices.SortStableFunc(m.order, func(a, b *subject) int {
		return strings.Compare(a.pkg.Path()+" "+a.name, b.pkg.Path()+" "+b.name)
	})
	for _, s := range m.order {
		if s.helper && len(s.tests) == 0 {
			continue
		}
		if s.method != nil && len(s.prod) == 0 && len(s.tests) == 0 {
			if via, ok := s.viaInterface(m.ifaces); ok {
				s.prod = append(s.prod, via)
			}
		}
		if head := s.pkg.Path(); head != section {
			section = head
			fmt.Fprintf(&buf, "\n## package %s (%s)\n\n", s.pkg.Name(), head)
		}
		switch {
		case len(s.prod) > 0:
			fmt.Fprintf(&buf, "%s: %s\n", s.name, slices.Min(s.prod))
		case len(s.tests) > 0:
			fmt.Fprintf(&buf, "%s: %s (test)\n", s.name, slices.Min(s.tests))
		default:
			fmt.Fprintf(&buf, "%s: none\n", s.name)
			unused = append(unused, s.pkg.Name()+"."+s.name)
		}
	}
	return buf.Bytes(), unused
}

func (m *manifest) add(pkg *types.Package, obj types.Object, name string, helper bool) {
	s := &subject{pkg: pkg, name: name, helper: helper}
	if fn, ok := obj.(*types.Func); ok && fn.Signature().Recv() != nil {
		s.method = fn
	}
	m.byPos[obj.Pos()] = s
	m.order = append(m.order, s)
}

// collect adds every name of pkg the manifest holds.
func (m *manifest) collect(pkg *types.Package) {
	scope := pkg.Scope()
	for _, name := range scope.Names() {
		obj := scope.Lookup(name)
		tn, isType := obj.(*types.TypeName)
		if !isType {
			if _, isFunc := obj.(*types.Func); isFunc || obj.Exported() {
				m.add(pkg, obj, name, !obj.Exported())
			}
			continue
		}
		if named, ok := tn.Type().(*types.Named); ok {
			m.collectType(pkg, tn, named)
		}
	}
}

// collectType adds a named type, its methods and, where it is exported, its
// exported fields or interface methods.
func (m *manifest) collectType(pkg *types.Package, tn *types.TypeName, named *types.Named) {
	name := tn.Name()
	if tn.Exported() {
		m.add(pkg, tn, name, false)
	}
	for fn := range named.Methods() {
		m.add(pkg, fn, name+"."+fn.Name(), !fn.Exported() || !tn.Exported())
	}
	if !tn.Exported() {
		return
	}
	var members []types.Object
	switch under := named.Underlying().(type) {
	case *types.Struct:
		for f := range under.Fields() {
			members = append(members, f)
		}
	case *types.Interface:
		for fn := range under.ExplicitMethods() {
			members = append(members, fn)
		}
	}
	for _, obj := range members {
		if obj.Exported() {
			m.add(pkg, obj, name+"."+obj.Name(), false)
		}
	}
}

// note records a use, never one by the subject's own declaration or, for a
// type, by its own methods.
func (s *subject) note(user string, test bool) {
	own := s.pkg.Name() + "." + s.name
	if user == own || strings.HasPrefix(user, own+".") && !strings.Contains(s.name, ".") {
		return
	}
	if test {
		s.tests = append(s.tests, user)
		return
	}
	s.prod = append(s.prod, user)
}

// viaInterface reports the interface method a use reaches this method through:
// one the module calls whose interface the receiver implements, or one of
// [implicit].
func (s *subject) viaInterface(used map[string][]*types.Interface) (string, bool) {
	recv := s.method.Signature().Recv().Type()
	ptr, isPtr := recv.(*types.Pointer)
	if !isPtr {
		ptr = types.NewPointer(recv)
	}
	for _, iface := range used[s.method.Name()] {
		if types.Implements(ptr, iface) {
			return "an interface's " + s.method.Name(), true
		}
	}
	if slices.Contains(implicit, s.method.Name()) {
		return "the standard library's " + s.method.Name(), true
	}
	return "", false
}

// ifaceOf answers the interface fn is a method of, taken from the production
// variant that declares it so a test variant's copy implements alike.
func ifaceOf(fn *types.Func, declared map[token.Pos]types.Object) (*types.Interface, bool) {
	recv := fn.Signature().Recv().Type()
	if decl, ok := declared[fn.Pos()].(*types.Func); ok {
		recv = decl.Signature().Recv().Type()
	}
	iface, ok := recv.Underlying().(*types.Interface)
	return iface, ok
}

// declLabel names a top-level declaration, qualified by its package's name.
func declLabel(pkg *types.Package, d ast.Decl) string {
	var name string
	switch d := d.(type) {
	case *ast.FuncDecl:
		name = d.Name.Name
		if d.Recv != nil && len(d.Recv.List) > 0 {
			if base, ok := recvBase(d.Recv.List[0].Type); ok {
				name = base + "." + name
			}
		}
	case *ast.GenDecl:
		name = genDeclName(d)
	}
	return strings.TrimSuffix(pkg.Name(), "_test") + "." + name
}

// genDeclName is the first name a declaration group declares.
func genDeclName(d *ast.GenDecl) string {
	for _, spec := range d.Specs {
		switch spec := spec.(type) {
		case *ast.TypeSpec:
			return spec.Name.Name
		case *ast.ValueSpec:
			return spec.Names[0].Name
		}
	}
	return ""
}

// impliedFields answers the fields n sets or reads without naming them: every
// field of an unkeyed struct literal, and of both sides of a conversion between
// struct types.
func impliedFields(info *types.Info, n ast.Node) []*types.Var {
	switch n := n.(type) {
	case *ast.CompositeLit:
		if len(n.Elts) == 0 {
			return nil
		}
		if _, keyed := n.Elts[0].(*ast.KeyValueExpr); keyed {
			return nil
		}
		return structFields(info.TypeOf(n))
	case *ast.CallExpr:
		if tv, ok := info.Types[n.Fun]; !ok || !tv.IsType() || len(n.Args) != 1 {
			return nil
		}
		from := structFields(info.TypeOf(n.Args[0]))
		if from == nil {
			return nil
		}
		return append(from, structFields(info.TypeOf(n))...)
	}
	return nil
}

// structFields answers the fields of typ's underlying struct, nil where it has none.
func structFields(typ types.Type) []*types.Var {
	if typ == nil {
		return nil
	}
	st, ok := typ.Underlying().(*types.Struct)
	if !ok {
		return nil
	}
	return slices.Collect(st.Fields())
}

func recvBase(e ast.Expr) (string, bool) {
	for {
		switch t := e.(type) {
		case *ast.StarExpr:
			e = t.X
		case *ast.IndexExpr:
			e = t.X
		case *ast.IndexListExpr:
			e = t.X
		case *ast.Ident:
			return t.Name, true
		default:
			return "", false
		}
	}
}
