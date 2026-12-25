package gen

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3/internal/gitlabwire"
	"github.com/cplieger/forgeapi/v3/internal/spec"
)

// gitlabScalars is GraphQL's built-in scalars, the only types a GitLab
// seam document's variables declare, so a renamed GitLab type never fails
// a document at validation.
var gitlabScalars = []string{"ID", "String", "Int", "Float", "Boolean"}

// documentRowFault is what a document row of product p breaks: a mutation
// declared other than a write or a query declared a write, a GitHub query
// without rateLimit { cost } or a mutation with it, a repository-scoped
// GitHub row that does not select the name and the id the move check
// compares, a mutation that names a repository, a document that selects a
// field its row drops, or a GitLab seam document whose variable is not a
// built-in scalar.
func documentRowFault(p spec.Product, row *spec.Row) error {
	text := widest(row)
	if base, ok := documents[row.Name]; ok && row.Text == "" && p == spec.GitHub {
		text = base
	}
	if !row.Document || text == "" {
		return nil
	}
	toks := tokens(text)
	mutation := len(toks) > 0 && toks[0] == "mutation"
	costed := slices.Contains(toks, "rateLimit") && slices.Contains(toks, "cost")
	switch {
	case mutation != (row.Exchange == spec.ExchangeWrite):
		return fmt.Errorf("a %s document declared a %s exchange", toks[0], row.Exchange)
	case p == spec.GitHub && mutation == costed:
		return errors.New("a GitHub query selects rateLimit { cost } and a mutation, whose root has no such field, does not")
	case row.Exchange == spec.ExchangeWrite && row.Scope != spec.ScopeNone:
		return errors.New("a mutation addresses its node by id and names no repository")
	case p == spec.GitHub && row.Scope != spec.ScopeNone && (!slices.Contains(toks, "nameWithOwner") || !slices.Contains(toks, "databaseId")):
		return errors.New("a repository-scoped document selects nameWithOwner and databaseId")
	case p == spec.GitLab && row.Scope != spec.ScopeNone && (!slices.Contains(toks, "fullPath") || !slices.Contains(toks, "id")):
		return errors.New("a project-scoped document selects id and fullPath")
	}
	for _, d := range row.Dropped {
		if slices.Contains(toks, d) {
			return fmt.Errorf("the document selects %s, which its row drops", d)
		}
	}
	if p != spec.GitLab {
		return nil
	}
	for i := 0; i+2 < len(toks); i++ {
		if !strings.HasPrefix(toks[i], "$") || toks[i+1] != ":" {
			continue
		}
		j := i + 2
		for j < len(toks) && toks[j] == "[" {
			j++
		}
		if j < len(toks) && !slices.Contains(gitlabScalars, toks[j]) {
			return fmt.Errorf("variable %s is a %s, not a built-in scalar", toks[i], toks[j])
		}
	}
	return nil
}

func TestEveryDocumentRowHoldsItsScope(t *testing.T) {
	for i := range spec.Table {
		e := &spec.Table[i]
		for j := range e.Rows {
			if err := documentRowFault(e.Product, &e.Rows[j]); err != nil {
				t.Errorf("%s on %s, row %q: %v", e.Method, e.Product, e.Rows[j].Name, err)
			}
		}
	}
	doc := func(scope spec.Scope, exchange spec.Exchange, text string, dropped ...string) *spec.Row {
		return &spec.Row{Name: "Probe", Document: true, Exchange: exchange, Scope: scope, Text: text, Dropped: dropped}
	}
	for name, test := range map[string]struct {
		p   spec.Product
		row *spec.Row
	}{
		"github_list_without_the_id":    {spec.GitHub, doc(spec.ScopeList, spec.ExchangeRead, `query P($owner: String!, $name: String!) { rateLimit { cost } repository(owner: $owner, name: $name) { nameWithOwner } }`)},
		"github_single_without_a_name":  {spec.GitHub, doc(spec.ScopeSingle, spec.ExchangeRead, `query P($owner: String!, $name: String!) { rateLimit { cost } repository(owner: $owner, name: $name) { databaseId } }`)},
		"mutation_naming_a_repository":  {spec.GitHub, doc(spec.ScopeSingle, spec.ExchangeWrite, `mutation P($id: ID!) { x(input: {id: $id}) { repository { nameWithOwner databaseId } } }`)},
		"a_dropped_field_selected":      {spec.GitHub, doc(spec.ScopeNone, spec.ExchangeRead, `query P { rateLimit { cost } viewer { login secretField } }`, "secretField")},
		"gitlab_enum_variable":          {spec.GitLab, doc(spec.ScopeList, spec.ExchangeRead, `query P($fullPath: ID!, $state: VulnerabilityState) { project(fullPath: $fullPath) { id fullPath } }`)},
		"gitlab_project_without_its_id": {spec.GitLab, doc(spec.ScopeList, spec.ExchangeRead, `query P($fullPath: ID!) { project(fullPath: $fullPath) { fullPath } }`)},
		"mutation_declared_a_read":      {spec.GitLab, doc(spec.ScopeNone, spec.ExchangeRead, `mutation P($id: ID!) { x(input: {id: $id}) { errors } }`)},
		"query_declared_a_write":        {spec.GitLab, doc(spec.ScopeNone, spec.ExchangeWrite, `query P { currentUser { id } }`)},
		"github_query_without_its_cost": {spec.GitHub, doc(spec.ScopeNone, spec.ExchangeRead, `query P { viewer { login } }`)},
		"github_mutation_with_a_cost":   {spec.GitHub, doc(spec.ScopeNone, spec.ExchangeWrite, `mutation P($id: ID!) { rateLimit { cost } x(input: {id: $id}) { clientMutationId } }`)},
	} {
		if documentRowFault(test.p, test.row) == nil {
			t.Errorf("%s: documentRowFault = nil, want the row refused", name)
		}
	}
}

