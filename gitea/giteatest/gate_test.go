package giteatest

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// gateDo is f's answer to method on path below the API root under token,
// none where "", with body.
func gateDo(t *testing.T, f *Fake, method, path, token, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, f.mount+restRoot+path, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", token)
	}
	got := httptest.NewRecorder()
	f.serve(got, req)
	return got
}

// TestEveryRepositoryRouteAnswersOnlyACallerTheRepositoryIsVisibleTo walks
// every route the fake registers under /repos/{owner}/{repo} on both
// products: a repository the fake does not hold answers 404 to a token, and
// a private one answers 404 to an anonymous caller, a write included, as
// both products assign the repository before a route's own token check.
// Neither reaches a route of the table, while the same route serves a token
// on the private repository.
func TestEveryRepositoryRouteAnswersOnlyACallerTheRepositoryIsVisibleTo(t *testing.T) {
	const body = `{"title":"t","head":"main","base":"main","tag_name":"v9","state":"success"}`
	for _, p := range []forgeapi.Product{forgeapi.ProductGitea, forgeapi.ProductForgejo} {
		f := New(t, p)
		f.AddRepo(&Repo{ID: 4, Owner: "example", Name: "private", Private: true, DefaultBranch: "main"})
		routes := f.mux.Under(repoRoot)
		if len(routes) < 40 {
			t.Fatalf("Setup: the route table holds %d repository routes", len(routes))
		}
		every := f.mux.Under("")
		reached := func() (n int64) {
			for _, pattern := range every {
				n += f.mux.Reached(pattern)
			}
			return n
		}
		for _, pattern := range routes {
			for _, test := range []struct{ caller, repo, token string }{
				{"a token", "missing", "token example"},
				{"no token", "private", ""},
			} {
				method, path := seam.Fill(pattern, map[string]string{"owner": "example", "repo": test.repo})
				before := reached()
				if got := gateDo(t, f, method, path, test.token, body); got.Code != http.StatusNotFound || reached() != before {
					t.Errorf("%v: %s %s as %s = %d %s, reaching %d routes, want 404 from the gate", p, method, path, test.caller, got.Code, got.Body, reached()-before)
				}
			}
			method, path := seam.Fill(pattern, map[string]string{"owner": "example", "repo": "private"})
			before := f.mux.Reached(pattern)
			if got := gateDo(t, f, method, path, "token example", body); f.mux.Reached(pattern) != before+1 {
				t.Errorf("%v: %s %s as a token = %d %s without reaching %s", p, method, path, got.Code, got.Body, pattern)
			}
		}
	}
}

// The issue search is routed past the repository gate for its one method,
// GET, so another method on a repository named issues/search is that
// repository's, which a private one answers an anonymous caller 404.
func TestOnlyTheIssueSearchsMethodPassesTheGate(t *testing.T) {
	for _, p := range []forgeapi.Product{forgeapi.ProductGitea, forgeapi.ProductForgejo} {
		f := New(t, p)
		f.AddRepo(&Repo{ID: 4, Owner: "issues", Name: "search", Private: true, DefaultBranch: "main"})
		if got := gateDo(t, f, http.MethodPatch, "/repos/issues/search", "", `{"description":"d"}`); got.Code != http.StatusNotFound {
			t.Errorf("%v: PATCH /repos/issues/search with no token = %d %s, want the private repository's 404", p, got.Code, got.Body)
		}
		if got := gateDo(t, f, http.MethodGet, "/repos/issues/search", "", ""); got.Code != http.StatusUnauthorized {
			t.Errorf("%v: GET /repos/issues/search with no token = %d %s, want the search's 401", p, got.Code, got.Body)
		}
	}
}
