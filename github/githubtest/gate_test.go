package githubtest

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// gateSHA is the one commit every repository of the gate tests holds.
const gateSHA = "1111111111111111111111111111111111111111"

// gateBody is the body every swept request carries, with a field for each
// kind of write; a request the gate refuses never reaches a route to read
// it.
const gateBody = `{"state":"success","context":"ci","tag_name":"v9","tag":"v9","message":"m","object":"` + gateSHA +
	`","type":"commit","ref":"refs/tags/v9","sha":"` + gateSHA + `","title":"t","body":"b","head":"main","base":"main",` +
	`"names":["x"],"name":"x","labels":["x"],"color":"ededed","event":"COMMENT","reviewers":["x"],"inputs":{}}`

// userToken is a token the fake did not mint: the fake's user.
const userToken = "Bearer ghp_example"

// gateFake is a fake holding the organization example and its repositories
// granted (3) and private (4), both private, and public (5), each at
// [gateSHA] on main, and installation 42 of the organization reaching
// granted alone with contents write; the second result is the
// Authorization of the installation's token.
func gateFake(t *testing.T) (*Fake, string) {
	t.Helper()
	f := New(t, forgeapi.ProductGitHubCom)
	owner := forgeapi.Owner{ForgeID: 7, Login: "example", Kind: forgeapi.OwnerOrg}
	f.Owners.Add(owner)
	for _, r := range []Repo{
		{ID: 3, Name: "granted", Owner: owner, Private: true, DefaultBranch: "main", Push: true},
		{ID: 4, Name: "private", Owner: owner, Private: true, DefaultBranch: "main", Push: true},
		{ID: 5, Name: "public", Owner: owner, DefaultBranch: "main", Push: true},
	} {
		f.AddRepo(&r)
		f.Commits.Add("example/"+r.Name, &Commit{SHA: gateSHA, Branches: []string{"main"}})
	}
	f.Apps.AddInstallation(&Installation{ID: 42, Account: owner, Selected: true, Repos: []int64{3}, Permissions: map[string]string{"contents": "write", "metadata": "read"}})
	minted := gateDo(t, f, http.MethodPost, "/app/installations/42/access_tokens", "Bearer a.b.c", "")
	if minted.Code != http.StatusCreated || !strings.Contains(minted.Body.String(), `"ghs_fake1"`) {
		t.Fatalf("Setup: minting the installation's token = %d %s", minted.Code, minted.Body)
	}
	return f, "Bearer ghs_fake1"
}

// gateDo is f's answer to method on path under auth, none where "", with
// body; a path under [uploadPrefix] goes to the upload host.
func gateDo(t *testing.T, f *Fake, method, path, auth, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
	if rest, upload := strings.CutPrefix(path, uploadPrefix); upload {
		req = httptest.NewRequestWithContext(t.Context(), method, rest, strings.NewReader(body))
		req.Host = dotComUploads
	}
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	got := httptest.NewRecorder()
	f.serve(got, req)
	return got
}

// TestEveryRepositoryRouteAnswersOnlyACallerTheRepositoryIsVisibleTo walks
// every route the fake registers under /repos/{owner}/{repo}, upload routes
// included, as each caller the repository gate refuses: 404 for a
// repository the fake does not hold, for a private one to an anonymous
// caller and to an installation outside its grant; 403 for a write by an
// installation to a public repository outside its grant. None of them
// reaches a route of the table, while the same route serves each caller
// the gate admits: the fake's user on the private repository and the
// installation inside its grant.
func TestEveryRepositoryRouteAnswersOnlyACallerTheRepositoryIsVisibleTo(t *testing.T) {
	f, installation := gateFake(t)
	routes := append(f.mux.Under(repoRoot), f.mux.Under(uploadPrefix+repoRoot)...)
	if len(f.mux.Under(repoRoot)) < 50 || len(f.mux.Under(uploadPrefix+repoRoot)) == 0 {
		t.Fatalf("Setup: the route table holds %d repository and upload routes", len(routes))
	}
	every := f.mux.Under("")
	reached := func() (n int64) {
		for _, p := range every {
			n += f.mux.Reached(p)
		}
		return n
	}
	for _, pattern := range routes {
		fill := func(repo string) (method, path string) {
			return seam.Fill(pattern, map[string]string{"owner": "example", "repo": repo, "sha": gateSHA, "ref": "main", "tag": "v9"})
		}
		for _, test := range []struct {
			caller, repo, auth string
			write              bool
			status             int
			body               string
		}{
			{"a token", "missing", userToken, false, http.StatusNotFound, notFoundBody},
			{"no token", "private", "", false, http.StatusNotFound, notFoundBody},
			{"an installation outside its grant", "private", installation, false, http.StatusNotFound, notFoundBody},
			{"an installation outside its grant", "public", installation, true, http.StatusForbidden, integrationBody},
		} {
			method, path := fill(test.repo)
			if test.write && (method == http.MethodGet || method == http.MethodHead) {
				continue
			}
			before := reached()
			got := gateDo(t, f, method, path, test.auth, gateBody)
			if got.Code != test.status || got.Body.String() != test.body || reached() != before {
				t.Errorf("%s %s as %s = %d %s, reaching %d routes, want %d %s from the gate", method, path, test.caller, got.Code, got.Body, reached()-before, test.status, test.body)
			}
		}
		for _, allowed := range []struct{ caller, repo, auth string }{
			{"the fake's user", "private", userToken},
			{"the installation inside its grant", "granted", installation},
		} {
			method, path := fill(allowed.repo)
			before := f.mux.Reached(pattern)
			if got := gateDo(t, f, method, path, allowed.auth, gateBody); f.mux.Reached(pattern) != before+1 {
				t.Errorf("%s %s as %s = %d %s without reaching %s", method, path, allowed.caller, got.Code, got.Body, pattern)
			}
		}
	}
}