// gitlabSchemaFixture is the GitLab schema the documents are validated
// against, cut from an introspection of gitlab.com to the types they reach.
var gitlabSchemaFixture = filepath.Join("testdata", "gitlab-schema.json")

// gitlabSchema is each type's fields by name and each field's named type.
type gitlabSchema struct {
	Types map[string]map[string]string `json:"types"`
	Note  string                       `json:"//"`
}

// gitlabDocuments is every GitLab document the table sends: the base's and
// each seam row's.
func gitlabDocuments() map[string]string {
	out := map[string]string{}
	for _, d := range []gitlabwire.Document{
		gitlabwire.OwnerLookup, gitlabwire.CurrentNamespace, gitlabwire.PRList, gitlabwire.PRRead, gitlabwire.RerunHead,
		gitlabwire.SetDraft, gitlabwire.RequestChanges, gitlabwire.AddReviewers,
	} {
		out[d.Name] = d.Text
	}
	for i := range spec.Table {
		e := &spec.Table[i]
		for j := range e.Rows {
			if r := &e.Rows[j]; e.Product == spec.GitLab && r.Text != "" {
				out[e.Method+" "+r.Name] = widest(r)
			}
		}
	}
	return out
}

// TestGitLabDocumentsMatchTheSchema walks every GitLab document's
// selections and refuses a field its parent type does not define. Run with
// GITLAB_SCHEMA_CAPTURE naming a gitlab.com introspection answer, it cuts
// the fixture from that capture to the types the documents reach.
func TestGitLabDocumentsMatchTheSchema(t *testing.T) {
	capture := os.Getenv("GITLAB_SCHEMA_CAPTURE")
	schema, err := loadGitLabSchema(capture)
	if err != nil {
		t.Fatalf("Setup: %v (cut it with GITLAB_SCHEMA_CAPTURE=<introspection.json> go test -run TestGitLabDocumentsMatchTheSchema ./internal/gen)", err)
	}
	reached := map[string]bool{}
	for name, text := range gitlabDocuments() {
		for _, problem := range walkDocument(text, schema, reached) {
			t.Errorf("%s: %s", name, problem)
		}
	}
	for _, bad := range []string{
		`query P($fullPath: ID!) { project(fullPath: $fullPath) { id fullPath noSuchField } }`,
		`query P($fullPath: ID!) { project(fullPath: $fullPath) { mergeRequests { nodes { ... on MergeRequest { iid noSuchField } } } } }`,
		`query P { currentUser { renamed: noSuchField } }`,
	} {
		if len(walkDocument(bad, schema, map[string]bool{})) == 0 {
			t.Errorf("walkDocument(%q) found nothing, want noSuchField refused", bad)
		}
	}
	if capture == "" {
		return
	}
	cut := gitlabSchema{Note: "cut from an anonymous introspection of gitlab.com's GraphQL API, read 2026-12-13, to the types the documents reach", Types: map[string]map[string]string{}}
	for name := range reached {
		cut.Types[name] = schema.Types[name]
	}
	b, err := json.MarshalIndent(cut, "", " ")
	if err != nil {
		t.Fatalf("encoding the fixture: %v", err)
	}
	if err := os.WriteFile(gitlabSchemaFixture, append(b, '\n'), 0o600); err != nil {
		t.Fatalf("writing the fixture: %v", err)
	}
}

