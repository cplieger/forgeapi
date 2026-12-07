package forgeapi_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"io"
	"log/slog"
	"maps"
	"math/big"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v4"
	"github.com/cplieger/go/masked"
)

const (
	giteaVersion     = `{"version":"1.22.0"}`
	gatewayHeader    = "X-Gateway-Secret"
	gatewayValue     = "gateway-literal"
	forgejoDocument  = `{"info":{"title":"Forgejo API"},"paths":{}}`
	neitherDocument  = `{"info":{"title":"Some Other API"},"paths":{}}`
	witnessUserBody  = `{"id":7,"login":"someone"}`
	versionRoute     = "GET /api/v1/version"
	documentRoute    = "GET /swagger.v1.json"
	settingsAPIRoute = "GET /api/v1/settings/api"
)

// seen is one request a TLS recipient received: its route, Authorization,
// the connection header and whether a client certificate was presented.
type seen struct {
	route, auth, header string
	cert                bool
}

// tlsRecipient is a TLS instance asking for a client certificate, answering
// each route from routes (404 elsewhere), a route in redirects 302 to its
// target, recording what arrived.
type tlsRecipient struct {
	srv       *httptest.Server
	routes    map[string]string
	redirects map[string]string
	got       []seen
	mu        sync.Mutex
}

func newTLSRecipient(t *testing.T, routes, redirects map[string]string) *tlsRecipient {
	t.Helper()
	r := &tlsRecipient{routes: routes, redirects: redirects}
	r.srv = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		route := req.Method + " " + req.URL.EscapedPath()
		r.mu.Lock()
		r.got = append(r.got, seen{route, req.Header.Get("Authorization"), req.Header.Get(gatewayHeader), req.TLS != nil && len(req.TLS.PeerCertificates) > 0})
		r.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if to, ok := r.redirects[route]; ok {
			w.Header().Set("Location", to)
			w.WriteHeader(http.StatusFound)
			return
		}
		body, ok := r.routes[route]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			body = `{"message":"Not Found"}`
		}
		_, _ = io.WriteString(w, body)
	}))
	r.srv.TLS = &tls.Config{ClientAuth: tls.RequestClientCert, MinVersion: tls.VersionTLS12}
	r.srv.StartTLS()
	t.Cleanup(r.srv.Close)
	return r
}

func (r *tlsRecipient) arrivals() []seen {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.got)
}

func (r *tlsRecipient) routesSeen() []string {
	var out []string
	for _, s := range r.arrivals() {
		out = append(out, s.route)
	}
	return out
}

// selfSignedClient is a client certificate and its PEM key.
func selfSignedClient(t *testing.T) (certPEM []byte, keyPEM masked.Secret) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("Setup: generating a client key: %v", err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "forgeapi test client"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("Setup: signing a client certificate: %v", err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatalf("Setup: encoding a client key: %v", err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		masked.NewSecret(string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})))
}

// witnessConnection is a credentialed connection to web and api (api nil
// for a single host) carrying a connection header and a client certificate.
func witnessConnection(t *testing.T, web, api *tlsRecipient, family forgeapi.Family, src forgeapi.CredentialSource) forgeapi.Connection {
	t.Helper()
	cert, key := selfSignedClient(t)
	conn := forgeapi.Connection{
		WebBaseURL: web.srv.URL, Family: family, Credential: src,
		CABytes:    pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: web.srv.Certificate().Raw}),
		ClientCert: cert, ClientKey: key,
		Headers: []forgeapi.Header{{Name: gatewayHeader, Value: masked.NewSecret(gatewayValue)}},
	}
	if api != nil {
		conn.APIBaseURL = api.srv.URL + "/api/v1"
	}
	return conn
}

func openWitnessed(t *testing.T, conn forgeapi.Connection) (*forgeapi.Client, error) {
	t.Helper()
	client, err := forgeapi.Open(t.Context(), conn, forgeapi.WithPrivateAddresses(true),
		forgeapi.WithLogger(slog.New(slog.DiscardHandler)))
	if err == nil {
		t.Cleanup(client.Close)
	}
	return client, err
}

