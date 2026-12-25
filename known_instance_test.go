package forgeapi_test

import (
	"errors"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/cplieger/forgeapi/v3"
)

const (
	githubWitness = "X-Github-Request-Id"
	gitlabMeta    = "X-Gitlab-Meta"
)

// rerouted is a wire sending every request to srv, recording the host and
// path each was addressed to, so a connection to a public instance runs
// against a fake.
type rerouted struct {
	srv  *httptest.Server
	seen []string
	mu   sync.Mutex
}

func (r *rerouted) RoundTrip(req *http.Request) (*http.Response, error) {
	r.mu.Lock()
	r.seen = append(r.seen, req.Method+" "+req.URL.Host+req.URL.EscapedPath())
	r.mu.Unlock()
	out := req.Clone(req.Context())
	out.URL.Scheme, out.URL.Host, out.Host = "http", strings.TrimPrefix(r.srv.URL, "http://"), ""
	return r.srv.Client().Transport.RoundTrip(out)
}

func (r *rerouted) requests() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.seen)
}

// forgeFake answers each "METHOD /path" in routes 200 with its body, and
// anything else 404, every answer carrying header.
func forgeFake(t *testing.T, header http.Header, routes map[string]string) *rerouted {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		maps.Copy(w.Header(), header)
		w.Header().Set("Content-Type", "application/json")
		body, ok := routes[r.Method+" "+r.URL.EscapedPath()]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			body = `{"message":"Not Found"}`
		}
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return &rerouted{srv: srv}
}

func openOnWire(t *testing.T, conn forgeapi.Connection, wire http.RoundTripper) (*forgeapi.Client, error) {
	t.Helper()
	conn.Credential = newBearerSource()
	client, err := forgeapi.Open(t.Context(), conn, forgeapi.FakeInstance(), forgeapi.WithWireTransport(wire),
		forgeapi.WithLogger(slog.New(slog.DiscardHandler)))
	if err == nil {
		t.Cleanup(client.Close)
	}
	return client, err
}

