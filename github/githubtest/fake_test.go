package githubtest_test

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
)

const pin = "2026-03-10"

var (
	org  = forgeapi.Owner{ForgeID: 7, Login: "example", Kind: forgeapi.OwnerOrg}
	user = githubtest.User{ID: 42, Login: "example-user", Name: "Example User", Email: "example-user@forge.example", Scopes: []string{"repo", "workflow"}}
	repo = githubtest.Repo{
		ID: 3, Owner: org, Name: "example", Description: "Example repository.", DefaultBranch: "main",
		UpdatedAt: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC), Push: true, HasIssues: true, MergeCommit: true, SquashMerge: true,
	}
)

// issue is the canonical issue the conformance fixtures carry.
var issue = githubtest.Issue{
	ID: 11, Number: 1, State: "open", StateReason: "reopened", Title: "Example issue", Body: "Example issue body.",
	Author: "example-user", AuthorType: "User", CreatedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
	UpdatedAt: repo.UpdatedAt, Labels: []githubtest.Label{{Name: "example-label", Color: "ededed", Description: "Example label."}},
	Comments: 3, Locked: true, LockReason: "resolved", Type: "Bug",
}

func seeded(t *testing.T, p forgeapi.Product) *githubtest.Fake {
	t.Helper()
	f := githubtest.New(t, p)
	f.SetUser(&user)
	f.Owners.Add(org)
	f.Owners.Add(forgeapi.Owner{ForgeID: 43, Login: "example-reviewer", Kind: forgeapi.OwnerUser})
	f.AddRepo(&repo)
	f.Issues.Add("example/example", &issue)
	f.Issues.AddLabel("example/example", &githubtest.Label{ID: 31, Name: "example-label", Color: "ededed", Description: "Example label.", Default: true})
	f.Releases.Add("example/example", &githubtest.Release{
		ID: 41, TagName: "v1.0.0", Target: "1f0e7b3c9a5d84620ef1c3b7a6d5948e2f0b1c3d", Name: "Example release", Body: "Example release notes.",
		Author: "example-user", Immutable: true, CreatedAt: time.Unix(1, 0), PublishedAt: time.Unix(1, 0), UpdatedAt: time.Unix(2, 0),
		Assets: []githubtest.Asset{{ID: 51, Name: "example.tar.gz", ContentType: "application/gzip", Size: 1024, DownloadCount: 5, CreatedAt: time.Unix(1, 0), UpdatedAt: time.Unix(2, 0)}},
	})
	f.Releases.AddTag("example/example", githubtest.Tag{Name: "v1.0.0", Commit: "1f0e7b3c9a5d84620ef1c3b7a6d5948e2f0b1c3d"})
	f.Pulls.Add("example/example", &githubtest.PullRequest{
		MergeRequest: "630b9d5e-3f2a-4f7e-8b0c-2d5f9a8c1e42", MergeResult: "merged", AutoMerge: true,
		Number: 1, Title: "Example pull request", Body: "Example body.", State: "OPEN", Author: "example-user", AuthorType: "User",
		HeadRef: "example-feature", HeadRepo: "example/example", BaseRef: "main", HeadSHA: "1f0e7b3c9a5d84620ef1c3b7a6d5948e2f0b1c3d",
		Mergeable: "MERGEABLE", MergeState: "CLEAN", Labels: []githubtest.Label{{Name: "example-label", Color: "ededed", Description: "Example label."}},
		Reviews: []string{"APPROVED", "CHANGES_REQUESTED", "APPROVED"}, Comments: 3, CreatedAt: time.Unix(1, 0), UpdatedAt: time.Unix(2, 0),
		EditedAt: time.Unix(2, 0), PublishedAt: time.Unix(1, 0), Requested: []string{"example-user"},
	})
	f.Commits.Add("example/example", &githubtest.Commit{SHA: "1f0e7b3c9a5d84620ef1c3b7a6d5948e2f0b1c3d", Branches: []string{"main", "example-feature"}})
	f.Commits.AddStatus("example/example", "1f0e7b3c9a5d84620ef1c3b7a6d5948e2f0b1c3d", &githubtest.Status{
		ID: 1, State: "success", Context: "example/build", Description: "Example build.", TargetURL: "https://ci.example/build/1",
		CreatedAt: time.Unix(1, 0),
	})
	f.Actions.AddRun(&githubtest.WorkflowRun{
		Repo: "example/example", RepoID: 7, ID: 31, RunNumber: 4, Name: "build", DisplayTitle: "Example run",
		Path: ".github/workflows/build.yml@main", HeadBranch: "main", HeadSHA: "1f0e7b3c9a5d84620ef1c3b7a6d5948e2f0b1c3d",
		Event: "push", Status: "in_progress", WebURL: "https://forge.example/example/example/actions/runs/31",
		CreatedAt: time.Unix(1, 0), UpdatedAt: time.Unix(1, 0), StartedAt: time.Unix(1, 0), CommittedAt: time.Unix(1, 0),
	})
	return f
}

