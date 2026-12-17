package forgeapi_test

import (
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"

	"github.com/cplieger/forgeapi/v3"
)

// capsFake answers each route in routes with its body and header, every other
// request 404, and records the method and path of every request and the
// query of the latest on each.
type capsFake struct {
	srv     *httptest.Server
	queries map[string]url.Values
	seen    []string
	mu      sync.Mutex
}

func newCapsFake(t *testing.T, header http.Header, routes map[string]string) *capsFake {
	t.Helper()
	f := &capsFake{queries: map[string]url.Values{}}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.seen = append(f.seen, r.Method+" "+r.URL.EscapedPath())
		f.queries[r.Method+" "+r.URL.EscapedPath()] = r.URL.Query()
		f.mu.Unlock()
		maps.Copy(w.Header(), header)
		w.Header().Set("Content-Type", "application/json")
		body, ok := routes[r.Method+" "+r.URL.EscapedPath()]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			body = `{"message":"Not Found"}`
		}
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *capsFake) requests() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.seen...)
}

// query is the query the latest request to route carried.
func (f *capsFake) query(route string) url.Values {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.queries[route]
}

func (f *capsFake) open(t *testing.T, family forgeapi.Family) *forgeapi.Client {
	t.Helper()
	opts := []forgeapi.Option{
		forgeapi.WithWireTransport(f.srv.Client().Transport), forgeapi.WithPlaintextHTTP(true), forgeapi.WithPrivateAddresses(true),
		forgeapi.WithLogger(slog.New(slog.DiscardHandler)),
	}
	client, err := forgeapi.Open(t.Context(), withStatic(t, forgeapi.Connection{WebBaseURL: f.srv.URL, Family: family}, opts...), opts...)
	if err != nil {
		t.Fatalf("Setup: Open = %v", err)
	}
	t.Cleanup(client.Close)
	return client
}

const (
	capsSettings      = `{"max_response_items":50}`
	capsForgejoMarker = `{"version":"11.0.0+gitea-1.22.0"}`
)

// Caps answers what the client holds and never sends a request: on a pinned
// GitHub or GitLab connection, which reads nothing in Open, and on a pinned
// Gitea family after its witness exchange.
func TestCapsSendsNoRequest(t *testing.T) {
	for _, tc := range []struct {
		name    string
		header  http.Header
		routes  map[string]string
		family  forgeapi.Family
		product forgeapi.Product
		opened  int
	}{
		{name: "ghes", header: http.Header{"X-Github-Request-Id": {"ID"}}, family: forgeapi.FamilyGitHub, product: forgeapi.ProductGHES},
		{name: "gitlab", header: http.Header{"X-Gitlab-Meta": {`{"version":"1"}`}}, family: forgeapi.FamilyGitLab, product: forgeapi.ProductGitLab},
		{
			name:   "gitea",
			routes: map[string]string{"GET /api/v1/version": `{"version":"1.22.0"}`, "GET /swagger.v1.json": giteaDocument},
			family: forgeapi.FamilyGitea, product: forgeapi.ProductGitea, opened: 2,
		},
		{
			name:   "forgejo",
			routes: map[string]string{"GET /api/v1/version": capsForgejoMarker},
			family: forgeapi.FamilyGitea, product: forgeapi.ProductForgejo, opened: 1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCapsFake(t, tc.header, tc.routes)
			client := f.open(t, tc.family)
			if got := len(f.requests()); got != tc.opened {
				t.Fatalf("Open sent %q, want %d requests", f.requests(), tc.opened)
			}
			for range 2 {
				caps := client.Caps()
				if caps.Family != tc.family || caps.Product != tc.product || caps.Instance != forgeapi.InstanceOther {
					t.Errorf("Caps() = family %v product %v instance %v, want %v, %v and %v",
						caps.Family, caps.Product, caps.Instance, tc.family, tc.product, forgeapi.InstanceOther)
				}
			}
			if got := f.requests(); len(got) != tc.opened {
				t.Errorf("Caps sent %q, want nothing", got[tc.opened:])
			}
		})
	}
}

