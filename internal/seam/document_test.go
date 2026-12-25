package seam_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/seam"
	"github.com/cplieger/forgeapi/v3/internal/spec"
)

// The document test rows: a list read, a repeated alias read whose aliases
// may be absent, a mutation and a GitLab list read.
var (
	opDocList     = "seamtest.DocList"
	opDocAliases  = "seamtest.DocAliases"
	opDocMutation = "seamtest.DocMutation"
	opDocParts    = "seamtest.DocParts"
	opDocSecret   = "seamtest.DocSecret"
	opDocSlots    = "seamtest.DocSlots"
	opDocWrite    = "seamtest.DocWrite"
)

func init() {
	doc := func(name, text string, scope spec.Scope, exchange spec.Exchange, pool string) spec.Row {
		replay := spec.ReplayRead
		if exchange == spec.ExchangeWrite {
			replay = spec.ReplayNone
		}
		return spec.Row{
			Name: name, Exchange: exchange, Replay: replay, Credential: spec.CredentialRequired, Pool: pool,
			Estimate: 1, Points: 1, Redirect: spec.RedirectNone, Document: true, Text: text, Scope: scope,
		}
	}
	list := doc("DocList", `query DocList($owner: String!, $name: String!, $first: Int!) {
  rateLimit { cost }
  repository(owner: $owner, name: $name) { databaseId nameWithOwner things(first: $first) { name } }
}`, spec.ScopeList, spec.ExchangeRead, spec.PoolCore)
	aliases := doc("DocAliases", `query DocAliases($owner: String!, $name: String!, {repeat-vars}) {
  rateLimit { cost }
  repository(owner: $owner, name: $name) { databaseId nameWithOwner
{repeat}
  }
}`, spec.ScopeSingle, spec.ExchangeRead, spec.PoolCore)
	aliases.Absent = []string{"repository.pr{i}"}
	aliases.Repeat = &spec.Repeat{Parent: "repository", Block: "pr{i}: pullRequest(number: $n{i}) { number }", Var: "n", Max: 3}
	mutation := doc("DocMutation", `mutation DocMutation($id: ID!) { doThing(input: {id: $id}) { thing { name } } }`, spec.ScopeNone, spec.ExchangeWrite, spec.PoolCore)
	hosted := doc("DocHosted", `query DocHosted { rateLimit { cost } viewer { login } }`, spec.ScopeNone, spec.ExchangeRead, spec.PoolCore)
	hosted.HostedOnly = true
	floored := doc("DocFloored", `query DocFloored { rateLimit { cost } viewer { login } }`, spec.ScopeNone, spec.ExchangeRead, spec.PoolCore)
	floored.Floor = "3.19"
	gitlab := doc("DocList", `query DocList($fullPath: ID!) { project(fullPath: $fullPath) { id fullPath } }`, spec.ScopeList, spec.ExchangeRead, spec.PoolGitLabAPI)
	gitlab.Points = 0
	secret := doc("DocSecret", `query DocSecret($fullPath: ID!) { project(fullPath: $fullPath) { id fullPath thing { name } } }`, spec.ScopeSingle, spec.ExchangeRead, spec.PoolGitLabAPI)
	secret.Points, secret.Dropped = 0, []string{"details"}
	slots := doc("DocSlots", `query DocSlots { things({state}, {kind}) { name } }`, spec.ScopeNone, spec.ExchangeRead, spec.PoolGitLabAPI)
	slots.Points = 0
	slots.Slots = []spec.Slot{
		{Name: "state", Arg: "state", List: true, Members: []string{"OPEN", "SHUT", "GONE"}, Default: []string{"OPEN"}},
		{Name: "kind", Arg: "kind", Members: []string{"A", "B"}},
	}
	write := doc("DocWrite", `mutation DocWrite { change(input: {{node}}) { errors } }`, spec.ScopeNone, spec.ExchangeWrite, spec.PoolGitLabAPI)
	write.Points = 0
	write.Slots = []spec.Slot{{Name: "node", Arg: "id", GlobalID: "gid://gitlab/Thing/"}}
	entry := func(method string, p spec.Product, rows ...spec.Row) spec.Entry {
		_, op, _ := strings.Cut(method, ".")
		return spec.Entry{
			Method: method, Package: pkgSeam, Product: p, Support: spec.Supported,
			Variants: []spec.Variant{{Name: op, Row: rows[0].Name}}, Rows: rows, Requests: spec.Requests{Min: 1, Max: 1},
		}
	}
	spec.Table = append(spec.Table,
		entry(opDocList, spec.GitHub, list),
		entry(opDocAliases, spec.GitHub, aliases),
		entry(opDocMutation, spec.GitHub, mutation),
		entry(opDocParts, spec.GitHub, floored, hosted),
		entry(opDocList, spec.GitLab, gitlab),
		entry(opDocSecret, spec.GitLab, secret),
		entry(opDocSlots, spec.GitLab, slots),
		entry(opDocWrite, spec.GitLab, write),
	)
}

