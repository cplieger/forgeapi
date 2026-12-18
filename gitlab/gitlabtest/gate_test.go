package gitlabtest

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// TestEveryProjectRouteAnswersOnlyACallerTheProjectIsVisibleTo walks every
// route the fake registers under /projects/{id}: a project the fake does
// not hold answers 404 to a token, and a private one answers an anonymous
// read 404 (gitlab-src lib/api/helpers.rb, find_project!) and refuses an
// anonymous write, 401 where the resource authenticates a write first
// (authenticate_non_get!) or 404.
func TestEveryProjectRouteAnswersOnlyACallerTheProjectIsVisibleTo(t *testing.T) {
	f := New(t)
	f.AddProject(&Project{ID: 4, Path: "example/private", Name: "private", Visibility: "private", DefaultBranch: "main"})
	routes := f.mux.Under("/projects/{id}")
	if len(routes) < 30 {
		t.Fatalf("Setup: the route table holds %d project routes", len(routes))
	}
	for _, pattern := range routes {
		for _, test := range []struct {
			caller, id, token string
			write             int
		}{
			{"a token", "999", "glpat-example", http.StatusNotFound},
			{"a token", "example%2Fmissing", "glpat-example", http.StatusNotFound},
			{"no token", "4", "", http.StatusUnauthorized},
		} {
			method, path := seam.Fill(pattern, map[string]string{"id": test.id})
			req := httptest.NewRequestWithContext(t.Context(), method, f.mount+restRoot+path, strings.NewReader(`{"title":"t","ref":"main","tag_name":"v9","name":"x","state":"success"}`))
			if test.token != "" {
				req.Header.Set("PRIVATE-TOKEN", test.token)
			}
			got := httptest.NewRecorder()
			f.serve(got, req)
			if got.Code != http.StatusNotFound && (method == http.MethodGet || got.Code != test.write) {
				t.Errorf("%s %s as %s = %d %s, want 404", method, path, test.caller, got.Code, got.Body)
			}
		}
	}
}

// The merge trains API finds the project before its read ability, which an
// anonymous caller lacks: 403 on a public project
// (gitlab-src ee/lib/api/merge_trains.rb:10-12, :194-196).
func TestAMergeTrainReadFindsTheProjectBeforeTheAbility(t *testing.T) {
	f := New(t)
	f.AddProject(&Project{ID: 5, Path: "example/public", Name: "public", Visibility: "public", DefaultBranch: "main", MergeTrains: true})
	for _, path := range []string{"/projects/5/merge_trains", "/projects/5/merge_trains/main", "/projects/5/merge_trains/merge_requests/1"} {
		got := httptest.NewRecorder()
		f.serve(got, httptest.NewRequestWithContext(t.Context(), http.MethodGet, f.mount+restRoot+path, http.NoBody))
		if got.Code != http.StatusForbidden {
			t.Errorf("GET %s with no token = %d %s, want 403", path, got.Code, got.Body)
		}
	}
}
