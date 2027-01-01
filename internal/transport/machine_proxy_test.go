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

// TestTheMachinesProxyToTheStore reads a file from the host the forge keeps files on through
// the machine's proxy, with its login.
func TestTheMachinesProxyToTheStore(t *testing.T) {
	const store = "store.example.com"
	ca := newTestCA(t)
	files := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("file")) }))
	files.TLS = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{ca.leaf(t, store)}}
	files.StartTLS()
	t.Cleanup(files.Close)
	machine := startProxy(t, proxySpec{scheme: schemeHTTP, forge: files.Listener.Addr().String()})
	at, err := url.Parse(machine.url())
	if err != nil {
		t.Fatal(err)
	}
	at.User = url.UserPassword("machine", "way-out")
	opts := resolvedBy(testDNS())
	opts.StoreHost = store
	c := openConnWith(t, Config{WebBaseURL: forgeURL, CABytes: ca.pem}, opts, withWireTransport(nil), func(s *Settings) { s.Proxy = http.ProxyURL(at) })
	if got, err := c.ReadStored(t.Context(), "op", "https://"+store+"/a", 1<<10); err != nil || string(got) != "file" {
		t.Errorf("ReadStored = (%q, %v), want the file", got, err)
	}
	if asks := machine.observed(); len(asks) != 1 || asks[0].auth != "Basic "+base64.StdEncoding.EncodeToString([]byte("machine:way-out")) {
		t.Errorf("the machine's proxy was asked %+v, want once, with its login", asks)
	}
}

// TestTheMachinesProxyNamedLater has it name none for a server over plain http when the
// connection opens and one when it dials: nothing goes to that proxy.
func TestTheMachinesProxyNamedLater(t *testing.T) {
	forge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("{}")) }))
	t.Cleanup(forge.Close)
	machine := startProxy(t, proxySpec{scheme: schemeHTTP, forge: forge.Listener.Addr().String()})
	at, err := url.Parse(machine.url())
	if err != nil {
		t.Fatal(err)
	}
	opened := false
	c := openConnWith(t, Config{WebBaseURL: "http://forge.example.com"}, resolvedBy(testDNS()), withWireTransport(nil), func(s *Settings) {
		s.Proxy = func(*http.Request) (*url.URL, error) {
			if opened {
				return at, nil
			}
			return nil, nil
		}
	})
	opened = true
	if err := readRepo(t, c); err == nil || len(machine.observed()) != 0 {
		t.Errorf("the read = %v, and the proxy was asked %+v, want a failure and nothing asked", err, machine.observed())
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
		// replaced has the wire replaced, which then has a way of its own.
		replaced bool
	}{
		"one with a login, for nobody":   {ask: answers("http://machine:way-out@proxy.example.com:3128", nil), web: forgeURL, nobody: true},
		"none for the server":            {ask: answers("", nil), web: forgeURL},
		"none for one over plain http":   {ask: answers("", nil), web: "http://forge.example.com"},
		"one for one over plain http":    {ask: answers("http://machine:way-out@proxy.example.com:3128", nil), web: "http://forge.example.com", refused: true},
		"one that resolves names itself": {ask: answers("socks5h://machine:way-out@proxy.example.com:1080", nil), web: forgeURL, refused: true},
		"one without a host":             {ask: answers("http://", nil), web: forgeURL, refused: true},
		"one that no wire of ours uses":  {ask: answers("socks5h://proxy.example.com:1080", nil), web: "http://forge.example.com", replaced: true},
		"a failure":                      {ask: answers("", errors.New("way-out")), web: forgeURL, refused: true},
	} {
		t.Run(name, func(t *testing.T) {
			set := settingsFor(loopbackOptions(func(s *Settings) {
				s.Proxy = tc.ask
				if !tc.replaced {
					s.WireTransport = nil
				}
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
