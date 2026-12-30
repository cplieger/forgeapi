package forgeapi_test

import (
	"context"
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
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/go/core/masked"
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
// target, recording what arrived, and into order, where set, under name.
type tlsRecipient struct {
	srv       *httptest.Server
	routes    map[string]string
	redirects map[string]string
	order     *requestOrder
	name      string
	got       []seen
	mu        sync.Mutex
}

// requestOrder is the order requests reached the recipients sharing it in.
type requestOrder struct {
	got []string
	mu  sync.Mutex
}

func (o *requestOrder) add(arrival string) {
	o.mu.Lock()
	o.got = append(o.got, arrival)
	o.mu.Unlock()
}

func (o *requestOrder) seen() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return slices.Clone(o.got)
}

// inOrder records each request r receives into order, as name and its route.
func (r *tlsRecipient) inOrder(order *requestOrder, name string) {
	r.mu.Lock()
	r.order, r.name = order, name
	r.mu.Unlock()
}

func newTLSRecipient(t *testing.T, routes, redirects map[string]string) *tlsRecipient {
	t.Helper()
	r := &tlsRecipient{routes: routes, redirects: redirects}
	r.srv = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		route := req.Method + " " + req.URL.EscapedPath()
		r.mu.Lock()
		r.got = append(r.got, seen{route, req.Header.Get("Authorization"), req.Header.Get(gatewayHeader), req.TLS != nil && len(req.TLS.PeerCertificates) > 0})
		if r.order != nil {
			r.order.add(r.name + " " + route)
		}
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
// the API host with the bearer: a release there opens a Forgejo, and a 404 or
// a body carrying no release leaves a Gitea that serves no document undetected,
// its refusal carrying the route's answer and naming the pin that opens it. A
// document that names neither product or does not decode is no 404, so the
// route is not read and the refusal carries the document's answer, and one the
// validation refuses ends Open there.
func TestAWalkReadsForgejosRouteOnlyAfterTheDocuments404(t *testing.T) {
	over := `{"info":{"title":"Gitea API"},"paths":{},"tags":[` + strings.Repeat(`"x",`, 100_000) + `"x"]}`
	// The walk asks GitLab's and GitHub's reads first, under the API base.
	const (
		gitlab   = "api GET /api/v1/metadata"
		github   = "api GET /api/v1/meta"
		version  = "api " + versionRoute
		document = "web " + documentRoute
		route    = "api " + forgejoVersionRoute
		settings = "api " + settingsAPIRoute
	)
	for _, tc := range []struct {
		name, document, route, code string
		want                        []string
		product                     forgeapi.Product
		status                      int
	}{
		{name: "a_release_on_the_route", route: forgejoRouteRelease, product: forgeapi.ProductForgejo, want: []string{gitlab, github, version, document, route, settings}},
		{name: "no_route", code: forgeapi.CodeFamilyUndetected, status: http.StatusNotFound, want: []string{gitlab, github, version, document, route}},
		{name: "a_route_answering_no_release", route: `{"version":"main"}`, code: forgeapi.CodeFamilyUndetected, status: http.StatusOK, want: []string{gitlab, github, version, document, route}},
		{name: "a_document_titled_neither", document: neitherDocument, route: forgejoRouteRelease, code: forgeapi.CodeFamilyUndetected, status: http.StatusOK, want: []string{gitlab, github, version, document}},
		{name: "a_document_that_does_not_decode", document: `{"info":{"title":42},"paths":{}}`, route: forgejoRouteRelease, code: forgeapi.CodeFamilyUndetected, status: http.StatusOK, want: []string{gitlab, github, version, document}},
		{name: "a_document_over_the_bound", document: over, route: forgejoRouteRelease, code: forgeapi.CodeValidation, want: []string{gitlab, github, version, document}},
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
			order := &requestOrder{}
			api.inOrder(order, "api")
			web.inOrder(order, "web")
			src := newBearerSource()
			client, err := openWitnessed(t, witnessConnection(t, web, api, forgeapi.FamilyUnknown, src))
			if got := order.seen(); !slices.Equal(got, tc.want) {
				t.Errorf("the walk sent %q, want %q in that order", got, tc.want)
			}
			checkRecipients(t, api.arrivals(), web.arrivals(), *src.calls)
			if tc.product == forgeapi.ProductUnknown {
				fe, ok := errors.AsType[*forgeapi.Error](err)
				if !ok {
					t.Fatalf("Open = %v, want a refusal", err)
				}
				if fe.Code != tc.code || (tc.code == forgeapi.CodeFamilyUndetected && !strings.Contains(fe.Message, "FamilyGitea")) {
					t.Errorf("Open = %v, want %q, naming FamilyGitea where undetected", err, tc.code)
				}
				if tc.status != 0 && fe.Status != tc.status {
					t.Errorf("Open's status = %d, want the last read's %d", fe.Status, tc.status)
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

// Every refusal detection builds carries its last read's status and figures:
// each read here answers a remaining figure of its own, so a refusal built on
// an earlier read than the last shows it.
func TestADetectionRefusalCarriesItsLastRead(t *testing.T) {
	const versionFigure, documentFigure, lastFigure = 5000, 4000, 3000
	figures := map[string]int{
		"/api/v1/version": versionFigure, "/gitea-api/version": versionFigure,
		"/swagger.v1.json": documentFigure, "/api/forgejo/v1/version": lastFigure,
	}
	for _, tc := range []struct {
		routes         map[string]string
		name, api      string
		code           string
		family         forgeapi.Family
		status, figure int
	}{
		{name: "a_walk_on_a_document_titled_neither", routes: map[string]string{versionRoute: giteaVersion, documentRoute: neitherDocument}, code: forgeapi.CodeFamilyUndetected, status: http.StatusOK, figure: documentFigure},
		{name: "a_walk_on_a_document_that_does_not_decode", routes: map[string]string{versionRoute: giteaVersion, documentRoute: `{"info":{"title":42},"paths":{}}`}, code: forgeapi.CodeFamilyUndetected, status: http.StatusOK, figure: documentFigure},
		{name: "a_walk_on_the_routes_404", routes: map[string]string{versionRoute: giteaVersion}, code: forgeapi.CodeFamilyUndetected, status: http.StatusNotFound, figure: lastFigure},
		{name: "a_walk_on_a_route_with_no_release", routes: map[string]string{versionRoute: giteaVersion, forgejoVersionRoute: `{"version":"main"}`}, code: forgeapi.CodeFamilyUndetected, status: http.StatusOK, figure: lastFigure},
		{name: "a_walk_beside_an_api_base_placing_no_route", api: "/gitea-api", routes: map[string]string{"GET /gitea-api/version": giteaVersion}, code: forgeapi.CodeFamilyUndetected, status: http.StatusNotFound, figure: documentFigure},
		{name: "a_pin_on_a_route_with_no_release", family: forgeapi.FamilyGitea, routes: map[string]string{versionRoute: giteaVersion, forgejoVersionRoute: `{"version":"main"}`}, code: forgeapi.CodeFamilyMismatch, status: http.StatusOK, figure: lastFigure},
		{name: "a_pin_beside_an_api_base_placing_no_route", family: forgeapi.FamilyGitea, api: "/gitea-api", routes: map[string]string{"GET /gitea-api/version": giteaVersion}, code: forgeapi.CodeConnectionInvalid, status: http.StatusOK, figure: versionFigure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn := forgeapi.Connection{WebBaseURL: "https://forge.example.test", Family: tc.family}
			if tc.api != "" {
				conn.APIBaseURL = conn.WebBaseURL + tc.api
			}
			_, err := openOnWire(t, conn, figured{wire: forgeFake(t, nil, tc.routes), remaining: figures})
			fe, ok := errors.AsType[*forgeapi.Error](err)
			if !ok || fe.Code != tc.code {
				t.Fatalf("Open = %v, want %q", err, tc.code)
			}
			if fe.Status != tc.status || fe.Remaining != tc.figure {
				t.Errorf("Open's status = %d, remaining %d, want %d and %d, the last read's", fe.Status, fe.Remaining, tc.status, tc.figure)
			}
		})
	}
}

// A version header names the product before the version body's mark, and
// X-Forgejo-Version before X-Gitea-Version, so a pinned connection whose
// version read carries one reads nothing more for it.
func TestAPinnedConnectionsVersionHeaderNamesTheProduct(t *testing.T) {
	for _, tc := range []struct {
		header        http.Header
		name, version string
		product       forgeapi.Product
	}{
		{name: "a_bare_body_and_x_forgejo_version", header: http.Header{"X-Forgejo-Version": {"17.0.3"}}, version: forgejoRouteRelease, product: forgeapi.ProductForgejo},
		{name: "a_marked_body_and_x_gitea_version", header: http.Header{"X-Gitea-Version": {"1.22.0"}}, version: forgejoVersion, product: forgeapi.ProductGitea},
		{name: "both_headers", header: http.Header{"X-Forgejo-Version": {"17.0.3"}, "X-Gitea-Version": {"1.22.0"}}, version: giteaVersion, product: forgeapi.ProductForgejo},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wire := forgeFake(t, tc.header, map[string]string{versionRoute: tc.version})
			client, err := openOnWire(t, pin(forgeapi.Connection{WebBaseURL: "https://forge.example.test"}, forgeapi.FamilyGitea), wire)
			if err != nil {
				t.Fatalf("Open = %v, want a client", err)
			}
			if got := client.Caps().Product; got != tc.product {
				t.Errorf("Caps().Product = %v, want %v", got, tc.product)
			}
			if got, want := wire.requests(), []string{"GET forge.example.test/api/v1/version"}; !slices.Equal(got, want) {
				t.Errorf("Open sent %q, want %q", got, want)
			}
		})
	}
}

// A pinned connection's detection reads, the version route and Forgejo's
// route beside it, keep the API base's mount as the connection spells it, with
// or without a trailing slash, so a gateway routing on the escaped path
// reaches both. The fake serves only that spelling.
func TestAPinnedDetectionKeepsTheAPIBasesMount(t *testing.T) {
	for _, tc := range []struct{ name, api, version, route string }{
		{name: "an_escaped_mount", api: "/team%3Ablue/api/v1", version: "/team%3Ablue/api/v1/version", route: "/team%3Ablue/api/forgejo/v1/version"},
		{name: "an_escaped_mount_and_a_trailing_slash", api: "/team%3Ablue/api/v1/", version: "/team%3Ablue/api/v1/version", route: "/team%3Ablue/api/forgejo/v1/version"},
		{name: "a_mount_and_a_trailing_slash", api: "/git/api/v1/", version: "/git/api/v1/version", route: "/git/api/forgejo/v1/version"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wire := forgeFake(t, nil, map[string]string{"GET " + tc.version: giteaVersion, "GET " + tc.route: forgejoRouteRelease})
			conn := pin(forgeapi.Connection{WebBaseURL: "https://forge.example.test", APIBaseURL: "https://forge.example.test" + tc.api}, forgeapi.FamilyGitea)
			client, err := openOnWire(t, conn, wire)
			if err != nil {
				t.Fatalf("Open = %v, want a client", err)
			}
			want := []string{"GET forge.example.test" + tc.version, "GET forge.example.test" + tc.route}
			if got := wire.requests(); !slices.Equal(got, want) {
				t.Errorf("Open sent %q, want %q", got, want)
			}
			if got := client.Caps().Product; got != forgeapi.ProductForgejo {
				t.Errorf("Caps().Product = %v, want %v", got, forgeapi.ProductForgejo)
			}
		})
	}
}

// Forgejo's route sits beside the REST root, so an API base that does not end
// in /api/v1 places none and nothing is sent for it: a pinned connection whose
// version body names no product is refused, one whose body carries Forgejo's
// mark opens, and a walk stays undetected on the document's 404, its last read.
func TestAnAPIBaseOutsideAPIV1PlacesNoForgejoRoute(t *testing.T) {
	const mounted = "/gitea-api"
	for _, tc := range []struct {
		name, version, code string
		family              forgeapi.Family
		status              int
	}{
		{name: "a_pinned_bare_body", version: giteaVersion, family: forgeapi.FamilyGitea, code: forgeapi.CodeConnectionInvalid},
		{name: "a_pinned_marked_body", version: forgejoVersion, family: forgeapi.FamilyGitea},
		{name: "a_walk_after_the_documents_404", version: giteaVersion, code: forgeapi.CodeFamilyUndetected, status: http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := newTLSRecipient(t, map[string]string{"GET " + mounted + "/version": tc.version, forgejoVersionRoute: forgejoRouteRelease}, nil)
			web := newTLSRecipient(t, map[string]string{forgejoVersionRoute: forgejoRouteRelease}, nil)
			conn := witnessConnection(t, web, api, tc.family, newBearerSource())
			conn.APIBaseURL = api.srv.URL + mounted
			client, err := openWitnessed(t, conn)
			if slices.Contains(api.routesSeen(), forgejoVersionRoute) || slices.Contains(web.routesSeen(), forgejoVersionRoute) {
				t.Errorf("Open sent Forgejo's route: API %q, web %q", api.routesSeen(), web.routesSeen())
			}
			if tc.family == forgeapi.FamilyGitea && !slices.Equal(api.routesSeen(), []string{"GET " + mounted + "/version"}) {
				t.Errorf("Open sent %q to the API recipient, want the version read alone", api.routesSeen())
			}
			if tc.code == "" {
				if err != nil || client.Caps().Product != forgeapi.ProductForgejo {
					t.Errorf("Open = %v, want a Forgejo client", err)
				}
				return
			}
			fe, ok := errors.AsType[*forgeapi.Error](err)
			if !ok || fe.Code != tc.code {
				t.Fatalf("Open = %v, want %q", err, tc.code)
			}
			if tc.status != 0 && fe.Status != tc.status {
				t.Errorf("Open's status = %d, want %d", fe.Status, tc.status)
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

// statusOn answers requests to path with status, only the first times of them
// where times is set, and sends the rest on, recording each one's Authorization.
type statusOn struct {
	*rerouted
	path   string
	auths  []string
	status int
	times  int
}

func (s *statusOn) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Path != s.path {
		return s.rerouted.RoundTrip(req)
	}
	s.mu.Lock()
	s.auths = append(s.auths, req.Header.Get("Authorization"))
	if s.times != 0 && len(s.auths) > s.times {
		s.mu.Unlock()
		return s.rerouted.RoundTrip(req)
	}
	s.seen = append(s.seen, req.Method+" "+req.URL.Host+req.URL.EscapedPath())
	s.mu.Unlock()
	return &http.Response{
		StatusCode: s.status, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(`{"message":"unauthorized"}`)), Request: req,
	}, nil
}

// changing is a source that answers another token once told of a 401.
type changing struct{ discardCounting }

func (c changing) Token(context.Context) (string, error) {
	if c.told.Load() > 0 {
		return "other-token", nil
	}
	return "derived-token", nil
}

// A 401 on Forgejo's route is resent with the same bearer, as any credentialed
// read's is, where the source asks for a resend, and the release the resend
// answers names Forgejo; a source that changes its token for the resend is
// refused with nothing more sent.
func TestForgejosVersionRouteIsResentAfterA401(t *testing.T) {
	counting := discardCounting{bearerSource: newBearerSource(), told: new(atomic.Int32)}
	for _, tc := range []struct {
		src   forgeapi.CredentialSource
		name  string
		code  string
		auths []string
	}{
		{name: "the_same_token", src: counting, auths: []string{"Bearer derived-token", "Bearer derived-token"}},
		{name: "another_token", src: changing{discardCounting{bearerSource: newBearerSource(), told: new(atomic.Int32)}}, code: forgeapi.CodeReconnectRequired, auths: []string{"Bearer derived-token"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wire := forgeFake(t, nil, map[string]string{versionRoute: giteaVersion, forgejoVersionRoute: forgejoRouteRelease})
			refusing := &statusOn{rerouted: wire, path: "/api/forgejo/v1/version", status: http.StatusUnauthorized, times: 1}
			conn := pin(forgeapi.Connection{WebBaseURL: "https://forge.example.test", Credential: tc.src}, forgeapi.FamilyGitea)
			client, err := forgeapi.Open(t.Context(), conn, forgeapi.WithWireTransport(refusing), forgeapi.WithLogger(slog.New(slog.DiscardHandler)))
			refusing.mu.Lock()
			auths := slices.Clone(refusing.auths)
			refusing.mu.Unlock()
			if !slices.Equal(auths, tc.auths) {
				t.Errorf("the route received Authorization %q, want %q", auths, tc.auths)
			}
			if tc.code != "" {
				if !isCode(err, tc.code) {
					t.Errorf("Open = %v, want %q", err, tc.code)
				}
				return
			}
			if err != nil {
				t.Fatalf("Open = %v, want a client", err)
			}
			t.Cleanup(client.Close)
			if got := client.Caps().Product; got != forgeapi.ProductForgejo {
				t.Errorf("Caps().Product = %v, want %v", got, forgeapi.ProductForgejo)
			}
			if n := counting.told.Load(); n != 1 {
				t.Errorf("Discard was told %d time(s), want once", n)
			}
		})
	}
}

type notFoundOn struct {
	*rerouted
	body func() io.Reader
	path string
}

func (s notFoundOn) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Path != s.path {
		return s.rerouted.RoundTrip(req)
	}
	s.mu.Lock()
	s.seen = append(s.seen, req.Method+" "+req.URL.Host+req.URL.EscapedPath())
	s.mu.Unlock()
	return &http.Response{
		StatusCode: http.StatusNotFound, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(s.body()), Request: req,
	}, nil
}

// A 404 the connection cannot read whole, its body cut short or over the bound,
// is a failed read and not the instance serving no such route: a pinned Open ends
// on that read's own failure rather than naming a product, a walk's refusal
// carries it, and neither reads anything after it.
func TestA404ReadShortOfWholeNamesNoProduct(t *testing.T) {
	const (
		version  = "GET forge.example.test/api/v1/version"
		route    = "GET forge.example.test/api/forgejo/v1/version"
		document = "GET forge.example.test/swagger.v1.json"
	)
	cut := func() io.Reader {
		return io.MultiReader(strings.NewReader(`{"message":"Not`), iotest.ErrReader(io.ErrUnexpectedEOF))
	}
	over := func() io.Reader {
		return strings.NewReader(`{"message":"` + strings.Repeat("x", 33<<20) + `"}`)
	}
	walked := []string{"GET forge.example.test/api/v4/metadata", "GET forge.example.test/api/v3/meta", version}
	for _, tc := range []struct {
		body       func() io.Reader
		routes     map[string]string
		name, path string
		code       string
		kind       forgeapi.ErrorKind
		want       []string
		family     forgeapi.Family
	}{
		{name: "a_pinned_version_read_cut_short", body: cut, path: "/api/v1/version", family: forgeapi.FamilyGitea, kind: forgeapi.KindTransient, want: []string{version}},
		{name: "a_pinned_route_read_cut_short", body: cut, path: "/api/forgejo/v1/version", family: forgeapi.FamilyGitea, routes: map[string]string{versionRoute: giteaVersion}, kind: forgeapi.KindTransient, want: []string{version, route}},
		{name: "a_walked_document_read_cut_short", body: cut, path: "/swagger.v1.json", routes: map[string]string{versionRoute: giteaVersion, forgejoVersionRoute: forgejoRouteRelease}, code: forgeapi.CodeFamilyUndetected, kind: forgeapi.KindTransient, want: append(slices.Clone(walked), document)},
		{name: "a_walked_route_read_cut_short", body: cut, path: "/api/forgejo/v1/version", routes: map[string]string{versionRoute: giteaVersion}, code: forgeapi.CodeFamilyUndetected, kind: forgeapi.KindTransient, want: append(slices.Clone(walked), document, route)},
		{name: "a_pinned_version_read_over_the_bound", body: over, path: "/api/v1/version", family: forgeapi.FamilyGitea, code: forgeapi.CodeResponseTooLarge, want: []string{version}},
		{name: "a_pinned_route_read_over_the_bound", body: over, path: "/api/forgejo/v1/version", family: forgeapi.FamilyGitea, routes: map[string]string{versionRoute: giteaVersion}, code: forgeapi.CodeResponseTooLarge, want: []string{version, route}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wire := forgeFake(t, nil, tc.routes)
			conn := forgeapi.Connection{WebBaseURL: "https://forge.example.test", Family: tc.family, Credential: newBearerSource()}
			client, err := forgeapi.Open(t.Context(), conn, forgeapi.FakeInstance(), forgeapi.WithWireTransport(notFoundOn{rerouted: wire, path: tc.path, body: tc.body}),
				forgeapi.WithRetries(0), forgeapi.WithLogger(slog.New(slog.DiscardHandler)))
			if err == nil {
				t.Cleanup(client.Close)
				t.Fatalf("Open = a %v client, want the failed read", client.Caps().Product)
			}
			if got := wire.requests(); !slices.Equal(got, tc.want) {
				t.Errorf("Open sent %q, want %q and nothing after", got, tc.want)
			}
			fe, ok := errors.AsType[*forgeapi.Error](err)
			if !ok || fe.Status != http.StatusNotFound || (tc.code != "" && fe.Code != tc.code) || (tc.kind != forgeapi.KindUnknown && fe.Kind != tc.kind) {
				t.Errorf("Open = %v, want the read's own failure at Status 404 (code %q, kind %v)", err, tc.code, tc.kind)
			}
			if ok && tc.family != forgeapi.FamilyUnknown && (fe.Code == forgeapi.CodeFamilyMismatch || fe.Code == forgeapi.CodeFamilyUndetected) {
				t.Errorf("Open's code = %q, want the read's own failure, not a family verdict", fe.Code)
			}
			if ok && strings.HasSuffix(tc.name, "cut_short") && (fe.Describe() != "The connection ended before the answer was complete." || fe.CauseWord() != "reset") {
				t.Errorf("Open's failure says %q, %q, want what the network did", fe.Describe(), fe.CauseWord())
			}
		})
	}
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

// routeFigure is the remaining figure [figured] gives Forgejo's route, apart
// from the version read's 5000.
const routeFigure = 4000

// figured gives each answer the RateLimit figure remaining holds for its path,
// so a refusal shows which answer it was built on.
type figured struct {
	wire      http.RoundTripper
	remaining map[string]int
}

func (f figured) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := f.wire.RoundTrip(r)
	if n, ok := f.remaining[r.URL.Path]; ok && err == nil {
		resp.Header.Set("RateLimit", `"baseline";r=`+strconv.Itoa(n)+`;t=60`)
	}
	return resp, err
}

func TestCodebergIsHeldToForgejosWitness(t *testing.T) {
	const host = "GET codeberg.org"
	for _, tc := range []struct {
		header http.Header
		routes map[string]string
		name   string
		want   []string
		status int
		figure int
		ok     bool
	}{
		{name: "forgejos_version_body", routes: map[string]string{versionRoute: `{"version":"17.0.0-121-39320c0+gitea-1.22.0"}`}, ok: true, want: []string{host + "/api/v1/version"}},
		{name: "a_bare_body_and_forgejos_route", routes: map[string]string{versionRoute: giteaVersion, forgejoVersionRoute: forgejoRouteRelease}, ok: true, want: []string{host + "/api/v1/version", host + "/api/forgejo/v1/version"}},
		{name: "a_bare_body_and_no_forgejo_route", routes: map[string]string{versionRoute: giteaVersion, documentRoute: forgejoDocument}, status: http.StatusNotFound, figure: routeFigure, want: []string{host + "/api/v1/version", host + "/api/forgejo/v1/version"}},
		{name: "a_gitea_version_header", header: http.Header{"X-Gitea-Version": {"1.22.0"}}, routes: map[string]string{versionRoute: giteaVersion}, status: http.StatusOK, figure: 5000, want: []string{host + "/api/v1/version"}},
		{name: "forgejos_route_answering_no_release", routes: map[string]string{versionRoute: giteaVersion, forgejoVersionRoute: `{"version":"main"}`}, status: http.StatusOK, figure: routeFigure, want: []string{host + "/api/v1/version", host + "/api/forgejo/v1/version"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wire := forgeFake(t, tc.header, tc.routes)
			client, err := openOnWire(t, forgeapi.Connection{WebBaseURL: "https://codeberg.org"}, figured{wire: wire, remaining: map[string]int{"/api/v1/version": 5000, "/api/forgejo/v1/version": routeFigure}})
			if got := wire.requests(); !slices.Equal(got, tc.want) {
				t.Errorf("Open sent %q, want %q", got, tc.want)
			}
			if !tc.ok {
				fe, ok := errors.AsType[*forgeapi.Error](err)
				if !ok || fe.Code != forgeapi.CodeFamilyMismatch || fe.Kind != forgeapi.KindUnsupported {
					t.Fatalf("Open = %v, want %q", err, forgeapi.CodeFamilyMismatch)
				}
				if tc.status != 0 && (fe.Status != tc.status || fe.Remaining != tc.figure) {
					t.Errorf("Open's status = %d, remaining %d, want %d and %d, the answer that named the product", fe.Status, fe.Remaining, tc.status, tc.figure)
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
