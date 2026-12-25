package forgeapi_test

import (
	"context"
	"crypto/tls"
	"encoding/pem"
	"errors"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/go/core/masked"
)

// countingServer answers Open's Gitea-family version read, and 404 to every
// other request, counting those.
func countingServer(t *testing.T) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var n atomic.Int32
	srv := httptest.NewServer(answeringVersion(func(w http.ResponseWriter, _ *http.Request) {
		n.Add(1)
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(srv.Close)
	return srv, &n
}

var everyFamily = []forgeapi.Family{forgeapi.FamilyUnknown, forgeapi.FamilyGitHub, forgeapi.FamilyGitLab, forgeapi.FamilyGitea}

func refusedWith(t *testing.T, err error, code, naming, what string) {
	t.Helper()
	fe, ok := errors.AsType[*forgeapi.Error](err)
	if !ok || fe.Code != code || !strings.Contains(fe.Message, naming) {
		t.Errorf("%s = %v, want %q naming %q", what, err, code, naming)
	}
}

func TestOpenRefusesAConnectionNamingNeitherOrBothCredentialAndAnonymous(t *testing.T) {
	srv, sent := countingServer(t)
	cases := map[string]struct {
		conn   forgeapi.Connection
		naming string
	}{
		"neither": {forgeapi.Connection{WebBaseURL: srv.URL}, "neither"},
		"both":    {forgeapi.Connection{WebBaseURL: srv.URL, Credential: unboundCredential{}, Anonymous: true}, "both"},
	}
	for name, tc := range cases {
		for _, family := range everyFamily {
			t.Run(name+"_"+family.String(), func(t *testing.T) {
				client, err := forgeapi.Open(t.Context(), pin(tc.conn, family), fakeOpts(srv)...)
				if client != nil {
					client.Close()
				}
				refusedWith(t, err, forgeapi.CodeConnectionInvalid, tc.naming, "Open")
			})
		}
	}
	if n := sent.Load(); n != 0 {
		t.Errorf("the refused connections sent %d requests, want none", n)
	}
}

func TestAnAnonymousConnectionCarryingIdentityMaterialIsRefused(t *testing.T) {
	srv, sent := countingServer(t)
	proxy, proxied := countingServer(t)
	cases := map[string]struct {
		edit  func(*forgeapi.Connection)
		field string
	}{
		"an_untrusted_header": {func(c *forgeapi.Connection) {
			c.Headers = []forgeapi.Header{{Name: "X-Gateway-Key", Value: masked.NewSecret("gateway-secret")}}
		}, "Headers"},
		"the_reverse_proxy_user_header": {func(c *forgeapi.Connection) {
			c.Headers = []forgeapi.Header{{Name: "X-WEBAUTH-USER", Value: masked.NewSecret("someone")}}
		}, "Headers"},
		"a_client_certificate": {func(c *forgeapi.Connection) {
			c.ClientCert, c.ClientKey = []byte("certificate"), masked.NewSecret("key")
		}, "ClientCert"},
		"a_proxy_login": {func(c *forgeapi.Connection) {
			c.Proxy, c.ProxyUsername, c.ProxyPassword = proxy.URL, "someone", masked.NewSecret("proxy-secret")
		}, "ProxyUsername"},
	}
	for name, tc := range cases {
		for _, family := range everyFamily {
			t.Run(name+"_"+family.String(), func(t *testing.T) {
				conn := forgeapi.Connection{WebBaseURL: srv.URL, Anonymous: true, Family: family}
				tc.edit(&conn)
				client, err := forgeapi.Open(t.Context(), conn, fakeOpts(srv)...)
				if client != nil {
					client.Close()
				}
				refusedWith(t, err, forgeapi.CodeConnectionInvalid, tc.field, "Open")
			})
		}
	}
	if n, p := sent.Load(), proxied.Load(); n != 0 || p != 0 {
		t.Errorf("the refused connections sent %d requests to the instance and %d to the proxy, want none", n, p)
	}
}

// identityFake is an instance that resolves its caller from everything a
// gateway or the forge could read as identity, and answers GET /user 401
// whatever it receives, recording each request's identity material.
type identityFake struct {
	srv    *httptest.Server
	routes map[string]string
	header http.Header
	got    [][]string
	paths  []string
	mu     sync.Mutex
}

var identityHeaders = []string{"Authorization", "Proxy-Authorization", "Private-Token", "Job-Token", "Cookie", "Sudo", "X-Webauth-User"}

var identityQuery = []string{"private_token", "access_token", "job_token", "sudo", "token"}

func newIdentityFake(t *testing.T, header http.Header, routes map[string]string) *identityFake {
	t.Helper()
	f := &identityFake{routes: routes, header: header}
	f.srv = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.got = append(f.got, identityOf(r))
		f.paths = append(f.paths, r.URL.Path)
		f.mu.Unlock()
		maps.Copy(w.Header(), f.header)
		w.Header().Set("Content-Type", "application/json")
		body, ok := f.routes[r.Method+" "+r.URL.EscapedPath()]
		switch {
		case strings.HasSuffix(r.URL.Path, "/user"):
			w.WriteHeader(http.StatusUnauthorized)
			body = `{"message":"401 Unauthorized"}`
		case !ok:
			w.WriteHeader(http.StatusNotFound)
			body = `{"message":"404 Not Found"}`
		}
		if _, err := io.WriteString(w, body); err != nil {
			t.Errorf("Setup: writing %s: %v", r.URL.Path, err)
		}
	}))
	f.srv.TLS = &tls.Config{ClientAuth: tls.RequestClientCert, MinVersion: tls.VersionTLS12}
	f.srv.StartTLS()
	t.Cleanup(f.srv.Close)
	return f
}

