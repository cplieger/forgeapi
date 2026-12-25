package giteatest

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// gateCall is one request a gate case sends: its method, its path below the
// API root, its token, none where "", and its body.
type gateCall struct{ method, path, token, body string }

// gateDo is f's answer to call.
func gateDo(t *testing.T, f *Fake, call gateCall) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), call.method, f.mount+restRoot+call.path, strings.NewReader(call.body))
	if call.token != "" {
		req.Header.Set("Authorization", call.token)
	}
	got := httptest.NewRecorder()
	f.serve(got, req)
	return got
}

// TestEveryRepositoryRouteAnswersOnlyACallerTheRepositoryIsVisibleTo walks
// every route the fake registers under /repos/{owner}/{repo} on both
// products: a repository the fake does not hold answers 404 to a token, and
// a private one answers 404 to an anonymous caller, a write included, as
// both products assign the repository before a route's own token check;
// neither reaches a route or the miss. A token on the private repository
// and an anonymous caller on a public one reach the route their request
// fills, which proves the dispatch, not the route's answer.
func TestEveryRepositoryRouteAnswersOnlyACallerTheRepositoryIsVisibleTo(t *testing.T) {
	const body = `{"title":"t","head":"main","base":"main","tag_name":"v9","state":"success"}`
	for _, p := range []forgeapi.Product{forgeapi.ProductGitea, forgeapi.ProductForgejo} {
		f := New(t, p)
		f.AddRepo(&Repo{ID: 4, Owner: "example", Name: "private", Private: true, DefaultBranch: "main"})
		f.AddRepo(&Repo{ID: 5, Owner: "example", Name: "public", DefaultBranch: "main"})
		routes := f.mux.Under(repoRoot)
		if len(routes) < 29 {
			t.Fatalf("Setup: the route table holds %d repository routes, want at least 29", len(routes))
		}
		for _, pattern := range routes {
			for _, test := range []struct{ caller, repo, token string }{
				{"a token", "missing", "token example"},
				{"no token", "private", ""},
			} {
				method, path := seam.Fill(pattern, map[string]string{"owner": "example", "repo": test.repo})
				before := f.mux.Served()
				if got := gateDo(t, f, gateCall{method: method, path: path, token: test.token, body: body}); got.Code != http.StatusNotFound || f.mux.Served() != before {
					t.Errorf("%v: %s %s as %s = %d %s, served %d times past the gate, want 404 from the gate", p, method, path, test.caller, got.Code, got.Body, f.mux.Served()-before)
				}
			}
			for _, allowed := range []struct{ caller, repo, token string }{
				{"a token", "private", "token example"},
				{"no token", "public", ""},
			} {
				method, path := seam.Fill(pattern, map[string]string{"owner": "example", "repo": allowed.repo})
				before := f.mux.Reached(pattern)
				if got := gateDo(t, f, gateCall{method: method, path: path, token: allowed.token, body: body}); f.mux.Reached(pattern) != before+1 {
					t.Errorf("%v: %s %s as %s = %d %s without reaching %s", p, method, path, allowed.caller, got.Code, got.Body, pattern)
				}
			}
		}
	}
}

// The issue search is routed past the repository gate by its GET pattern,
// which serves HEAD too, so another method on a repository named
// issues/search is that repository's, which a private one answers an
// anonymous caller 404.
func TestOnlyTheIssueSearchsMethodPassesTheGate(t *testing.T) {
	for _, p := range []forgeapi.Product{forgeapi.ProductGitea, forgeapi.ProductForgejo} {
		f := New(t, p)
		f.AddRepo(&Repo{ID: 4, Owner: "issues", Name: "search", Private: true, DefaultBranch: "main"})
		if got := gateDo(t, f, gateCall{method: http.MethodPatch, path: "/repos/issues/search", token: "", body: `{"description":"d"}`}); got.Code != http.StatusNotFound {
			t.Errorf("%v: PATCH /repos/issues/search with no token = %d %s, want the private repository's 404", p, got.Code, got.Body)
		}
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			if got := gateDo(t, f, gateCall{method: method, path: "/repos/issues/search", token: ""}); got.Code != http.StatusUnauthorized {
				t.Errorf("%v: %s /repos/issues/search with no token = %d %s, want the search's 401", p, method, got.Code, got.Body)
			}
		}
	}
}