// The document routes: github.com's beside its API root, GitLab's beside
// /api/v4.
const (
	docRoute   = "POST /graphql"
	gitlabDocs = "POST /api/graphql"
)

func docRef(sel string) forgeapi.RepoRef {
	return forgeapi.RepoRef{Family: forgeapi.FamilyGitHub, Selector: sel, DisplayPath: sel}
}

type pull struct {
	Number int `json:"number"`
}

// The envelope rule (a) to (d): a NOT_FOUND at a declared absence path
// with null data there is an answer; every other entry fails the exchange
// and decodes nothing; a mutation that ran is never a refusal.
func TestTheEnvelopeRule(t *testing.T) {
	const repo = `"repository":{"databaseId":7,"nameWithOwner":"o/r",`
	for _, test := range []struct {
		name, body string
		op         string
		code       string
		kind       forgeapi.ErrorKind
		nils       []bool
	}{
		{
			name: "absent_alias_is_an_answer", op: opDocAliases,
			body: `{"data":{` + repo + `"pr0":{"number":1},"pr1":null,"pr2":{"number":3}}},"errors":[{"type":"NOT_FOUND","path":["repository","pr1"],"message":"Could not resolve to a PullRequest with the number of 2."}]}`,
			nils: []bool{false, true, false},
		},
		{
			name: "not_found_at_the_root", op: opDocAliases, kind: forgeapi.KindUpstream,
			body: `{"data":{"repository":null},"errors":[{"type":"NOT_FOUND","path":["repository"],"message":"Could not resolve to a Repository with the name 'o/r'."}]}`,
		},
		{
			name: "not_found_with_data_at_its_path", op: opDocAliases, kind: forgeapi.KindUpstream,
			body: `{"data":{` + repo + `"pr0":{"number":1},"pr1":{"number":2},"pr2":null}},"errors":[{"type":"NOT_FOUND","path":["repository","pr1"],"message":"x"}]}`,
		},
		{
			name: "forbidden_under_one_alias", op: opDocAliases, kind: forgeapi.KindForbidden,
			body: `{"data":{` + repo + `"pr0":{"number":1},"pr1":null,"pr2":null}},"errors":[{"type":"FORBIDDEN","path":["repository","pr1"],"message":"Resource not accessible by integration"}]}`,
		},
		{
			name: "rate_limited", op: opDocList, kind: forgeapi.KindRateLimited,
			body: `{"data":null,"errors":[{"type":"RATE_LIMITED","message":"API rate limit exceeded for user ID 1."}]}`,
		},
		{
			name: "another_entry", op: opDocList, kind: forgeapi.KindUpstream,
			body: `{"data":{` + repo + `"things":null}},"errors":[{"type":"MAX_NODE_LIMIT_EXCEEDED","path":["repository","things"],"message":"resource limits were exceeded"}]}`,
		},
		{
			name: "mutation_ran_with_an_error", op: opDocMutation, code: forgeapi.CodeOutcomeUnknown, kind: forgeapi.KindTransient,
			body: `{"data":{"doThing":null},"errors":[{"type":"UNPROCESSABLE","path":["doThing"],"message":"Pull request is in clean status"}]}`,
		},
		{
			name: "absent_path_under_null_data", op: opDocAliases, kind: forgeapi.KindUpstream,
			body: `{"data":null,"errors":[{"type":"NOT_FOUND","path":["repository","pr1"],"message":"Could not resolve to a PullRequest with the number of 2."}]}`,
		},
		{
			name: "absent_path_with_data_omitted", op: opDocAliases, kind: forgeapi.KindUpstream,
			body: `{"errors":[{"type":"NOT_FOUND","path":["repository","pr1"],"message":"Could not resolve to a PullRequest with the number of 2."}]}`,
		},
		{
			name: "mutation_ran_data_null", op: opDocMutation, code: forgeapi.CodeOutcomeUnknown, kind: forgeapi.KindTransient,
			body: `{"data":null,"errors":[{"type":"FORBIDDEN","message":"Resource not accessible"}]}`,
		},
		{
			name: "mutation_error_below_the_root", op: opDocMutation, code: forgeapi.CodeOutcomeUnknown, kind: forgeapi.KindTransient,
			body: `{"data":{"doThing":{"thing":null}},"errors":[{"type":"NOT_FOUND","path":["doThing","thing"],"message":"Could not resolve to a node"}]}`,
		},
		{
			name: "mutation_never_executed", op: opDocMutation, kind: forgeapi.KindUpstream,
			body: `{"errors":[{"message":"Variable $id of type ID! was provided invalid value"}]}`,
		},
		{
			name: "mutation_limited_beside_data", op: opDocMutation, code: forgeapi.CodeOutcomeUnknown, kind: forgeapi.KindTransient,
			body: `{"data":{"doThing":{"thing":{"name":"x"}}},"errors":[{"type":"RATE_LIMITED","message":"API rate limit exceeded"}]}`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := githubFake(t, map[string]reply{docRoute: {body: test.body}})
			conn := openDotCom(t, f)
			var err error
			var aliases []*pull
			switch test.op {
			case opDocAliases:
				_, err = conn.Document(t.Context(), seam.Lookup(pkgSeam, test.op), &seam.Doc{Repo: docRef("o/r"), Repeat: []int{1, 2, 3}}, &aliases)
			case opDocList:
				_, err = conn.Document(t.Context(), seam.Lookup(pkgSeam, test.op), &seam.Doc{Repo: docRef("o/r"), Vars: map[string]any{"first": 10}}, &json.RawMessage{})
			default:
				_, err = conn.Document(t.Context(), seam.Lookup(pkgSeam, test.op), &seam.Doc{Vars: map[string]any{"id": "X"}}, &json.RawMessage{})
			}
			if test.kind == 0 {
				if err != nil || len(aliases) != len(test.nils) {
					t.Fatalf("Document = %v with %d aliases, want an answer of %d", err, len(aliases), len(test.nils))
				}
				for i, isNil := range test.nils {
					if (aliases[i] == nil) != isNil || (!isNil && aliases[i].Number != i+1) {
						t.Errorf("alias %d = %+v, want nil %v", i, aliases[i], isNil)
					}
				}
				return
			}
			e := asError(t, err)
			if e.Kind != test.kind || (test.code != "" && e.Code != test.code) || aliases != nil {
				t.Errorf("Document = %v (kind %s, code %s), want kind %s code %q and nothing decoded", err, e.Kind, e.Code, test.kind, test.code)
			}
		})
	}
}

