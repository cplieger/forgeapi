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

	"github.com/cplieger/forgeapi/v3"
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
	// forgejoVersionRoute is Forgejo's own version route, beside the REST
	// root, and forgejoRouteRelease its answer on a Forgejo built with a
	// version of its own.
	forgejoVersionRoute = "GET /api/forgejo/v1/version"
	forgejoRouteRelease = `{"version":"17.0.3"}`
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
// certificate, the bearer to the API recipient, Forgejo's version route
// included, and none to the web recipient's document probe, and the source to
// one Token call per bearer.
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

// A pinned connection reads the version, then, where the body names no
// product, Forgejo's own version route on the API host with the bearer, and
// never the API document, even where the instance serves one.
func TestAPinnedGiteaFamilySendsItsWitnessExchangeInOpen(t *testing.T) {
	for _, tc := range []struct {
		version, document, route string
		name                     string
		wantAPI, wantWeb         []string
		product                  forgeapi.Product
		split                    bool
	}{
		{name: "gitea_single_host", version: giteaVersion, document: giteaDocument, product: forgeapi.ProductGitea, wantWeb: []string{versionRoute, forgejoVersionRoute}},
		{name: "forgejo_single_host", version: forgejoVersion, product: forgeapi.ProductForgejo, wantWeb: []string{versionRoute}},
		{name: "gitea_split_host", version: giteaVersion, document: giteaDocument, product: forgeapi.ProductGitea, split: true, wantAPI: []string{versionRoute, forgejoVersionRoute}},
		{name: "forgejo_split_host", version: forgejoVersion, product: forgeapi.ProductForgejo, split: true, wantAPI: []string{versionRoute}},
		{name: "forgejo_named_by_its_route", version: giteaVersion, document: giteaDocument, route: forgejoRouteRelease, product: forgeapi.ProductForgejo, split: true, wantAPI: []string{versionRoute, forgejoVersionRoute}},
		{name: "forgejo_named_by_its_route_single_host", version: giteaVersion, route: forgejoRouteRelease, product: forgeapi.ProductForgejo, wantWeb: []string{versionRoute, forgejoVersionRoute}},
		{name: "gitea_serving_no_document", version: giteaVersion, product: forgeapi.ProductGitea, split: true, wantAPI: []string{versionRoute, forgejoVersionRoute}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			apiRoutes := map[string]string{versionRoute: tc.version, settingsAPIRoute: `{"max_response_items":50}`}
			if tc.route != "" {
				apiRoutes[forgejoVersionRoute] = tc.route
			}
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
			if got := client.Caps().Product; got != tc.product {
				t.Errorf("Caps().Product = %v, want %v", got, tc.product)
			}
		})
	}
}

// A walk reads Forgejo's own version route only after the document's 404, on
// the API host with the bearer: a release there opens a Forgejo, and a 404
// leaves a Gitea that serves no document undetected, its refusal carrying the
// route's 404 and naming the pin that opens it. A document that names neither
// product, does not decode or fails is no 404, so the route is not read.
func TestAWalkReadsForgejosRouteOnlyAfterTheDocuments404(t *testing.T) {
	over := `[` + strings.Repeat(`"x",`, 100_000) + `"x"]`
	for _, tc := range []struct {
		name, document, route string
		product               forgeapi.Product
		wantRoute             bool
	}{
		{name: "a_release_on_the_route", route: forgejoRouteRelease, product: forgeapi.ProductForgejo, wantRoute: true},
		{name: "no_route", wantRoute: true},
		{name: "a_document_titled_neither", document: neitherDocument, route: forgejoRouteRelease},
		{name: "a_document_that_does_not_decode", document: `{"info":`, route: forgejoRouteRelease},
		{name: "a_document_over_the_bound", document: over, route: forgejoRouteRelease},
	} {
		t.Run(tc.name, func(t *testing.T) {
			apiRoutes := map[string]string{versionRoute: giteaVersion, settingsAPIRoute: `{"max_response_items":50}`}
			if tc.route != "" {
				apiRoutes[forgejoVersionRoute] = tc.route
			}
			webRoutes := map[string]string{}
			if tc.document != "" {
				webRoutes[documentRoute] = tc.document
			}
			api, web := newTLSRecipient(t, apiRoutes, nil), newTLSRecipient(t, webRoutes, nil)
			src := newBearerSource()
			client, err := openWitnessed(t, witnessConnection(t, web, api, forgeapi.FamilyUnknown, src))
			if got := slices.Contains(api.routesSeen(), forgejoVersionRoute); got != tc.wantRoute {
				t.Errorf("the walk sent %q to the API recipient, want Forgejo's route read %t", api.routesSeen(), tc.wantRoute)
			}
			if got := web.routesSeen(); !slices.Equal(got, []string{documentRoute}) {
				t.Errorf("the web recipient received %q, want the document probe alone", got)
			}
			checkRecipients(t, api.arrivals(), web.arrivals(), *src.calls)
			if tc.product == forgeapi.ProductUnknown {
				fe, ok := errors.AsType[*forgeapi.Error](err)
				if !ok {
					t.Fatalf("Open = %v, want a refusal", err)
				}
				if tc.wantRoute && (fe.Code != forgeapi.CodeFamilyUndetected || fe.Status != http.StatusNotFound || !strings.Contains(fe.Message, "FamilyGitea")) {
					t.Errorf("Open = %v (status %d), want %q on the route's 404, naming FamilyGitea", err, fe.Status, forgeapi.CodeFamilyUndetected)
				}
				return
			}
			if err != nil {
				t.Fatalf("Open = %v, want a client", err)
			}
			if got := client.Caps().Product; got != tc.product {
				t.Errorf("Caps().Product = %v, want %v", got, tc.product)
			}
		})
	}
}