// TestADocumentResolvesOnlyARepositoryItsCallerMayRead holds the GraphQL
// lookups to the same rule: a repository read and the issue and pull
// request searches answer none the caller may not read, as GitHub resolves
// no repository and searches none the caller cannot see.
func TestADocumentResolvesOnlyARepositoryItsCallerMayRead(t *testing.T) {
	f, installation := gateFake(t)
	for _, name := range []string{"granted", "private"} {
		x, _ := f.Repo("example", name)
		f.Issues.Add("example/"+name, &Issue{ID: x.ID, Number: 1, State: "open", Title: name})
		f.Pulls.Add("example/"+name, &PullRequest{Number: 2, Title: name, State: docOpen, HeadRef: "main", HeadRepo: "example/" + name, BaseRef: "main"})
	}
	document := func(auth, operation, variables string) string {
		t.Helper()
		return gateDo(t, f, http.MethodPost, "/graphql", auth, `{"operationName":"`+operation+`","query":"q","variables":`+variables+`}`).Body.String()
	}
	for _, test := range []struct {
		auth, name string
		resolved   bool
	}{
		{installation, "granted", true},
		{installation, "private", false},
		{userToken, "private", true},
		{userToken, "Example/PRIVATE", true},
		{userToken, "missing", false},
	} {
		owner, name, _ := strings.Cut(test.name, "/")
		if name == "" {
			owner, name = "example", owner
		}
		body := document(test.auth, "CommitRollup", `{"owner":"`+owner+`","name":"`+name+`","ref":"main","first":10}`)
		if resolved := !strings.Contains(body, "Could not resolve to a Repository"); resolved != test.resolved {
			t.Errorf("CommitRollup on %s/%s under %s resolved = %t, want %t: %s", owner, name, test.auth[:len("Bearer ghx")], resolved, test.resolved, body)
		}
	}
	if body := document(installation, "IssueMine", `{"q":"type:issue","first":10}`); !strings.Contains(body, `"issueCount":1`) || strings.Contains(body, `"private"`) {
		t.Errorf("an issue search under the installation's token = %s, want the granted repository's issue alone", body)
	}
	if body := document(userToken, "IssueMine", `{"q":"type:issue","first":10}`); !strings.Contains(body, `"issueCount":2`) {
		t.Errorf("an issue search under the user's token = %s, want both repositories' issues", body)
	}
	if body := document(installation, "PRMine", `{"q":"type:pr","first":10}`); !strings.Contains(body, `"issueCount":1`) || strings.Contains(body, `"example/private"`) {
		t.Errorf("a pull request search under the installation's token = %s, want the granted repository's pull request alone", body)
	}
}