func TestADocumentTakesOnlyWhatItsRowDeclares(t *testing.T) {
	for name, test := range map[string]struct {
		op string
		d  seam.Doc
	}{
		"repository_on_a_mutation":    {op: opDocMutation, d: seam.Doc{Repo: docRef("o/r"), Vars: map[string]any{"id": "X"}}},
		"repository_id_on_a_mutation": {op: opDocMutation, d: seam.Doc{RepoForgeID: 7, Vars: map[string]any{"id": "X"}}},
		"undeclared_variable":         {op: opDocList, d: seam.Doc{Repo: docRef("o/r"), Vars: map[string]any{"after": "x"}}},
		"no_repository":               {op: opDocList, d: seam.Doc{Vars: map[string]any{"first": 1}}},
		"repeat_over_its_maximum":     {op: opDocAliases, d: seam.Doc{Repo: docRef("o/r"), Repeat: []int{1, 2, 3, 4}}},
		"repeat_on_a_plain_row":       {op: opDocList, d: seam.Doc{Repo: docRef("o/r"), Repeat: []int{1}}},
		"another_familys_repository":  {op: opDocList, d: seam.Doc{Repo: forgeapi.RepoRef{Family: forgeapi.FamilyGitLab, Selector: "g/p"}, Vars: map[string]any{"first": 1}}},
		"a_selector_walking_out":      {op: opDocList, d: seam.Doc{Repo: docRef("o/.."), Vars: map[string]any{"first": 1}}},
	} {
		t.Run(name, func(t *testing.T) {
			f := githubFake(t, map[string]reply{})
			conn := openDotCom(t, f)
			before := len(f.arrivals())
			_, err := conn.Document(t.Context(), seam.Lookup(pkgSeam, test.op), &test.d, nil)
			want := forgeapi.CodeRequestInvalid
			if test.d.Repo.Family == forgeapi.FamilyGitLab || strings.Contains(test.d.Repo.Selector, "..") {
				want = forgeapi.CodeRepoRefInvalid
			}
			if e := asError(t, err); e.Code != want || len(f.arrivals()) != before {
				t.Errorf("Document = %v after %d requests, want %s with nothing sent", err, len(f.arrivals())-before, want)
			}
		})
	}
}

