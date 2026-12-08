package conformance

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v4"
	"github.com/cplieger/forgeapi/v4/internal/spec"
)

// listCall drives one list operation with the options a case names.
type listCall func(ctx context.Context, c *forgeapi.Client, s subject, opts ...forgeapi.ListOption) (any, error)

// lists is every list operation the Client declares, keyed by the table's spelling, so
// a case about the list-option vocabulary can reach each one with options the
// contract's own invoke does not pass.
var lists = map[string]listCall{
	"Client.ListRepos": func(ctx context.Context, c *forgeapi.Client, _ subject, opts ...forgeapi.ListOption) (any, error) {
		return c.ListRepos(ctx, opts...)
	},
}

// entryFor is one product's table entry for one operation.
func entryFor(p spec.Product, method string) (spec.Entry, bool) {
	for _, e := range baseTable() {
		if e.Product == p && e.Method == method {
			return e, true
		}
	}
	return spec.Entry{}, false
}

// requireEntry is entryFor for a case that has nothing to hold without the entry: a
// table that carries no entry for a published operation is the failure itself.
func requireEntry(t *testing.T, p spec.Product, method string) spec.Entry {
	t.Helper()
	e, ok := entryFor(p, method)
	if !ok {
		t.Fatalf("spec.Table carries no %s entry for %s, want one: the operation is published on every product, measured or pending", method, p)
	}
	return e
}

// listAgainst drives one list against the server it is given, with the options the
// case names, after the prelude the operation declares, and answers what the list
// returned and the requests the list itself sent.
func listAgainst(t *testing.T, e spec.Entry, f fixture, opts ...forgeapi.ListOption) (got any, requests []sent, err error) {
	t.Helper()
	srv, rec := newFixtureServer(t, e.Product, f)
	return listOn(t, e, srv, rec, opts...)
}

// listOn is listAgainst over a server the case built itself.
func listOn(t *testing.T, e spec.Entry, srv *httptest.Server, rec *recorder, opts ...forgeapi.ListOption) (got any, requests []sent, err error) {
	t.Helper()
	list, ok := lists[e.Method]
	if !ok {
		t.Fatalf("Setup: %s is not a list this suite drives with options", e.Method)
	}
	conn := forgeapi.Connection{WebBaseURL: srv.URL, APIBaseURL: srv.URL + apiRoot(e.Product)}
	client, err := guard(func() (*forgeapi.Client, error) { return newClient(e.Product, conn, offlineOptions(srv)...) })
	if err != nil {
		t.Fatalf("Setup: %s client: %v", e.Product, err)
	}
	s := canonicalSubject(e.Product)
	if op, declared := operationFor(e.Method); declared {
		if prelude := op.prelude; prelude != "" {
			runPrelude(t, e, prelude, client, s)
		}
	}
	before := rec.count()
	got, err = guard(func() (any, error) { return list(t.Context(), client, s, opts...) })
	return got, withoutSettingsRead(e.Product, rec.since(before)), err
}

// withoutSettingsRead is requests less the API settings read a pinned Gitea-family
// client's first page-numbered list sends before its first page, which the
// list's own case prices; a case driving a list's scope counts the list's pages.
func withoutSettingsRead(p spec.Product, requests []sent) []sent {
	if family(p) == forgeapi.FamilyGitea && len(requests) > 0 && strings.HasSuffix(requests[0].path, "/settings/api") {
		return requests[1:]
	}
	return requests
}

// searchText is every string a document request carries, its query text and every
// variable value, which is where a search's terms can ride.
func searchText(body []byte) string {
	var decoded any
	if err := json.Unmarshal(body, &decoded); err != nil {
		return string(body)
	}
	var out []string
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case string:
			out = append(out, x)
		case map[string]any:
			for _, k := range slices.Sorted(maps.Keys(x)) {
				walk(x[k])
			}
		case []any:
			for _, item := range x {
				walk(item)
			}
		}
	}
	walk(decoded)
	return strings.Join(out, "\n")
}

// checkLocalRefusal holds a refusal the library issues before any request to its
// code and to the local group's reading of the four fields an upstream answer
// writes: no operation, no family, no status and no diagnostic id.
func checkLocalRefusal(t *testing.T, e spec.Entry, code string, err error, requests []sent) {
	t.Helper()
	if len(requests) != 0 {
		t.Errorf("%s on %s sent %d request(s) %v, want 0: the refusal precedes any request", e.Method, e.Product, len(requests), requests)
	}
	var fe *forgeapi.Error
	if !asForgeError(err, &fe) {
		t.Errorf("%s on %s = error %v, want a *forgeapi.Error with code %q", e.Method, e.Product, err, code)
		return
	}
	if fe.Code != code {
		t.Errorf("%s on %s = code %q, want %q", e.Method, e.Product, fe.Code, code)
	}
	if fe.Op != "" {
		t.Errorf("%s on %s = Op %q, want empty: a local refusal precedes the operation", e.Method, e.Product, fe.Op)
	}
	if fe.Family != forgeapi.FamilyUnknown {
		t.Errorf("%s on %s = family %v, want the unknown member: a local refusal names no answering family", e.Method, e.Product, fe.Family)
	}
	if fe.Status != 0 {
		t.Errorf("%s on %s = status %d, want 0: no request was sent", e.Method, e.Product, fe.Status)
	}
	if fe.DiagID != "" {
		t.Errorf("%s on %s = DiagID %q, want empty: a local refusal mints no diagnostic id", e.Method, e.Product, fe.DiagID)
	}
}

// describeRequests is a short rendering of what arrived, for a failure message.
func describeRequests(requests []sent) string {
	out := make([]string, 0, len(requests))
	for _, r := range requests {
		out = append(out, fmt.Sprintf("%s?%s", r, r.query.Encode()))
	}
	return strings.Join(out, ", ")
}
