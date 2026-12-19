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
	minted := gateDo(t, f, gateCall{method: http.MethodPost, path: "/app/installations/42/access_tokens", auth: "Bearer a.b.c", body: ""})
	if minted.Code != http.StatusCreated || !strings.Contains(minted.Body.String(), `"ghs_fake1"`) {
		t.Fatalf("Setup: minting the installation's token = %d %s", minted.Code, minted.Body)
	}
	return f, "Bearer ghs_fake1"
}

// gateCall is one request a gate case sends: its method, its path, its
// Authorization, none where "", and its body.
type gateCall struct{ method, path, auth, body string }

// gateDo is f's answer to call; a path under [uploadPrefix] goes to the
// upload host.
func gateDo(t *testing.T, f *Fake, call gateCall) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), call.method, call.path, strings.NewReader(call.body))
	if rest, upload := strings.CutPrefix(call.path, uploadPrefix); upload {
		req = httptest.NewRequestWithContext(t.Context(), call.method, rest, strings.NewReader(call.body))
		req.Host = dotComUploads
	}
	if call.auth != "" {
		req.Header.Set("Authorization", call.auth)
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
			methods := []string{method}
			if method == http.MethodGet {
				methods = append(methods, http.MethodHead)
			}
			for _, method := range methods {
				before := f.mux.Served()
				got := gateDo(t, f, gateCall{method: method, path: path, auth: test.auth, body: gateBody})
				if got.Code != test.status || got.Body.String() != test.body || f.mux.Served() != before {
					t.Errorf("%s %s as %s = %d %s, served %d times past the gate, want %d %s from the gate", method, path, test.caller, got.Code, got.Body, f.mux.Served()-before, test.status, test.body)
				}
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
				if got := gateDo(t, f, gateCall{method: method, path: path, auth: allowed.auth, body: gateBody}); f.mux.Reached(pattern) != before+1 {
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
	document := func(d gateDocument) string {
		t.Helper()
		return gateDo(t, f, gateCall{method: http.MethodPost, path: "/graphql", auth: d.auth, body: `{"operationName":"` + d.operation + `","query":"q","variables":{"owner":"` + d.owner + `","name":"` + d.name + `",` + d.variables + `}}`}).Body.String()
	}
	const at = "data.repository."
	for _, test := range []struct {
		operation, variables string
		state                map[string]any
	}{
		{"CommitRollup", `"ref":"main","first":10`, map[string]any{"object.oid": gateSHA, "object.statusCheckRollup.contexts.nodes.0.state": "SUCCESS"}},
		{"RepoLabels", `"first":10`, map[string]any{"labels.nodes.0.name": "bug"}},
		{"PRList", `"first":10`, map[string]any{"pullRequests.nodes.0.number": 2.0}},
		{"PRRead", `"number":2`, map[string]any{"pullRequest.number": 2.0}},
		{"MergeTarget", `"number":2`, map[string]any{"pullRequest.headRefOid": gateSHA, "pullRequest.baseRefName": "main"}},
		{"MergeState", `"number":2`, map[string]any{"pullRequest.url": "https://github.com/example/private/pull/2"}},
		{"QueueTargets", `"n0":2`, map[string]any{"pr0.number": 2.0}},
		{"QueueTarget", `"number":2`, map[string]any{"pullRequest.number": 2.0}},
		{"QueueStackPage", `"number":2`, map[string]any{"pullRequest.stack.entries.nodes.0.position": 1.0, "pullRequest.stack.entries.nodes.0.pullRequest.number": 2.0}},
		{"QueueConfig", `"branch":"main"`, map[string]any{"mergeQueue.configuration.mergeMethod": "SQUASH"}},
		{"QueueAction", `"number":2`, map[string]any{"pullRequest.number": 2.0, "pullRequest.headRefOid": gateSHA}},
		{"QueueState", `"number":2`, map[string]any{"pullRequest.state": "OPEN", "pullRequest.stack.baseRefName": "main"}},
	} {
		var answers []string
		for _, name := range [][2]string{{"example", "private"}, {"Example", "PRIVATE"}} {
			answer := document(gateDocument{auth: userToken, operation: test.operation, owner: name[0], name: name[1], variables: test.variables})
			answers = append(answers, answer)
			want := map[string]any{"errors": nil, at + "nameWithOwner": "example/private", at + "databaseId": 4.0}
			for path, value := range test.state {
				want[at+path] = value
			}
			for path, value := range want {
				if got := answerAt(t, answerPath{answer: answer, path: path}); got != value {
					t.Errorf("%s on %s/%s answers %s = %v, want %v: %s", test.operation, name[0], name[1], path, got, value, answer)
				}
			}
		}
		if answers[1] != answers[0] {
			t.Errorf("%s on Example/PRIVATE = %s, want what example/private answers: %s", test.operation, answers[1], answers[0])
		}
		var refused struct {
			Data   map[string]json.RawMessage `json:"data"`
			Errors []struct{ Type, Message string }
		}
		answer := document(gateDocument{auth: installation, operation: test.operation, owner: "Example", name: "PRIVATE", variables: test.variables})
		if json.Unmarshal([]byte(answer), &refused) != nil || string(refused.Data["repository"]) != "null" || len(refused.Errors) != 1 ||
			refused.Errors[0].Type != typeNotFound || refused.Errors[0].Message != "Could not resolve to a Repository with the name 'Example/PRIVATE'." {
			t.Errorf("%s on Example/PRIVATE outside the installation's grant = %s, want a null repository, unresolved as sent", test.operation, answer)
		}
	}
	f.Pulls.Add("example/private", &PullRequest{Number: 3, Title: "t", State: docOpen, HeadRef: "topic", HeadSHA: gateSHA, HeadRepo: "example/private", BaseRef: "next"})
	f.Merge.MoveAfter("example/gone", "Example/PRIVATE", 0)
	moved := document(gateDocument{auth: userToken, operation: "QueueState", owner: "Example", name: "GONE", variables: `"number":3`})
	for path, value := range map[string]any{"errors": nil, at + "nameWithOwner": "example/private", at + "databaseId": 4.0, at + "pullRequest.state": "OPEN", at + "pullRequest.baseRefName": "next"} {
		if got := answerAt(t, answerPath{answer: moved, path: path}); got != value {
			t.Errorf("QueueState of #3 on Example/GONE, moved to Example/PRIVATE, answers %s = %v, want %v: %s", path, got, value, moved)
		}
	}
}

// gateDocument is one GraphQL document a gate case posts under auth: its
// operation, the repository's owner and name where it names one, and the
// rest of its variables as JSON.
type gateDocument struct{ auth, operation, owner, name, variables string }

// answerPath is a dotted path into a JSON answer, its numeric segments
// indexing arrays.
type answerPath struct{ answer, path string }

// answerAt is the value at the path in the answer; nil where it holds none.
func answerAt(t *testing.T, at answerPath) any {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(at.answer), &v); err != nil {
		t.Fatalf("Setup: decoding %s: %v", at.answer, err)
	}
	for key := range strings.SplitSeq(at.path, ".") {
		switch node := v.(type) {
		case map[string]any:
			v = node[key]
		case []any:
			i, err := strconv.Atoi(key)
			if err != nil || i < 0 || i >= len(node) {
				return nil
			}
			v = node[i]
		default:
			return nil
		}
	}
	return v
}

// search is one search document: its operation and its query.
type search struct{ operation, query string }

func searchHits(t *testing.T, f *Fake, s search) []string {
	t.Helper()
	got := gateDo(t, f, gateCall{method: http.MethodPost, path: "/graphql", auth: userToken, body: `{"operationName":"` + s.operation + `","query":"q","variables":{"q":"` + s.query + `","first":10}}`})
	var answer struct {
		Data struct {
			Search *struct {
				IssueCount *int `json:"issueCount"`
				Nodes      []struct {
					Repository struct {
						NameWithOwner string `json:"nameWithOwner"`
					} `json:"repository"`
					Number int `json:"number"`
				} `json:"nodes"`
			} `json:"search"`
		} `json:"data"`
		Errors []any `json:"errors"`
	}
	if err := json.Unmarshal(got.Body.Bytes(), &answer); got.Code != http.StatusOK || err != nil || answer.Errors != nil || answer.Data.Search == nil || answer.Data.Search.IssueCount == nil || answer.Data.Search.Nodes == nil {
		t.Fatalf("%s %q = %d %s, want a search answer with its count and nodes", s.operation, s.query, got.Code, got.Body)
	}
	hits := []string{}
	for _, node := range answer.Data.Search.Nodes {
		hits = append(hits, node.Repository.NameWithOwner+"#"+strconv.Itoa(node.Number))
	}
	if *answer.Data.Search.IssueCount != len(hits) {
		t.Errorf("%s %q counts %d hits beside the %v it answers", s.operation, s.query, *answer.Data.Search.IssueCount, hits)
	}
	return hits
}

// TestASearchReadsALoginInAnyCase holds the issue and pull request
// searches to GitHub's reading of a login in a qualifier in any case, a
// reviewer asked under another spelling to the account the fake holds,
// and state: to open and closed, a merged pull request closed.
func TestASearchReadsALoginInAnyCase(t *testing.T) {
	f, _ := gateFake(t)
	f.SetUser(&User{ID: 9, Login: "example-user"})
	f.Owners.Add(forgeapi.Owner{ForgeID: 10, Login: "someone", Kind: forgeapi.OwnerUser})
	f.Owners.Add(forgeapi.Owner{ForgeID: 11, Login: "third", Kind: forgeapi.OwnerUser})
	other := forgeapi.Owner{ForgeID: 8, Login: "other", Kind: forgeapi.OwnerOrg}
	f.Owners.Add(other)
	f.AddRepo(&Repo{ID: 6, Name: "decoy", Owner: other, DefaultBranch: "main"})
	f.Issues.Add("example/private", &Issue{ID: 4, Number: 1, State: "open", Title: "t", Author: "example-user"})
	f.Issues.Add("example/private", &Issue{ID: 6, Number: 9, State: "closed", Title: "t", Author: "example-user"})
	f.Issues.Add("other/decoy", &Issue{ID: 5, Number: 7, State: "open", Title: "t", Author: "someone"})
	for _, pr := range []PullRequest{
		{Number: 2, State: docOpen, Author: "example-user"},
		{Number: 3, State: docOpen, Author: "someone"},
		{Number: 4, State: "MERGED", Author: "example-user"},
		{Number: 5, State: "CLOSED", Author: "someone", Requested: []string{"third"}},
	} {
		pr.Title, pr.HeadRef, pr.BaseRef = "t", "main", "main"
		f.Pulls.Add("example/private", &pr)
	}
	f.Pulls.Add("other/decoy", &PullRequest{Number: 8, Title: "t", State: docOpen, Author: "someone", HeadRef: "main", BaseRef: "main"})
	for _, ask := range [][2]string{{"example/private/pulls/3", `["EXAMPLE-USER","third"]`}, {"other/decoy/pulls/8", `["third","EXAMPLE-USER"]`}} {
		if got := gateDo(t, f, gateCall{method: http.MethodPost, path: "/repos/" + ask[0] + "/requested_reviewers", auth: userToken, body: `{"reviewers":` + ask[1] + `}`}); got.Code != http.StatusCreated {
			t.Fatalf("Setup: asking %s to review %s = %d %s", ask[1], ask[0], got.Code, got.Body)
		}
	}
	const private = "example/private#"
	for _, test := range []struct {
		operation, query string
		hits             []string
	}{
		{"IssueMine", "type:issue user:EXAMPLE state:open", []string{private + "1"}},
		{"IssueMine", "type:issue author:Example-User state:closed", []string{private + "9"}},
		{"IssueMine", "type:issue author:@me", []string{private + "1", private + "9"}},
		{"PRMine", "type:pr user:EXAMPLE state:open", []string{private + "2", private + "3"}},
		{"PRMine", "type:pr author:Example-User state:open", []string{private + "2"}},
		{"PRMine", "type:pr user-review-requested:@me", []string{private + "3", "other/decoy#8"}},
		{"PRMine", "type:pr user:Example state:closed", []string{private + "4", private + "5"}},
		{"PRMine", "type:pr state:merged", []string{}},
	} {
		if got := searchHits(t, f, search{operation: test.operation, query: test.query}); !slices.Equal(got, test.hits) {
			t.Errorf("%s %q = %v, want %v", test.operation, test.query, got, test.hits)
		}
	}
	if got := f.Pulls.Get("example/private", 3).Requested; !slices.Equal(got, []string{"example-user", "third"}) {
		t.Errorf("the reviewers asked as EXAMPLE-USER and third = %q, want the held logins example-user and third", got)
	}
	const asked = "data.repository.pullRequest.reviewRequests.nodes."
	for _, test := range []struct {
		owner, name string
		number      int
		viewer      [2]bool
	}{{"example", "private", 3, [2]bool{true, false}}, {"other", "decoy", 8, [2]bool{false, true}}} {
		read := gateDo(t, f, gateCall{method: http.MethodPost, path: "/graphql", auth: userToken, body: `{"operationName":"PRRead","query":"q","variables":{"owner":"` + test.owner + `","name":"` + test.name + `","number":` + strconv.Itoa(test.number) + `}}`}).Body.String()
		if first, second := answerAt(t, answerPath{answer: read, path: asked + "0.requestedReviewer.isViewer"}), answerAt(t, answerPath{answer: read, path: asked + "1.requestedReviewer.isViewer"}); first != test.viewer[0] || second != test.viewer[1] {
			t.Errorf("PRRead of %s/%s#%d answers isViewer %v and %v, want %v: %s", test.owner, test.name, test.number, first, second, test.viewer, read)
		}
	}
}

func TestARequestedReviewerIsAUserTheFakeHoldsOtherThanTheAuthor(t *testing.T) {
	f, _ := gateFake(t)
	f.SetUser(&User{ID: 9, Login: "Example-User"})
	f.Owners.Add(forgeapi.Owner{ForgeID: 10, Login: "Reviewer", Kind: forgeapi.OwnerUser})
	f.Owners.Add(forgeapi.Owner{ForgeID: 11, Login: "someone", Kind: forgeapi.OwnerUser})
	f.Pulls.Add("example/private", &PullRequest{Number: 2, Title: "t", State: docOpen, Author: "example-user", HeadRef: "main", BaseRef: "main", Requested: []string{"SOMEONE"}})
	ask := func(reviewers string) *httptest.ResponseRecorder {
		t.Helper()
		return gateDo(t, f, gateCall{method: http.MethodPost, path: "/repos/example/private/pulls/2/requested_reviewers", auth: userToken, body: `{"reviewers":` + reviewers + `}`})
	}
	for _, refused := range []string{`["reviewer","unknown"]`, `["example"]`, `["EXAMPLE-USER"]`, `[]`} {
		if got := ask(refused); got.Code != http.StatusUnprocessableEntity {
			t.Errorf("asking %s to review = %d %s, want 422", refused, got.Code, got.Body)
		}
		if got := f.Pulls.Get("example/private", 2).Requested; !slices.Equal(got, []string{"SOMEONE"}) {
			t.Errorf("the reviewers after asking %s = %q, want the one asked before, SOMEONE", refused, got)
		}
	}
	got := ask(`["reviewer","REVIEWER","someone"]`)
	var answer struct {
		Requested []struct {
			Login string `json:"login"`
		} `json:"requested_reviewers"`
	}
	logins := []string{}
	if got.Code != http.StatusCreated || json.Unmarshal(got.Body.Bytes(), &answer) != nil {
		t.Fatalf("asking reviewer under two spellings and someone = %d %s, want 201", got.Code, got.Body)
	}
	for _, r := range answer.Requested {
		logins = append(logins, r.Login)
	}
	want := []string{"SOMEONE", "Reviewer"}
	if held := f.Pulls.Get("example/private", 2).Requested; !slices.Equal(held, want) || !slices.Equal(logins, want) {
		t.Errorf("the reviewers asked = %q, answered %q, want %q: Reviewer once by its held login, someone not again", held, logins, want)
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
	document := func(d gateDocument) string {
		t.Helper()
		return gateDo(t, f, gateCall{method: http.MethodPost, path: "/graphql", auth: d.auth, body: `{"operationName":"` + d.operation + `","query":"q","variables":` + d.variables + `}`}).Body.String()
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
		body := document(gateDocument{auth: test.auth, operation: "CommitRollup", variables: `{"owner":"` + owner + `","name":"` + name + `","ref":"main","first":10}`})
		if resolved := !strings.Contains(body, "Could not resolve to a Repository"); resolved != test.resolved {
			t.Errorf("CommitRollup on %s/%s under %s resolved = %t, want %t: %s", owner, name, test.auth[:len("Bearer ghx")], resolved, test.resolved, body)
		}
	}
	if body := document(gateDocument{auth: installation, operation: "IssueMine", variables: `{"q":"type:issue","first":10}`}); !strings.Contains(body, `"issueCount":1`) || strings.Contains(body, `"private"`) {
		t.Errorf("an issue search under the installation's token = %s, want the granted repository's issue alone", body)
	}
	if body := document(gateDocument{auth: userToken, operation: "IssueMine", variables: `{"q":"type:issue","first":10}`}); !strings.Contains(body, `"issueCount":2`) {
		t.Errorf("an issue search under the user's token = %s, want both repositories' issues", body)
	}
	if body := document(gateDocument{auth: installation, operation: "PRMine", variables: `{"q":"type:pr","first":10}`}); !strings.Contains(body, `"issueCount":1`) || strings.Contains(body, `"example/private"`) {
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
		body := gateDo(t, f, gateCall{method: http.MethodPost, path: "/graphql", auth: test.auth, body: `{"operationName":"RepoOwned","query":"q","variables":{"owner":"EXAMPLE","first":10}}`}).Body.String()
		for _, name := range []string{"granted", "private", "public"} {
			if listed := strings.Contains(body, `"example/`+name+`"`); listed != strings.Contains(strings.Join(test.listed, " "), name) {
				t.Errorf("RepoOwned under %s lists example/%s = %t, want %t: %s", test.caller, name, listed, !listed, body)
			}
		}
	}
	if got := gateDo(t, f, gateCall{method: http.MethodGet, path: "/user/repos", auth: userToken, body: ""}); got.Code != http.StatusOK || strings.Count(got.Body.String(), `"full_name"`) != 3 {
		t.Errorf("GET /user/repos under the user's token = %d %s, want the three repositories", got.Code, got.Body)
	}
	if got := gateDo(t, f, gateCall{method: http.MethodGet, path: "/user/repos", auth: installation, body: ""}); got.Code != http.StatusForbidden || got.Body.String() != wantIntegration {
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
		if got := gateDo(t, f, gateCall{method: http.MethodGet, path: "/repos/example/private", auth: auth, body: ""}); got.Code != http.StatusNotFound {
			t.Errorf("GET a private repository outside the grant under %q = %d %s, want 404", auth, got.Code, got.Body)
		}
		if got := gateDo(t, f, gateCall{method: http.MethodGet, path: "/repos/example/granted", auth: auth, body: ""}); got.Code != http.StatusOK {
			t.Errorf("GET the granted repository under %q = %d %s, want 200", auth, got.Code, got.Body)
		}
	}
	for _, auth := range []string{"Bearer", "Bearer ", "token   "} {
		if got := gateDo(t, f, gateCall{method: http.MethodGet, path: "/repos/example/private", auth: auth, body: ""}); got.Code != http.StatusNotFound {
			t.Errorf("GET a private repository under %q = %d %s, want the anonymous 404", auth, got.Code, got.Body)
		}
		if got := gateDo(t, f, gateCall{method: http.MethodGet, path: "/user/repos", auth: auth, body: ""}); got.Code != http.StatusUnauthorized {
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
	if got := gateDo(t, f, gateCall{method: http.MethodGet, path: "/repos/EXAMPLE/Private", auth: userToken, body: ""}); got.Code != http.StatusOK || !strings.Contains(got.Body.String(), `"full_name":"example/private"`) {
		t.Errorf("GET /repos/EXAMPLE/Private = %d %s, want example/private", got.Code, got.Body)
	}
	if got := gateDo(t, f, gateCall{method: http.MethodGet, path: "/repos/Example/PRIVATE/releases/tags/v1.0.0", auth: userToken, body: ""}); got.Code != http.StatusOK || !strings.Contains(got.Body.String(), `"id":9`) {
		t.Errorf("GET a release under another case = %d %s, want release 9", got.Code, got.Body)
	}
	if got := gateDo(t, f, gateCall{method: http.MethodGet, path: "/users/EXAMPLE", auth: userToken, body: ""}); got.Code != http.StatusOK || !strings.Contains(got.Body.String(), `"login":"example"`) {
		t.Errorf("GET /users/EXAMPLE = %d %s, want the account example", got.Code, got.Body)
	}
	f.Pulls.Add("example/private", &PullRequest{Number: 2, Title: "t", State: docOpen, HeadRef: "main", HeadRepo: "Example/PRIVATE", BaseRef: "main"})
	if got := gateDo(t, f, gateCall{method: http.MethodGet, path: "/repos/example/private/pulls/2", auth: userToken, body: ""}); got.Code != http.StatusOK || !strings.Contains(got.Body.String(), `"head":{"ref":"main","repo":{"full_name":"example/private","id":4}`) {
		t.Errorf("GET a pull request whose head repository is named Example/PRIVATE = %d %s, want its head repository example/private", got.Code, got.Body)
	}
	if body := gateDo(t, f, gateCall{method: http.MethodPost, path: "/graphql", auth: userToken, body: `{"operationName":"PRRead","query":"q","variables":{"owner":"example","name":"private","number":2}}`}).Body.String(); !strings.Contains(body, `"headRepository":{"nameWithOwner":"example/private"}`) {
		t.Errorf("PRRead of a pull request whose head repository is named Example/PRIVATE = %s, want headRepository example/private", body)
	}
	f.Owners.SetPlan("example", "team")
	if got := gateDo(t, f, gateCall{method: http.MethodGet, path: "/orgs/EXAMPLE", auth: userToken, body: ""}); got.Code != http.StatusOK || !strings.Contains(got.Body.String(), `"login":"example"`) || !strings.Contains(got.Body.String(), `"plan":{"name":"team"}`) {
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
		got := gateDo(t, f, gateCall{method: http.MethodPost, path: "/app/installations/42/access_tokens", auth: "Bearer a.b.c", body: `{"permissions":` + test.permissions + `}`})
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
		hits  []string
	}{{"type:issue author:@me", []string{"example/private#1"}}, {"type:issue state:@me", []string{}}} {
		if got := searchHits(t, f, search{operation: "IssueMine", query: test.query}); !slices.Equal(got, test.hits) {
			t.Errorf("IssueMine %q under the account open = %v, want %v", test.query, got, test.hits)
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
		got := gateDo(t, f, gateCall{method: http.MethodPost, path: "/app/installations/" + test.installation + "/access_tokens", auth: "Bearer a.b.c", body: test.body})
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