// The repeated block is bound as Int! variables, never spliced into the
// text, and its aliases are named by index.
func TestARepeatedBlockBindsEachValueAsAVariable(t *testing.T) {
	f := githubFake(t, map[string]reply{docRoute: {body: `{"data":{"repository":{"databaseId":7,"nameWithOwner":"o/r","pr0":{"number":40},"pr1":{"number":41}}}}`}})
	conn := openDotCom(t, f)
	var aliases []*pull
	if _, err := conn.Document(t.Context(), seam.Lookup(pkgSeam, opDocAliases), &seam.Doc{Repo: docRef("o/r"), Repeat: []int{40, 41}}, &aliases); err != nil {
		t.Fatalf("Document = %v", err)
	}
	var sent struct {
		Query string         `json:"query"`
		Vars  map[string]any `json:"variables"`
	}
	arrived := f.arrivals()
	if err := json.Unmarshal([]byte(arrived[len(arrived)-1].body), &sent); err != nil {
		t.Fatalf("Setup: decoding the document: %v", err)
	}
	if !strings.Contains(sent.Query, "pr1: pullRequest(number: $n1)") || !strings.Contains(sent.Query, "$n0: Int!, $n1: Int!") || strings.Contains(sent.Query, "40") ||
		sent.Vars["n0"] != float64(40) || sent.Vars["n1"] != float64(41) || sent.Vars["owner"] != "o" || sent.Vars["name"] != "r" {
		t.Errorf("Document sent %q with %v, want each value an Int! variable and the repository's owner and name", sent.Query, sent.Vars)
	}
}

// The move check: the confirmed id first, then the name, letter case
// aside; a list answers Moved, a single read and a call's later document
// refuse.
func TestADocumentHoldsItsAnswerToTheAddressedRepository(t *testing.T) {
	answer := func(id int, name string) string {
		return `{"data":{"rateLimit":{"cost":1},"repository":{"databaseId":` + itoa(id) + `,"nameWithOwner":"` + name + `","things":[]}}}`
	}
	for _, test := range []struct {
		name, body string
		d          seam.Doc
		moved      bool
		refused    bool
		forgeID    int64
	}{
		{name: "case_only", body: answer(7, "O/R"), d: seam.Doc{Repo: docRef("o/r")}},
		{name: "renamed_list", body: answer(7, "o/renamed"), d: seam.Doc{Repo: docRef("o/r")}, moved: true, forgeID: 7},
		{name: "renamed_later_document", body: answer(7, "o/renamed"), d: seam.Doc{Repo: docRef("o/r"), Later: true}, refused: true, forgeID: 7},
		{name: "replaced", body: answer(8, "o/r"), d: seam.Doc{Repo: docRef("o/r"), RepoForgeID: 7}, refused: true, forgeID: 7},
		{name: "replaced_and_renamed", body: answer(8, "o/renamed"), d: seam.Doc{Repo: docRef("o/r"), RepoForgeID: 7}, refused: true, forgeID: 7},
		{name: "confirmed", body: answer(7, "o/r"), d: seam.Doc{Repo: docRef("o/r"), RepoForgeID: 7}},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := githubFake(t, map[string]reply{docRoute: {body: test.body}})
			conn := openDotCom(t, f)
			test.d.Vars = map[string]any{"first": 1}
			a, err := conn.Document(t.Context(), seam.Lookup(pkgSeam, opDocList), &test.d, &json.RawMessage{})
			switch {
			case test.refused:
				if e := asError(t, err); e.Kind != forgeapi.KindMoved || e.Code != forgeapi.CodeRepoRefStale || e.Moved == nil || e.Moved.ForgeID != test.forgeID {
					t.Errorf("Document = %v, want moved naming %d", err, test.forgeID)
				}
			case err != nil:
				t.Fatalf("Document = %v", err)
			case test.moved != (a.Moved != nil):
				t.Errorf("Document moved = %+v, want moved %v", a.Moved, test.moved)
			case test.moved && (a.Moved.ForgeID != test.forgeID || a.Moved.To == nil || a.Moved.To.Ref.Selector != "o/renamed"):
				t.Errorf("Document moved = %+v, want id %d and the new home", a.Moved, test.forgeID)
			case a.RepoForgeID != 7:
				t.Errorf("Document RepoForgeID = %d, want the answered repository's 7", a.RepoForgeID)
			}
		})
	}
}

