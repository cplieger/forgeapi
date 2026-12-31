package transport

import (
	"crypto/tls"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/go/core/masked"
)

// TestTheMachinesProxy has a connection without a proxy of its own go through the machine's,
// with its login, and one with a proxy of its own leave the machine's alone.
func TestTheMachinesProxy(t *testing.T) {
	ca := newTestCA(t)
	forge := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("{}")) }))
	forge.TLS = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{ca.leaf(t, "forge.example.com")}}
	forge.StartTLS()
	t.Cleanup(forge.Close)
	for _, scheme := range []string{schemeHTTP, schemeSOCKS5} {
		t.Run(scheme, func(t *testing.T) {
			spec := proxySpec{scheme: scheme, forge: forge.Listener.Addr().String()}
			machine, own := startProxy(t, spec), startProxy(t, spec)
			through := func(at *testProxy) func(*http.Request) (*url.URL, error) {
				return func(r *http.Request) (*url.URL, error) {
					if r.URL.Scheme != schemeHTTPS || r.URL.Hostname() != "forge.example.com" {
						t.Errorf("asked about %s, want the forge", r.URL)
					}
					u, err := url.Parse(at.url())
					u.User = url.UserPassword("machine", "way-out")
					return u, err
				}
			}
			c := openConnWith(t, Config{WebBaseURL: forgeURL, CABytes: ca.pem}, resolvedBy(testDNS()), withWireTransport(nil), func(s *Settings) { s.Proxy = through(machine) })
			if err := readRepo(t, c); err != nil {
				t.Fatalf("through the machine's proxy: %v", err)
			}
			login := map[string]string{schemeHTTP: "Basic " + base64.StdEncoding.EncodeToString([]byte("machine:way-out")), schemeSOCKS5: "machine:way-out"}[scheme]
			if asks := machine.observed(); len(asks) != 1 || asks[0].auth != login || asks[0].named {
				t.Errorf("the machine's proxy was asked %+v, want once, for a checked address, with its login", asks)
			}
			c = openConnWith(t, Config{WebBaseURL: forgeURL, CABytes: ca.pem, Proxy: own.url(), ProxyUsername: "ada", ProxyPassword: masked.NewSecret("own")}, resolvedBy(testDNS()), withWireTransport(nil), func(s *Settings) { s.Proxy = through(machine) })
			if err := readRepo(t, c); err != nil {
				t.Fatalf("through its own proxy: %v", err)
			}
			if len(machine.observed()) != 1 || len(own.observed()) != 1 {
				t.Errorf("the proxies were asked %d and %d times, want once each", len(machine.observed()), len(own.observed()))
			}
		})
	}
}

// TestTheMachinesProxyThatCannotBe is refused before anything is sent, and in words that name
// neither the proxy nor its login.
func TestTheMachinesProxyThatCannotBe(t *testing.T) {
	answers := func(raw string, err error) func(*http.Request) (*url.URL, error) {
		return func(*http.Request) (*url.URL, error) {
			u, bad := url.Parse(raw)
			if bad != nil || raw == "" {
				u = nil
			}
			return u, err
		}
	}
	for name, tc := range map[string]struct {
		ask     func(*http.Request) (*url.URL, error)
		web     string
		refused bool
		// nobody has the connection carry no credential, which may have no login of its own.
		nobody bool
	}{
		"one with a login, for nobody":   {ask: answers("http://machine:way-out@proxy.example.com:3128", nil), web: forgeURL, nobody: true},
		"none for the server":            {ask: answers("", nil), web: forgeURL},
		"none for one over plain http":   {ask: answers("", nil), web: "http://forge.example.com"},
		"one for one over plain http":    {ask: answers("http://machine:way-out@proxy.example.com:3128", nil), web: "http://forge.example.com", refused: true},
		"one that resolves names itself": {ask: answers("socks5h://machine:way-out@proxy.example.com:1080", nil), web: forgeURL, refused: true},
		"one without a host":             {ask: answers("http://", nil), web: forgeURL, refused: true},
		"a failure":                      {ask: answers("", errors.New("way-out")), web: forgeURL, refused: true},
	} {
		t.Run(name, func(t *testing.T) {
			set := settingsFor(loopbackOptions(func(s *Settings) {
				s.Proxy = tc.ask
				if tc.nobody {
					s.Credential, s.Anonymous = nil, true
				}
			})...)
			_, err := Open(&Config{WebBaseURL: tc.web}, set, testOptions())
			if !tc.refused {
				if err != nil {
					t.Errorf("Open = %v", err)
				}
				return
			}
			var fe *Failure
			if !asError(err, &fe) || fe.Code != codes.ConnectionInvalid || strings.Contains(err.Error(), "way-out") || strings.Contains(err.Error(), "proxy.example.com") {
				t.Errorf("Open = %v, want %s without the proxy or its login", err, codes.ConnectionInvalid)
			}
		})
	}
}