// loadGitLabSchema reads the fixture, or an introspection capture where
// capture names one.
func loadGitLabSchema(capture string) (gitlabSchema, error) {
	if capture == "" {
		var s gitlabSchema
		b, err := os.ReadFile(gitlabSchemaFixture)
		if err != nil {
			return s, err
		}
		return s, json.Unmarshal(b, &s)
	}
	b, err := os.ReadFile(capture)
	if err != nil {
		return gitlabSchema{}, err
	}
	var in struct {
		Data struct {
			Schema struct {
				Types []struct {
					Name   string `json:"name"`
					Fields []struct {
						Name string          `json:"name"`
						Type json.RawMessage `json:"type"`
					} `json:"fields"`
				} `json:"types"`
			} `json:"__schema"`
		} `json:"data"`
	}
	if err := json.Unmarshal(b, &in); err != nil {
		return gitlabSchema{}, err
	}
	out := gitlabSchema{Types: map[string]map[string]string{}}
	for _, ty := range in.Data.Schema.Types {
		fields := map[string]string{}
		for _, f := range ty.Fields {
			fields[f.Name] = namedType(f.Type)
		}
		out.Types[ty.Name] = fields
	}
	return out, nil
}

// namedType is an introspected type reference's named type, its list and
// non-null wrappers taken off.
func namedType(raw json.RawMessage) string {
	var ref struct {
		Name   *string         `json:"name"`
		OfType json.RawMessage `json:"ofType"`
	}
	if json.Unmarshal(raw, &ref) != nil {
		return ""
	}
	if ref.Name != nil {
		return *ref.Name
	}
	return namedType(ref.OfType)
}

// walkDocument is each field a document selects that its parent type does
// not define, the types it reaches recorded in reached.
func walkDocument(text string, s gitlabSchema, reached map[string]bool) []string {
	toks := tokens(text)
	if len(toks) == 0 {
		return []string{"no document"}
	}
	root := map[string]string{"query": "Query", "mutation": "Mutation"}[toks[0]]
	i := slices.Index(toks, "{")
	if root == "" || i < 0 {
		return []string{"no query or mutation"}
	}
	var problems []string
	walkSelection(toks, i, root, s, reached, &problems)
	return problems
}

// walkSelection walks the selection set opening at toks[open] on type
// parent, and answers the index of its closing brace.
func walkSelection(toks []string, open int, parent string, s gitlabSchema, reached map[string]bool, problems *[]string) int {
	reached[parent] = true
	fields, ok := s.Types[parent]
	if !ok {
		*problems = append(*problems, "type "+parent+" is not in the schema")
	}
	for i := open + 1; i < len(toks); i++ {
		switch tok := toks[i]; {
		case tok == "}":
			return i
		case tok == "..." && i+3 < len(toks) && toks[i+1] == "on":
			i = walkSelection(toks, i+3, toks[i+2], s, reached, problems)
		case isName(tok):
			field := tok
			if i+2 < len(toks) && toks[i+1] == ":" {
				i += 2
				field = toks[i]
			}
			if i+1 < len(toks) && toks[i+1] == "(" {
				i = closing(toks, i+1)
			}
			for i+1 < len(toks) && toks[i+1] == "@" {
				i += 2
				if i+1 < len(toks) && toks[i+1] == "(" {
					i = closing(toks, i+1)
				}
			}
			child, known := fields[field]
			if !known && field != "__typename" && ok {
				*problems = append(*problems, parent+" has no field "+field)
			}
			if i+1 < len(toks) && toks[i+1] == "{" {
				i = walkSelection(toks, i+1, child, s, reached, problems)
			}
		}
	}
	return len(toks)
}

// closing is the index of the bracket closing the one at toks[open].
func closing(toks []string, open int) int {
	depth := 0
	for i := open; i < len(toks); i++ {
		switch toks[i] {
		case "(", "[", "{":
			depth++
		case ")", "]", "}":
			if depth--; depth == 0 {
				return i
			}
		}
	}
	return len(toks)
}

// isName reports a token that names a field.
func isName(tok string) bool {
	return tok != "" && tok[0] != '$' && (tok[0] == '_' || tok[0] >= 'a' && tok[0] <= 'z' || tok[0] >= 'A' && tok[0] <= 'Z')
}