func TestAKnownInstanceSkipsTheWalkAndIsNamed(t *testing.T) {
	for _, tc := range []struct {
		header   http.Header
		routes   map[string]string
		name     string
		web      string
		api      string
		want     []string
		instance forgeapi.Instance
		product  forgeapi.Product
	}{
		{
			name: "github.com", web: "https://github.com", instance: forgeapi.GitHubDotCom, product: forgeapi.ProductGitHubCom,
			header: http.Header{githubWitness: {"EXAMPLE:REQUEST:ID"}},
			routes: map[string]string{"GET /versions": `["2026-03-10"]`, "GET /user": `{"id":7,"login":"someone"}`},
			want:   []string{"GET api.github.com/versions", "GET api.github.com/user"},
		},
		{
			name: "github.com_naming_its_own_api", web: "https://GitHub.com/", api: "https://api.github.com/", instance: forgeapi.GitHubDotCom, product: forgeapi.ProductGitHubCom,
			header: http.Header{githubWitness: {"EXAMPLE:REQUEST:ID"}},
			routes: map[string]string{"GET /versions": `["2026-03-10"]`, "GET /user": `{"id":7,"login":"someone"}`},
			want:   []string{"GET api.github.com/versions", "GET api.github.com/user"},
		},
		{
			name: "gitlab.com", web: "https://gitlab.com", instance: forgeapi.GitLabDotCom, product: forgeapi.ProductGitLab,
			header: http.Header{gitlabMeta: {`{"version":"1"}`}},
			routes: map[string]string{"GET /api/v4/user": `{"id":7,"username":"someone"}`},
			want:   []string{"GET gitlab.com/api/v4/user"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wire := forgeFake(t, tc.header, tc.routes)
			client, err := openOnWire(t, forgeapi.Connection{WebBaseURL: tc.web, APIBaseURL: tc.api}, wire)
			if err != nil {
				t.Fatalf("Open = %v, want a client", err)
			}
			if got := wire.requests(); len(got) != 0 {
				t.Errorf("Open sent %q, want nothing", got)
			}
			if _, err := client.Whoami(t.Context()); err != nil {
				t.Fatalf("Whoami = %v, want the account", err)
			}
			caps := client.Caps()
			if caps.Instance != tc.instance || caps.Product != tc.product {
				t.Errorf("Caps() = instance %v product %v, want %v and %v", caps.Instance, caps.Product, tc.instance, tc.product)
			}
			if got := wire.requests(); !slices.Equal(got, tc.want) {
				t.Errorf("requests = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestAnotherInstanceIsNamedOther(t *testing.T) {
	wire := forgeFake(t, http.Header{githubWitness: {"EXAMPLE:REQUEST:ID"}}, map[string]string{
		"GET /api/v3/versions": `["2026-03-10"]`, "GET /api/v3/user": `{"id":7,"login":"someone"}`,
	})
	client, err := openOnWire(t, pin(forgeapi.Connection{WebBaseURL: "https://github.example.test"}, forgeapi.FamilyGitHub), wire)
	if err != nil {
		t.Fatalf("Open = %v, want a client", err)
	}
	caps := client.Caps()
	if caps.Instance != forgeapi.InstanceOther {
		t.Errorf("Instance = %v, want %v", caps.Instance, forgeapi.InstanceOther)
	}
}

// TestAGitHubNamedOriginWithAPortOrMountKeepsItsBearerOnIt holds a derived
// root on the origin the caller named: a github.com name with a port or a mount
// is no public instance, so neither detection nor a read reaches api.github.com.
func TestAGitHubNamedOriginWithAPortOrMountKeepsItsBearerOnIt(t *testing.T) {
	for _, tc := range []struct {
		name, web, origin string
		family            forgeapi.Family
	}{
		{name: "port_detected", web: "https://github.com:8443", origin: "github.com:8443/api/v3/"},
		{name: "port_pinned", web: "https://github.com:8443", origin: "github.com:8443/api/v3/", family: forgeapi.FamilyGitHub},
		{name: "mount_detected", web: "https://github.com/mount", origin: "github.com/mount/api/v3/"},
		{name: "mount_pinned", web: "https://github.com/mount", origin: "github.com/mount/api/v3/", family: forgeapi.FamilyGitHub},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := "/" + strings.SplitN(tc.origin, "/", 2)[1]
			wire := forgeFake(t, http.Header{githubWitness: {"EXAMPLE:REQUEST:ID"}}, map[string]string{
				"GET " + root + "meta":     `{"installed_version":"3.19.0"}`,
				"GET " + root + "versions": `["2026-03-10"]`,
				"GET " + root + "user":     `{"id":7,"login":"someone"}`,
			})
			conn := pin(forgeapi.Connection{WebBaseURL: tc.web}, tc.family)
			client, err := openOnWire(t, conn, wire)
			if err != nil {
				t.Fatalf("Open = %v, want a client", err)
			}
			if _, err := client.Whoami(t.Context()); err != nil {
				t.Fatalf("Whoami = %v, want the account", err)
			}
			if got := client.Caps().Product; got != forgeapi.ProductGHES {
				t.Errorf("Product = %v, want %v", got, forgeapi.ProductGHES)
			}
			sentRoot := false
			for _, r := range wire.requests() {
				target := strings.Fields(r)[1]
				if strings.HasPrefix(target, "api.github.com") {
					t.Errorf("sent %s to the public API, want only the named origin", r)
				}
				sentRoot = sentRoot || strings.HasPrefix(target, tc.origin)
			}
			if !sentRoot {
				t.Errorf("requests = %q, want reads under %s", wire.requests(), tc.origin)
			}
			if tc.family != forgeapi.FamilyGitHub {
				return
			}
			d, err := forgeapi.DestinationOf(conn)
			if err != nil {
				t.Fatalf("DestinationOf = %v", err)
			}
			if want := "https://" + strings.TrimSuffix(tc.origin, "/"); d.API() != want {
				t.Errorf("DestinationOf.API() = %q, want %q", d.API(), want)
			}
		})
	}
}

func TestAKnownInstancePinnedToAnotherFamilyIsRefusedBeforeAnyRequest(t *testing.T) {
	for name, conn := range map[string]forgeapi.Connection{
		"github.com_as_gitlab": pin(forgeapi.Connection{WebBaseURL: "https://github.com"}, forgeapi.FamilyGitLab),
		"gitlab.com_as_gitea":  pin(forgeapi.Connection{WebBaseURL: "https://gitlab.com"}, forgeapi.FamilyGitea),
		"codeberg_as_github":   pin(forgeapi.Connection{WebBaseURL: "https://codeberg.org"}, forgeapi.FamilyGitHub),
	} {
		t.Run(name, func(t *testing.T) {
			wire := forgeFake(t, nil, nil)
			_, err := openOnWire(t, conn, wire)
			if fe, ok := errors.AsType[*forgeapi.Error](err); !ok || fe.Code != forgeapi.CodeConnectionInvalid {
				t.Errorf("Open = %v, want %q", err, forgeapi.CodeConnectionInvalid)
			}
			if _, err := forgeapi.DestinationOf(conn); err == nil {
				t.Errorf("DestinationOf = nil error, want %q", forgeapi.CodeConnectionInvalid)
			}
			if got := wire.requests(); len(got) != 0 {
				t.Errorf("requests = %q, want none", got)
			}
		})
	}
}

func TestAKnownInstanceHasItsPinnedFamilysDestination(t *testing.T) {
	for _, tc := range []struct {
		web, api string
		family   forgeapi.Family
	}{
		{web: "https://github.com", api: "https://api.github.com", family: forgeapi.FamilyGitHub},
		{web: "https://gitlab.com", api: "https://gitlab.com/api/v4", family: forgeapi.FamilyGitLab},
		{web: "https://codeberg.org", api: "https://codeberg.org/api/v1", family: forgeapi.FamilyGitea},
	} {
		t.Run(tc.web, func(t *testing.T) {
			known, err := forgeapi.DestinationOf(forgeapi.Connection{WebBaseURL: tc.web})
			if err != nil {
				t.Fatalf("DestinationOf = %v", err)
			}
			pinned, err := forgeapi.DestinationOf(pin(forgeapi.Connection{WebBaseURL: tc.web}, tc.family))
			if err != nil {
				t.Fatalf("DestinationOf pinned = %v", err)
			}
			if known != pinned || known.API() != tc.api {
				t.Errorf("DestinationOf = %q %q, want the pinned family's, API %q", known.Web(), known.API(), tc.api)
			}
		})
	}
}

// A pinned family's first answer must carry the family's witness; one that
// does not is the family's mismatch, and the client sends nothing more.
func TestAPinnedFamilyIsHeldToItsWitness(t *testing.T) {
	githubRoutes := map[string]string{"GET /api/v3/versions": `["2026-03-10"]`, "GET /api/v3/user": `{"id":7,"login":"someone"}`}
	gitlabRoutes := map[string]string{"GET /api/v4/user": `{"id":7,"username":"someone"}`}
	for _, tc := range []struct {
		header  http.Header
		routes  map[string]string
		name    string
		family  forgeapi.Family
		witness bool
		web     string
	}{
		{name: "github_with_its_witness", family: forgeapi.FamilyGitHub, header: http.Header{githubWitness: {"id"}}, routes: githubRoutes, witness: true},
		{name: "github_without_a_witness", family: forgeapi.FamilyGitHub, routes: githubRoutes},
		{name: "github_with_gitlabs_witness", family: forgeapi.FamilyGitHub, header: http.Header{gitlabMeta: {"{}"}}, routes: githubRoutes},
		{name: "gitlab_with_its_witness", family: forgeapi.FamilyGitLab, header: http.Header{gitlabMeta: {"{}"}}, routes: gitlabRoutes, witness: true},
		{name: "gitlab_without_a_witness", family: forgeapi.FamilyGitLab, routes: gitlabRoutes},
		{name: "gitlab_with_githubs_witness", family: forgeapi.FamilyGitLab, header: http.Header{githubWitness: {"id"}}, routes: gitlabRoutes},
		{
			name: "github.com_without_a_witness", web: "https://github.com", header: http.Header{gitlabMeta: {"{}"}},
			routes: map[string]string{"GET /versions": `["2026-03-10"]`, "GET /user": `{"id":7,"login":"someone"}`},
		},
		{name: "gitlab.com_without_a_witness", web: "https://gitlab.com", header: http.Header{githubWitness: {"id"}}, routes: gitlabRoutes},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wire := forgeFake(t, tc.header, tc.routes)
			conn := pin(forgeapi.Connection{WebBaseURL: "https://forge.example.test"}, tc.family)
			if tc.web != "" {
				conn = forgeapi.Connection{WebBaseURL: tc.web}
			}
			client, err := openOnWire(t, conn, wire)
			if err != nil {
				t.Fatalf("Open = %v, want a client", err)
			}
			_, err = client.Whoami(t.Context())
			if tc.witness {
				if err != nil {
					t.Fatalf("Whoami = %v, want the account", err)
				}
				return
			}
			fe, ok := errors.AsType[*forgeapi.Error](err)
			if !ok || fe.Code != forgeapi.CodeFamilyMismatch || fe.Kind != forgeapi.KindUnsupported || fe.Retryable || fe.Status != http.StatusOK {
				t.Fatalf("Whoami = %v, want %q, %v, not retryable, status 200", err, forgeapi.CodeFamilyMismatch, forgeapi.KindUnsupported)
			}
			sent := len(wire.requests())
			if sent != 1 {
				t.Errorf("Whoami sent %q, want the one request whose answer lacked the witness", wire.requests())
			}
			_, err = client.ListRepos(t.Context())
			if fe, ok := errors.AsType[*forgeapi.Error](err); !ok || fe.Code != forgeapi.CodeFamilyMismatch || fe.Status != 0 {
				t.Errorf("ListRepos after the mismatch = %v, want %q with nothing sent", err, forgeapi.CodeFamilyMismatch)
			}
			if got := wire.requests(); len(got) != sent {
				t.Errorf("after the mismatch the client sent %q, want nothing more", got[sent:])
			}
		})
	}
}

// A 2xx body the bounded decode refuses ends the walk unchanged, whichever
// family's read it answered: no later family's read stands in for it.
func TestAPermanentDecodeRefusalEndsTheWalk(t *testing.T) {
	over := `[` + strings.Repeat(`"x",`, 300_000) + `"x"]`
	for _, tc := range []struct {
		routes map[string]string
		name   string
		want   []string
	}{
		{
			name:   "the_gitea_familys_version_read",
			routes: map[string]string{"GET /api/v1/version": over},
			want:   []string{"GET forge.example.test/api/v4/metadata", "GET forge.example.test/api/v3/meta", "GET forge.example.test/api/v1/version"},
		},
		{
			name:   "githubs_metadata_read",
			routes: map[string]string{"GET /api/v3/meta": over},
			want:   []string{"GET forge.example.test/api/v4/metadata", "GET forge.example.test/api/v3/meta"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wire := forgeFake(t, nil, tc.routes)
			_, err := openOnWire(t, forgeapi.Connection{WebBaseURL: "https://forge.example.test"}, wire)
			fe, ok := errors.AsType[*forgeapi.Error](err)
			if !ok || fe.Code != forgeapi.CodeValidation || fe.Retryable {
				t.Errorf("Open = %v, want %q, not retryable, never %q", err, forgeapi.CodeValidation, forgeapi.CodeFamilyUndetected)
			}
			if got := wire.requests(); !slices.Equal(got, tc.want) {
				t.Errorf("requests = %q, want %q and nothing after", got, tc.want)
			}
		})
	}
}

// TestAKnownInstanceReachesAProxyByName holds the known instances' hosts as
// the one name a proxy tunnel carries: a proxy allowing destinations by name
// admits github.com's API, gitlab.com and codeberg.org, which the client
// never resolves.
func TestAKnownInstanceReachesAProxyByName(t *testing.T) {
	for _, test := range []struct {
		web, want string
	}{
		{web: "https://github.com", want: "api.github.com:443"},
		{web: "https://gitlab.com", want: "gitlab.com:443"},
		{web: "https://codeberg.org", want: "codeberg.org:443"},
	} {
		t.Run(test.want, func(t *testing.T) {
			proxy := startConnectProxy(t, "")
			opts := []forgeapi.Option{forgeapi.WithPrivateAddresses(true), forgeapi.WithRetries(0), forgeapi.WithLogger(slog.New(slog.DiscardHandler))}
			client, err := forgeapi.Open(t.Context(), withStatic(t, forgeapi.Connection{WebBaseURL: test.web, Proxy: proxy.url}, opts...), opts...)
			if err == nil {
				_, err = client.Whoami(t.Context())
				client.Close()
			}
			if err == nil {
				t.Fatal("a read the proxy refused = nil, want its failure")
			}
			if got := proxy.targets(); !slices.Equal(got, []string{test.want}) {
				t.Errorf("the proxy was asked for %v, want one tunnel named %s", got, test.want)
			}
		})
	}
}
