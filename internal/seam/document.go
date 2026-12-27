package seam

import (
	"cmp"
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/gitlabwire"
	"github.com/cplieger/forgeapi/v3/internal/link"
	"github.com/cplieger/forgeapi/v3/internal/spec"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// Doc is what an extension says about one GraphQL document: only values.
// The row holds the text, the repeated alias block, the absence paths and
// the scope.
type Doc struct {
	// Vars names only variables the row's text declares.
	Vars map[string]any
	// Slots is the values of each literal argument the row declares, by
	// the slot's name: members of its enum, or one global id.
	Slots map[string][]string
	// Repo is a repository-scoped row's repository: the seam sets the
	// document's owner and name (GitHub) or full path (GitLab) from it and
	// compares the answer's name with it, letter case aside. Empty on a row
	// whose Scope is none.
	Repo forgeapi.RepoRef
	// Variant names the operation's variant by its selector suffix, empty
	// for its first.
	Variant string
	// Row names the operation's document row, empty for its variant's
	// start row.
	Row string
	// Newest names the start of a family of rows that differ by version
	// floor: the seam sends the one with the highest floor the instance's
	// version admits, read first where due, on a hosted instance the
	// highest of all. Row is then empty.
	Newest string
	// Repeat is one value per repeated alias, at most the row's maximum.
	Repeat []int
	// RepoForgeID is the repository the person confirmed or the caller
	// stored, compared with the answer's id before anything is decoded; 0
	// where the call holds none.
	RepoForgeID int64
	// NotMergeable says a mutation that GitHub answered with errors and no
	// data below 500, so it took no effect, is a merge refusal:
	// [forgeapi.CodeNotMergeable] with GitHub's message, instead of the
	// base's upstream failure.
	NotMergeable bool
	// Later marks a document after a call's first, which addresses the
	// repository the first answered: one naming yet another fails the call.
	Later bool
}

// jsonNull is JSON's null as a raw message spells it.
const jsonNull = "null"

// declared is a document's variable declarations, "$name:".
var declared = regexp.MustCompile(`\$([A-Za-z_][A-Za-z0-9_]*)\s*:`)

// Document sends the row's own GraphQL document with d's values, refused
// as [Conn.Read] refuses a row, under the envelope rule: a NOT_FOUND at one
// of the row's absence paths with null data there is an answer, any other
// error entry fails the exchange and decodes nothing, and on a mutation
// data beside an error is an unknown outcome, since its root may have run.
// On a row with a repeated alias block into is a *[]*T, one element per
// Repeat value in order, nil where the alias answered absent; on any other
// row into is the data.
func (x *Conn) Document(ctx context.Context, op Op, d *Doc, into any) (Answer, error) {
	e, _, ok := x.served(op)
	if !ok {
		return Answer{}, x.Require(ctx, op)
	}
	ctx, variant, row, err := x.documentRow(ctx, e, d)
	if err != nil {
		return Answer{}, err
	}
	if fe := transport.RefuseDropped(e.Op(), &transport.Row{Dropped: row.Dropped}, into); fe != nil {
		return Answer{}, link.ErrorOf(fe)
	}
	req, err := x.compose(e.Op(), &row, d)
	if err != nil {
		return Answer{}, errorOf(err)
	}
	if ctx, err = x.gate(ctx, op, &row); err != nil {
		return Answer{}, err
	}
	env, err := x.base.Document(ctx, variant.Name, row.Name, req)
	if err != nil {
		return Answer{}, sentFailure(err, &row)
	}
	if failed := x.envelopeFailure(ctx, req, &row, &env, d); failed != nil {
		return Answer{}, failed
	}
	a := x.answer(ctx, &row, req, env.Resp)
	if row.Scope != spec.ScopeNone {
		moved, id, refused := x.moveCheck(ctx, e.Op(), &row, &env, d)
		if refused != nil {
			return Answer{}, refused
		}
		a.Moved, a.RepoForgeID = moved, id
	}
	if err := decodeInto(&row, &env, d, into); err != nil {
		fe := x.base.Wire().FailDecode(ctx, e.Op(), transport.Document(http.MethodPost), env.Resp, err)
		return Answer{}, sentFailure(fe, &row)
	}
	return a, nil
}

// documentRow is the variant d takes of e and the document row it sends,
// or the refusal of a variant or a row e lacks, before any request but
// the version read Newest makes due.
func (x *Conn) documentRow(ctx context.Context, e *spec.Entry, d *Doc) (context.Context, spec.Variant, spec.Row, error) {
	variant := e.Variants[0]
	if d.Variant != "" {
		i := slices.IndexFunc(e.Variants, func(v spec.Variant) bool { return v.Name == e.Method+":"+d.Variant })
		if i < 0 {
			return ctx, variant, spec.Row{}, link.ErrorOf(local(e.Op(), "this operation has no such variant"))
		}
		variant = e.Variants[i]
	}
	name := cmp.Or(d.Row, variant.Row)
	if d.Newest != "" {
		var err error
		if ctx, name, err = x.newest(ctx, e, d.Newest); err != nil {
			return ctx, variant, spec.Row{}, err
		}
	}
	row, ok := e.Row(name)
	if !ok || !row.Document || row.Text == "" {
		return ctx, variant, spec.Row{}, link.ErrorOf(local(e.Op(), "this operation declares no such document row"))
	}
	return ctx, variant, row, nil
}

// newest is the row of e whose name starts with prefix and whose floor is
// the highest this instance's version admits, a row with no floor below
// every floor, after the version read where it is due.
func (x *Conn) newest(ctx context.Context, e *spec.Entry, prefix string) (context.Context, string, error) {
	instance := x.client.Caps().Instance
	hosted := instance == forgeapi.GitHubDotCom || instance == forgeapi.GitLabDotCom
	var version string
	if !hosted {
		var err error
		if ctx, version, err = x.base.Version(ctx); err != nil {
			return ctx, "", errorOf(err)
		}
	}
	best, at := "", ""
	for i := range e.Rows {
		r := &e.Rows[i]
		admitted := r.Floor == "" || hosted || spec.VersionAtLeast(version, r.Floor)
		if !strings.HasPrefix(r.Name, prefix) || !admitted {
			continue
		}
		if best == "" || r.Floor != "" && (at == "" || spec.VersionAtLeast(r.Floor, at)) {
			best, at = r.Name, r.Floor
		}
	}
	if best == "" {
		return ctx, "", link.ErrorOf(local(e.Op(), "this operation declares no such document row"))
	}
	return ctx, best, nil
}

// compose is d as the document row sends it, or the refusal of a value the
// row does not admit, before any request.
func (x *Conn) compose(op string, row *spec.Row, d *Doc) (*transport.Request, error) {
	family, err := x.admit(op, row, d)
	if err != nil {
		return nil, err
	}
	text, vars := expand(row, d.Repeat)
	if text, err = fill(op, row, text, d.Slots); err != nil {
		return nil, err
	}
	switch {
	case row.Scope == spec.ScopeNone:
	case family == forgeapi.FamilyGitLab:
		vars["fullPath"] = d.Repo.Selector
	default:
		owner, name, _ := strings.Cut(d.Repo.Selector, "/")
		vars["owner"], vars["name"] = owner, name
	}
	names := map[string]bool{}
	for _, m := range declared.FindAllStringSubmatch(text, -1) {
		names[m[1]] = true
	}
	for name, v := range d.Vars {
		if _, bound := vars[name]; bound || !names[name] {
			return nil, local(op, "this document declares no variable of that name that the call sets")
		}
		vars[name] = v
	}
	return &transport.Request{
		Op: op, Method: http.MethodPost, Document: true,
		Body: map[string]any{"operationName": documentName(text), "query": text, "variables": vars},
	}, nil
}

// admit is the family whose repository a document row addresses, or the
// refusal of a repository, an id or a repeated value the row does not take.
func (x *Conn) admit(op string, row *spec.Row, d *Doc) (forgeapi.Family, error) {
	family := forgeapi.FamilyGitHub
	if x.base.Product() == spec.GitLab {
		family = forgeapi.FamilyGitLab
	}
	scoped := row.Scope != spec.ScopeNone
	switch {
	case d.NotMergeable && row.Exchange != spec.ExchangeWrite:
		return family, local(op, "only a mutation is refused as a merge")
	case !scoped && (d.Repo.Selector != "" || d.RepoForgeID != 0):
		return family, local(op, "this document addresses no repository, so it takes neither one nor its id")
	case scoped && d.Repo.Selector == "":
		return family, local(op, "this document reads one repository, which the call names")
	case row.Repeat == nil && len(d.Repeat) > 0, row.Repeat != nil && (len(d.Repeat) == 0 || len(d.Repeat) > row.Repeat.Max):
		return family, local(op, "this document's repeated block takes one value per alias, at least one and at most its maximum")
	case scoped:
		return family, familyRepo(family, d.Repo)
	}
	return family, nil
}

// expand is the row's text with its repeated block written once per value,
// each value bound as its alias's Int! variable.
func expand(row *spec.Row, values []int) (text string, vars map[string]any) {
	vars = map[string]any{}
	if row.Repeat == nil {
		return row.Text, vars
	}
	blocks, decls := make([]string, len(values)), make([]string, len(values))
	for i, n := range values {
		idx := strconv.Itoa(i)
		blocks[i] = strings.ReplaceAll(row.Repeat.Block, "{i}", idx)
		decls[i] = "$" + row.Repeat.Var + idx + ": Int!"
		vars[row.Repeat.Var+idx] = n
	}
	text = strings.Replace(row.Text, "{repeat}", strings.Join(blocks, "\n"), 1)
	return strings.Replace(text, "{repeat-vars}", strings.Join(decls, ", "), 1), vars
}

// fill is text with each of the row's slots written from values, or the
// refusal of a slot the row lacks or a value its slot does not take.
func fill(op string, row *spec.Row, text string, values map[string][]string) (string, error) {
	for name := range values {
		if !slices.ContainsFunc(row.Slots, func(s spec.Slot) bool { return s.Name == name }) {
			return "", local(op, "this document declares no literal argument of that name")
		}
	}
	for i := range row.Slots {
		s := &row.Slots[i]
		v, set := values[s.Name]
		if !set {
			v = s.Default
		}
		lit, ok := literal(s, v)
		if !ok {
			return "", local(op, "a literal argument holds a value its type does not take")
		}
		text = strings.ReplaceAll(text, "{"+s.Name+"}", lit)
	}
	return text, nil
}

// literal is slot s written with values, "" for none, false where a value
// is outside s's members or s takes one value and values hold another
// count.
func literal(s *spec.Slot, values []string) (string, bool) {
	if len(values) == 0 {
		return "", true
	}
	if s.GlobalID != "" {
		if _, _, ok := gitlabwire.GlobalID(values[0]); len(values) != 1 || !ok || !strings.HasPrefix(values[0], s.GlobalID) {
			return "", false
		}
		return s.Arg + `: "` + values[0] + `"`, true
	}
	for _, v := range values {
		if !slices.Contains(s.Members, v) {
			return "", false
		}
	}
	if !s.List {
		if len(values) != 1 {
			return "", false
		}
		return s.Arg + ": " + values[0], true
	}
	return s.Arg + ": [" + strings.Join(values, ", ") + "]", true
}

// documentName is the operation name a document's text declares.
func documentName(text string) string {
	fields := strings.FieldsFunc(text, func(r rune) bool { return r == ' ' || r == '(' || r == '{' || r == '\n' })
	if len(fields) < 2 {
		return ""
	}
	return fields[1]
}

// sentFailure is err as the caller's error, on a mutation row a 2xx answer
// that could not be read, or a status of 500 or more, being the unknown
// outcome: the root may have run.
func sentFailure(err error, row *spec.Row) error {
	fe, ok := errors.AsType[*transport.Failure](err)
	acted := ok && !fe.Unacted && (fe.Status/100 == 2 || fe.Status >= http.StatusInternalServerError) && fe.Kind != codes.KindRateLimited
	if acted && row.Exchange == spec.ExchangeWrite && fe.Code != codes.OutcomeUnknown {
		fe.Code, fe.Kind, fe.Retryable = codes.OutcomeUnknown, codes.KindTransient, false
	}
	if ok {
		return link.ErrorOf(fe)
	}
	return errorOf(err)
}

// envelopeFailure is the envelope rule's verdict on env, nil where it
// answers: every error entry at a declared absence path with null data
// there, or no entry at all.
func (x *Conn) envelopeFailure(ctx context.Context, req *transport.Request, row *spec.Row, env *link.Envelope, d *Doc) error {
	if len(env.Errors) == 0 {
		return nil
	}
	mutation := row.Exchange == spec.ExchangeWrite
	if !mutation && allAbsent(row, env, d) {
		return nil
	}
	failed := x.base.DocumentFailure(ctx, req, env)
	if !mutation || len(env.Data) == 0 {
		fe, ok := errors.AsType[*transport.Failure](failed)
		if ok && mutation && d.NotMergeable && fe.Kind == codes.KindUpstream && fe.Code == "" && fe.Status < http.StatusInternalServerError {
			fe.Code, fe.Kind = codes.NotMergeable, codes.KindNotMergeable
			return link.ErrorOf(fe)
		}
		return errorOf(failed)
	}
	fe, ok := errors.AsType[*transport.Failure](failed)
	if !ok {
		return errorOf(failed)
	}
	fe.Code, fe.Kind, fe.Retryable = codes.OutcomeUnknown, codes.KindTransient, false
	return link.ErrorOf(fe)
}

// allAbsent reports every error entry a NOT_FOUND at one of the row's
// absence paths whose data is null.
func allAbsent(row *spec.Row, env *link.Envelope, d *Doc) bool {
	paths := absencePaths(row, d)
	for _, e := range env.Errors {
		if e.Type != "NOT_FOUND" || !slices.Contains(paths, e.Path) || !nullAt(env.Data, e.Path) {
			return false
		}
	}
	return true
}

// absencePaths is the row's absence paths with each repeated index named.
func absencePaths(row *spec.Row, d *Doc) []string {
	var out []string
	for _, p := range row.Absent {
		if !strings.Contains(p, "{i}") {
			out = append(out, p)
			continue
		}
		for i := range d.Repeat {
			out = append(out, strings.ReplaceAll(p, "{i}", strconv.Itoa(i)))
		}
	}
	return out
}

// nullAt reports the data at path, names joined by ".", sent as null: an
// alias the answer left out, or data that is null above it, is no answer.
func nullAt(data json.RawMessage, path string) bool {
	v, ok := at(data, path)
	return ok && string(v) == jsonNull
}

// at is the data at path, false where a step is missing.
func at(data json.RawMessage, path string) (json.RawMessage, bool) {
	cur := data
	for step := range strings.SplitSeq(path, ".") {
		var obj map[string]json.RawMessage
		if json.Unmarshal(cur, &obj) != nil {
			return nil, false
		}
		next, ok := obj[step]
		if !ok {
			return nil, false
		}
		cur = next
	}
	return cur, true
}

// docRepo is a repository-scoped answer's repository: GitHub's
// nameWithOwner and databaseId, GitLab's fullPath and global id.
type docRepo struct {
	NameWithOwner string `json:"nameWithOwner"`
	FullPath      string `json:"fullPath"`
	GlobalID      string `json:"id"`
	DatabaseID    int64  `json:"databaseId"`
}

// identity is r's name and id: GitHub's nameWithOwner and databaseId, or
// GitLab's fullPath and the id of its project global id, 0 for an id of
// another form.
func (r *docRepo) identity(gitlab bool) (name string, id int64) {
	if !gitlab {
		return r.NameWithOwner, r.DatabaseID
	}
	if model, n, ok := gitlabwire.GlobalID(r.GlobalID); ok && model == "Project" {
		return r.FullPath, n
	}
	return r.FullPath, 0
}

// moveCheck compares the answer's repository with the addressed one, and
// gives its id: the id first, where the call holds one, a different one
// refused moved with the confirmed id; then the name, letter case aside, a
// different one answered Moved on a list row and refused on a single row or
// a call's later document.
func (x *Conn) moveCheck(ctx context.Context, op string, row *spec.Row, env *link.Envelope, d *Doc) (*forgeapi.Move, int64, error) {
	gitlab := x.base.Product() == spec.GitLab
	root := "repository"
	if gitlab {
		root = "project"
	}
	raw, ok := at(env.Data, root)
	var r docRepo
	if ok && string(raw) == jsonNull && gitlab {
		// GitLab's full-path loader answers null, with no error entry, for a
		// path that names no project and for one the credential cannot see
		// (lib/gitlab/graphql/loaders/full_path_model_loader.rb at v19.6.3-ee).
		return nil, 0, x.fail(ctx, op, env, codes.ScopeNotVisible, codes.KindNotFound, "no project at this path is visible to the credential")
	}
	if !ok || jsonv2.Unmarshal(raw, &r) != nil {
		return nil, 0, x.fail(ctx, op, env, codes.Validation, codes.KindUpstream, "the document answered no repository")
	}
	name, id := r.identity(gitlab)
	switch {
	case name == "" || id <= 0:
		return nil, 0, x.fail(ctx, op, env, codes.Validation, codes.KindUpstream, "the document answered a repository without its name or its id")
	case d.RepoForgeID != 0 && id != d.RepoForgeID:
		fe := x.base.Wire().Fail(ctx, op, transport.Document(http.MethodPost), env.Resp, codes.RepoRefStale, codes.KindMoved,
			"the repository at this address is not the one you confirmed: it moved, and another took its place")
		fe.Moved = &transport.Move{ForgeID: d.RepoForgeID}
		return nil, 0, link.ErrorOf(fe)
	case transport.EqualASCIIFold(name, d.Repo.Selector):
		return nil, id, nil
	}
	to := x.base.MovedRepo(name, id)
	if row.Scope == spec.ScopeList && !d.Later {
		home, _ := to.(*forgeapi.Repository)
		return &forgeapi.Move{ForgeID: id, To: home}, id, nil
	}
	fe := x.base.Wire().Fail(ctx, op, transport.Document(http.MethodPost), env.Resp, codes.RepoRefStale, codes.KindMoved,
		"the repository answered under another name, which is a rename or a transfer; re-point the reference that was stored")
	fe.Moved = &transport.Move{ForgeID: id}
	return nil, 0, x.base.MovedError(fe, to)
}

// fail is the failure of an answer the seam itself read wrong.
func (x *Conn) fail(ctx context.Context, op string, env *link.Envelope, code string, kind codes.Kind, words string) error {
	return link.ErrorOf(x.base.Wire().Fail(ctx, op, transport.Document(http.MethodPost), env.Resp, code, kind, words))
}

// decodeInto decodes env's data into into: whole, or on a repeated block
// one element per alias under its parent, nil where the alias is null.
func decodeInto(row *spec.Row, env *link.Envelope, d *Doc, into any) error {
	if into == nil {
		return nil
	}
	if row.Repeat == nil {
		return transport.Decode(&transport.Row{}, env.Data, into)
	}
	list := reflect.ValueOf(into)
	if list.Kind() != reflect.Pointer || list.Elem().Kind() != reflect.Slice || list.Elem().Type().Elem().Kind() != reflect.Pointer {
		return errors.New("a repeated document decodes into a pointer to a slice of pointers")
	}
	parent, ok := at(env.Data, row.Repeat.Parent)
	if !ok {
		return errors.New("the document answered no " + row.Repeat.Parent)
	}
	var aliases map[string]json.RawMessage
	if err := json.Unmarshal(parent, &aliases); err != nil {
		return err
	}
	alias, _, _ := strings.Cut(row.Repeat.Block, "{i}")
	elem := list.Elem().Type().Elem()
	out := reflect.MakeSlice(list.Elem().Type(), len(d.Repeat), len(d.Repeat))
	for i := range d.Repeat {
		raw := aliases[alias+strconv.Itoa(i)]
		if len(raw) == 0 || string(raw) == jsonNull {
			continue
		}
		v := reflect.New(elem.Elem())
		if err := jsonv2.Unmarshal(raw, v.Interface()); err != nil {
			return err
		}
		out.Index(i).Set(v)
	}
	list.Elem().Set(out)
	return nil
}
