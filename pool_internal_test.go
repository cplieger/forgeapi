package forgeapi

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/spec"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// TestADriverRequestIsDeclaredByItsRow holds every request a driver sends to
// its row: the row's kind, replay and redirect policies, pool, price and query
// keys, and a row the spec does not declare leaves the request undeclared,
// which the transport refuses before sending.
func TestADriverRequestIsDeclaredByItsRow(t *testing.T) {
	h := giteaNewHarness(t, map[string]string{})
	conn := h.driver.core
	for _, c := range []struct {
		op, row    string
		query      []string
		noRedirect bool
	}{
		{op: "Whoami", row: "GET /user", noRedirect: true},
		{op: "ListRepos", row: "GET /user/repos", query: []string{"page", "limit"}},
	} {
		req := declare(conn, c.row, &transport.Request{Op: c.op, Method: http.MethodGet})
		if req.Exchange != transport.ExchangeRead || req.Replay != transport.ReplayRead || req.NoRedirect != c.noRedirect {
			t.Errorf("declare(%s, %s) = %v, %v, NoRedirect %v, want a read resent as a read, NoRedirect %v", c.op, c.row, req.Exchange, req.Replay, req.NoRedirect, c.noRedirect)
		}
		if got := req.Row; got.Name != c.row || got.Pool != PoolService || got.Estimate != 1 || got.Points != 0 || !slices.Equal(got.Query, c.query) {
			t.Errorf("declare(%s, %s) = row %+v, want %s on %s at estimate 1 declaring %v", c.op, c.row, got, c.row, PoolService, c.query)
		}
	}
	for _, c := range []struct{ op, row string }{{"Whoami", "GET /nowhere"}, {"NoSuchOperation", "GET /user"}} {
		req := declare(conn, c.row, &transport.Request{Op: c.op, Method: http.MethodGet, Path: "/user"})
		if req.Exchange != 0 || req.Replay != 0 || req.NoRedirect || req.Row.Name != "" || req.Row.Pool != "" || req.Row.Query != nil {
			t.Errorf("declare(%s, %s) = %+v, want it undeclared", c.op, c.row, req)
		}
		_, err := conn.Do(t.Context(), req)
		var fe *transport.Failure
		if !giteaAsForgeError(err, &fe) || fe.Code != CodeRequestInvalid {
			t.Errorf("sending %s's undeclared %s = %v, want %s", c.op, c.row, err, CodeRequestInvalid)
		}
	}
	if got := h.instance.arrived(); len(got) != 0 {
		t.Errorf("the instance saw %v, want nothing: an undeclared request is refused before it is sent", got)
	}
}

// statedValue sets the Value of the literal op's entry on product p states
// for field to value until the test ends; the table is a package global, so
// the test runs serially.
func statedValue(t *testing.T, p spec.Product, op, field, value string) {
	t.Helper()
	for i := range spec.Table {
		e := &spec.Table[i]
		if e.Product != p || e.Op() != op {
			continue
		}
		for j := range e.Sends {
			if s := &e.Sends[j]; s.Field == field && s.Holds == spec.HoldsLiteral {
				was := s.Value
				s.Value = value
				t.Cleanup(func() { s.Value = was })
				return
			}
		}
	}
	t.Fatalf("Setup: %s's %s states no literal %s", p, op, field)
}

