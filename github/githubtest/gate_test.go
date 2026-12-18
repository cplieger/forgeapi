package githubtest

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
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

// GitHub's answers to a repository the caller may not see and to an
// installation's write outside its grant
// (https://docs.github.com/en/rest/using-the-rest-api/troubleshooting-the-rest-api).
const (
	wantNotFound    = `{"message":"Not Found","documentation_url":"https://docs.github.com/rest","status":"404"}`
	wantIntegration = `{"message":"Resource not accessible by integration","documentation_url":"https://docs.github.com/rest","status":"403"}`
)

// TestEveryRepositoryRouteAnswersOnlyACallerTheRepositoryIsVisibleTo walks
// every repository route, upload routes included: a caller the gate refuses
// reaches no route and no miss, and one it admits reaches the route its
// request fills, which proves the dispatch, not the route's answer.
func TestEveryRepositoryRouteAnswersOnlyACallerTheRepositoryIsVisibleTo(t *testing.T) {
	f, installation := gateFake(t)
	routes := append(f.mux.Under(repoRoot), f.mux.Under(uploadPrefix+repoRoot)...)
	if len(f.mux.Under(repoRoot)) < 50 || len(f.mux.Under(uploadPrefix+repoRoot)) == 0 {
		t.Fatalf("Setup: the route table holds %d repository and upload routes", len(routes))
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
			{"a token", "missing", userToken, false, http.StatusNotFound, wantNotFound},
			{"no token", "private", "", false, http.StatusNotFound, wantNotFound},
			{"an installation outside its grant", "private", installation, false, http.StatusNotFound, wantNotFound},
			{"an installation outside its grant", "public", installation, true, http.StatusForbidden, wantIntegration},
		} {
			method, path := fill(test.repo)
			if test.write && (method == http.MethodGet || method == http.MethodHead) {
				continue
			}
			before := f.mux.Served()
			got := gateDo(t, f, method, path, test.auth, gateBody)
			if got.Code != test.status || got.Body.String() != test.body || f.mux.Served() != before {
				t.Errorf("%s %s as %s = %d %s, served %d times past the gate, want %d %s from the gate", method, path, test.caller, got.Code, got.Body, f.mux.Served()-before, test.status, test.body)
			}
		}
		for _, allowed := range []struct {
			caller, repo, auth string
			read               bool
		}{
			{"the fake's user", "private", userToken, false},
			{"the installation inside its grant", "granted", installation, false},
			{"no token", "public", "", false},
			{"an installation outside its grant", "public", installation, true},
		} {
			method, path := fill(allowed.repo)
			if allowed.read && method != http.MethodGet && method != http.MethodHead {
				continue
			}
			methods := []string{method}
			if method == http.MethodGet {
				methods = append(methods, http.MethodHead)
			}
			for _, method := range methods {
				before := f.mux.Reached(pattern)
				if got := gateDo(t, f, method, path, allowed.auth, gateBody); f.mux.Reached(pattern) != before+1 {
					t.Errorf("%s %s as %s = %d %s without reaching %s", method, path, allowed.caller, got.Code, got.Body, pattern)
				}
			}
		}
	}
}