// On a single read a case-only difference answers and a rename refuses,
// since no single read carries a move.
func TestASingleDocumentRefusesARename(t *testing.T) {
	answer := func(name string) string {
		return `{"data":{"rateLimit":{"cost":1},"repository":{"databaseId":7,"nameWithOwner":"` + name + `","pr0":{"number":1}}}}`
	}
	for _, test := range []struct {
		name, body string
		refused    bool
	}{
		{name: "case_only", body: answer("Cplieger/Forgeapi-Sandbox")},
		{name: "renamed", body: answer("cplieger/renamed"), refused: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := githubFake(t, map[string]reply{docRoute: {body: test.body}})
			conn := openDotCom(t, f)
			var aliases []*pull
			a, err := conn.Document(t.Context(), seam.Lookup(pkgSeam, opDocAliases), &seam.Doc{Repo: docRef("cplieger/forgeapi-sandbox"), Repeat: []int{1}}, &aliases)
			if test.refused {
				if e := asError(t, err); e.Kind != forgeapi.KindMoved || e.Code != forgeapi.CodeRepoRefStale || e.Moved == nil || e.Moved.ForgeID != 7 || aliases != nil {
					t.Errorf("Document = %v, want moved naming 7 and nothing decoded", err)
				}
				return
			}
			if err != nil || a.Moved != nil || len(aliases) != 1 || aliases[0] == nil {
				t.Errorf("Document = (%+v, %v) with %v, want the answer from the addressed reference", a, err, aliases)
			}
		})
	}
}

// GitLab's fine-grained denial is the base's answer before the envelope
// rule, and a project's global id is its forge id.
func TestAGitLabDocumentAnswersTheBasesDenialFirst(t *testing.T) {
	f := newFake(t, gitlabWitness, map[string]reply{
		"GET /api/v4/metadata": {body: `{"version":"19.6.3-ee","enterprise":true}`},
		gitlabDocs:             {body: `{"data":{"project":null},"errors":[{"message":"Access denied: This operation requires a fine-grained personal access token with the following project permissions: [Vulnerability: Read]."}]}`},
	})
	conn, _ := open(t, f, forgeapi.FamilyGitLab)
	ref := forgeapi.RepoRef{Family: forgeapi.FamilyGitLab, Selector: "g/p"}
	_, err := conn.Document(t.Context(), seam.Lookup(pkgSeam, opDocList), &seam.Doc{Repo: ref}, &json.RawMessage{})
	if e := asError(t, err); e.Kind != forgeapi.KindForbidden || e.Code != forgeapi.CodeScopeInsufficient || len(e.Needs) != 1 || e.Needs[0] != "Vulnerability: Read" {
		t.Errorf("Document = %v, want the fine-grained denial naming Vulnerability: Read", err)
	}
	bare := newFake(t, gitlabWitness, map[string]reply{
		"GET /api/v4/metadata": {body: `{"version":"19.6.3-ee","enterprise":true}`},
		gitlabDocs:             {body: `{"errors":[{"message":"Access denied: This operation requires a fine-grained personal access token with the following project permissions: [Vulnerability: Read]."}]}`},
	})
	conn, _ = open(t, bare, forgeapi.FamilyGitLab)
	_, err = conn.Document(t.Context(), seam.Lookup(pkgSeam, opDocList), &seam.Doc{Repo: ref}, &json.RawMessage{})
	if e := asError(t, err); e.Kind != forgeapi.KindForbidden || e.Code != forgeapi.CodeScopeInsufficient || len(e.Needs) != 1 {
		t.Errorf("Document with no data = %v, want the fine-grained denial", err)
	}
	moved := newFake(t, gitlabWitness, map[string]reply{
		"GET /api/v4/metadata": {body: `{"version":"19.6.3-ee","enterprise":true}`},
		gitlabDocs:             {body: `{"data":{"project":{"id":"gid://gitlab/Project/42","fullPath":"g/renamed"}}}`, status: http.StatusOK},
	})
	conn, _ = open(t, moved, forgeapi.FamilyGitLab)
	a, err := conn.Document(t.Context(), seam.Lookup(pkgSeam, opDocList), &seam.Doc{Repo: ref, RepoForgeID: 42}, &json.RawMessage{})
	if err != nil || a.Moved == nil || a.Moved.ForgeID != 42 {
		t.Errorf("Document = (%+v, %v), want the project moved, id 42", a, err)
	}
}

