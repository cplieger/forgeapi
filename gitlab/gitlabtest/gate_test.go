package gitlabtest

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// projectNotFound is the refusal a project route answers a caller who may
// not read the project (gitlab-src lib/api/helpers.rb:636-641).
const projectNotFound = `{"message":"404 Project Not Found"}`

// TestEveryProjectRouteAnswersOnlyACallerTheProjectIsVisibleTo walks every
// route the fake registers under /projects/{id}: a project the fake does
// not hold answers 404 Project Not Found to a token, and a private one
// answers the same to an anonymous read (gitlab-src lib/api/helpers.rb,
// find_project!) and refuses an anonymous write, 401 where the resource
// authenticates a write first (authenticate_non_get!) or that 404; none is
// admitted on a project. A token on the private project, by its id or its
// encoded path, is admitted on it by the route its request fills.
func TestEveryProjectRouteAnswersOnlyACallerTheProjectIsVisibleTo(t *testing.T) {
	const body = `{"title":"t","ref":"main","tag_name":"v9","name":"x","state":"success"}`
	f := New(t)
	f.AddProject(&Project{ID: 4, Path: "example/private", Name: "private", Visibility: "private", DefaultBranch: "main"})
	routes := f.mux.Under("/projects/{id}")
	if len(routes) < 27 {
		t.Fatalf("Setup: the route table holds %d project routes, want at least 27", len(routes))
	}
	type gateCall struct{ method, path, token string }
	do := func(call gateCall) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(t.Context(), call.method, f.mount+restRoot+call.path, strings.NewReader(body))
		if call.token != "" {
			req.Header.Set("PRIVATE-TOKEN", call.token)
		}
		got := httptest.NewRecorder()
		f.serve(got, req)
		return got
	}
	admissions := func() int64 {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.admissions
	}
	for _, pattern := range routes {
		for _, test := range []struct{ caller, id, token string }{
			{"a token", "999", "glpat-example"},
			{"a token", "example%2Fmissing", "glpat-example"},
			{"no token", "4", ""},
		} {
			method, path := seam.Fill(pattern, map[string]string{"id": test.id})
			before := admissions()
			got := do(gateCall{method: method, path: path, token: test.token})
			refused := got.Code == http.StatusNotFound && got.Body.String() == projectNotFound
			if !refused && (method == http.MethodGet || test.token != "" || got.Code != http.StatusUnauthorized) || admissions() != before {
				t.Errorf("%s %s as %s = %d %s, admitted %d times, want 404 %s", method, path, test.caller, got.Code, got.Body, admissions()-before, projectNotFound)
			}
		}
		for _, id := range []string{"4", "example%2Fprivate"} {
			method, path := seam.Fill(pattern, map[string]string{"id": id})
			before, reached := admissions(), f.mux.Reached(pattern)
			if got := do(gateCall{method: method, path: path, token: "glpat-example"}); admissions() == before || f.mux.Reached(pattern) != reached+1 || got.Body.String() == projectNotFound {
				t.Errorf("%s %s as a token = %d %s, want %s to admit the project", method, path, got.Code, got.Body, pattern)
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