// identityOf is every piece of identity material r carries.
func identityOf(r *http.Request) []string {
	var out []string
	for _, name := range identityHeaders {
		if v := r.Header.Get(name); v != "" {
			out = append(out, name+": "+v)
		}
	}
	for _, key := range identityQuery {
		if r.URL.Query().Has(key) {
			out = append(out, "query "+key)
		}
	}
	if r.URL.User != nil {
		out = append(out, "userinfo")
	}
	if r.TLS != nil && len(r.TLS.PeerCertificates) > 0 {
		out = append(out, "client certificate")
	}
	return out
}

func (f *identityFake) identities() [][]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.got)
}

func (f *identityFake) connection() forgeapi.Connection {
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: f.srv.Certificate().Raw})
	return forgeapi.Connection{WebBaseURL: f.srv.URL, CABytes: ca}
}

var identityFakes = []struct {
	name    string
	header  http.Header
	routes  map[string]string
	product forgeapi.Product
	family  forgeapi.Family
}{
	{
		name:    "gitlab",
		header:  http.Header{"X-Gitlab-Meta": {`{"cid":"x"}`}},
		routes:  map[string]string{"GET /api/v4/metadata": `{"version":"17.0.0"}`},
		product: forgeapi.ProductGitLab,
		family:  forgeapi.FamilyGitLab,
	},
	{
		name: "gitea",
		routes: map[string]string{
			"GET /api/v1/version":      `{"version":"1.22.0"}`,
			"GET /swagger.v1.json":     giteaDocument,
			"GET /api/v1/settings/api": `{"max_response_items":50}`,
		},
		product: forgeapi.ProductGitea,
		family:  forgeapi.FamilyGitea,
	},
}

func TestAnAnonymousConnectionSendsNoIdentityAndSpendsTheAnonymousQuota(t *testing.T) {
	for _, fake := range identityFakes {
		for _, family := range []forgeapi.Family{forgeapi.FamilyUnknown, fake.family} {
			t.Run(fake.name+"_"+family.String(), func(t *testing.T) {
				f := newIdentityFake(t, fake.header, fake.routes)
				var quotas []forgeapi.Quota
				var mu sync.Mutex
				hook := forgeapi.WithAttemptHook(forgeapi.AttemptHook{Before: func(_ context.Context, a forgeapi.Attempt) error {
					mu.Lock()
					defer mu.Unlock()
					quotas = append(quotas, a.Quota)
					return nil
				}})
				conn := f.connection()
				conn.Anonymous, conn.Family = true, family
				client, err := forgeapi.Open(t.Context(), conn, forgeapi.WithPrivateAddresses(true), hook,
					forgeapi.WithLogger(slog.New(slog.DiscardHandler)))
				if err != nil {
					t.Fatalf("Open = %v, want a client", err)
				}
				defer client.Close()
				if got := client.Caps().Product; got != fake.product {
					t.Fatalf("Caps().Product = %v, want %v", got, fake.product)
				}
				sent := len(f.identities())
				if _, err := client.Whoami(t.Context()); !isCode(err, forgeapi.CodeAnonymousRefused) {
					t.Errorf("Whoami = %v, want %q", err, forgeapi.CodeAnonymousRefused)
				}
				got := f.identities()
				if len(got) != sent {
					t.Errorf("Whoami sent %d requests, want none", len(got)-sent)
				}
				// A pinned GitLab connection reads nothing in Open; the walk and
				// the Gitea family's witness exchange do.
				if read := family == forgeapi.FamilyUnknown || family == forgeapi.FamilyGitea; read != (sent > 0) {
					t.Fatalf("Open sent %d requests, want them only where it reads the connection", sent)
				}
				for i, id := range got {
					if len(id) != 0 {
						t.Errorf("request %d arrived carrying %q, want no identity material", i, id)
					}
				}
				instance := strings.ToLower(f.srv.URL)
				for _, q := range quotas {
					if q != (forgeapi.Quota{Instance: instance, Kind: forgeapi.QuotaAnonymous}) {
						t.Errorf("an attempt spent %+v, want the anonymous quota of %s", q, instance)
					}
				}
			})
		}
	}
}