// A row's drop list binds the extension's own answer type, refused before
// any request where it can read a dropped member; the base reads the
// envelope raw, so a row that drops a member still answers.
func TestADocumentRefusesAnAnswerTypeThatReadsADroppedMember(t *testing.T) {
	f := newFake(t, gitlabWitness, map[string]reply{
		gitlabDocs: {body: `{"data":{"project":{"id":"gid://gitlab/Project/42","fullPath":"g/p","thing":{"name":"n","details":"s3cret"}}}}`},
	})
	conn, _ := open(t, f, forgeapi.FamilyGitLab)
	ref := forgeapi.RepoRef{Family: forgeapi.FamilyGitLab, Selector: "g/p"}
	before := len(f.arrivals())
	var open json.RawMessage
	if _, err := conn.Document(t.Context(), seam.Lookup(pkgSeam, opDocSecret), &seam.Doc{Repo: ref}, &open); asError(t, err).Code != forgeapi.CodeRequestInvalid || len(f.arrivals()) != before {
		t.Errorf("Document into a raw message = %v after %d requests, want refused with nothing sent", err, len(f.arrivals())-before)
	}
	var named struct {
		Project struct {
			Thing struct {
				Name string `json:"name"`
			} `json:"thing"`
		} `json:"project"`
	}
	if _, err := conn.Document(t.Context(), seam.Lookup(pkgSeam, opDocSecret), &seam.Doc{Repo: ref}, &named); err != nil || named.Project.Thing.Name != "n" {
		t.Errorf("Document = (%+v, %v), want the named member read", named, err)
	}
}

// GitLab's full-path loader answers null for a path naming no project the
// credential sees (lib/gitlab/graphql/loaders/full_path_model_loader.rb).
func TestAGitLabDocumentAnswersANullProjectAsNotVisible(t *testing.T) {
	f := newFake(t, gitlabWitness, map[string]reply{gitlabDocs: {body: `{"data":{"project":null}}`}})
	conn, _ := open(t, f, forgeapi.FamilyGitLab)
	ref := forgeapi.RepoRef{Family: forgeapi.FamilyGitLab, Selector: "g/p"}
	_, err := conn.Document(t.Context(), seam.Lookup(pkgSeam, opDocList), &seam.Doc{Repo: ref}, &json.RawMessage{})
	if e := asError(t, err); e.Kind != forgeapi.KindNotFound || e.Code != forgeapi.CodeScopeNotVisible {
		t.Errorf("Document = %v, want not found, scope not visible", err)
	}
	if _, err := conn.Document(t.Context(), seam.Lookup(pkgSeam, opDocList), &seam.Doc{Repo: ref, Variant: "other"}, &json.RawMessage{}); asError(t, err).Code != forgeapi.CodeRequestInvalid {
		t.Errorf("Document with a variant the operation lacks = %v, want request invalid", err)
	}
}