// checkRecipients holds every arrival to the connection's header and client
// certificate, the bearer to the API recipient and none to the web
// recipient's document probe, and the source to one Token call per bearer.
func checkRecipients(t *testing.T, api, web []seen, calls int) {
	t.Helper()
	for _, s := range slices.Concat(api, web) {
		if s.header != gatewayValue || !s.cert {
			t.Errorf("%s arrived with header %q, certificate %t, want %q and the certificate", s.route, s.header, s.cert, gatewayValue)
		}
	}
	bearers := 0
	for _, s := range api {
		if s.route == documentRoute {
			continue
		}
		bearers++
		if s.auth != "Bearer derived-token" {
			t.Errorf("%s at the API recipient carried Authorization %q, want the source's bearer", s.route, s.auth)
		}
	}
	for _, s := range slices.Concat(api, web) {
		if s.route == documentRoute && s.auth != "" {
			t.Errorf("the document probe carried Authorization %q, want none", s.auth)
		}
	}
	if calls != bearers {
		t.Errorf("the source was asked %d time(s), want %d, one per request carrying its bearer and none for the probe", calls, bearers)
	}
}

func TestAPinnedGiteaFamilySendsItsWitnessExchangeInOpen(t *testing.T) {
	for _, tc := range []struct {
		version, document string
		name              string
		wantAPI, wantWeb  []string
		product           forgeapi.Product
		split             bool
	}{
		{name: "gitea_single_host", version: giteaVersion, document: giteaDocument, product: forgeapi.ProductGitea, wantWeb: []string{versionRoute, documentRoute}},
		{name: "forgejo_single_host", version: forgejoVersion, product: forgeapi.ProductForgejo, wantWeb: []string{versionRoute}},
		{name: "gitea_split_host", version: giteaVersion, document: giteaDocument, product: forgeapi.ProductGitea, split: true, wantAPI: []string{versionRoute}, wantWeb: []string{documentRoute}},
		{name: "forgejo_split_host", version: forgejoVersion, product: forgeapi.ProductForgejo, split: true, wantAPI: []string{versionRoute}},
		{name: "forgejo_named_by_its_document", version: giteaVersion, document: forgejoDocument, product: forgeapi.ProductForgejo, split: true, wantAPI: []string{versionRoute}, wantWeb: []string{documentRoute}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			apiRoutes := map[string]string{versionRoute: tc.version, settingsAPIRoute: `{"max_response_items":50}`}
			webRoutes := map[string]string{}
			if tc.document != "" {
				webRoutes[documentRoute] = tc.document
			}
			var api *tlsRecipient
			web := newTLSRecipient(t, webRoutes, nil)
			if tc.split {
				api = newTLSRecipient(t, apiRoutes, nil)
			} else {
				maps.Copy(web.routes, apiRoutes)
			}
			src := newBearerSource()
			client, err := openWitnessed(t, witnessConnection(t, web, api, forgeapi.FamilyGitea, src))
			if err != nil {
				t.Fatalf("Open = %v, want a client", err)
			}
			var apiSeen []seen
			if api != nil {
				apiSeen = api.arrivals()
				if got := api.routesSeen(); !slices.Equal(got, tc.wantAPI) {
					t.Errorf("Open sent %q to the API recipient, want %q", got, tc.wantAPI)
				}
			}
			if got := web.routesSeen(); !slices.Equal(got, tc.wantWeb) {
				t.Errorf("Open sent %q to the web recipient, want %q", got, tc.wantWeb)
			}
			if !tc.split {
				apiSeen, web.got = web.arrivals(), nil
			}
			checkRecipients(t, apiSeen, web.arrivals(), *src.calls)
			caps, err := client.ConnectionCaps(t.Context())
			if err != nil || caps.Product != tc.product {
				t.Errorf("ConnectionCaps = %v product %v, want %v", err, caps.Product, tc.product)
			}
		})
	}
}

