package transport

import (
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/go/outbound/ssrf"
)

// TestAProxysOwnPortOpensNoPortToTheForge holds the connection's port set
// through a proxy: the proxy listens on a port outside it and still carries
// the connection, while neither a redirect hop nor a dial to the forge may
// use that port.
func TestAProxysOwnPortOpensNoPortToTheForge(t *testing.T) {
	ca := newTestCA(t)
	for _, scheme := range proxySchemes {
		t.Run(scheme, func(t *testing.T) {
			var proxyPort string
			forge := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, "https://"+net.JoinHostPort("forge.example.com", proxyPort)+r.URL.Path, http.StatusFound)
			}))
			forge.TLS = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{ca.leaf(t, "forge.example.com")}}
			forge.StartTLS()
			t.Cleanup(forge.Close)
			spec := proxySpec{scheme: scheme, forge: forge.Listener.Addr().String()}
			if scheme == schemeHTTPS {
				leaf := ca.leaf(t, proxyName)
				spec.leaf = &leaf
			}
			p := startProxy(t, spec)
			_, proxyPort, _ = net.SplitHostPort(p.l.Addr().String())
			c := proxiedConn(t, forgeURL, p, testDNS(), ca)

			err := readRepo(t, c)
			var fe *Failure
			if !asError(err, &fe) || fe.Code != codes.RedirectPortRefused {
				t.Errorf("a hop to the proxy's port %s = %v, want %q", proxyPort, err, codes.RedirectPortRefused)
			}
			if got := p.accepted.Load(); got != 1 {
				t.Errorf("the proxy accepted %d connection(s), want 1: the first request's, none for the hop", got)
			}

			conn, err := c.wire.open.DialTLSContext(t.Context(), "tcp", net.JoinHostPort("forge.example.com", proxyPort))
			if err == nil {
				_ = conn.Close()
			}
			var se *ssrf.Error
			if !errors.As(err, &se) || se.Kind != ssrf.KindBadPort {
				t.Errorf("a dial to the forge at the proxy's port = %v, want ssrf's %v", err, ssrf.KindBadPort)
			}
			if got := p.accepted.Load(); got != 1 {
				t.Errorf("the proxy accepted %d connection(s) after the refused dial, want still 1", got)
			}
		})
	}
}

// TestASecretBearingConnectionKeepsItsProtocolsThroughAnHTTPSProxy holds the
// fields set on the wire after it is built: TLS to an h2-capable forge runs
// inside the tunnel under the wire's Protocols and idle limit, so a
// secret-bearing connection Go may log HTTP/2 headers for speaks HTTP/1.1 and
// keeps no idle connection.
func TestASecretBearingConnectionKeepsItsProtocolsThroughAnHTTPSProxy(t *testing.T) {
	for _, test := range []struct {
		name   string
		mayLog bool
	}{
		{name: "while_go_may_log_http2_headers", mayLog: true},
		{name: "where_go_cannot_log_them", mayLog: false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if test.mayLog {
				t.Setenv("GODEBUG", "http2debug=1")
			} else if initialEnv.traced {
				t.Fatal("Setup: this process started with GODEBUG asking for Go's HTTP/2 debug log, want it started without")
			}
			base, forgeCA, seen := h2Fake(t)
			fake, err := url.Parse(base)
			if err != nil {
				t.Fatalf("Setup: parsing %q: %v", base, err)
			}
			ca := newTestCA(t)
			leaf := ca.leaf(t, proxyName)
			p := startProxy(t, proxySpec{scheme: schemeHTTPS, leaf: &leaf, forge: fake.Host})
			conn := Config{WebBaseURL: base, Proxy: p.url(), CABytes: append([]byte(forgeCA), ca.pem...)}
			c, err := Open(&conn, settingsFor(
				withCredentialSource(stubCredential{}), withPrivateAddresses(true), withRetries(0), withLogger(discardLogger()),
			), resolvedBy(testDNS()))
			if err != nil {
				t.Fatalf("Setup: Open: %v", err)
			}
			t.Cleanup(c.Close)
			for range 3 {
				if err := readRepo(t, c); err != nil {
					t.Fatalf("a read through the proxy = %v, want nil", err)
				}
			}
			proto, tunnels := "HTTP/2.0", int32(1)
			if test.mayLog {
				proto, tunnels = "HTTP/1.1", 3
			}
			got := seen()
			if len(got) != 3 {
				t.Fatalf("the fake saw %d reads, want 3", len(got))
			}
			for i, r := range got {
				if r.proto != proto {
					t.Errorf("read %d arrived over %s, want %s", i, r.proto, proto)
				}
				if !strings.Contains(r.auth, "transport-placeholder") {
					t.Errorf("read %d carried Authorization %q, want the credential's token", i, r.auth)
				}
			}
			if got := p.accepted.Load(); got != tunnels {
				t.Errorf("the proxy carried %d tunnel(s), want %d", got, tunnels)
			}
		})
	}
}