// A GitLab project's id is the number its global id ends in,
// gid://gitlab/Project/<n>, which the answer carries; an id of another form
// is no id, so the answer is refused as one without its id.
func TestAGitLabDocumentReadsTheProjectIDFromItsGlobalID(t *testing.T) {
	ref := forgeapi.RepoRef{Family: forgeapi.FamilyGitLab, Selector: "g/p"}
	for _, test := range []struct {
		name, id string
		want     int64
	}{
		{name: "a_project_id", id: "gid://gitlab/Project/42", want: 42},
		{name: "a_bare_number", id: "42"},
		{name: "a_group_id", id: "gid://gitlab/Group/42"},
		{name: "past_int64", id: "gid://gitlab/Project/9223372036854775808"},
		{name: "none", id: ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newFake(t, gitlabWitness, map[string]reply{gitlabDocs: {body: `{"data":{"project":{"id":"` + test.id + `","fullPath":"g/p"}}}`}})
			conn, _ := open(t, f, forgeapi.FamilyGitLab)
			a, err := conn.Document(t.Context(), seam.Lookup(pkgSeam, opDocList), &seam.Doc{Repo: ref}, &json.RawMessage{})
			if test.want == 0 {
				if e := asError(t, err); e.Kind != forgeapi.KindUpstream || e.Code != forgeapi.CodeValidation {
					t.Errorf("Document = (%+v, %v), want validation", a, err)
				}
				return
			}
			if err != nil || a.RepoForgeID != test.want {
				t.Errorf("Document = (%+v, %v), want RepoForgeID %d", a, err, test.want)
			}
		})
	}
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// A document row only github.com serves, or one under its version floor, is
// refused on GHES as a REST row is: the floor after the version read, with
// nothing of the row's own sent.
func TestADocumentRowIsGatedAsARESTRowIs(t *testing.T) {
	const meta = "GET /api/v3/meta"
	for name, test := range map[string]struct {
		version, row, floor string
		served              bool
	}{
		"hosted_only":       {version: "3.20.0", row: "DocHosted"},
		"below_the_floor":   {version: "3.18.2", row: "DocFloored", floor: "3.19"},
		"at_or_above_floor": {version: "3.19.0", row: "DocFloored", served: true},
	} {
		t.Run(name, func(t *testing.T) {
			f := githubFake(t, map[string]reply{meta: {body: `{"installed_version":"` + test.version + `"}`}, "POST /api/graphql": {body: `{"data":{"viewer":{"login":"x"}}}`}})
			conn, _ := open(t, f, forgeapi.FamilyGitHub)
			_, err := conn.Document(t.Context(), seam.Lookup(pkgSeam, opDocParts), &seam.Doc{Row: test.row}, &json.RawMessage{})
			if test.served {
				if err != nil || f.sent("POST /api/graphql") != 1 {
					t.Errorf("Document = %v after %d documents, want the answer", err, f.sent("POST /api/graphql"))
				}
				return
			}
			e := asError(t, err)
			if e.Kind != forgeapi.KindUnsupported || e.Code != forgeapi.CodeCapabilityUnsupported || e.Evidence.Floor != test.floor {
				t.Errorf("Document = (%v, %q, floor %q), want unsupported, floor %q", e.Kind, e.Code, e.Evidence.Floor, test.floor)
			}
			if n := f.sent("POST /api/graphql"); n != 0 {
				t.Errorf("sent %d documents, want none", n)
			}
		})
	}
}

// sentQuery is the document text of a GraphQL request body.
func sentQuery(t *testing.T, body string) string {
	t.Helper()
	var b struct {
		Query string `json:"query"`
	}
	if err := json.Unmarshal([]byte(body), &b); err != nil {
		t.Fatalf("the document body %q: %v", body, err)
	}
	return b.Query
}

// A slot is written as a literal from the call's values, its default where
// the call names none and nothing where it has none.
func TestASlotIsWrittenAsALiteral(t *testing.T) {
	for _, tc := range []struct {
		slots map[string][]string
		name  string
		want  string
	}{
		{name: "defaults", want: `things(state: [OPEN], ) { name }`},
		{name: "values", slots: map[string][]string{"state": {"SHUT", "GONE"}, "kind": {"B"}}, want: `things(state: [SHUT, GONE], kind: B) { name }`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFake(t, gitlabWitness, map[string]reply{gitlabDocs: {body: `{"data":{"things":[]}}`}})
			conn, _ := open(t, f, forgeapi.FamilyGitLab)
			if _, err := conn.Document(t.Context(), seam.Lookup(pkgSeam, opDocSlots), &seam.Doc{Slots: tc.slots}, &json.RawMessage{}); err != nil {
				t.Fatalf("Document = %v", err)
			}
			got := f.arrivals()
			if q := sentQuery(t, got[len(got)-1].body); !strings.Contains(q, tc.want) {
				t.Errorf("sent %q, want it to hold %q", q, tc.want)
			}
		})
	}
}

