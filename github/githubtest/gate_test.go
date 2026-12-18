package githubtest

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// gateSHA is the one commit every repository of the gate test holds.
const gateSHA = "1111111111111111111111111111111111111111"

// gateBody is a body every write route of the fake accepts as a write, so a
// write the gate let through would change the fake's state.
const gateBody = `{"state":"success","context":"ci","tag_name":"v9","tag":"v9","message":"m","object":"` + gateSHA +
	`","type":"commit","ref":"refs/tags/v9","sha":"` + gateSHA + `","title":"t","body":"b","head":"main","base":"main",` +
	`"names":["x"],"name":"x","labels":["x"],"color":"ededed","event":"COMMENT","reviewers":["x"],"inputs":{}}`

// gateState is the fake's write state, compared before and after the
// sweep: every map a write route of the base fills, and the id counters.
func gateState(f *Fake) string {
	f.Releases.mu.Lock()
	releases := fmt.Sprint(f.Releases.releases, f.Releases.tags, f.Releases.objects, f.Releases.lastID)
	f.Releases.mu.Unlock()
	f.Commits.mu.Lock()
	commits := fmt.Sprint(f.Commits.statuses, f.Commits.lastID)
	f.Commits.mu.Unlock()
	f.Issues.mu.Lock()
	issues := fmt.Sprint(f.Issues.held)
	f.Issues.mu.Unlock()
	f.Pulls.mu.Lock()
	pulls := fmt.Sprint(f.Pulls.held)
	f.Pulls.mu.Unlock()
	f.mu.Lock()
	repos := fmt.Sprint(f.repos)
	f.mu.Unlock()
	return strings.Join([]string{releases, commits, issues, pulls, repos}, "\n")
}

// TestEveryRepositoryRouteAnswersOnlyACallerTheRepositoryIsVisibleTo walks
// every route the fake registers under /repos/{owner}/{repo}, upload routes
// included, as each caller the repository gate refuses: 404 for a
// repository the fake does not hold, for a private one to an anonymous
// caller and to an installation outside its grant; 403 for a write by an
// installation to a public repository outside its grant. None of them
// writes anything.
func TestEveryRepositoryRouteAnswersOnlyACallerTheRepositoryIsVisibleTo(t *testing.T) {
	f := New(t, forgeapi.ProductGitHubCom)
	owner := forgeapi.Owner{ForgeID: 7, Login: "example", Kind: forgeapi.OwnerOrg}
	for _, r := range []Repo{
		{ID: 3, Name: "granted", Owner: owner, Private: true, DefaultBranch: "main", Push: true},
		{ID: 4, Name: "private", Owner: owner, Private: true, DefaultBranch: "main", Push: true},
		{ID: 5, Name: "public", Owner: owner, DefaultBranch: "main", Push: true},
	} {
		f.AddRepo(&r)
		f.Commits.Add("example/"+r.Name, &Commit{SHA: gateSHA, Branches: []string{"main"}})
	}
	f.Apps.AddInstallation(&Installation{ID: 42, Account: owner, Selected: true, Repos: []int64{3}, Permissions: map[string]string{"contents": "write", "metadata": "read"}})
	mint := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/app/installations/42/access_tokens", http.NoBody)
	mint.Header.Set("Authorization", "Bearer a.b.c")
	minted := httptest.NewRecorder()
	f.serve(minted, mint)
	installation := "Bearer ghs_fake1"
	if minted.Code != http.StatusCreated || !strings.Contains(minted.Body.String(), `"ghs_fake1"`) {
		t.Fatalf("Setup: minting the installation's token = %d %s", minted.Code, minted.Body)
	}
	before := gateState(f)
	routes := f.mux.Under(repoRoot)
	uploads := f.mux.Under(uploadPrefix + repoRoot)
	if len(routes) < 50 || len(uploads) == 0 {
		t.Fatalf("Setup: the route table holds %d repository routes and %d upload routes", len(routes), len(uploads))
	}
	for _, pattern := range append(routes, uploads...) {
		for _, test := range []struct {
			caller, repo, auth string
			write              bool
			status             int
			body               string
		}{
			{"a token", "missing", "Bearer ghp_example", false, http.StatusNotFound, notFoundBody},
			{"no token", "private", "", false, http.StatusNotFound, notFoundBody},
			{"an installation outside its grant", "private", installation, false, http.StatusNotFound, notFoundBody},
			{"an installation outside its grant", "public", installation, true, http.StatusForbidden, integrationBody},
		} {
			method, path := seam.Fill(pattern, map[string]string{"owner": "example", "repo": test.repo, "sha": gateSHA, "ref": "main", "tag": "v9"})
			if test.write && (method == http.MethodGet || method == http.MethodHead) {
				continue
			}
			req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(gateBody))
			if rest, upload := strings.CutPrefix(path, uploadPrefix); upload {
				req = httptest.NewRequestWithContext(t.Context(), method, rest, strings.NewReader(gateBody))
				req.Host = dotComUploads
			}
			if test.auth != "" {
				req.Header.Set("Authorization", test.auth)
			}
			got := httptest.NewRecorder()
			f.serve(got, req)
			if got.Code != test.status || got.Body.String() != test.body {
				t.Errorf("%s %s as %s = %d %s, want %d %s", method, path, test.caller, got.Code, got.Body, test.status, test.body)
			}
		}
	}
	if after := gateState(f); after != before {
		t.Errorf("a refused request changed the fake's state:\nbefore %s\nafter  %s", before, after)
	}
}

