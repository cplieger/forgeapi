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
	// The canonical commit's parent, a root holding no file: no list under a
	// path lists it.
	f.Commits.Add("example/example", &githubtest.Commit{SHA: "9e8d7c6b5a4f3e2d1c0b9a8f7e6d5c4b3a2f1e0d", CommittedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)})
	f.Commits.Add("example/example", &githubtest.Commit{
		SHA: "1f0e7b3c9a5d84620ef1c3b7a6d5948e2f0b1c3d", Message: "Example commit", Author: "Example User", Branches: []string{"main", "example-feature"},
		Parents: []string{"9e8d7c6b5a4f3e2d1c0b9a8f7e6d5c4b3a2f1e0d"}, AuthoredAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), CommittedAt: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC),
		Files: map[string]githubtest.File{"docs/a.txt": {Content: []byte("hello")}},
	})
	f.Commits.AddStatus("example/example", "1f0e7b3c9a5d84620ef1c3b7a6d5948e2f0b1c3d", &githubtest.Status{
		ID: 1, State: "success", Context: "example/build", Description: "Example build.", TargetURL: "https://ci.example/build/1",
		CreatedAt: time.Unix(1, 0), UpdatedAt: time.Unix(2, 0),
	})
	f.Actions.AddRun(&githubtest.WorkflowRun{
		Repo: "example/example", RepoID: 7, ID: 31, RunNumber: 4, Name: "build", DisplayTitle: "Example run",
		Path: ".github/workflows/build.yml@main", HeadBranch: "main", HeadSHA: "1f0e7b3c9a5d84620ef1c3b7a6d5948e2f0b1c3d",
		Event: "push", Status: "in_progress", WebURL: "https://forge.example/example/example/actions/runs/31",
		CreatedAt: time.Unix(1, 0), UpdatedAt: time.Unix(1, 0), StartedAt: time.Unix(1, 0), CommittedAt: time.Unix(1, 0),
	})
	return f
}