func TestACredentialedConnectionSendsOnlyItsSourcesIdentity(t *testing.T) {
	for _, fake := range identityFakes {
		t.Run(fake.name, func(t *testing.T) {
			f := newIdentityFake(t, fake.header, fake.routes)
			opts := []forgeapi.Option{forgeapi.WithPrivateAddresses(true), forgeapi.WithLogger(slog.New(slog.DiscardHandler))}
			client, err := forgeapi.Open(t.Context(), withStatic(t, f.connection(), opts...), opts...)
			if err != nil {
				t.Fatalf("Open = %v, want a client", err)
			}
			defer client.Close()
			_, _ = client.Whoami(t.Context())
			got := f.identities()
			if len(got) == 0 {
				t.Fatal("the client sent nothing")
			}
			f.mu.Lock()
			paths := slices.Clone(f.paths)
			f.mu.Unlock()
			for i, id := range got {
				want := []string{"Authorization: Bearer " + staticSourceToken}
				if paths[i] == "/swagger.v1.json" {
					want = nil
				}
				if !slices.Equal(id, want) {
					t.Errorf("request %d (%s) arrived carrying %q, want %q", i, paths[i], id, want)
				}
			}
		})
	}
}

func TestAnAnonymousConnectionIsRefusedWhatTheForgeDoesNotServeAnonymously(t *testing.T) {
	srv, sent := countingServer(t)
	calls := map[string]func(*forgeapi.Client) error{
		"Whoami":    func(c *forgeapi.Client) error { _, err := c.Whoami(t.Context()); return err },
		"GrantCaps": func(c *forgeapi.Client) error { _, err := c.GrantCaps(t.Context()); return err },
		"ListRepos": func(c *forgeapi.Client) error { _, err := c.ListRepos(t.Context()); return err },
		"ListRepos_owner": func(c *forgeapi.Client) error {
			_, err := c.ListRepos(t.Context(), forgeapi.WithOwner("someone"))
			return err
		},
		"ListRepos_digitowner": func(c *forgeapi.Client) error {
			_, err := c.ListRepos(t.Context(), forgeapi.WithOwner("123"))
			return err
		},
		"RepoAffordances": func(c *forgeapi.Client) error {
			_, err := c.RepoAffordances(t.Context(), forgeapi.RepoRef{Selector: "someone/repo"})
			return err
		},
	}
	for _, family := range everyFamily[1:] {
		client, err := forgeapi.Open(t.Context(), forgeapi.Connection{WebBaseURL: srv.URL, Anonymous: true, Family: family}, fakeOpts(srv)...)
		if err != nil {
			t.Fatalf("Setup: Open(%v) = %v", family, err)
		}
		t.Cleanup(client.Close)
		for name, call := range calls {
			t.Run(family.String()+"_"+name, func(t *testing.T) {
				if err := call(client); !isCode(err, forgeapi.CodeAnonymousRefused) {
					t.Errorf("%s = %v, want %q", name, err, forgeapi.CodeAnonymousRefused)
				}
			})
		}
	}
	if n := sent.Load(); n != 0 {
		t.Errorf("the refused calls sent %d requests, want none", n)
	}
}

// appSource is a consumer source of one App kind counting its Token calls.
type appSource struct {
	calls *atomic.Int32
	kind  forgeapi.CredKind
}

func (s appSource) Token(context.Context) (string, error) {
	s.calls.Add(1)
	return "app-placeholder", nil
}
func (s appSource) Kind() forgeapi.CredKind { return s.kind }
func (appSource) State() forgeapi.CredState { return forgeapi.CredValid }

func TestOpenHoldsAnAppInstallationSourceToGitHubOverHTTPS(t *testing.T) {
	holdsAnAppSourceToGitHubOverHTTPS(t, forgeapi.CredKindAppInstallation)
}

