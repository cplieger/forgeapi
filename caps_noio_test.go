package forgeapi_test

import (
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/cplieger/forgeapi/v4"
)

// capsFake answers each route in routes with its body and header, every other
// request 404, and records the method and path of every request.
type capsFake struct {
	srv  *httptest.Server
	mu   sync.Mutex
	seen []string
}

func newCapsFake(t *testing.T, header http.Header, routes map[string]string) *capsFake {
	t.Helper()
	f := &capsFake{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.seen = append(f.seen, r.Method+" "+r.URL.EscapedPath())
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

func (f *capsFake) open(t *testing.T, family forgeapi.Family) *forgeapi.Client {
	t.Helper()
	client, err := forgeapi.Open(t.Context(), forgeapi.Connection{WebBaseURL: f.srv.URL, Family: family, Credential: openCredential{}},
		forgeapi.WithWireTransport(f.srv.Client().Transport), forgeapi.WithPlaintextHTTP(true), forgeapi.WithPrivateAddresses(true),
		forgeapi.WithLogger(slog.New(slog.DiscardHandler)))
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

// A pinned Gitea family's re-run verdict comes from the API document its
// witness read, and stays unknown where the witness read none.
func TestAPinnedGiteaFamilysCapsReadsTheWitnessDocument(t *testing.T) {
	rerunDoc := `{"info":{"title":"Gitea API"},"paths":{"/repos/{owner}/{repo}/actions/runs/{run}/rerun-failed-jobs":{}}}`
	for _, tc := range []struct {
		name    string
		routes  map[string]string
		support forgeapi.Support
		source  forgeapi.EvidenceSource
		scope   forgeapi.RerunScope
	}{
		{
			name:    "document_with_the_route",
			routes:  map[string]string{"GET /api/v1/version": `{"version":"1.22.0"}`, "GET /swagger.v1.json": rerunDoc},
			support: forgeapi.SupportYes, source: forgeapi.EvidenceSwagger, scope: forgeapi.RerunScopeFailedJobs,
		},
		{
			name:    "document_without_it",
			routes:  map[string]string{"GET /api/v1/version": `{"version":"1.22.0"}`, "GET /swagger.v1.json": giteaDocument},
			support: forgeapi.SupportNo, source: forgeapi.EvidenceSwagger, scope: forgeapi.RerunScopeUnknown,
		},
		{
			name:    "no_document_read",
			routes:  map[string]string{"GET /api/v1/version": capsForgejoMarker},
			support: forgeapi.SupportUnknown, source: forgeapi.EvidenceDefault, scope: forgeapi.RerunScopeUnknown,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			caps := newCapsFake(t, nil, tc.routes).open(t, forgeapi.FamilyGitea).Caps()
			if got, ev := caps.Caps[forgeapi.CapRerunChecks], caps.Ev[forgeapi.CapRerunChecks]; got != tc.support || ev.Source != tc.source || ev.Detail == "" {
				t.Errorf("Caps()[rerun_checks] = %v, %+v, want %v from %q", got, ev, tc.support, tc.source)
			}
			if caps.RerunScope != tc.scope {
				t.Errorf("Caps().RerunScope = %v, want %v", caps.RerunScope, tc.scope)
			}
		})
	}
}

// Each Caps answer is a copy: a caller editing its maps changes nothing the
// next caller reads from the scope detection held.
func TestCapsAnswersACopy(t *testing.T) {
	f := newCapsFake(t, http.Header{"X-Gitlab-Meta": {`{"version":"1"}`}}, map[string]string{"GET /api/v4/metadata": `{"version":"19.2.0"}`})
	client := f.open(t, forgeapi.FamilyUnknown)
	first := client.Caps()
	if first.Caps[forgeapi.CapRerunChecks] != forgeapi.SupportYes {
		t.Fatalf("Setup: Caps()[rerun_checks] = %v, want the metadata read's yes", first.Caps[forgeapi.CapRerunChecks])
	}
	first.Caps[forgeapi.CapRerunChecks] = forgeapi.SupportNo
	first.Ev[forgeapi.CapRerunChecks] = forgeapi.Evidence{Detail: "edited"}
	second := client.Caps()
	if second.Caps[forgeapi.CapRerunChecks] != forgeapi.SupportYes || second.Ev[forgeapi.CapRerunChecks].Source != forgeapi.EvidenceMetadata {
		t.Errorf("Caps() after an edit of the first answer = %v, %+v, want the held answer", second.Caps[forgeapi.CapRerunChecks], second.Ev[forgeapi.CapRerunChecks])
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