// Forgejo's route sits beside the REST root, so an API base that does not end
// in /api/v1 places none: a pinned connection whose version body names no
// product is refused there with nothing more sent, and one whose body carries
// Forgejo's mark needs no route and opens.
func TestAPinnedAPIBaseOutsideAPIV1PlacesNoForgejoRoute(t *testing.T) {
	const mounted = "/gitea-api"
	for _, tc := range []struct {
		name, version string
		ok            bool
	}{
		{name: "a_bare_body", version: giteaVersion},
		{name: "a_marked_body", version: forgejoVersion, ok: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := newTLSRecipient(t, map[string]string{"GET " + mounted + "/version": tc.version, forgejoVersionRoute: forgejoRouteRelease}, nil)
			web := newTLSRecipient(t, map[string]string{forgejoVersionRoute: forgejoRouteRelease}, nil)
			conn := witnessConnection(t, web, api, forgeapi.FamilyGitea, newBearerSource())
			conn.APIBaseURL = api.srv.URL + mounted
			client, err := openWitnessed(t, conn)
			if got := api.routesSeen(); !slices.Equal(got, []string{"GET " + mounted + "/version"}) {
				t.Errorf("Open sent %q to the API recipient, want the version read alone", got)
			}
			if got := web.routesSeen(); len(got) != 0 {
				t.Errorf("Open sent %q to the web recipient, want nothing", got)
			}
			if tc.ok {
				if err != nil || client.Caps().Product != forgeapi.ProductForgejo {
					t.Errorf("Open = %v, want a Forgejo client", err)
				}
				return
			}
			if !isCode(err, forgeapi.CodeConnectionInvalid) {
				t.Errorf("Open = %v, want %q", err, forgeapi.CodeConnectionInvalid)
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
	if got := client.Caps().Product; got != forgeapi.ProductGitea {
		t.Errorf("Caps().Product = %v, want %v", got, forgeapi.ProductGitea)
	}
}

func TestTheDocumentProbeFollowsNoRedirect(t *testing.T) {
	api := newTLSRecipient(t, map[string]string{versionRoute: giteaVersion}, nil)
	web := newTLSRecipient(t, map[string]string{"GET /elsewhere": giteaDocument}, nil)
	web.redirects = map[string]string{documentRoute: web.srv.URL + "/elsewhere"}
	_, err := openWitnessed(t, witnessConnection(t, web, api, forgeapi.FamilyUnknown, newBearerSource()))
	if err == nil {
		t.Error("Open = nil, want the walk to end on the probe's refused redirect")
	}
	if got := web.routesSeen(); !slices.Equal(got, []string{documentRoute}) {
		t.Errorf("the web recipient received %q, want the probe and nothing at the Location", got)
	}
}

func TestForgejosVersionRouteFollowsNoRedirect(t *testing.T) {
	web := newTLSRecipient(t, map[string]string{versionRoute: giteaVersion, "GET /elsewhere": forgejoRouteRelease}, nil)
	web.redirects = map[string]string{forgejoVersionRoute: web.srv.URL + "/elsewhere"}
	_, err := openWitnessed(t, witnessConnection(t, web, nil, forgeapi.FamilyGitea, newBearerSource()))
	if !isCode(err, forgeapi.CodeRedirectRefused) {
		t.Errorf("Open = %v, want %q", err, forgeapi.CodeRedirectRefused)
	}
	if got := web.routesSeen(); !slices.Equal(got, []string{versionRoute, forgejoVersionRoute}) {
		t.Errorf("requests = %q, want the version read and the route, nothing at the Location", got)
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
	conn := forgeapi.Connection{WebBaseURL: "https://forge.example.test", Credential: src}
	_, err := forgeapi.Open(t.Context(), conn, forgeapi.WithWireTransport(refusing), forgeapi.WithLogger(slog.New(slog.DiscardHandler)))
	if err == nil {
		t.Fatal("Open = nil, want the probe's 401")
	}
	if n := src.told.Load(); n != 0 {
		t.Errorf("Discard was told %d time(s), want none: the probe carried no token", n)
	}
	got := wire.requests()
	if tail := got[max(len(got)-2, 0):]; !slices.Equal(tail, []string{"GET forge.example.test/api/v1/version", "GET forge.example.test/swagger.v1.json"}) {
		t.Errorf("requests = %q, want the walk to end on the version read and one probe", got)
	}
}

// declining is a source told of every 401 that has no other token, so
// nothing is replayed.
type declining struct {
	bearerSource
	told *atomic.Int32
}

func (d declining) Discard(string) bool {
	d.told.Add(1)
	return false
}

// Forgejo's route carries the credential, so its 401 is the credential's
// refusal, answered as Open's and told to the source as any credentialed
// read's is, never read as a family verdict and never followed by the
// document.
func TestForgejosVersionRouteAnswered401IsTheCredentialsRefusal(t *testing.T) {
	src := declining{bearerSource: newBearerSource(), told: new(atomic.Int32)}
	wire := forgeFake(t, nil, map[string]string{versionRoute: giteaVersion})
	refusing := &statusOn{rerouted: wire, path: "/api/forgejo/v1/version", status: http.StatusUnauthorized}
	conn := pin(forgeapi.Connection{WebBaseURL: "https://forge.example.test", Credential: src}, forgeapi.FamilyGitea)
	_, err := forgeapi.Open(t.Context(), conn, forgeapi.WithWireTransport(refusing), forgeapi.WithLogger(slog.New(slog.DiscardHandler)))
	if fe, ok := errors.AsType[*forgeapi.Error](err); !ok || fe.Status != http.StatusUnauthorized || fe.Code == forgeapi.CodeFamilyMismatch {
		t.Errorf("Open = %v, want the route's 401, not a family verdict", err)
	}
	if n := src.told.Load(); n != 1 {
		t.Errorf("Discard was told %d time(s), want once: the route carried the token", n)
	}
	if got := wire.requests(); !slices.Equal(got, []string{"GET forge.example.test/api/v1/version", "GET forge.example.test/api/forgejo/v1/version"}) {
		t.Errorf("requests = %q, want the version read and one route read", got)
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
		{name: "forgejos_route_answering_no_release", routes: map[string]string{versionRoute: giteaVersion, forgejoVersionRoute: `{"version":"main"}`, documentRoute: giteaDocument}, code: forgeapi.CodeFamilyMismatch, want: []string{versionRoute, forgejoVersionRoute}},
		{name: "forgejos_route_answering_a_user", routes: map[string]string{versionRoute: giteaVersion, forgejoVersionRoute: witnessUserBody}, code: forgeapi.CodeFamilyMismatch, want: []string{versionRoute, forgejoVersionRoute}},
		{name: "a_version_body_over_the_bound", routes: map[string]string{versionRoute: over}, code: forgeapi.CodeValidation, want: []string{versionRoute}},
		{name: "forgejos_route_over_the_bound", routes: map[string]string{versionRoute: giteaVersion, forgejoVersionRoute: over}, code: forgeapi.CodeValidation, want: []string{versionRoute, forgejoVersionRoute}},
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
		status int
		ok     bool
	}{
		{name: "forgejos_version_body", routes: map[string]string{versionRoute: `{"version":"17.0.0-121-39320c0+gitea-1.22.0"}`}, ok: true, want: []string{host + "/api/v1/version"}},
		{name: "a_bare_body_and_forgejos_route", routes: map[string]string{versionRoute: giteaVersion, forgejoVersionRoute: forgejoRouteRelease}, ok: true, want: []string{host + "/api/v1/version", host + "/api/forgejo/v1/version"}},
		{name: "a_bare_body_and_no_forgejo_route", routes: map[string]string{versionRoute: giteaVersion, documentRoute: forgejoDocument}, status: http.StatusNotFound, want: []string{host + "/api/v1/version", host + "/api/forgejo/v1/version"}},
		{name: "a_gitea_version_header", header: http.Header{"X-Gitea-Version": {"1.22.0"}}, routes: map[string]string{versionRoute: giteaVersion}, want: []string{host + "/api/v1/version"}},
		{name: "forgejos_route_answering_no_release", routes: map[string]string{versionRoute: giteaVersion, forgejoVersionRoute: `{"version":"main"}`}, status: http.StatusOK, want: []string{host + "/api/v1/version", host + "/api/forgejo/v1/version"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wire := forgeFake(t, tc.header, tc.routes)
			client, err := openOnWire(t, forgeapi.Connection{WebBaseURL: "https://codeberg.org"}, wire)
			if got := wire.requests(); !slices.Equal(got, tc.want) {
				t.Errorf("Open sent %q, want %q", got, tc.want)
			}
			if !tc.ok {
				fe, ok := errors.AsType[*forgeapi.Error](err)
				if !ok || fe.Code != forgeapi.CodeFamilyMismatch || fe.Kind != forgeapi.KindUnsupported {
					t.Fatalf("Open = %v, want %q", err, forgeapi.CodeFamilyMismatch)
				}
				if tc.status != 0 && fe.Status != tc.status {
					t.Errorf("Open's status = %d, want %d, the answer that named the product", fe.Status, tc.status)
				}
				return
			}
			if err != nil {
				t.Fatalf("Open = %v, want a client", err)
			}
			if caps := client.Caps(); caps.Instance != forgeapi.Codeberg || caps.Product != forgeapi.ProductForgejo {
				t.Errorf("Caps() = instance %v product %v, want %v and %v", caps.Instance, caps.Product, forgeapi.Codeberg, forgeapi.ProductForgejo)
			}
		})
	}
}