func TestAWalkedSplitHostGiteaSendsItsDocumentProbeWithNoCredential(t *testing.T) {
	api := newTLSRecipient(t, map[string]string{versionRoute: giteaVersion, settingsAPIRoute: `{"max_response_items":50}`}, nil)
	web := newTLSRecipient(t, map[string]string{documentRoute: giteaDocument}, nil)
	src := newBearerSource()
	client, err := openWitnessed(t, witnessConnection(t, web, api, forgeapi.FamilyUnknown, src))
	if err != nil {
		t.Fatalf("Open = %v, want a client", err)
	}
	if got := web.routesSeen(); !slices.Equal(got, []string{documentRoute}) {
		t.Errorf("the web recipient received %q, want only the document probe", got)
	}
	checkRecipients(t, api.arrivals(), web.arrivals(), *src.calls)
	caps, err := client.ConnectionCaps(t.Context())
	if err != nil || caps.Product != forgeapi.ProductGitea {
		t.Errorf("ConnectionCaps = %v product %v, want %v", err, caps.Product, forgeapi.ProductGitea)
	}
}

func TestTheDocumentProbeFollowsNoRedirect(t *testing.T) {
	web := newTLSRecipient(t, map[string]string{versionRoute: giteaVersion, "GET /elsewhere": giteaDocument}, nil)
	web.redirects = map[string]string{documentRoute: web.srv.URL + "/elsewhere"}
	_, err := openWitnessed(t, witnessConnection(t, web, nil, forgeapi.FamilyGitea, newBearerSource()))
	if !isCode(err, forgeapi.CodeRedirectRefused) {
		t.Errorf("Open = %v, want %q", err, forgeapi.CodeRedirectRefused)
	}
	if got := web.routesSeen(); !slices.Equal(got, []string{versionRoute, documentRoute}) {
		t.Errorf("requests = %q, want the version read and the probe, nothing at the Location", got)
	}
}

// discardCounting is a source told of every 401.
type discardCounting struct {
	bearerSource
	told *atomic.Int32
}

func (d discardCounting) Discard(string) bool {
	d.told.Add(1)
	return true
}

func TestADocumentProbeAnswered401TellsTheSourceNothing(t *testing.T) {
	src := discardCounting{bearerSource: newBearerSource(), told: new(atomic.Int32)}
	wire := forgeFake(t, nil, map[string]string{versionRoute: giteaVersion})
	refusing := &statusOn{rerouted: wire, path: "/swagger.v1.json", status: http.StatusUnauthorized}
	conn := pin(forgeapi.Connection{WebBaseURL: "https://forge.example.test", Credential: src}, forgeapi.FamilyGitea)
	_, err := forgeapi.Open(t.Context(), conn, forgeapi.WithWireTransport(refusing), forgeapi.WithLogger(slog.New(slog.DiscardHandler)))
	if err == nil {
		t.Fatal("Open = nil, want the probe's 401")
	}
	if n := src.told.Load(); n != 0 {
		t.Errorf("Discard was told %d time(s), want none: the probe carried no token", n)
	}
	if got := wire.requests(); !slices.Equal(got, []string{"GET forge.example.test/api/v1/version", "GET forge.example.test/swagger.v1.json"}) {
		t.Errorf("requests = %q, want the version read and one probe", got)
	}
}

// statusOn answers requests to path with status, and sends the rest on.
type statusOn struct {
	*rerouted
	path   string
	status int
}

func (s *statusOn) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Path != s.path {
		return s.rerouted.RoundTrip(req)
	}
	s.mu.Lock()
	s.seen = append(s.seen, req.Method+" "+req.URL.Host+req.URL.EscapedPath())
	s.mu.Unlock()
	return &http.Response{
		StatusCode: s.status, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(`{"message":"unauthorized"}`)), Request: req,
	}, nil
}

