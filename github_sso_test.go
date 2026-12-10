package forgeapi

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

const (
	githubUserReposPage = "GET /api/v3/user/repos"
	githubSSOPartial    = "partial-results; organizations=21955855,20582480"
	githubTwoRepos      = `[{"id":1,"full_name":"example/one","owner":{"id":7,"login":"example","type":"Organization"}},` +
		`{"id":2,"full_name":"example/two","owner":{"id":7,"login":"example","type":"Organization"}}]`
)

// ssoWithheld checks p is the Partial an X-GitHub-SSO partial-results header
// marks: sso_withheld, the page's rows fetched, none counted as omitted.
func ssoWithheld(t *testing.T, name string, p *Partial, rows int) {
	t.Helper()
	if p == nil || p.Reason != PartialSSOWithheld || p.Fetched != rows || p.OmittedAtLeast != 0 {
		t.Errorf("%s Partial = %+v, want sso_withheld with Fetched %d and OmittedAtLeast 0", name, p, rows)
	}
}

func TestAGitHubListPageTheSSOHeaderMarksKeepsItsRowsAndNext(t *testing.T) {
	f := githubOwnerForge()
	f.set(githubUserReposPage, githubTwoRepos, githubTwoRepos)
	f.set(githubOrgsRoute, githubOrgs(7, 8), githubOrgs(9))
	f.headers[githubUserReposPage] = http.Header{"X-Github-Sso": {githubSSOPartial}}
	f.headers[githubOrgsRoute] = http.Header{"X-Github-Sso": {githubSSOPartial}}
	c := ownerClient(t, "github", f, tokens("ghp_placeholder"))

	repos, err := c.ListRepos(t.Context(), WithPageBound(2))
	if err != nil {
		t.Fatal(err)
	}
	if len(repos.Items) != 2 || repos.Next == "" {
		t.Errorf("ListRepos = %d rows, Next %q, want both rows and the next page kept", len(repos.Items), repos.Next)
	}
	ssoWithheld(t, "ListRepos", repos.Partial, 2)

	owners, err := c.ListOwners(t.Context(), WithPageBound(3))
	if err != nil {
		t.Fatal(err)
	}
	if got := ownerIDs(owners); len(got) != 3 || owners.Next == "" {
		t.Errorf("ListOwners = %v, Next %q, want the own namespace, 7 and 8 with the next page kept", got, owners.Next)
	}
	ssoWithheld(t, "ListOwners", owners.Partial, 3)
}

func TestAGitHubListPageWithoutTheSSOHeaderIsNotPartial(t *testing.T) {
	f := githubOwnerForge()
	f.set(githubUserReposPage, githubTwoRepos)
	f.headers[githubUserReposPage] = http.Header{"X-Github-Sso": {"required; url=https://github.com/orgs/example/sso"}}
	c := ownerClient(t, "github", f, tokens("ghp_placeholder"))
	page, err := c.ListRepos(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if page.Partial != nil {
		t.Errorf("ListRepos Partial = %+v, want none", page.Partial)
	}
}

// githubETagRepos serves GET /user/repos with a fixed ETag, answering a
// matching If-None-Match with a 304 carrying sso as X-GitHub-SSO.
type githubETagRepos struct {
	sso  string
	sent []string
	mu   sync.Mutex
}

func (g *githubETagRepos) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	switch r.URL.Path {
	case "/api/v3" + githubVersionsPath:
		_, _ = w.Write([]byte(githubServedVersions))
	case "/api/v3/user/repos":
		g.sent = append(g.sent, r.Header.Get("If-None-Match"))
		w.Header().Set("ETag", `W/"repos-1"`)
		if r.Header.Get("If-None-Match") == `W/"repos-1"` {
			w.Header().Set("X-GitHub-SSO", g.sso)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		_, _ = w.Write([]byte(githubTwoRepos))
	default:
		w.WriteHeader(http.StatusInternalServerError)
	}
}

func TestANotModifiedCarryingTheSSOHeaderMarksThePage(t *testing.T) {
	g := &githubETagRepos{sso: githubSSOPartial}
	srv := httptest.NewServer(g)
	t.Cleanup(srv.Close)
	c := ownerClientOn(t, "github", srv, tokens("ghs_placeholder"))
	if first, err := c.ListRepos(t.Context()); err != nil || first.Partial != nil {
		t.Fatalf("first ListRepos = %+v, %v, want a complete page", first.Partial, err)
	}
	page, err := c.ListRepos(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	g.mu.Lock()
	sent := g.sent
	g.mu.Unlock()
	if len(sent) != 2 || sent[1] != `W/"repos-1"` {
		t.Fatalf("validators sent = %q, want the second read revalidated", sent)
	}
	if len(page.Items) != 2 {
		t.Errorf("revalidated ListRepos = %d rows, want the stored 2", len(page.Items))
	}
	ssoWithheld(t, "revalidated ListRepos", page.Partial, 2)
}