func asError(t *testing.T, err error) *forgeapi.Error {
	t.Helper()
	e, ok := errors.AsType[*forgeapi.Error](err)
	if !ok {
		t.Fatalf("error = %v, want a *forgeapi.Error", err)
	}
	return e
}

func TestFakeServesTheBaseReads(t *testing.T) {
	for _, p := range []forgeapi.Product{forgeapi.ProductGitHubCom, forgeapi.ProductGHES} {
		t.Run(p.String(), func(t *testing.T) {
			f := seeded(t, p)
			c := f.Client(t, "ghp_example")
			ctx := t.Context()
			if a, err := c.Whoami(ctx); err != nil || a.Login != user.Login || a.ID != user.ID || !slices.Equal(a.Scopes, user.Scopes) {
				t.Errorf("Whoami = (%+v, %v), want %s with its scopes", a, err, user.Login)
			}
			ref := forgeapi.RepoRef{Family: forgeapi.FamilyGitHub, Selector: "example/example"}
			for name, sel := range map[string]forgeapi.RepoSelector{"by_ref": forgeapi.ByRef(ref), "by_forge_id": forgeapi.ByForgeID(3)} {
				r, err := c.ReadRepo(ctx, sel)
				if err != nil || r.ForgeID != 3 || r.Owner.ForgeID != org.ForgeID || r.Affordances.DefaultBranch != "main" {
					t.Errorf("ReadRepo %s = (%+v, %v), want the repository", name, r, err)
				}
			}
			if page, err := c.ListRepos(ctx); err != nil || len(page.Items) != 1 || page.Items[0].ForgeID != 3 {
				t.Errorf("ListRepos = (%+v, %v), want the one repository", page, err)
			}
			if page, err := c.ListRepos(ctx, forgeapi.WithOwner("example")); err != nil || len(page.Items) != 1 || page.Items[0].ForgeID != 3 {
				t.Errorf("ListRepos under the owner = (%+v, %v), want the one repository", page, err)
			}
		})
	}
}

func TestFakeServesThePullRequestReads(t *testing.T) {
	f := seeded(t, forgeapi.ProductGitHubCom)
	c := f.Client(t, "ghp_example")
	ref := forgeapi.RepoRef{Family: forgeapi.FamilyGitHub, Selector: "example/example"}
	page, err := c.ListPRs(t.Context(), ref)
	if err != nil || len(page.Items) != 1 || page.RepoForgeID != 3 {
		t.Fatalf("ListPRs = (%+v, %v), want the one pull request of repository 3", page, err)
	}
	pr := page.Items[0]
	if pr.Action.Checks != forgeapi.CheckPassing || pr.Action.ChecksTotal != 1 || pr.Action.Approvals != 2 || pr.Action.ChangesRequested != 1 || pr.Action.MergeBlocked != forgeapi.MergeBlockNone {
		t.Errorf("ListPRs row = %+v, want the one passing status, two approvals, one change request and nothing blocking", pr.Action)
	}
	if !pr.ReviewRequested || !pr.BodyEditedAt.Equal(time.Unix(2, 0)) {
		t.Errorf("ListPRs row = %+v, want the user's own review asked for and the body's edit time", pr)
	}
	if page, err := c.ListPRs(t.Context(), ref, forgeapi.WithState(forgeapi.ListStateClosed)); err != nil || len(page.Items) != 0 {
		t.Errorf("ListPRs(closed) = (%+v, %v), want none", page, err)
	}
	if got, err := c.ReadPR(t.Context(), ref, forgeapi.PRRef{Number: 1}); err != nil || got.Title != "Example pull request" || got.RepoForgeID != 3 {
		t.Errorf("ReadPR(1) = (%+v, %v), want it", got, err)
	}
	if _, err := c.ReadPR(t.Context(), ref, forgeapi.PRRef{Number: 2}); asError(t, err).Code != forgeapi.CodePRNotFound {
		t.Errorf("ReadPR(2) = %v, want %s", err, forgeapi.CodePRNotFound)
	}
}