// TestADocumentAnswersARepositoryNamedInAnyCaseAsTheFakeHoldsIt holds every
// repository document to GitHub's reading of names in any case: under
// another spelling it answers what it answers under the held one, the
// repository's state and its nameWithOwner as GitHub holds them, while a
// repository the caller may not read resolves under neither and is named
// as sent.
func TestADocumentAnswersARepositoryNamedInAnyCaseAsTheFakeHoldsIt(t *testing.T) {
	f, installation := gateFake(t)
	f.Commits.AddStatus("example/private", gateSHA, &Status{State: "success", Context: "ci", ID: 1})
	f.Issues.AddLabel("example/private", &Label{Name: "bug", Color: "d73a4a", ID: 1})
	f.Pulls.Add("example/private", &PullRequest{Number: 2, Title: "t", State: docOpen, HeadRef: "main", HeadSHA: gateSHA, HeadRepo: "example/private", BaseRef: "main", Stack: 1, StackPosition: 1})
	f.Merge.SetQueue("example/private", "main", &Queue{Config: &QueueConfig{MergeMethod: "SQUASH"}})
	document := func(auth, operation, owner, name, variables string) string {
		t.Helper()
		return gateDo(t, f, http.MethodPost, "/graphql", auth, `{"operationName":"`+operation+`","query":"q","variables":{"owner":"`+owner+`","name":"`+name+`",`+variables+`}}`).Body.String()
	}
	for _, test := range []struct{ operation, variables, state string }{
		{"CommitRollup", `"ref":"main","first":10`, `"statusCheckRollup":{`},
		{"RepoLabels", `"first":10`, `"name":"bug"`},
		{"PRList", `"first":10`, `"number":2`},
		{"PRRead", `"number":2`, `"number":2`},
		{"MergeTarget", `"number":2`, `"headRefOid":"` + gateSHA + `"`},
		{"MergeState", `"number":2`, `"pullRequest":{`},
		{"QueueTargets", `"n0":2`, `"pr0":{`},
		{"QueueTarget", `"number":2`, `"pullRequest":{`},
		{"QueueStackPage", `"number":2`, `"entries":{`},
		{"QueueConfig", `"branch":"main"`, `"mergeMethod":"SQUASH"`},
		{"QueueAction", `"number":2`, `"pullRequest":{`},
		{"QueueState", `"number":2`, `"pullRequest":{`},
	} {
		held := document(userToken, test.operation, "example", "private", test.variables)
		if !strings.Contains(held, `"nameWithOwner":"example/private"`) || !strings.Contains(held, test.state) {
			t.Errorf("Setup: %s on example/private = %s, want example/private holding %s", test.operation, held, test.state)
		}
		if other := document(userToken, test.operation, "Example", "PRIVATE", test.variables); other != held {
			t.Errorf("%s on Example/PRIVATE = %s, want what example/private answers: %s", test.operation, other, held)
		}
		refused := document(installation, test.operation, "Example", "PRIVATE", test.variables)
		if !strings.Contains(refused, `"Could not resolve to a Repository with the name 'Example/PRIVATE'."`) {
			t.Errorf("%s on Example/PRIVATE outside the installation's grant = %s, want the repository unresolved as sent", test.operation, refused)
		}
	}
	f.Merge.MoveAfter("example/gone", "Example/PRIVATE", 0)
	if moved := document(userToken, "QueueState", "Example", "GONE", `"number":2`); !strings.Contains(moved, `"nameWithOwner":"example/private"`) || !strings.Contains(moved, `"pullRequest":{`) {
		t.Errorf("QueueState on Example/GONE, moved to Example/PRIVATE = %s, want example/private's pull request 2", moved)
	}
}