func TestASlotValueItsTypeDoesNotTakeIsRefusedBeforeAnyRequest(t *testing.T) {
	for _, tc := range []struct {
		slots map[string][]string
		op    string
		name  string
	}{
		{name: "outside_the_members", op: opDocSlots, slots: map[string][]string{"state": {"OPEN", "open"}}},
		{name: "two_for_one", op: opDocSlots, slots: map[string][]string{"kind": {"A", "B"}}},
		{name: "an_undeclared_slot", op: opDocSlots, slots: map[string][]string{"other": {"A"}}},
		{name: "another_type_of_id", op: opDocWrite, slots: map[string][]string{"node": {"gid://gitlab/Project/1"}}},
		{name: "an_id_with_a_quote", op: opDocWrite, slots: map[string][]string{"node": {`gid://gitlab/Thing/1") { x } #`}}},
		{name: "a_zero_id", op: opDocWrite, slots: map[string][]string{"node": {"gid://gitlab/Thing/0"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFake(t, gitlabWitness, map[string]reply{gitlabDocs: {body: `{"data":{}}`}})
			conn, _ := open(t, f, forgeapi.FamilyGitLab)
			before := len(f.arrivals())
			_, err := conn.Document(t.Context(), seam.Lookup(pkgSeam, tc.op), &seam.Doc{Slots: tc.slots}, &json.RawMessage{})
			if e := asError(t, err); e.Code != forgeapi.CodeRequestInvalid {
				t.Errorf("Document = %v, want request_invalid", e)
			}
			if n := len(f.arrivals()) - before; n != 0 {
				t.Errorf("sent %d requests, want none", n)
			}
		})
	}
}

// GitLab raises these at a mutation's field before its resolver runs
// (lib/gitlab/graphql/authorize/authorize_resource.rb:10-11,
// app/graphql/mutations/base_mutation.rb:10,24-31,55-57 at v19.6.3-ee),
// so the write is refused, never an unknown outcome; any other error beside
// data may have run.
func TestAGitLabMutationRefusedBeforeItRanIsARefusal(t *testing.T) {
	entry := func(message string) string {
		return `{"data":{"change":null},"errors":[{"message":"` + message + `","path":["change"]}]}`
	}
	for _, tc := range []struct {
		name, body, code string
		kind             forgeapi.ErrorKind
	}{
		{name: "resource", body: entry("The resource that you are attempting to access does not exist or you don't have permission to perform this action"), code: forgeapi.CodeAnswerAmbiguous, kind: forgeapi.KindNotFound},
		{name: "read_only", body: entry("You cannot perform write operations on a read-only instance"), kind: forgeapi.KindUpstream},
		{name: "granular", body: entry("Access denied: This operation requires a fine-grained personal access token with the following project permissions: [Thing: Update]."), code: forgeapi.CodeScopeInsufficient, kind: forgeapi.KindForbidden},
		{name: "another_error", body: entry("Internal server error"), code: forgeapi.CodeOutcomeUnknown, kind: forgeapi.KindTransient},
		{name: "resource_with_data_at_its_path", body: `{"data":{"change":{"errors":[]}},"errors":[{"message":"The resource that you are attempting to access does not exist or you don't have permission to perform this action","path":["change"]}]}`, code: forgeapi.CodeOutcomeUnknown, kind: forgeapi.KindTransient},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFake(t, gitlabWitness, map[string]reply{gitlabDocs: {body: tc.body}})
			conn, _ := open(t, f, forgeapi.FamilyGitLab)
			_, err := conn.Document(t.Context(), seam.Lookup(pkgSeam, opDocWrite), &seam.Doc{Slots: map[string][]string{"node": {"gid://gitlab/Thing/5"}}}, &json.RawMessage{})
			if e := asError(t, err); e.Code != tc.code || e.Kind != tc.kind {
				t.Errorf("Document = %v (%v), want %q, %v", e, e.Kind, tc.code, tc.kind)
			}
		})
	}
}