// TestAStatedRequestDefaultIsTheTablesValue holds the request builders to the
// spec table's Sends column: a literal's Value changed in the table is the
// value the request carries, on the rows whose query takes it alone.
func TestAStatedRequestDefaultIsTheTablesValue(t *testing.T) {
	t.Run("list_owners_all_available", func(t *testing.T) {
		statedValue(t, spec.GitLab, "ListOwners", "all_available", "true")
		var mu sync.Mutex
		var asked url.Values
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			body := gitlabCurrentBody
			if r.URL.Path == "/api/v4/groups" {
				mu.Lock()
				asked = r.URL.Query()
				mu.Unlock()
				body = gitlabGroups(7)
			}
			gitlabLastPage(w.Header(), r, body)
			if _, err := w.Write([]byte(body)); err != nil {
				t.Errorf("Setup: %v", err)
			}
		}))
		t.Cleanup(srv.Close)
		d, err := gitlabOpen(&Connection{WebBaseURL: srv.URL, Credential: tokens("unit-placeholder")}, time.Now,
			WithWireTransport(srv.Client().Transport), WithPlaintextHTTP(true), WithPrivateAddresses(true))
		if err != nil {
			t.Fatalf("Setup: %v", err)
		}
		if _, err := (&Client{d: d}).ListOwners(t.Context()); err != nil {
			t.Fatalf("ListOwners = %v", err)
		}
		mu.Lock()
		defer mu.Unlock()
		if got := asked.Get("all_available"); got != "true" {
			t.Errorf("the groups read sent all_available=%q, want the table's true", got)
		}
	})
	t.Run("list_repos_membership", func(t *testing.T) {
		statedValue(t, spec.GitLab, "ListRepos", "membership", "false")
		f := newRepoListForge(map[string]repoListAnswer{repoListGitLab: {body: repoRows(gitlabListRow(3, "public"))}})
		if _, err := repoListClient(t, "gitlab", f, "").ListRepos(t.Context()); err != nil {
			t.Fatalf("ListRepos = %v", err)
		}
		if got := f.last(t, repoListGitLab).query.Get("membership"); got != "false" {
			t.Errorf("ListRepos sent membership=%q, want the table's false", got)
		}
	})
	t.Run("grant_probe_hide_secret_as_shipped", func(t *testing.T) {
		const scanning = "GET /api/v3/repos/example/example/secret-scanning/alerts"
		h := githubNewHarness(t, map[string]string{
			githubUserRoute: githubProbeUser, githubOwnerRoute: githubProbeOrg, githubOrgReposRoute: githubProbeRepos, scanning: `[]`,
		})
		githubReopen(t, h, tokens("github_pat_placeholder"))
		if _, err := h.client.GrantCaps(t.Context(), WithProbe("example", "secret_scanning_alerts:read")); err != nil {
			t.Fatalf("GrantCaps = %v", err)
		}
		h.instance.mu.Lock()
		defer h.instance.mu.Unlock()
		if got := h.instance.queries[scanning]; got.Get("hide_secret") != "true" {
			t.Errorf("the secret-scanning probe asked %v, want hide_secret=true", got)
		}
	})
	t.Run("grant_probe_hide_secret", func(t *testing.T) {
		statedValue(t, spec.GitHub, "GrantCaps", "hide_secret", "edited")
		const scanning, hooks = "GET /api/v3/repos/example/example/secret-scanning/alerts", "GET /api/v3/repos/example/example/hooks"
		h := githubNewHarness(t, map[string]string{
			githubUserRoute: githubProbeUser, githubOwnerRoute: githubProbeOrg, githubOrgReposRoute: githubProbeRepos,
			scanning: `[]`, hooks: `[]`,
		})
		githubReopen(t, h, tokens("github_pat_placeholder"))
		if _, err := h.client.GrantCaps(t.Context(), WithProbe("example", "secret_scanning_alerts:read", "repository_hooks:read")); err != nil {
			t.Fatalf("GrantCaps = %v", err)
		}
		h.instance.mu.Lock()
		defer h.instance.mu.Unlock()
		if got := h.instance.queries[scanning]; got.Get("hide_secret") != "edited" || got.Get("per_page") != "1" {
			t.Errorf("the secret-scanning probe asked %v, want the table's hide_secret=edited and per_page=1", got)
		}
		if got := h.instance.queries[hooks]; got.Has("hide_secret") {
			t.Errorf("the hooks probe asked %v, want no hide_secret: its row's query does not take it", got)
		}
		if got := h.instance.queries[githubOrgReposRoute]; got.Has("hide_secret") {
			t.Errorf("the repository page asked %v, want no hide_secret: its row's query does not take it", got)
		}
	})
}