func TestAGiteaFamilyPinWithoutItsWitnessIsAMismatch(t *testing.T) {
	over := `[` + strings.Repeat(`"x",`, 100_000) + `"x"]`
	for _, tc := range []struct {
		routes map[string]string
		name   string
		code   string
		want   []string
	}{
		{name: "a_user_body_on_the_version_route", routes: map[string]string{versionRoute: witnessUserBody, "GET /api/v1/user": witnessUserBody}, code: forgeapi.CodeFamilyMismatch, want: []string{versionRoute}},
		{name: "no_version_route", routes: map[string]string{"GET /api/v1/user": witnessUserBody}, code: forgeapi.CodeFamilyMismatch, want: []string{versionRoute}},
		{name: "a_document_titled_neither", routes: map[string]string{versionRoute: giteaVersion, documentRoute: neitherDocument}, code: forgeapi.CodeFamilyMismatch, want: []string{versionRoute, documentRoute}},
		{name: "no_document_after_a_markerless_body", routes: map[string]string{versionRoute: giteaVersion}, code: forgeapi.CodeFamilyMismatch, want: []string{versionRoute, documentRoute}},
		{name: "a_version_body_over_the_bound", routes: map[string]string{versionRoute: over}, code: forgeapi.CodeValidation, want: []string{versionRoute}},
		{name: "a_document_over_the_bound", routes: map[string]string{versionRoute: giteaVersion, documentRoute: over}, code: forgeapi.CodeValidation, want: []string{versionRoute, documentRoute}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			web := newTLSRecipient(t, tc.routes, nil)
			_, err := openWitnessed(t, witnessConnection(t, web, nil, forgeapi.FamilyGitea, newBearerSource()))
			fe, ok := errors.AsType[*forgeapi.Error](err)
			if !ok || fe.Code != tc.code || fe.Retryable {
				t.Errorf("Open = %v, want %q, not retryable", err, tc.code)
			}
			if ok && tc.code == forgeapi.CodeFamilyMismatch && fe.Kind != forgeapi.KindUnsupported {
				t.Errorf("Open's kind = %v, want %v", fe.Kind, forgeapi.KindUnsupported)
			}
			if got := web.routesSeen(); !slices.Equal(got, tc.want) {
				t.Errorf("requests = %q, want %q and nothing after", got, tc.want)
			}
		})
	}
}

func TestCodebergIsHeldToForgejosWitness(t *testing.T) {
	const host = "GET codeberg.org"
	for _, tc := range []struct {
		header http.Header
		routes map[string]string
		name   string
		want   []string
		ok     bool
	}{
		{name: "forgejos_version_body", routes: map[string]string{versionRoute: `{"version":"17.0.0-121-39320c0+gitea-1.22.0"}`}, ok: true, want: []string{host + "/api/v1/version"}},
		{name: "a_gitea_body_and_document", routes: map[string]string{versionRoute: giteaVersion, documentRoute: giteaDocument}, want: []string{host + "/api/v1/version", host + "/swagger.v1.json"}},
		{name: "a_gitea_body_and_no_document", routes: map[string]string{versionRoute: giteaVersion}, want: []string{host + "/api/v1/version", host + "/swagger.v1.json"}},
		{name: "a_gitea_version_header", header: http.Header{"X-Gitea-Version": {"1.22.0"}}, routes: map[string]string{versionRoute: giteaVersion}, want: []string{host + "/api/v1/version"}},
		{name: "a_document_titled_neither", routes: map[string]string{versionRoute: giteaVersion, documentRoute: neitherDocument}, want: []string{host + "/api/v1/version", host + "/swagger.v1.json"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wire := forgeFake(t, tc.header, tc.routes)
			client, err := openOnWire(t, forgeapi.Connection{WebBaseURL: "https://codeberg.org"}, wire)
			if got := wire.requests(); !slices.Equal(got, tc.want) {
				t.Errorf("Open sent %q, want %q", got, tc.want)
			}
			if !tc.ok {
				if fe, ok := errors.AsType[*forgeapi.Error](err); !ok || fe.Code != forgeapi.CodeFamilyMismatch || fe.Kind != forgeapi.KindUnsupported {
					t.Errorf("Open = %v, want %q", err, forgeapi.CodeFamilyMismatch)
				}
				return
			}
			if err != nil {
				t.Fatalf("Open = %v, want a client", err)
			}
			caps, err := client.ConnectionCaps(t.Context())
			if err != nil || caps.Instance != forgeapi.Codeberg || caps.Product != forgeapi.ProductForgejo {
				t.Errorf("ConnectionCaps = %v instance %v product %v, want %v and %v", err, caps.Instance, caps.Product, forgeapi.Codeberg, forgeapi.ProductForgejo)
			}
		})
	}
}