func TestOpenHoldsAnAppJWTSourceToGitHubOverHTTPS(t *testing.T) {
	holdsAnAppSourceToGitHubOverHTTPS(t, forgeapi.CredKindAppJWT)
}

func holdsAnAppSourceToGitHubOverHTTPS(t *testing.T, kind forgeapi.CredKind) {
	t.Helper()
	srv, sent := countingServer(t)
	tlsSrv := httptest.NewTLSServer(http.NotFoundHandler())
	t.Cleanup(tlsSrv.Close)
	calls := new(atomic.Int32)
	src := appSource{calls: calls, kind: kind}
	https := tlsSrv.URL
	cases := map[string]struct {
		conn forgeapi.Connection
		code string
	}{
		"a_plaintext_web_base": {forgeapi.Connection{WebBaseURL: srv.URL, Family: forgeapi.FamilyGitHub}, forgeapi.CodePlaintextRefused},
		"a_plaintext_api_base": {forgeapi.Connection{WebBaseURL: https, APIBaseURL: srv.URL + "/api/v3", Family: forgeapi.FamilyGitHub}, forgeapi.CodePlaintextRefused},
		"a_mismatched_api_base": {
			forgeapi.Connection{WebBaseURL: https, APIBaseURL: https + "/other/api/v3", Family: forgeapi.FamilyGitHub},
			forgeapi.CodeConnectionInvalid,
		},
		"no_family":      {forgeapi.Connection{WebBaseURL: https}, forgeapi.CodeConnectionInvalid},
		"another_family": {forgeapi.Connection{WebBaseURL: https, Family: forgeapi.FamilyGitLab}, forgeapi.CodeConnectionInvalid},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			tc.conn.Credential = src
			client, err := forgeapi.Open(t.Context(), tc.conn, fakeOpts(srv)...)
			if client != nil {
				client.Close()
			}
			if !isCode(err, tc.code) {
				t.Errorf("Open = %v, want %q", err, tc.code)
			}
		})
	}
	for name, conn := range map[string]forgeapi.Connection{
		"derived":  {WebBaseURL: https, Family: forgeapi.FamilyGitHub, Credential: src},
		"explicit": {WebBaseURL: https, APIBaseURL: https + "/api/v3", Family: forgeapi.FamilyGitHub, Credential: src},
	} {
		t.Run("github_over_https_"+name, func(t *testing.T) {
			client, err := forgeapi.Open(t.Context(), conn, forgeapi.WithPrivateAddresses(true))
			if err != nil {
				t.Fatalf("Open = %v, want a client", err)
			}
			client.Close()
		})
	}
	if n, c := sent.Load(), calls.Load(); n != 0 || c != 0 {
		t.Errorf("Open sent %d requests and asked %d tokens, want none", n, c)
	}
}

// ResolveOwner is served anonymously where the forge serves its route so, and
// GitLab's namespace route authenticates.
func TestAnAnonymousConnectionResolvesAnOwnerWhereTheForgeServesIt(t *testing.T) {
	f := newIdentityFake(t, nil, map[string]string{
		"GET /api/v1/version":      `{"version":"1.22.0"}`,
		"GET /swagger.v1.json":     giteaDocument,
		"GET /api/v1/settings/api": `{"max_response_items":50}`,
		"GET /api/v1/orgs/example": `{"id":7,"name":"example"}`,
	})
	conn := f.connection()
	conn.Anonymous, conn.Family = true, forgeapi.FamilyGitea
	client, err := forgeapi.Open(t.Context(), conn, forgeapi.WithPrivateAddresses(true), forgeapi.WithLogger(slog.New(slog.DiscardHandler)))
	if err != nil {
		t.Fatalf("Open = %v, want a client", err)
	}
	defer client.Close()
	sent := len(f.identities())
	got, err := client.ResolveOwner(t.Context(), "example")
	if err != nil || got.Kind != forgeapi.OwnerOrg || got.ForgeID != 7 {
		t.Fatalf("ResolveOwner = %+v, %v, want the organization", got, err)
	}
	ids := f.identities()
	if len(ids) != sent+1 {
		t.Errorf("ResolveOwner sent %d requests, want 1", len(ids)-sent)
	}
	for i, id := range ids {
		if len(id) != 0 {
			t.Errorf("request %d arrived carrying %q, want no identity material", i, id)
		}
	}

	srv, count := countingServer(t)
	gitlab, err := forgeapi.Open(t.Context(), forgeapi.Connection{WebBaseURL: srv.URL, Anonymous: true, Family: forgeapi.FamilyGitLab}, fakeOpts(srv)...)
	if err != nil {
		t.Fatalf("Setup: Open(GitLab) = %v", err)
	}
	defer gitlab.Close()
	for _, login := range []string{"example", "123"} {
		if _, err := gitlab.ResolveOwner(t.Context(), login); !isCode(err, forgeapi.CodeAnonymousRefused) {
			t.Errorf("GitLab ResolveOwner(%q) = %v, want %q", login, err, forgeapi.CodeAnonymousRefused)
		}
	}
	if n := count.Load(); n != 0 {
		t.Errorf("the refused calls sent %d requests, want none", n)
	}
}

