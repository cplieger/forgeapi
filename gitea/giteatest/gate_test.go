package giteatest

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// TestEveryRepositoryRouteAnswersOnlyACallerTheRepositoryIsVisibleTo walks
// every route the fake registers under /repos/{owner}/{repo} on both
// products: a repository the fake does not hold answers 404 to a token, and
// a private one answers 404 to an anonymous caller, a write included, as
// both products assign the repository before a route's own token check.
func TestEveryRepositoryRouteAnswersOnlyACallerTheRepositoryIsVisibleTo(t *testing.T) {
	for _, p := range []forgeapi.Product{forgeapi.ProductGitea, forgeapi.ProductForgejo} {
		f := New(t, p)
		f.AddRepo(&Repo{ID: 4, Owner: "example", Name: "private", Private: true, DefaultBranch: "main"})
		routes := f.mux.Under(repoRoot)
		if len(routes) < 40 {
			t.Fatalf("Setup: the route table holds %d repository routes", len(routes))
		}
		for _, pattern := range routes {
			for _, test := range []struct{ caller, repo, token string }{
				{"a token", "missing", "token example"},
				{"no token", "private", ""},
			} {
				method, path := seam.Fill(pattern, map[string]string{"owner": "example", "repo": test.repo})
				req := httptest.NewRequestWithContext(t.Context(), method, f.mount+restRoot+path, strings.NewReader(`{"title":"t","head":"main","base":"main","tag_name":"v9","state":"success"}`))
				if test.token != "" {
					req.Header.Set("Authorization", test.token)
				}
				got := httptest.NewRecorder()
				f.serve(got, req)
				if got.Code != http.StatusNotFound {
					t.Errorf("%v: %s %s as %s = %d %s, want 404", p, method, path, test.caller, got.Code, got.Body)
				}
			}
		}
	}
}