// asError is err as a *forgeapi.Error. Any other error, nil included, is
// reported and answers a zero Error, so the case's later checks still run.
func asError(t *testing.T, err error) *forgeapi.Error {
	t.Helper()
	e, ok := errors.AsType[*forgeapi.Error](err)
	if !ok {
		t.Errorf("error %v (%T), want a *forgeapi.Error", err, err)
		return &forgeapi.Error{}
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
			if o, err := c.ResolveOwner(ctx, "example"); err != nil || o.ForgeID != org.ForgeID || o.Kind != forgeapi.OwnerOrg {
				t.Errorf("ResolveOwner = (%+v, %v), want the organization", o, err)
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
			page, err := c.ListOwners(ctx)
			if err != nil || len(page.Items) != 2 || page.Items[0].Login != user.Login || page.Items[1].Login != org.Login {
				t.Errorf("ListOwners = (%+v, %v), want the user then the organization", page, err)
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

// GitHub serves a public repository's commits, releases and tags to an
// anonymous reader and answers a private one's 404.
func TestAnAnonymousClientResolvesAndListsOnlyAPublicRepositorysRefs(t *testing.T) {
	f := seeded(t, forgeapi.ProductGitHubCom)
	secret := repo
	secret.ID, secret.Name, secret.Private = 4, "secret", true
	f.AddRepo(&secret)
	f.Commits.Add("example/secret", &githubtest.Commit{SHA: sha, Branches: []string{"main"}})
	f.Releases.Add("example/secret", &githubtest.Release{ID: 42, TagName: "v1.0.0", Author: "example-user", CreatedAt: time.Unix(1, 0), PublishedAt: time.Unix(1, 0)})
	c := f.Client(t, "")
	public := forgeapi.RepoRef{Family: forgeapi.FamilyGitHub, Selector: "example/example"}
	private := forgeapi.RepoRef{Family: forgeapi.FamilyGitHub, Selector: "example/secret"}
	if got, err := c.ResolveRef(t.Context(), public, "main"); err != nil || got.SHA != sha {
		t.Errorf("anonymous ResolveRef of the public repository = (%+v, %v), want %s", got, err, sha)
	}
	if page, err := c.ListReleases(t.Context(), public); err != nil || len(page.Items) != 1 {
		t.Errorf("anonymous ListReleases of the public repository = (%+v, %v), want its release", page.Items, err)
	}
	for name, read := range map[string]func() error{
		"ResolveRef":   func() error { _, err := c.ResolveRef(t.Context(), private, "main"); return err },
		"ListReleases": func() error { _, err := c.ListReleases(t.Context(), private); return err },
		"ReleaseByTag": func() error { _, err := c.ReleaseByTag(t.Context(), private, "v1.0.0"); return err },
		"ListTags":     func() error { _, err := c.ListTags(t.Context(), private); return err },
	} {
		if e := asError(t, read()); e.Kind != forgeapi.KindNotFound {
			t.Errorf("anonymous %s of the private repository = %v, want not found", name, e.Kind)
		}
	}
	for _, r := range f.Requests() {
		if r.Authorized {
			t.Errorf("an anonymous read sent %s with an Authorization header", r.Route)
		}
	}
}

// GitHub resolves a ref by git's rules: a full or unique abbreviated id, a
// branch or a tag, bare or qualified as heads/ and tags/, an annotated tag
// peeled to its commit
// (https://docs.github.com/en/rest/commits/commits#get-a-commit, "ref").
func TestTheFakeResolvesEveryRefFormGitHubTakes(t *testing.T) {
	const tagged = "2b1c0d9e8f7a6b5c4d3e2f1a0b9c8d7e6f5a4b3c"
	f := seeded(t, forgeapi.ProductGitHubCom)
	f.Commits.Add("example/example", &githubtest.Commit{SHA: tagged, Message: "Tagged commit", Parents: []string{sha}})
	f.Releases.AddTag("example/example", githubtest.Tag{Name: "v2.0.0", Commit: tagged, Message: "Annotated.", Annotated: true})
	f.Releases.AddTag("example/example", githubtest.Tag{Name: "v2.0.1", Commit: tagged})
	c := f.Client(t, "ghp_example")
	ref := forgeapi.RepoRef{Family: forgeapi.FamilyGitHub, Selector: "example/example"}
	for name, want := range map[string]string{
		sha: sha, "main": sha, "heads/main": sha, "v1.0.0": sha, "tags/v1.0.0": sha, sha[:12]: sha,
		tagged: tagged, "v2.0.0": tagged, "tags/v2.0.0": tagged, "v2.0.1": tagged, "tags/v2.0.1": tagged, tagged[:7]: tagged,
		"HEAD": sha, strings.ToUpper(tagged[:7]): tagged, strings.ToUpper(sha): sha,
	} {
		if got, err := c.ResolveRef(t.Context(), ref, name); err != nil || got.SHA != want {
			t.Errorf("ResolveRef(%q) = (%q, %v), want %s", name, got.SHA, err, want)
		}
	}
	for _, name := range []string{"gone", "heads/v1.0.0", "tags/main"} {
		_, err := c.ResolveRef(t.Context(), ref, name)
		if e := asError(t, err); e.Kind != forgeapi.KindNotFound {
			t.Errorf("ResolveRef(%q) = %v, want not found: the repository holds no commit there", name, e.Kind)
		}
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
		{"/repos/example/inside/commits/main", "Bearer " + token.Token, http.StatusOK},
		{"/repos/example/inside/releases", "Bearer " + token.Token, http.StatusOK},
		{"/repos/example/inside/tags", "Bearer " + token.Token, http.StatusOK},
		{"/repos/example/outside/commits/main", "Bearer " + token.Token, http.StatusNotFound},
		{"/repos/example/outside/git/commits/" + sha, "Bearer " + token.Token, http.StatusNotFound},
		{"/repos/example/outside/releases", "Bearer " + token.Token, http.StatusNotFound},
		{"/repos/example/outside/releases/latest", "Bearer " + token.Token, http.StatusNotFound},
		{"/repos/example/outside/releases/tags/v1.0.0", "Bearer " + token.Token, http.StatusNotFound},
		{"/repos/example/outside/tags", "Bearer " + token.Token, http.StatusNotFound},
		{"/repos/example/outside/git/matching-refs/tags/v", "Bearer " + token.Token, http.StatusNotFound},
		{"/repos/example/outside/commits/main", "Bearer ghp_example", http.StatusOK},
		{"/repos/example/missing/commits/main", "Bearer ghp_example", http.StatusNotFound},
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

// GitHub tags only an object the repository holds: a ref or a tag object
// naming an id it has no commit of answers 422 "Object does not exist", and
// a tag object made in one repository names nothing in another
// (https://docs.github.com/en/rest/git/refs#create-a-reference).
func TestATagNamingNoCommitOfTheRepositoryIsRefusedAndWritesNothing(t *testing.T) {
	const absent, elsewhere = "0000000000000000000000000000000000000000", "2b1c0d9e8f7a6b5c4d3e2f1a0b9c8d7e6f5a4b3c"
	f := seeded(t, forgeapi.ProductGitHubCom)
	other := repo
	other.ID, other.Name = 5, "other"
	f.AddRepo(&other)
	f.Commits.Add("example/other", &githubtest.Commit{SHA: elsewhere, Branches: []string{"main"}})
	c := f.Client(t, "ghp_example")
	ref := forgeapi.RepoRef{Family: forgeapi.FamilyGitHub, Selector: "example/example"}
	for _, target := range []string{absent, elsewhere} {
		for _, message := range []string{"", "Annotated."} {
			_, err := c.CreateTag(t.Context(), ref, forgeapi.NewTag{Name: "v9.0.0", Target: target, Message: message})
			if e := asError(t, err); e.Status != http.StatusUnprocessableEntity {
				t.Errorf("CreateTag(at %s, message %q) answered %d, want 422", target[:7], message, e.Status)
			}
		}
	}
	if tags := f.Releases.Tags("example/example"); len(tags) != 1 {
		t.Errorf("the refused tags left %d tags, want the seeded one: %+v", len(tags), tags)
	}
	type request struct{ repo, path, body string }
	post := func(r request) (int, string) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, f.APIURL()+"/repos/"+r.repo+r.path, strings.NewReader(r.body))
		if err != nil {
			t.Fatalf("Setup: NewRequest: %v", err)
		}
		req.Header.Set("Authorization", "Bearer ghp_example")
		resp, err := http.DefaultTransport.RoundTrip(req)
		if err != nil {
			t.Fatalf("POST %s: %v", r.path, err)
		}
		defer resp.Body.Close()
		answer, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(answer)
	}
	status, made := post(request{repo: "example/other", path: "/git/tags", body: `{"tag":"v9.0.0","message":"m","object":"` + elsewhere + `","type":"commit"}`})
	var object struct {
		SHA string `json:"sha"`
	}
	if status != http.StatusCreated || json.Unmarshal([]byte(made), &object) != nil {
		t.Fatalf("Setup: the tag object in example/other = %d %s", status, made)
	}
	if status, answer := post(request{repo: "example/example", path: "/git/refs", body: `{"ref":"refs/tags/v9.0.0","sha":"` + object.SHA + `"}`}); status != http.StatusUnprocessableEntity {
		t.Errorf("a ref in example/example at example/other's tag object = %d %s, want 422", status, answer)
	}
	if tags := f.Releases.Tags("example/example"); len(tags) != 1 {
		t.Errorf("the refused ref left %d tags, want the seeded one", len(tags))
	}
}

// A ref keeps the name it was written under and names its object by the
// object's own id: a commit id or a tag object id in either case is stored
// as the object's, any number of refs may name one tag object, each
// peeling to its commit, a ref written twice answers 422 "Reference already
// exists", and a deleted ref's name takes the object again
// (https://docs.github.com/en/rest/git/refs#create-a-reference). A tag
// copied into another repository names no object of the first.
func TestATagRefKeepsItsNameAndNamesItsObject(t *testing.T) {
	const tagged = "2b1c0d9e8f7a6b5c4d3e2f1a0b9c8d7e6f5a4b3c"
	f := seeded(t, forgeapi.ProductGitHubCom)
	f.Commits.Add("example/example", &githubtest.Commit{SHA: tagged, Branches: []string{"next"}})
	f.Releases.Add("example/example", &githubtest.Release{ID: 0xabc, TagName: "v0.1.0", Target: tagged})
	other := repo
	other.ID, other.Name = 5, "other"
	f.AddRepo(&other)
	type request struct{ method, path, body string }
	call := func(r request) (int, string) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), r.method, f.APIURL()+r.path, strings.NewReader(r.body))
		if err != nil {
			t.Fatalf("Setup: NewRequest: %v", err)
		}
		req.Header.Set("Authorization", "Bearer ghp_example")
		resp, err := http.DefaultTransport.RoundTrip(req)
		if err != nil {
			t.Fatalf("%s %s: %v", r.method, r.path, err)
		}
		defer resp.Body.Close()
		answer, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(answer)
	}
	const at = "/repos/example/example"
	status, made := call(request{method: http.MethodPost, path: at + "/git/tags", body: `{"tag":"inner","message":"m","object":"` + strings.ToUpper(tagged) + `","type":"commit"}`})
	var object struct {
		SHA    string `json:"sha"`
		Object struct {
			SHA string `json:"sha"`
		} `json:"object"`
	}
	if status != http.StatusCreated || json.Unmarshal([]byte(made), &object) != nil || object.Object.SHA != tagged || strings.Trim(object.SHA, "0123456789") == "" {
		t.Fatalf("Setup: the tag object of %s = %d %s, want one naming %s by an id with a hex letter", strings.ToUpper(tagged), status, made, tagged)
	}
	for _, write := range []struct{ ref, sha string }{{"light", strings.ToUpper(tagged)}, {"v8.0.0", object.SHA}, {"v8.1.0", strings.ToUpper(object.SHA)}} {
		if status, answer := call(request{method: http.MethodPost, path: at + "/git/refs", body: `{"ref":"refs/tags/` + write.ref + `","sha":"` + write.sha + `"}`}); status != http.StatusCreated || !strings.Contains(answer, `"ref":"refs/tags/`+write.ref+`"`) {
			t.Errorf("the ref %s at %s = %d %s, want 201 under its own name", write.ref, write.sha, status, answer)
		}
	}
	if status, answer := call(request{method: http.MethodPost, path: at + "/git/refs", body: `{"ref":"refs/tags/short","sha":"` + tagged[:12] + `"}`}); status != http.StatusUnprocessableEntity {
		t.Errorf("a ref at the abbreviated id %s = %d %s, want 422: a ref names a whole object id", tagged[:12], status, answer)
	}
	if status, answer := call(request{method: http.MethodPost, path: at + "/git/refs", body: `{"ref":"refs/tags/v8.0.0","sha":"` + object.SHA + `"}`}); status != http.StatusUnprocessableEntity || !strings.Contains(answer, "Reference already exists") {
		t.Errorf("the ref v8.0.0 written again = %d %s, want 422 Reference already exists", status, answer)
	}
	got := map[string]githubtest.Tag{}
	for _, tag := range f.Releases.Tags("example/example") {
		got[tag.Name] = tag
	}
	for name, annotated := range map[string]bool{"light": false, "v8.0.0": true, "v8.1.0": true} {
		if tag, ok := got[name]; !ok || tag.Commit != tagged || tag.Annotated != annotated {
			t.Errorf("the tag %s = %+v (held %t), want it at %s, annotated %t", name, tag, ok, tagged, annotated)
		}
	}
	if _, ok := got["inner"]; ok {
		t.Error("a ref took its tag object's name inner")
	}
	if status, answer := call(request{method: http.MethodGet, path: at + "/git/matching-refs/tags/v8"}); status != http.StatusOK || strings.Count(answer, `"sha":"`+object.SHA+`"`) != 2 {
		t.Errorf("the matching refs under v8 = %d %s, want both refs naming the tag object %s", status, answer, object.SHA)
	}
	if status, answer := call(request{method: http.MethodDelete, path: at + "/git/refs/tags/v8.0.0"}); status != http.StatusNoContent {
		t.Fatalf("deleting the ref v8.0.0 = %d %s, want 204", status, answer)
	}
	if status, answer := call(request{method: http.MethodPost, path: at + "/git/refs", body: `{"ref":"refs/tags/v8.0.0","sha":"` + object.SHA + `"}`}); status != http.StatusCreated || !strings.Contains(answer, `"sha":"`+object.SHA+`"`) {
		t.Errorf("the deleted ref v8.0.0 written again at its tag object = %d %s, want 201 naming %s", status, answer, object.SHA)
	}
	f.Releases.AddTag("example/other", got["v8.0.0"])
	status, answer := call(request{method: http.MethodGet, path: "/repos/example/other/git/matching-refs/tags/v8"})
	var copied []struct {
		Ref    string `json:"ref"`
		Object struct {
			SHA  string `json:"sha"`
			Type string `json:"type"`
		} `json:"object"`
	}
	if status != http.StatusOK || json.Unmarshal([]byte(answer), &copied) != nil || len(copied) != 1 || copied[0].Ref != "refs/tags/v8.0.0" || copied[0].Object.Type != "tag" {
		t.Fatalf("the matching refs of a tag copied into example/other = %d %s, want its one tag ref", status, answer)
	}
	if id := copied[0].Object.SHA; len(id) != 40 || strings.Trim(id, "0123456789abcdef") != "" || id == object.SHA || id == tagged {
		t.Errorf("the tag copied into example/other names the tag object %q, want a whole tag object id, neither example/example's %s nor the commit %s", id, object.SHA, tagged)
	}
}

// A pull request opens from the branch its head names, never from a tag of
// the same name: GitHub's head is "the name of the branch"
// (https://docs.github.com/en/rest/pulls/pulls#create-a-pull-request).
func TestAPullRequestOpensFromTheBranchNotATagOfTheSameName(t *testing.T) {
	const tagged = "2b1c0d9e8f7a6b5c4d3e2f1a0b9c8d7e6f5a4b3c"
	f := seeded(t, forgeapi.ProductGitHubCom)
	f.Commits.Add("example/example", &githubtest.Commit{SHA: tagged, Parents: []string{sha}})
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

// GitHub takes a status write by the commit's id, and the status belongs
// to that commit
// (https://docs.github.com/en/rest/commits/statuses#create-a-commit-status).
func TestAStatusWrittenByTheCommitsIDIsTheCommits(t *testing.T) {
	f := seeded(t, forgeapi.ProductGitHubCom)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, f.APIURL()+"/repos/example/example/statuses/"+sha, strings.NewReader(`{"state":"failure","context":"example/full"}`))
	if err != nil {
		t.Fatalf("Setup: NewRequest: %v", err)
	}
	req.Header.Set("Authorization", "Bearer ghp_example")
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		t.Fatalf("POST the status: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST the status = %d, want 201", resp.StatusCode)
	}
	checks, err := f.Client(t, "ghp_example").CommitStatus(t.Context(), forgeapi.RepoRef{Family: forgeapi.FamilyGitHub, Selector: "example/example"}, sha)
	if err != nil || checks.Failing != 1 {
		t.Errorf("CommitStatus(%s) = (%+v, %v), want the status written by its id", sha, checks, err)
	}
}