func TestFakePagesALongList(t *testing.T) {
	f := githubtest.New(t, forgeapi.ProductGitHubCom)
	f.SetUser(&user)
	f.Owners.Add(org)
	for i := range 5 {
		r := repo
		r.ID, r.Name = int64(10+i), "r"+string(rune('a'+i))
		f.AddRepo(&r)
	}
	c := f.Client(t, "ghp_example")
	got, err := forgeapi.ListAll(t.Context(), c.ListRepos, func(r forgeapi.Repository) int64 { return r.ForgeID }, forgeapi.WithPageBound(2))
	if err != nil || len(got) != 5 {
		t.Fatalf("ListAll = (%d rows, %v), want all 5", len(got), err)
	}
	if n := f.Sent("GET /user/repos"); n != 3 {
		t.Errorf("sent %d list pages, want 3 at 2 a page", n)
	}
	docs, err := forgeapi.ListAll(t.Context(), c.ListRepos, func(r forgeapi.Repository) int64 { return r.ForgeID },
		forgeapi.WithPageBound(2), forgeapi.WithOwner("example"))
	if err != nil || len(docs) != 5 {
		t.Fatalf("ListAll under the owner = (%d rows, %v), want all 5", len(docs), err)
	}
	if n := f.Sent("POST /graphql"); n != 3 {
		t.Errorf("sent %d documents, want 3 at 2 a page", n)
	}
}

func TestFakeRecordsTheVersionPin(t *testing.T) {
	for _, c := range []struct {
		set    func(*githubtest.Fake)
		name   string
		pinned bool
	}{
		{name: "a_set_holding_the_pin", set: func(*githubtest.Fake) {}, pinned: true},
		{name: "a_set_lacking_it", set: func(f *githubtest.Fake) { f.SetVersions(http.StatusOK, "2022-11-28") }},
		{name: "a_404", set: func(f *githubtest.Fake) { f.SetVersions(http.StatusNotFound, "2022-11-28", pin) }},
		{name: "a_refusal", set: func(f *githubtest.Fake) { f.SetVersions(http.StatusForbidden, "2022-11-28", pin) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := seeded(t, forgeapi.ProductGitHubCom)
			c.set(f)
			client := f.Client(t, "ghp_example")
			if _, err := client.Whoami(t.Context()); err != nil {
				t.Fatalf("Whoami = %v", err)
			}
			if _, err := client.ListRepos(t.Context(), forgeapi.WithOwner("example")); err != nil {
				t.Fatalf("ListRepos under the owner = %v", err)
			}
			want := ""
			if c.pinned {
				want = pin
			}
			for _, r := range f.Requests() {
				got := r.APIVersion
				switch r.Route {
				case "GET /versions", "POST /graphql":
					if got != "" {
						t.Errorf("%s carried X-GitHub-Api-Version %q, want none", r.Route, got)
					}
				default:
					if got != want {
						t.Errorf("%s carried X-GitHub-Api-Version %q, want %q", r.Route, got, want)
					}
				}
			}
			if f.Sent("GET /versions") != 1 {
				t.Errorf("sent %d version-set reads, want 1", f.Sent("GET /versions"))
			}
		})
	}
}

// echoed is the X-GitHub-Api-Version-Selected f answers a request for path
// pinned to the version.
func echoed(t *testing.T, f *githubtest.Fake, path string) string {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, f.APIURL()+path, http.NoBody)
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	req.Header.Set("X-GitHub-Api-Version", pin)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	defer resp.Body.Close()
	return resp.Header.Get("X-GitHub-Api-Version-Selected")
}

func TestFakeEchoesAServedPin(t *testing.T) {
	f := seeded(t, forgeapi.ProductGitHubCom)
	for _, path := range []string{"/users/example", "/users/nobody"} {
		if got := echoed(t, f, path); got != pin {
			t.Errorf("GET %s echoed %q, want %q on an answer and a refusal alike", path, got, pin)
		}
	}
	f.SetRetiredPin(http.StatusGone)
	if got := echoed(t, f, "/users/example"); got != "" {
		t.Errorf("a retired pin echoed %q, want none", got)
	}
}

func TestFakeRefusesARetiredPin(t *testing.T) {
	for _, status := range []int{http.StatusBadRequest, http.StatusGone} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			f := seeded(t, forgeapi.ProductGitHubCom)
			f.SetRetiredPin(status)
			_, err := f.Client(t, "ghp_example").Whoami(t.Context())
			if e := asError(t, err); e.Code != forgeapi.CodeAPIVersionRetired || e.Status != status {
				t.Errorf("Whoami = (%q, status %d), want %q at %d", e.Code, e.Status, forgeapi.CodeAPIVersionRetired, status)
			}
		})
	}
}