// TestASearchReadsALoginInAnyCase holds the issue and pull request
// searches to GitHub's reading of a login in a qualifier in any case, @me
// naming the account in a login qualifier alone, and a reviewer asked
// under another spelling to the account the fake holds.
func TestASearchReadsALoginInAnyCase(t *testing.T) {
	f, _ := gateFake(t)
	f.SetUser(&User{ID: 9, Login: "example-user"})
	other := forgeapi.Owner{ForgeID: 8, Login: "other", Kind: forgeapi.OwnerOrg}
	f.Owners.Add(other)
	f.AddRepo(&Repo{ID: 6, Name: "decoy", Owner: other, DefaultBranch: "main"})
	f.Issues.Add("example/private", &Issue{ID: 4, Number: 1, State: "open", Title: "t", Author: "example-user"})
	f.Issues.Add("other/decoy", &Issue{ID: 5, Number: 7, State: "open", Title: "t", Author: "someone"})
	f.Pulls.Add("example/private", &PullRequest{Number: 2, Title: "t", State: docOpen, Author: "example-user", HeadRef: "main", BaseRef: "main"})
	f.Pulls.Add("other/decoy", &PullRequest{Number: 8, Title: "t", State: docOpen, Author: "someone", HeadRef: "main", BaseRef: "main"})
	if got := gateDo(t, f, http.MethodPost, "/repos/example/private/pulls/2/requested_reviewers", userToken, `{"reviewers":["EXAMPLE-USER"]}`); got.Code != http.StatusCreated {
		t.Fatalf("Setup: asking EXAMPLE-USER to review = %d %s", got.Code, got.Body)
	}
	search := func(operation, query string) string {
		t.Helper()
		return gateDo(t, f, http.MethodPost, "/graphql", userToken, `{"operationName":"`+operation+`","query":"q","variables":{"q":"`+query+`","first":10}}`).Body.String()
	}
	for _, test := range []struct{ operation, query, hit string }{
		{"IssueMine", "type:issue user:EXAMPLE state:open", `"number":1`},
		{"IssueMine", "type:issue author:Example-User", `"number":1`},
		{"IssueMine", "type:issue author:@me", `"number":1`},
		{"PRMine", "type:pr user:EXAMPLE state:open", `"number":2`},
		{"PRMine", "type:pr author:Example-User", `"number":2`},
		{"PRMine", "type:pr user-review-requested:@me", `"number":2`},
	} {
		if body := search(test.operation, test.query); !strings.Contains(body, `"issueCount":1`) || !strings.Contains(body, test.hit) {
			t.Errorf("%s %q = %s, want example/private's %s alone", test.operation, test.query, body, test.hit)
		}
	}
	if got := f.Pulls.Get("example/private", 2).Requested; !slices.Equal(got, []string{"example-user"}) {
		t.Errorf("the reviewers asked as EXAMPLE-USER = %q, want the held login example-user", got)
	}
	if body := gateDo(t, f, http.MethodPost, "/graphql", userToken, `{"operationName":"PRRead","query":"q","variables":{"owner":"example","name":"private","number":2}}`).Body.String(); !strings.Contains(body, `"isViewer":true`) {
		t.Errorf("PRRead of the pull request asked of EXAMPLE-USER = %s, want the viewer among its requested reviewers", body)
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
	if got := gateDo(t, f, http.MethodGet, "/user/repos", installation, ""); got.Code != http.StatusForbidden || got.Body.String() != wantIntegration {
		t.Errorf("GET /user/repos under the installation's token = %d %s, want 403 %s", got.Code, got.Body, wantIntegration)
	}
}

// TestATokenIsReadUnderEitherSchemeInAnyCase holds the caller model to
// GitHub's reading of Authorization (RFC 9110, section 11.1): a token
// under the Bearer or the token scheme, the scheme in any case and the
// token past one or more spaces, so the installation's token under any of
// them reads only inside its grant; a scheme with no token is no
// credential.
func TestATokenIsReadUnderEitherSchemeInAnyCase(t *testing.T) {
	f, installation := gateFake(t)
	token := strings.TrimPrefix(installation, "Bearer ")
	for _, auth := range []string{"Bearer " + token, "bearer " + token, "token " + token, "TOKEN " + token, "Bearer   " + token, "token  " + token} {
		if got := gateDo(t, f, http.MethodGet, "/repos/example/private", auth, ""); got.Code != http.StatusNotFound {
			t.Errorf("GET a private repository outside the grant under %q = %d %s, want 404", auth, got.Code, got.Body)
		}
		if got := gateDo(t, f, http.MethodGet, "/repos/example/granted", auth, ""); got.Code != http.StatusOK {
			t.Errorf("GET the granted repository under %q = %d %s, want 200", auth, got.Code, got.Body)
		}
	}
	for _, auth := range []string{"Bearer", "Bearer ", "token   "} {
		if got := gateDo(t, f, http.MethodGet, "/repos/example/private", auth, ""); got.Code != http.StatusNotFound {
			t.Errorf("GET a private repository under %q = %d %s, want the anonymous 404", auth, got.Code, got.Body)
		}
		if got := gateDo(t, f, http.MethodGet, "/user/repos", auth, ""); got.Code != http.StatusUnauthorized {
			t.Errorf("GET /user/repos under %q = %d %s, want 401", auth, got.Code, got.Body)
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
	f.Pulls.Add("example/private", &PullRequest{Number: 2, Title: "t", State: docOpen, HeadRef: "main", HeadRepo: "Example/PRIVATE", BaseRef: "main"})
	if got := gateDo(t, f, http.MethodGet, "/repos/example/private/pulls/2", userToken, ""); got.Code != http.StatusOK || !strings.Contains(got.Body.String(), `"head":{"ref":"main","repo":{"full_name":"example/private","id":4}`) {
		t.Errorf("GET a pull request whose head repository is named Example/PRIVATE = %d %s, want its head repository example/private", got.Code, got.Body)
	}
	if body := gateDo(t, f, http.MethodPost, "/graphql", userToken, `{"operationName":"PRRead","query":"q","variables":{"owner":"example","name":"private","number":2}}`).Body.String(); !strings.Contains(body, `"headRepository":{"nameWithOwner":"example/private"}`) {
		t.Errorf("PRRead of a pull request whose head repository is named Example/PRIVATE = %s, want headRepository example/private", body)
	}
	f.Owners.SetPlan("example", "team")
	if got := gateDo(t, f, http.MethodGet, "/orgs/EXAMPLE", userToken, ""); got.Code != http.StatusOK || !strings.Contains(got.Body.String(), `"login":"example"`) || !strings.Contains(got.Body.String(), `"plan":{"name":"team"}`) {
		t.Errorf("GET /orgs/EXAMPLE = %d %s, want the organization example on its plan team", got.Code, got.Body)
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

// TestAtMeNamesAnAccountInALoginQualifierAlone holds @me to the login
// qualifiers GitHub reads it in: under an account named open, state:@me is
// no state:open.
func TestAtMeNamesAnAccountInALoginQualifierAlone(t *testing.T) {
	f, _ := gateFake(t)
	f.SetUser(&User{ID: 9, Login: "open"})
	f.Issues.Add("example/private", &Issue{ID: 4, Number: 1, State: "open", Title: "t", Author: "open"})
	for _, test := range []struct {
		query string
		hits  int
	}{{"type:issue author:@me", 1}, {"type:issue state:@me", 0}} {
		body := gateDo(t, f, http.MethodPost, "/graphql", userToken, `{"operationName":"IssueMine","query":"q","variables":{"q":"`+test.query+`","first":10}}`).Body.String()
		if want := `"issueCount":` + strconv.Itoa(test.hits); !strings.Contains(body, want) {
			t.Errorf("IssueMine %q under the account open = %s, want %s", test.query, body, want)
		}
	}
}

// TestEveryInstallationHoldsMetadataRead holds the mint to GitHub's grant of
// metadata read to every installation
// (https://docs.github.com/en/apps/creating-github-apps/registering-a-github-app/choosing-permissions-for-a-github-app):
// an installation whose permissions do not list it mints it, alone or by
// default beside its own.
func TestEveryInstallationHoldsMetadataRead(t *testing.T) {
	f, _ := gateFake(t)
	owner := forgeapi.Owner{ForgeID: 7, Login: "example", Kind: forgeapi.OwnerOrg}
	f.Apps.AddInstallation(&Installation{ID: 43, Account: owner, Permissions: map[string]string{"contents": "write"}})
	f.Apps.AddInstallation(&Installation{ID: 44, Account: owner, Permissions: map[string]string{"metadata": "write"}})
	for _, test := range []struct {
		installation, body string
		want               map[string]string
	}{
		{"43", `{"permissions":{"metadata":"read"}}`, map[string]string{"metadata": "read"}},
		{"43", ``, map[string]string{"contents": "write", "metadata": "read"}},
		{"44", ``, map[string]string{"metadata": "read"}},
		{"44", `{"permissions":{"metadata":"write"}}`, nil},
	} {
		got := gateDo(t, f, http.MethodPost, "/app/installations/"+test.installation+"/access_tokens", "Bearer a.b.c", test.body)
		var minted struct {
			Permissions map[string]string `json:"permissions"`
		}
		if test.want == nil {
			if got.Code != http.StatusUnprocessableEntity {
				t.Errorf("minting %q for installation %s = %d %s, want 422: metadata is read-only", test.body, test.installation, got.Code, got.Body)
			}
			continue
		}
		if got.Code != http.StatusCreated || json.Unmarshal(got.Body.Bytes(), &minted) != nil || !maps.Equal(minted.Permissions, test.want) {
			t.Errorf("minting %q for installation %s = %d %s, want 201 granting %v", test.body, test.installation, got.Code, got.Body, test.want)
		}
	}
}