// sha is the canonical subject's commit.
const sha = "1f0e7b3c9a5d84620ef1c3b7a6d5948e2f0b1c3d"

// recordedRequest is what a fixture route is sent with: a write's body, as
// GitHub's REST pages document the route's parameters, and an upload's
// query and type.
type recordedRequest struct {
	body, query, contentType string
}

// writeRequests is each write route of the fixtures, keyed by its method
// and path, with the request that drives it.
var writeRequests = map[string]recordedRequest{
	"POST /repos/example/example/issues":                            {body: `{"title":"Example issue","body":"Example issue body.","type":"Bug","labels":["example-label"]}`},
	"PATCH /repos/example/example/issues/1":                         {body: `{"state":"closed","state_reason":"completed"}`},
	"PUT /repos/example/example/issues/1/lock":                      {body: `{"lock_reason":"resolved"}`},
	"DELETE /repos/example/example/issues/1/lock":                   {},
	"POST /repos/example/example/issues/1/comments":                 {body: `{"body":"Example comment."}`},
	"POST /repos/example/example/issues/1/labels":                   {body: `{"labels":["example-label"]}`},
	"DELETE /repos/example/example/issues/1/labels/example-label":   {},
	"POST /repos/example/example/labels":                            {body: `{"name":"other-label","color":"ededed","description":"Example label."}`},
	"PATCH /repos/example/example/labels/example-label":             {body: `{"description":"Example label."}`},
	"DELETE /repos/example/example/labels/example-label":            {},
	"POST /repos/example/example/releases":                          {body: `{"tag_name":"v1.0.1","name":"Example release","draft":false,"prerelease":false}`},
	"PATCH /repos/example/example/releases/41":                      {body: `{"name":"Example release"}`},
	"DELETE /repos/example/example/releases/41":                     {},
	"POST /api/uploads/repos/example/example/releases/41/assets":    {body: "example bytes", query: "name=other.tar.gz", contentType: "application/gzip"},
	"DELETE /repos/example/example/releases/assets/51":              {},
	"POST /repos/example/example/git/tags":                          {body: `{"tag":"v1.0.1","message":"Example tag.","object":"` + sha + `","type":"commit"}`},
	"POST /repos/example/example/git/refs":                          {body: `{"ref":"refs/tags/v1.0.1","sha":"` + sha + `"}`},
	"DELETE /repos/example/example/git/refs/tags/v1.0.0":            {},
	"POST /repos/example/example/statuses/" + sha:                   {body: `{"state":"success","context":"example/build","description":"Example build."}`},
	"POST /repos/example/example/actions/runs/{}/cancel":            {},
	"POST /repos/example/example/actions/runs/{}/rerun-failed-jobs": {},
	"PATCH /repos/example/example":                                  {body: `{"description":"Example repository."}`},
	"POST /repos/example/example/pulls":                             {body: `{"title":"Example pull request","body":"Example body.","head":"example-feature","base":"main"}`},
	"PATCH /repos/example/example/pulls/1":                          {body: `{"state":"closed"}`},
	"POST /repos/example/example/pulls/1/reviews":                   {body: `{"event":"COMMENT","body":"Example comment."}`},
	"POST /repos/example/example/pulls/1/requested_reviewers":       {body: `{"reviewers":["example-reviewer"]}`},
	"PUT /repos/example/example/pulls/1/update-branch":              {},
	"PUT /repos/example/example/pulls/1/merge":                      {body: `{"sha":"` + sha + `","merge_method":"merge"}`},
	"PUT /repos/example/example/pulls/1/merge-async":                {body: `{"sha":"` + sha + `","merge_method":"merge","merge_action":"default","bypass_rules":false}`},
	"PUT /repos/example/example/topics":                             {body: `{"names":["example"]}`},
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
	method, target, req := w.Method, f.APIURL()+strings.ReplaceAll(w.Path, "/{}", "/31"), recordedRequest{}
	switch {
	case w.GraphQL:
		body, ok := documentRequests[file]
		if !ok {
			t.Fatalf("Setup: no document request for %s", file)
		}
		method, target, req = http.MethodPost, root+"/api/graphql", recordedRequest{body: body}
	case strings.HasPrefix(w.Path, "/api/uploads/"):
		target = root + w.Path
		fallthrough
	case w.Method != http.MethodGet:
		r, ok := writeRequests[w.Method+" "+w.Path]
		if !ok {
			t.Fatalf("Setup: no request for %s %s", w.Method, w.Path)
		}
		req = r
	}
	if q := sentQuery(t, req.query, w.Query); q != "" {
		target += "?" + q
	}
	r, err := http.NewRequestWithContext(t.Context(), method, target, strings.NewReader(req.body))
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	r.Header.Set("Authorization", "Bearer ghp_example")
	if w.Accept != "" {
		r.Header.Set("Accept", w.Accept)
	}
	if req.contentType != "" {
		r.Header.Set("Content-Type", req.contentType)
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