// TestAListingAnswersOnlyTheRepositoriesItsCallerMayRead holds the
// repository listings outside the repository routes to the same rule: the
// RepoOwned document lists an installation's repositories inside its grant
// and the public ones, and GET /user/repos, a user route, refuses an
// installation token 403 "Resource not accessible by integration".
func TestAListingAnswersOnlyTheRepositoriesItsCallerMayRead(t *testing.T) {
	f, installation := gateFake(t)
	for _, test := range []struct {
		caller, auth string
		listed       []string
	}{
		{"the fake's user", userToken, []string{"granted", "private", "public"}},
		{"the installation", installation, []string{"granted", "public"}},
	} {
		body := gateDo(t, f, http.MethodPost, "/graphql", test.auth, `{"operationName":"RepoOwned","query":"q","variables":{"owner":"EXAMPLE","first":10}}`).Body.String()
		for _, name := range []string{"granted", "private", "public"} {
			if listed := strings.Contains(body, `"example/`+name+`"`); listed != strings.Contains(strings.Join(test.listed, " "), name) {
				t.Errorf("RepoOwned under %s lists example/%s = %t, want %t: %s", test.caller, name, listed, !listed, body)
			}
		}
	}
	if got := gateDo(t, f, http.MethodGet, "/user/repos", userToken, ""); got.Code != http.StatusOK || strings.Count(got.Body.String(), `"full_name"`) != 3 {
		t.Errorf("GET /user/repos under the user's token = %d %s, want the three repositories", got.Code, got.Body)
	}
	if got := gateDo(t, f, http.MethodGet, "/user/repos", installation, ""); got.Code != http.StatusForbidden || got.Body.String() != integrationBody {
		t.Errorf("GET /user/repos under the installation's token = %d %s, want 403 %s", got.Code, got.Body, integrationBody)
	}
}

// TestATokenIsReadUnderEitherSchemeInAnyCase holds the caller model to
// GitHub's reading of Authorization: a token under the Bearer or the token
// scheme, the scheme in any case, so the installation's token under any of
// them reads only inside its grant.
func TestATokenIsReadUnderEitherSchemeInAnyCase(t *testing.T) {
	f, installation := gateFake(t)
	token := strings.TrimPrefix(installation, "Bearer ")
	for _, auth := range []string{"Bearer " + token, "bearer " + token, "token " + token, "TOKEN " + token} {
		if got := gateDo(t, f, http.MethodGet, "/repos/example/private", auth, ""); got.Code != http.StatusNotFound {
			t.Errorf("GET a private repository outside the grant under %q = %d %s, want 404", auth, got.Code, got.Body)
		}
		if got := gateDo(t, f, http.MethodGet, "/repos/example/granted", auth, ""); got.Code != http.StatusOK {
			t.Errorf("GET the granted repository under %q = %d %s, want 200", auth, got.Code, got.Body)
		}
	}
}

// TestARepositoryIsNamedInAnyCase holds the fake to GitHub's reading of
// owner and repository names in any case: the gate admits the repository
// and every route reads it by the name the fake holds.
func TestARepositoryIsNamedInAnyCase(t *testing.T) {
	f, _ := gateFake(t)
	f.Releases.Add("example/private", &Release{ID: 9, TagName: "v1.0.0", Author: "example-user"})
	if got := gateDo(t, f, http.MethodGet, "/repos/EXAMPLE/Private", userToken, ""); got.Code != http.StatusOK || !strings.Contains(got.Body.String(), `"full_name":"example/private"`) {
		t.Errorf("GET /repos/EXAMPLE/Private = %d %s, want example/private", got.Code, got.Body)
	}
	if got := gateDo(t, f, http.MethodGet, "/repos/Example/PRIVATE/releases/tags/v1.0.0", userToken, ""); got.Code != http.StatusOK || !strings.Contains(got.Body.String(), `"id":9`) {
		t.Errorf("GET a release under another case = %d %s, want release 9", got.Code, got.Body)
	}
	if got := gateDo(t, f, http.MethodGet, "/users/EXAMPLE", userToken, ""); got.Code != http.StatusOK || !strings.Contains(got.Body.String(), `"login":"example"`) {
		t.Errorf("GET /users/EXAMPLE = %d %s, want the account example", got.Code, got.Body)
	}
}

// TestTheMintGrantsNoPermissionAboveTheInstallations holds the mint to
// GitHub's bound: a token asked for a permission the installation lacks, or
// at a level above its own, answers 422, and nothing is minted.
func TestTheMintGrantsNoPermissionAboveTheInstallations(t *testing.T) {
	f, _ := gateFake(t)
	for _, test := range []struct {
		permissions string
		status      int
	}{
		{`{"contents":"read"}`, http.StatusCreated},
		{`{"contents":"write","metadata":"read"}`, http.StatusCreated},
		{`{"contents":"admin"}`, http.StatusUnprocessableEntity},
		{`{"issues":"read"}`, http.StatusUnprocessableEntity},
		{`{"contents":"owner"}`, http.StatusUnprocessableEntity},
	} {
		before := f.Apps.Minted()
		got := gateDo(t, f, http.MethodPost, "/app/installations/42/access_tokens", "Bearer a.b.c", `{"permissions":`+test.permissions+`}`)
		if minted := f.Apps.Minted() - before; got.Code != test.status || minted != map[bool]int{true: 1, false: 0}[test.status == http.StatusCreated] {
			t.Errorf("minting %s = %d %s, minting %d, want %d", test.permissions, got.Code, got.Body, minted, test.status)
		}
	}
}