// A pinned Gitea family's re-run verdict and scope come from the version its
// witness read, with no other request, whatever the API document declares,
// and stay unknown on a version the table cannot place.
func TestAPinnedGiteaFamilysCapsAnswersFromItsVersion(t *testing.T) {
	rerunDoc := `{"info":{"title":"Gitea API"},"paths":{"/repos/{owner}/{repo}/actions/runs/{run}/rerun-failed-jobs":{}}}`
	for _, tc := range []struct {
		name    string
		routes  map[string]string
		support forgeapi.Support
		scope   forgeapi.RerunScope
		opened  int
	}{
		{
			name:    "gitea_1.22_declaring_the_route",
			routes:  map[string]string{"GET /api/v1/version": `{"version":"1.22.0"}`, "GET /swagger.v1.json": rerunDoc},
			support: forgeapi.SupportNo, scope: forgeapi.RerunScopeUnknown, opened: 2,
		},
		{
			name:    "gitea_1.26_declaring_none",
			routes:  map[string]string{"GET /api/v1/version": `{"version":"1.26.0"}`, "GET /swagger.v1.json": giteaDocument},
			support: forgeapi.SupportYes, scope: forgeapi.RerunScopeFailedJobs, opened: 2,
		},
		{
			name:    "forgejo_11",
			routes:  map[string]string{"GET /api/v1/version": capsForgejoMarker},
			support: forgeapi.SupportNo, scope: forgeapi.RerunScopeUnknown, opened: 1,
		},
		{
			name:    "forgejo_17",
			routes:  map[string]string{"GET /api/v1/version": `{"version":"17.0.0+gitea-1.22.0"}`},
			support: forgeapi.SupportYes, scope: forgeapi.RerunScopeWholeRun, opened: 1,
		},
		{
			name:    "forgejo_17_describe",
			routes:  map[string]string{"GET /api/v1/version": `{"version":"17.0.0-166-9de2751+gitea-1.22.0"}`},
			support: forgeapi.SupportYes, scope: forgeapi.RerunScopeWholeRun, opened: 1,
		},
		{
			name:    "forgejo_17_rc",
			routes:  map[string]string{"GET /api/v1/version": `{"version":"17.0.0-rc1+gitea-1.22.0"}`},
			support: forgeapi.SupportUnknown, scope: forgeapi.RerunScopeUnknown, opened: 1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCapsFake(t, nil, tc.routes)
			caps := f.open(t, forgeapi.FamilyGitea).Caps()
			if got, ev := verdictOf(caps.Support(forgeapi.CapRerunChecks)), evidenceOf(caps.Support(forgeapi.CapRerunChecks)); got != tc.support || ev.Source != forgeapi.EvidenceVersion || ev.Detail == "" {
				t.Errorf("Caps()[rerun_checks] = %v, %+v, want %v from the version", got, ev, tc.support)
			}
			if verdictOf(caps.RerunScope()) != tc.scope {
				t.Errorf("Caps().RerunScope = %v, want %v", verdictOf(caps.RerunScope()), tc.scope)
			}
			if sent := f.requests(); len(sent) != tc.opened {
				t.Errorf("Open and Caps sent %q, want the witness's %d requests alone", sent, tc.opened)
			}
		})
	}
}

// A pinned Gitea-family client reads the instance's page maximum before its
// first page-numbered list and holds it, so a second list sends only its page;
// a client Open's walk detected holds it already.
func TestAGiteaFamilysFirstListReadsThePageMaximumOnce(t *testing.T) {
	routes := map[string]string{
		"GET /api/v1/version":      `{"version":"1.22.0"}`,
		"GET /swagger.v1.json":     giteaDocument,
		"GET /api/v1/settings/api": capsSettings,
		"GET /api/v1/user/repos":   `[]`,
	}
	for _, tc := range []struct {
		name     string
		family   forgeapi.Family
		settings int
	}{
		{name: "pinned", family: forgeapi.FamilyGitea, settings: 1},
		{name: "walked", family: forgeapi.FamilyUnknown, settings: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCapsFake(t, nil, routes)
			client := f.open(t, tc.family)
			opened := len(f.requests())
			for range 2 {
				if _, err := client.ListRepos(t.Context()); err != nil {
					t.Fatalf("ListRepos = %v", err)
				}
			}
			settings := 0
			for _, r := range f.requests()[opened:] {
				if r == "GET /api/v1/settings/api" {
					settings++
				}
			}
			if settings != tc.settings {
				t.Errorf("two lists sent %q, want %d settings reads", f.requests()[opened:], tc.settings)
			}
		})
	}
}