// TestADocumentResolvesOnlyARepositoryItsCallerMayRead holds the GraphQL
// lookups to the same rule: a repository read and the issue and pull
// request searches answer none the caller may not read, as GitHub resolves
// no repository and searches none the caller cannot see.
func TestADocumentResolvesOnlyARepositoryItsCallerMayRead(t *testing.T) {
	f := New(t, forgeapi.ProductGitHubCom)
	owner := forgeapi.Owner{ForgeID: 7, Login: "example", Kind: forgeapi.OwnerOrg}
	for _, r := range []Repo{{ID: 3, Name: "granted", Owner: owner, Private: true}, {ID: 4, Name: "private", Owner: owner, Private: true}} {
		f.AddRepo(&r)
		f.Commits.Add("example/"+r.Name, &Commit{SHA: gateSHA, Branches: []string{"main"}})
		f.Issues.Add("example/"+r.Name, &Issue{ID: r.ID, Number: 1, State: "open", Title: r.Name})
		f.Pulls.Add("example/"+r.Name, &PullRequest{Number: 2, Title: r.Name, State: docOpen, HeadRef: "main", HeadRepo: "example/" + r.Name, BaseRef: "main"})
	}
	f.Apps.AddInstallation(&Installation{ID: 42, Account: owner, Selected: true, Repos: []int64{3}})
	mint := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/app/installations/42/access_tokens", http.NoBody)
	mint.Header.Set("Authorization", "Bearer a.b.c")
	f.serve(httptest.NewRecorder(), mint)
	document := func(auth, operation, variables string) string {
		t.Helper()
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/graphql", strings.NewReader(`{"operationName":"`+operation+`","query":"q","variables":`+variables+`}`))
		req.Header.Set("Authorization", auth)
		got := httptest.NewRecorder()
		f.serve(got, req)
		return got.Body.String()
	}
	for _, test := range []struct {
		auth, name string
		resolved   bool
	}{
		{"Bearer ghs_fake1", "granted", true},
		{"Bearer ghs_fake1", "private", false},
		{"Bearer ghp_example", "private", true},
		{"Bearer ghp_example", "missing", false},
	} {
		body := document(test.auth, "CommitRollup", `{"owner":"example","name":"`+test.name+`","ref":"main","first":10}`)
		if resolved := !strings.Contains(body, "Could not resolve to a Repository"); resolved != test.resolved {
			t.Errorf("CommitRollup on example/%s under %s resolved = %t, want %t: %s", test.name, test.auth[:len("Bearer ghx")], resolved, test.resolved, body)
		}
	}
	if body := document("Bearer ghs_fake1", "IssueMine", `{"q":"type:issue","first":10}`); !strings.Contains(body, `"issueCount":1`) || strings.Contains(body, `"private"`) {
		t.Errorf("an issue search under the installation's token = %s, want the granted repository's issue alone", body)
	}
	if body := document("Bearer ghp_example", "IssueMine", `{"q":"type:issue","first":10}`); !strings.Contains(body, `"issueCount":2`) {
		t.Errorf("an issue search under the user's token = %s, want both repositories' issues", body)
	}
	if body := document("Bearer ghs_fake1", "PRMine", `{"q":"type:pr","first":10}`); !strings.Contains(body, `"issueCount":1`) || strings.Contains(body, `"example/private"`) {
		t.Errorf("a pull request search under the installation's token = %s, want the granted repository's pull request alone", body)
	}
}