func TestFakeAnswersGHESMeta(t *testing.T) {
	f := githubtest.New(t, forgeapi.ProductGHES)
	get := func() (int, string) {
		t.Helper()
		resp, err := http.Get(f.APIURL() + "/meta")
		if err != nil {
			t.Fatalf("GET /meta: %v", err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	f.SetInstalledVersion("3.9.2")
	if status, body := get(); status != http.StatusOK || !strings.Contains(body, `"installed_version":"3.9.2"`) {
		t.Errorf("GET /meta = %d %s, want 3.9.2", status, body)
	}
	for _, status := range []int{http.StatusUnauthorized, http.StatusServiceUnavailable} {
		f.SetMetaStatus(status)
		if got, _ := get(); got != status {
			t.Errorf("GET /meta = %d, want %d", got, status)
		}
	}
	if n := f.Sent("GET /meta"); n != 3 {
		t.Errorf("recorded %d metadata reads, want 3", n)
	}
	dotCom := githubtest.New(t, forgeapi.ProductGitHubCom)
	resp, err := http.Get(dotCom.APIURL() + "/meta")
	if err != nil {
		t.Fatalf("GET /meta: %v", err)
	}
	defer resp.Body.Close()
	if b, _ := io.ReadAll(resp.Body); strings.Contains(string(b), "installed_version") {
		t.Errorf("github.com's /meta = %s, want no installed_version", b)
	}
}

func TestAnAnonymousClientReadsOnlyPublicState(t *testing.T) {
	f := seeded(t, forgeapi.ProductGitHubCom)
	secret := repo
	secret.ID, secret.Name, secret.Private = 4, "secret", true
	f.AddRepo(&secret)
	c := f.Client(t, "")
	if _, err := c.ReadRepo(t.Context(), forgeapi.ByForgeID(3)); err != nil {
		t.Errorf("ReadRepo of the public repository = %v", err)
	}
	if e := asError(t, func() error { _, err := c.ReadRepo(t.Context(), forgeapi.ByForgeID(4)); return err }()); e.Kind != forgeapi.KindNotFound {
		t.Errorf("ReadRepo of the private repository = %v, want not found", e.Kind)
	}
}

// A token reads a private repository only where it reaches it, as GitHub
// answers: an installation's token reads the repositories its grant holds
// and is answered 404 for another private one, and no token reads a
// repository the fake does not hold.
func TestAScopedInstallationReadsOnlyTheRepositoriesItReaches(t *testing.T) {
	f := seeded(t, forgeapi.ProductGitHubCom)
	outside, inside := repo, repo
	outside.ID, outside.Name, outside.Private = 4, "outside", true
	inside.ID, inside.Name, inside.Private = 6, "inside", true
	f.AddRepo(&outside)
	f.AddRepo(&inside)
	for _, name := range []string{"example/inside", "example/outside", "example/missing"} {
		f.Commits.Add(name, &githubtest.Commit{SHA: sha, Branches: []string{"main"}})
		f.Releases.Add(name, &githubtest.Release{ID: 42, TagName: "v1.0.0", Author: "example-user", CreatedAt: time.Unix(1, 0), PublishedAt: time.Unix(1, 0)})
	}
	f.Apps.AddInstallation(&githubtest.Installation{ID: 42, Account: org, Selected: true, Repos: []int64{3, 6}})
	type request struct{ path, auth string }
	get := func(r request) (int, string) {
		t.Helper()
		method, auth := http.MethodGet, r.auth
		if auth == "" {
			method, auth = http.MethodPost, "Bearer a.b.c"
		}
		req, err := http.NewRequestWithContext(t.Context(), method, f.APIURL()+r.path, http.NoBody)
		if err != nil {
			t.Fatalf("Setup: NewRequest: %v", err)
		}
		req.Header.Set("Authorization", auth)
		resp, err := http.DefaultTransport.RoundTrip(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, r.path, err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body)
	}
	status, minted := get(request{path: "/app/installations/42/access_tokens"})
	var token struct {
		Token string `json:"token"`
	}
	if status != http.StatusCreated || json.Unmarshal([]byte(minted), &token) != nil || token.Token == "" {
		t.Fatalf("Setup: minting the installation's token = %d %s", status, minted)
	}
	for _, test := range []struct {
		path, auth string
		status     int
	}{
		{"/repos/example/inside/releases", "Bearer " + token.Token, http.StatusOK},
		{"/repos/example/inside/tags", "Bearer " + token.Token, http.StatusOK},
		{"/repos/example/outside/releases", "Bearer " + token.Token, http.StatusNotFound},
		{"/repos/example/outside/tags", "Bearer " + token.Token, http.StatusNotFound},
		{"/repos/example/outside/releases/latest", "Bearer " + token.Token, http.StatusNotFound},
		{"/repos/example/outside/releases/tags/v1.0.0", "Bearer " + token.Token, http.StatusNotFound},
		{"/repos/example/outside/tags", "Bearer " + token.Token, http.StatusNotFound},
		{"/repos/example/outside/git/matching-refs/tags/v", "Bearer " + token.Token, http.StatusNotFound},
		{"/repos/example/outside/releases", "Bearer ghp_example", http.StatusOK},
		{"/repos/example/missing/releases", "Bearer ghp_example", http.StatusNotFound},
	} {
		if status, body := get(request{path: test.path, auth: test.auth}); status != test.status {
			t.Errorf("GET %s under %s = %d %s, want %d", test.path, test.auth[:len("Bearer ghs")], status, body, test.status)
		}
	}
}

// GitHub lists a draft release only to a caller with push access
// (https://docs.github.com/en/rest/releases/releases#list-releases).
func TestADraftReleaseIsListedOnlyToACallerWithPushAccess(t *testing.T) {
	f := seeded(t, forgeapi.ProductGitHubCom)
	f.Releases.Add("example/example", &githubtest.Release{ID: 43, TagName: "v2.0.0", Draft: true, Author: "example-user", CreatedAt: time.Unix(3, 0)})
	readOnly := repo
	readOnly.ID, readOnly.Name, readOnly.Push = 5, "read-only", false
	f.AddRepo(&readOnly)
	f.Releases.Add("example/read-only", &githubtest.Release{ID: 44, TagName: "v2.0.0", Draft: true, Author: "example-user", CreatedAt: time.Unix(3, 0)})
	f.Apps.AddInstallation(&githubtest.Installation{ID: 42, Account: org, Selected: true, Repos: []int64{3}, Permissions: map[string]string{"contents": "write"}})
	f.Apps.AddInstallation(&githubtest.Installation{ID: 43, Account: org, Selected: true, Repos: []int64{3}, Permissions: map[string]string{"contents": "read"}})
	f.Apps.AddInstallation(&githubtest.Installation{ID: 44, Account: org, Selected: true, Repos: []int64{5}, Permissions: map[string]string{"contents": "write"}})
	writer, reader, elsewhere := mintToken(t, f, 42, ""), mintToken(t, f, 43, ""), mintToken(t, f, 44, "")
	narrowed := mintToken(t, f, 42, `{"permissions":{"contents":"read"}}`)
	for _, test := range []struct {
		name, repo, token string
		drafts            int
	}{
		{"an anonymous caller", "example/example", "", 0},
		{"a pusher", "example/example", "ghp_example", 1},
		{"a reader", "example/read-only", "ghp_example", 0},
		{"an installation with contents write", "example/example", writer, 1},
		{"an installation with contents read", "example/example", reader, 0},
		{"a token narrowed to contents read", "example/example", narrowed, 0},
		{"an installation the repository is not granted to", "example/example", elsewhere, 0},
	} {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, f.APIURL()+"/repos/"+test.repo+"/releases", http.NoBody)
		if err != nil {
			t.Fatalf("Setup: NewRequest: %v", err)
		}
		if test.token != "" {
			req.Header.Set("Authorization", "Bearer "+test.token)
		}
		resp, err := http.DefaultTransport.RoundTrip(req)
		if err != nil {
			t.Fatalf("GET releases: %v", err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if n := strings.Count(string(body), `"draft":true`); resp.StatusCode != http.StatusOK || n != test.drafts {
			t.Errorf("the release list to %s = %d with %d drafts, want 200 with %d", test.name, resp.StatusCode, n, test.drafts)
		}
	}
}

// mintToken is an installation token the fake mints for installation id
// under the App's JWT, body the token request's.
func mintToken(t *testing.T, f *githubtest.Fake, id int64, body string) string {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, f.APIURL()+"/app/installations/"+strconv.FormatInt(id, 10)+"/access_tokens", strings.NewReader(body))
	if err != nil {
		t.Fatalf("Setup: NewRequest: %v", err)
	}
	req.Header.Set("Authorization", "Bearer a.b.c")
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		t.Fatalf("Setup: minting installation %d's token: %v", id, err)
	}
	defer resp.Body.Close()
	var token struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&token); err != nil || resp.StatusCode != http.StatusCreated || token.Token == "" {
		t.Fatalf("Setup: minting installation %d's token = %d (%v)", id, resp.StatusCode, err)
	}
	return token.Token
}

// An annotated tag's ref names its tag object, a light one's its commit
// (https://docs.github.com/en/rest/git/refs#list-matching-references).
func TestATagRefNamesItsObject(t *testing.T) {
	f := seeded(t, forgeapi.ProductGitHubCom)
	f.Releases.AddTag("example/example", githubtest.Tag{Name: "v8.0.0", Commit: sha, Annotated: true})
	f.Releases.AddTag("example/example", githubtest.Tag{Name: "v8.1.0", Commit: sha})
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, f.APIURL()+"/repos/example/example/git/matching-refs/tags/v8", http.NoBody)
	if err != nil {
		t.Fatalf("Setup: NewRequest: %v", err)
	}
	req.Header.Set("Authorization", "Bearer ghp_example")
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		t.Fatalf("GET the matching refs: %v", err)
	}
	defer resp.Body.Close()
	var refs []struct {
		Ref    string `json:"ref"`
		Object struct {
			SHA  string `json:"sha"`
			Type string `json:"type"`
		} `json:"object"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&refs); err != nil || len(refs) != 2 {
		t.Fatalf("the matching refs under v8 = %+v, %v, want both tags", refs, err)
	}
	for _, r := range refs {
		switch r.Ref {
		case "refs/tags/v8.0.0":
			if r.Object.Type != "tag" || len(r.Object.SHA) != 40 || r.Object.SHA == sha {
				t.Errorf("the annotated tag's ref = %+v, want a tag object's id, not the commit's", r)
			}
		case "refs/tags/v8.1.0":
			if r.Object.Type != "commit" || r.Object.SHA != sha {
				t.Errorf("the light tag's ref = %+v, want the commit %s", r, sha)
			}
		default:
			t.Errorf("an unexpected ref %q", r.Ref)
		}
	}
}

// A pull request opens from the branch its head names, never from a tag of
// the same name: GitHub's head is "the name of the branch"
// (https://docs.github.com/en/rest/pulls/pulls#create-a-pull-request).
func TestAPullRequestOpensFromTheBranchNotATagOfTheSameName(t *testing.T) {
	const tagged = "2b1c0d9e8f7a6b5c4d3e2f1a0b9c8d7e6f5a4b3c"
	f := seeded(t, forgeapi.ProductGitHubCom)
	f.Commits.Add("example/example", &githubtest.Commit{SHA: tagged})
	f.Releases.AddTag("example/example", githubtest.Tag{Name: "example-feature", Commit: tagged})
	c := f.Client(t, "ghp_example")
	pr, err := c.CreatePR(t.Context(), forgeapi.RepoRef{Family: forgeapi.FamilyGitHub, Selector: "example/example"}, forgeapi.NewPullRequest{SourceBranch: "example-feature", TargetBranch: "main", Title: "Feature"})
	if err != nil || pr.HeadSHA != sha {
		t.Errorf("CreatePR from example-feature = (%q, %v), want the branch's head %s", pr.HeadSHA, err, sha)
	}
	if _, err := c.CreatePR(t.Context(), forgeapi.RepoRef{Family: forgeapi.FamilyGitHub, Selector: "example/example"}, forgeapi.NewPullRequest{SourceBranch: tagged, TargetBranch: "main", Title: "By id"}); err == nil {
		t.Error("CreatePR from a commit id = nil, want the refusal of a head naming no branch")
	}
}

// sha is the canonical subject's commit.
const sha = "1f0e7b3c9a5d84620ef1c3b7a6d5948e2f0b1c3d"

// writeRequests is each write route of the fixtures, keyed by its method
// and path, with the request that drives it.
var writeRequests = map[string]string{
	"POST /repos/example/example/issues":                            `{"title":"Example issue","body":"Example issue body.","type":"Bug","labels":["example-label"]}`,
	"PATCH /repos/example/example/issues/1":                         `{"state":"closed","state_reason":"completed"}`,
	"POST /repos/example/example/issues/1/labels":                   `{"labels":["example-label"]}`,
	"DELETE /repos/example/example/issues/1/labels/example-label":   "",
	"POST /repos/example/example/releases":                          `{"tag_name":"v1.0.1","name":"Example release","draft":false,"prerelease":false}`,
	"POST /repos/example/example/actions/runs/{}/cancel":            "",
	"POST /repos/example/example/actions/runs/{}/rerun-failed-jobs": "",
	"POST /repos/example/example/pulls":                             `{"title":"Example pull request","body":"Example body.","head":"example-feature","base":"main"}`,
	"PATCH /repos/example/example/pulls/1":                          `{"state":"closed"}`,
	"PUT /repos/example/example/pulls/1/merge":                      `{"sha":"` + sha + `","merge_method":"merge"}`,
	"PUT /repos/example/example/pulls/1/merge-async":                `{"sha":"` + sha + `","merge_method":"merge","merge_action":"default","bypass_rules":false}`,
}

// documentRequests is the document each fixture holding one sends, by the
// fixture's file name.
var documentRequests = map[string]string{
	"Client.CommitStatus.json":      `{"operationName":"CommitRollup","variables":{"owner":"example","name":"example","ref":"` + sha + `","first":100}}`,
	"Client.ListLabels.json":        `{"operationName":"RepoLabels","variables":{"owner":"example","name":"example","first":100}}`,
	"Client.ListMyIssues.json":      `{"operationName":"IssueMine","variables":{"q":"type:issue author:@me state:open","first":100}}`,
	"Client.ListMyPRs.json":         `{"operationName":"PRMine","variables":{"q":"type:pr author:@me state:open","first":15,"mergeState":true,"reviews":true}}`,
	"Client.ListPRs.json":           `{"operationName":"PRList","variables":{"owner":"example","name":"example","first":30,"states":["OPEN"],"mergeState":true,"reviews":true}}`,
	"Client.SetDraft.json":          `{"operationName":"ConvertToDraft","variables":{"id":"PR_example/example#1"}}`,
	"Client.MergePR.json":           `{"operationName":"MergeTargetEnterprise","variables":{"owner":"example","name":"example","number":1}}`,
	"Client.MergeResult.json":       `{"operationName":"MergeTarget","variables":{"owner":"example","name":"example","number":1}}`,
	"Client.MergeStatus.json":       `{"operationName":"MergeState","variables":{"owner":"example","name":"example","number":1}}`,
	"Client.CancelAutoMerge.json":   `{"operationName":"MergeTargetEnterprise","variables":{"owner":"example","name":"example","number":1}}`,
	"Client.CancelAutoMerge.json#2": `{"operationName":"DisableAutoMerge","variables":{"id":"PR_example/example#1"}}`,
	"Client.ReadPR.json":            `{"operationName":"PRRead","variables":{"owner":"example","name":"example","number":1,"mergeState":true,"reviews":true}}`,
}

// fixtureRoute is one route a conformance fixture records.
type fixtureRoute struct {
	Method string `json:"method"`
	Path   string `json:"path"`
	// Accept is the media type the recorded request named, and Text the
	// answer that is not JSON, compared byte for byte.
	Accept string          `json:"accept"`
	Text   *string         `json:"text"`
	Body   json.RawMessage `json:"body"`
	// Query is the keys the recorded request carried, each at its value, or
	// absent where it names null.
	Query   map[string]*string `json:"query"`
	Status  int                `json:"status"`
	GraphQL bool               `json:"graphql"`
}

// sentQuery is query with the recorded route's keys set as pins names them,
// so a route replays the request the client sent.
func sentQuery(t *testing.T, query string, pins map[string]*string) string {
	t.Helper()
	v, err := url.ParseQuery(query)
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	for key, want := range pins {
		if want == nil {
			v.Del(key)
			continue
		}
		v.Set(key, *want)
	}
	return v.Encode()
}

// TestTwoFakesShareNoHold holds a fake to an instance of its own: a limit
// one fake answers holds the account on that fake alone, for every client
// of it, so a client of another fake in the process, on the same account,
// still sends.
func TestTwoFakesShareNoHold(t *testing.T) {
	limited := `{"message":"You have exceeded a secondary rate limit. Please wait a few minutes before you try again.","status":"403"}`
	for _, p := range []forgeapi.Product{forgeapi.ProductGitHubCom, forgeapi.ProductGHES} {
		t.Run(p.String(), func(t *testing.T) {
			for name, tok := range map[string]string{"anonymous": "", "signed_in": "ghp_example"} {
				t.Run(name, func(t *testing.T) {
					open := func(f *githubtest.Fake) *forgeapi.Client {
						c := f.Client(t, tok)
						if tok != "" {
							if _, err := c.Whoami(t.Context()); err != nil {
								t.Fatalf("Setup: Whoami = %v", err)
							}
						}
						return c
					}
					held := seeded(t, p)
					held.Answer("GET /repositories/3", http.StatusForbidden, nil, limited)
					if e := asError(t, func() error { _, err := open(held).ReadRepo(t.Context(), forgeapi.ByForgeID(3)); return err }()); e.Kind != forgeapi.KindRateLimited {
						t.Fatalf("Setup: ReadRepo on the limited fake = %v, want rate limited", e)
					}
					if e := asError(t, func() error { _, err := open(held).ReadRepo(t.Context(), forgeapi.ByForgeID(3)); return err }()); e.Code != forgeapi.CodeReserveHeld {
						t.Errorf("ReadRepo by a second client of the limited fake = %v, want the hold", e)
					}
					other := seeded(t, p)
					if _, err := open(other).ReadRepo(t.Context(), forgeapi.ByForgeID(3)); err != nil {
						t.Errorf("ReadRepo on another fake = %v, want the repository", err)
					}
					if n := other.Sent("GET /repositories/3"); n != 1 {
						t.Errorf("the other fake was sent %d reads, want 1", n)
					}
				})
			}
		})
	}
}

// TestFakesAnswerAsRecorded holds every route the conformance fixtures
// record to the fake's answer on a freshly seeded fake: the recorded status,
// and each member the fixture's body holds, held by the fake's with the
// same JSON type.
func TestFakesAnswerAsRecorded(t *testing.T) {
	dir := filepath.Join("..", "..", "conformance", "testdata", "github")
	files, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil || len(files) == 0 {
		t.Fatalf("Setup: no fixtures under %s: %v", dir, err)
	}
	checked := 0
	for _, file := range files {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("Setup: %v", err)
		}
		var fx struct {
			Routes []fixtureRoute `json:"routes"`
		}
		if err := json.Unmarshal(b, &fx); err != nil {
			t.Fatalf("Setup: decoding %s: %v", file, err)
		}
		documents := 0
		for _, w := range fx.Routes {
			name := filepath.Base(file) + "_" + w.Method + strings.ReplaceAll(w.Path, "/", "_")
			key := filepath.Base(file)
			if w.GraphQL {
				if documents++; documents > 1 {
					key += "#" + strconv.Itoa(documents)
				}
			}
			t.Run(name, func(t *testing.T) {
				answerAsRecorded(t, key, &w)
			})
			checked++
		}
	}
	if checked < 60 {
		t.Errorf("checked %d recorded routes, want every route of the fixtures", checked)
	}
}

// answerAsRecorded sends w's request to a freshly seeded fake and holds
// the answer to w's status and shape.
func answerAsRecorded(t *testing.T, file string, w *fixtureRoute) {
	t.Helper()
	f := seeded(t, forgeapi.ProductGHES)
	root := strings.TrimSuffix(f.APIURL(), "/api/v3")
	method, target, req := w.Method, f.APIURL()+strings.ReplaceAll(w.Path, "/{}", "/31"), ""
	switch {
	case w.GraphQL:
		body, ok := documentRequests[file]
		if !ok {
			t.Fatalf("Setup: no document request for %s", file)
		}
		method, target, req = http.MethodPost, root+"/api/graphql", body
	case w.Method != http.MethodGet:
		r, ok := writeRequests[w.Method+" "+w.Path]
		if !ok {
			t.Fatalf("Setup: no request for %s %s", w.Method, w.Path)
		}
		req = r
	}
	if q := sentQuery(t, "", w.Query); q != "" {
		target += "?" + q
	}
	r, err := http.NewRequestWithContext(t.Context(), method, target, strings.NewReader(req))
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	r.Header.Set("Authorization", "Bearer ghp_example")
	if w.Accept != "" {
		r.Header.Set("Accept", w.Accept)
	}
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatalf("%s %s: %v", method, w.Path, err)
	}
	defer resp.Body.Close()
	got, _ := io.ReadAll(resp.Body)
	want := w.Status
	if want == 0 {
		want = http.StatusOK
	}
	if resp.StatusCode != want {
		t.Fatalf("%s %s = %d %s, want %d", method, w.Path, resp.StatusCode, got, want)
	}
	if w.Text != nil {
		if string(got) != *w.Text {
			t.Errorf("%s %s = %q, want %q", method, w.Path, got, *w.Text)
		}
		return
	}
	if len(w.Body) == 0 || string(w.Body) == "null" {
		return
	}
	for _, d := range shapeDiff("", decode(t, w.Body), decode(t, got)) {
		t.Errorf("%s %s: %s", method, w.Path, d)
	}
}

func decode(t *testing.T, b []byte) any {
	t.Helper()
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatalf("decoding %s: %v", b, err)
	}
	return v
}

// shapeDiff is each member want holds that got lacks or holds at another
// JSON type; a recorded null admits any type.
func shapeDiff(at string, want, got any) []string {
	switch w := want.(type) {
	case nil:
		return nil
	case map[string]any:
		g, ok := got.(map[string]any)
		if !ok {
			return []string{at + " is not an object"}
		}
		var out []string
		for k, v := range w {
			gv, ok := g[k]
			if !ok {
				out = append(out, at+"."+k+" is missing")
				continue
			}
			out = append(out, shapeDiff(at+"."+k, v, gv)...)
		}
		return out
	case []any:
		g, ok := got.([]any)
		if !ok {
			return []string{at + " is not an array"}
		}
		if len(w) == 0 || len(g) == 0 {
			return nil
		}
		return shapeDiff(at+"[0]", w[0], g[0])
	}
	if want != nil && got != nil && kindOf(want) != kindOf(got) {
		return []string{at + " has another type"}
	}
	return nil
}

func kindOf(v any) string {
	switch v.(type) {
	case string:
		return "string"
	case float64:
		return "number"
	case bool:
		return "bool"
	}
	return "other"
}