// ReadRepo is served anonymously by path on every Gitea-family release, at
// the price of the owner's kind where the record states none, and by forge id
// refused unsent, since that route authenticates.
func TestAnAnonymousGiteaFamilyReadRepoCountsItsRequests(t *testing.T) {
	const (
		typedRepo = `{"id":3,"full_name":"example/a","owner":{"id":7,"login":"example","type":"Organization"}}`
		orgRepo   = `{"id":3,"full_name":"example/a","owner":{"id":7,"login":"example"}}`
		userRepo  = `{"id":3,"full_name":"example/u","owner":{"id":9,"login":"someone"}}`
	)
	for _, test := range []struct {
		name, version, document, selector, repo string
		owner                                   map[string]string
		want                                    int
	}{
		{"gitea_28", "28.0.0", giteaDocument, "example/a", typedRepo, nil, 1},
		{"gitea_1.22_organization", "1.22.0", giteaDocument, "example/a", orgRepo, map[string]string{"GET /api/v1/orgs/example": `{"id":7,"name":"example"}`}, 2},
		{"gitea_1.22_user", "1.22.0", giteaDocument, "example/u", userRepo, map[string]string{"GET /api/v1/users/someone": `{"id":9,"login":"someone"}`}, 3},
		{"forgejo_organization", "16.0.5+gitea-1.22.0", forgejoDocument, "example/a", orgRepo, map[string]string{"GET /api/v1/orgs/example": `{"id":7,"name":"example"}`}, 2},
		{"forgejo_user", "16.0.5+gitea-1.22.0", forgejoDocument, "example/u", userRepo, map[string]string{"GET /api/v1/users/someone": `{"id":9,"login":"someone"}`}, 3},
	} {
		t.Run(test.name, func(t *testing.T) {
			routes := map[string]string{
				"GET /api/v1/version":                `{"version":"` + test.version + `"}`,
				"GET /swagger.v1.json":               test.document,
				"GET /api/v1/settings/api":           `{"max_response_items":50}`,
				"GET /api/v1/repos/" + test.selector: test.repo,
			}
			maps.Copy(routes, test.owner)
			f := newIdentityFake(t, nil, routes)
			conn := f.connection()
			conn.Anonymous, conn.Family = true, forgeapi.FamilyGitea
			client, err := forgeapi.Open(t.Context(), conn, forgeapi.WithPrivateAddresses(true), forgeapi.WithLogger(slog.New(slog.DiscardHandler)))
			if err != nil {
				t.Fatalf("Open = %v, want a client", err)
			}
			defer client.Close()

			opened := len(f.identities())
			if _, err := client.ReadRepo(t.Context(), forgeapi.ByForgeID(3)); !isCode(err, forgeapi.CodeAnonymousRefused) {
				t.Errorf("ReadRepo(ByForgeID) = %v, want %q", err, forgeapi.CodeAnonymousRefused)
			}
			if n := len(f.identities()) - opened; n != 0 {
				t.Errorf("ReadRepo(ByForgeID) sent %d requests, want none", n)
			}
			ref := forgeapi.RepoRef{Family: forgeapi.FamilyGitea, Selector: test.selector, DisplayPath: test.selector}
			ref.ID = ref.Encode()
			got, err := client.ReadRepo(t.Context(), forgeapi.ByRef(ref))
			if err != nil || got.ForgeID != 3 || got.Owner.Kind == forgeapi.OwnerUnknown {
				t.Fatalf("ReadRepo(ByRef) = %+v, %v, want the repository and its owner's kind", got, err)
			}
			ids := f.identities()
			if n := len(ids) - opened; n != test.want {
				t.Errorf("ReadRepo(ByRef) sent %d requests, want %d", n, test.want)
			}
			for i, id := range ids {
				if len(id) != 0 {
					t.Errorf("request %d arrived carrying %q, want no identity material", i, id)
				}
			}
		})
	}
}
