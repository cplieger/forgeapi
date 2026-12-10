package transport

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"sync"
	"testing"

	"github.com/cplieger/forgeapi/v3/internal/codes"
)

var proxySchemes = []string{schemeHTTP, schemeHTTPS, schemeSOCKS5}

// TestABaseOutsideTheAddressPolicyIsRefusedAtOpen holds FA §4.10's base rules on
// a direct connection and through each proxy mode: on a proxied connection the
// destination's host form is still the client's to check.
func TestABaseOutsideTheAddressPolicyIsRefusedAtOpen(t *testing.T) {
	cases := []struct {
		name, base, code string
	}{
		{name: "userinfo", base: "https://user@forge.example.com", code: codes.ConnectionInvalid},
		{name: "a_query", base: "https://forge.example.com/?private_token=x", code: codes.ConnectionInvalid},
		{name: "a_fragment", base: "https://forge.example.com/#top", code: codes.ConnectionInvalid},
		{name: "plain_http", base: "http://forge.example.com", code: codes.PlaintextRefused},
		{name: "a_private_literal", base: "https://10.1.2.3", code: codes.PrivateAddressRefused},
		{name: "a_private_ipv6_literal", base: "https://[fd00::1]", code: codes.PrivateAddressRefused},
		{name: "a_loopback_literal", base: "https://127.0.0.1", code: codes.PrivateAddressRefused},
		{name: "a_single_label_host", base: "https://forge", code: codes.PrivateAddressRefused},
	}
	for _, proxy := range append([]string{""}, proxySchemes...) {
		via := "direct"
		conn := Config{}
		if proxy != "" {
			via, conn.Proxy = proxy, proxy+"://proxy.example.com:1080"
		}
		t.Run(via, func(t *testing.T) {
			for _, test := range cases {
				t.Run(test.name, func(t *testing.T) {
					conn := conn
					conn.WebBaseURL = test.base
					_, err := Open(&conn, settingsFor(withCredentialSource(stubCredential{}), withLogger(discardLogger())), testOptions())
					var fe *Failure
					if !asError(err, &fe) || fe.Code != test.code {
						t.Errorf("Open(%q) = %v, want %q", test.base, err, test.code)
					}
				})
			}
			t.Run("each_private_form_under_the_opt_in", func(t *testing.T) {
				for _, base := range []string{"https://10.1.2.3", "https://forge"} {
					conn := conn
					conn.WebBaseURL = base
					c, err := Open(&conn, settingsFor(withCredentialSource(stubCredential{}), withPrivateAddresses(true), withLogger(discardLogger())), testOptions())
					if err != nil {
						t.Errorf("Open(%q) with private addresses allowed = %v, want it opened", base, err)
						continue
					}
					c.Close()
				}
			})
		})
	}
}

// TestADirectDialIsRefusedAtThePrivateAddressItDialed holds the socket half of
// the address policy: the verdict is taken on the address dialed, whatever
// name led there, and counted where it is taken.
func TestADirectDialIsRefusedAtThePrivateAddressItDialed(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Setup: listening: %v", err)
	}
	var accepted sync.WaitGroup
	accepts := 0
	accepted.Go(func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			accepts++
			_ = conn.Close()
		}
	})
	t.Cleanup(func() { _ = l.Close(); accepted.Wait() })
	_, port, _ := net.SplitHostPort(l.Addr().String())
	spy := newCounterSpy()
	c, err := Open(&Config{WebBaseURL: "https://forge.example.com:" + port}, settingsFor(
		withCredentialSource(stubCredential{}), withCounters(spy.counters()), withLogger(discardLogger()),
	), testOptions())
	if err != nil {
		t.Fatalf("Setup: Open: %v", err)
	}
	t.Cleanup(c.Close)
	conn, err := c.wire.DialContext(t.Context(), "tcp", l.Addr().String())
	if err == nil {
		_ = conn.Close()
		t.Fatal("a dial to a loopback address on a public connection = connected, want it refused")
	}
	if code, _, _ := failureOf(err); code != codes.PrivateAddressRefused {
		t.Errorf("the refused dial = %v, read as %q, want %q", err, code, codes.PrivateAddressRefused)
	}
	if got := spy.times("AddressRefusal:dial"); got != 1 {
		t.Errorf("AddressRefusal fired %d time(s), want 1", got)
	}
	_ = l.Close()
	accepted.Wait()
	if accepts != 0 {
		t.Errorf("the loopback listener accepted %d connection(s), want 0: the policy refuses before connecting", accepts)
	}
}

// proxiedConn opens a connection to web through p, its names answered by dns
// and its anchors ca's, with retries off.
func proxiedConn(t *testing.T, web string, p *testProxy, dns *fakeDNS, ca *testCA, extra ...option) *Conn {
	t.Helper()
	return proxiedConnVia(t, web, p.url(), dns, ca, extra...)
}

// proxiedConnVia is proxiedConn through the proxy URL proxy.
func proxiedConnVia(t *testing.T, web, proxy string, dns *fakeDNS, ca *testCA, extra ...option) *Conn {
	t.Helper()
	conn := Config{WebBaseURL: web, Proxy: proxy, CABytes: ca.pem}
	opts := append([]option{withCredentialSource(stubCredential{}), withRetries(0), withLogger(discardLogger())}, extra...)
	c, err := Open(&conn, settingsFor(opts...), resolvedBy(dns))
	if err != nil {
		t.Fatalf("Setup: Open through %s: %v", proxy, err)
	}
	t.Cleanup(c.Close)
	return c
}

// refusingProxy starts a proxy of scheme that refuses every tunnel, an https
// one presenting a leaf ca signed for proxyName.
func refusingProxy(t *testing.T, scheme string, ca *testCA) *testProxy {
	t.Helper()
	spec := proxySpec{scheme: scheme, refuse: "HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\n\r\n"}
	if scheme == schemeHTTPS {
		leaf := ca.leaf(t, proxyName)
		spec.leaf = &leaf
	}
	return startProxy(t, spec)
}

func readRepo(t *testing.T, c *Conn) error {
	t.Helper()
	_, err := c.Do(Call(t.Context(), "ReadRepo"), &Request{Op: "ReadRepo", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/repos/o/r"})
	return err
}

// TestAProxyIsAskedForTheAddressTheClientChecked holds the address check
// through a proxy: the client resolves the forge's name itself and every mode
// asks the proxy for a tunnel to the checked address, never to the name, so
// the proxy resolves nothing.
func TestAProxyIsAskedForTheAddressTheClientChecked(t *testing.T) {
	ca := newTestCA(t)
	for _, scheme := range proxySchemes {
		t.Run(scheme, func(t *testing.T) {
			p := refusingProxy(t, scheme, ca)
			dns := testDNS()
			c := proxiedConn(t, forgeURL, p, dns, ca)
			if err := readRepo(t, c); err == nil {
				t.Fatal("a read the proxy refused = nil, want its failure")
			}
			asks := p.observed()
			if len(asks) != 1 {
				t.Fatalf("the proxy was asked %d time(s), want 1", len(asks))
			}
			if want := net.JoinHostPort(forgeIP.String(), "443"); asks[0].target != want || asks[0].named {
				t.Errorf("the proxy was asked for %q (named %t), want the checked address %s", asks[0].target, asks[0].named, want)
			}
			if !slices.Contains(dns.lookups(), "forge.example.com") {
				t.Errorf("the client resolved %v, want forge.example.com among them", dns.lookups())
			}
		})
	}
}

// TestAPrivateForgeBehindAProxyIsRefusedBeforeTheProxy holds the address
// verdict through a proxy: a forge whose name resolves privately is refused
// and counted before any byte reaches the proxy, unless the connection opts
// in to private addresses.
func TestAPrivateForgeBehindAProxyIsRefusedBeforeTheProxy(t *testing.T) {
	ca := newTestCA(t)
	for _, scheme := range proxySchemes {
		t.Run(scheme, func(t *testing.T) {
			p := refusingProxy(t, scheme, ca)
			dns := testDNS()
			dns.names["forge.example.com"] = []netip.Addr{netip.MustParseAddr("10.0.0.5")}
			spy := newCounterSpy()
			c := proxiedConn(t, forgeURL, p, dns, ca, withCounters(spy.counters()))
			err := readRepo(t, c)
			var fe *Failure
			if !asError(err, &fe) || fe.Code != codes.PrivateAddressRefused {
				t.Errorf("a read of a forge resolving to 10.0.0.5 = %v, want %q", err, codes.PrivateAddressRefused)
			}
			if got := spy.times("AddressRefusal:dial"); got != 1 {
				t.Errorf("AddressRefusal fired %d time(s), want 1", got)
			}
			if got := p.accepted.Load(); got != 0 {
				t.Errorf("the proxy accepted %d connection(s), want 0", got)
			}
			if got := dns.lookups(); !slices.Equal(got, []string{"forge.example.com"}) {
				t.Errorf("the client resolved %v, want the forge's name alone, refused before the proxy's", got)
			}
		})
		t.Run(scheme+"_under_the_opt_in", func(t *testing.T) {
			p := refusingProxy(t, scheme, ca)
			dns := testDNS()
			dns.names["forge.example.com"] = []netip.Addr{netip.MustParseAddr("10.0.0.5")}
			c := proxiedConn(t, forgeURL, p, dns, ca, withPrivateAddresses(true))
			if err := readRepo(t, c); err == nil {
				t.Fatal("a read the proxy refused = nil, want its failure")
			}
			if asks := p.observed(); len(asks) != 1 || asks[0].target != "10.0.0.5:443" {
				t.Errorf("the proxy was asked %v, want one tunnel to 10.0.0.5:443", asks)
			}
		})
	}
}

// TestALANProxyNeedsNoPrivateAddressOptIn holds [WithPrivateAddresses] to the
// forge's addresses: a proxy on a private literal or a single-label name
// carries the connection without the opt-in, and a forge resolving to a
// private address through that proxy is still refused before the proxy.
func TestALANProxyNeedsNoPrivateAddressOptIn(t *testing.T) {
	ca := newTestCA(t)
	forge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{}`)
	}))
	t.Cleanup(forge.Close)
	lanDNS := func() *fakeDNS {
		dns := testDNS()
		dns.names["squid"] = []netip.Addr{netip.MustParseAddr("127.0.0.1")}
		return dns
	}
	for _, scheme := range proxySchemes {
		for _, host := range []string{"127.0.0.1", "squid"} {
			spec := proxySpec{scheme: scheme, forge: forge.Listener.Addr().String()}
			if scheme == schemeHTTPS {
				leaf := ca.leaf(t, host)
				spec.leaf = &leaf
			}
			t.Run(scheme+"_at_"+host+"_reaches_the_forge", func(t *testing.T) {
				p := startProxy(t, spec)
				c := proxiedConnVia(t, "http://forge.example.com", p.urlAt(host), lanDNS(), ca, withPlaintextHTTP(true))
				if _, err := c.Do(t.Context(), &Request{Op: "Whoami", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user"}); err != nil {
					t.Fatalf("a read through a proxy at %s = %v, want nil", host, err)
				}
				if asks := p.observed(); len(asks) != 1 || asks[0].target != net.JoinHostPort(forgeIP.String(), "80") {
					t.Errorf("the proxy at %s was asked %+v, want one tunnel to %s:80", host, asks, forgeIP)
				}
			})
			t.Run(scheme+"_at_"+host+"_refuses_a_private_forge", func(t *testing.T) {
				spec := spec
				spec.refuse = "HTTP/1.1 403 Forbidden\r\n\r\n"
				p := startProxy(t, spec)
				dns := lanDNS()
				dns.names["forge.example.com"] = []netip.Addr{netip.MustParseAddr("10.0.0.5")}
				err := readRepo(t, proxiedConnVia(t, forgeURL, p.urlAt(host), dns, ca))
				var fe *Failure
				if !asError(err, &fe) || fe.Code != codes.PrivateAddressRefused {
					t.Errorf("a read of a forge resolving to 10.0.0.5 through a proxy at %s = %v, want %q", host, err, codes.PrivateAddressRefused)
				}
				if got := p.accepted.Load(); got != 0 {
					t.Errorf("the proxy at %s accepted %d connection(s), want 0", host, got)
				}
			})
		}
	}
}

// TestANameTheClientCannotResolveIsUnreachableThroughAProxy holds where a
// proxied name is resolved: a forge's name only the proxy could resolve fails
// before the proxy is reached, and a proxy's own name that does not resolve
// says so.
func TestANameTheClientCannotResolveIsUnreachableThroughAProxy(t *testing.T) {
	ca := newTestCA(t)
	for _, scheme := range proxySchemes {
		for _, test := range []struct {
			name, unresolved, said string
		}{
			{name: "the_forge", unresolved: "forge.example.com", said: "cannot reach the forge: the host name did not resolve"},
			{name: "the_proxy", unresolved: proxyName, said: "cannot reach the forge: the proxy's host name did not resolve"},
		} {
			t.Run(scheme+"_"+test.name, func(t *testing.T) {
				p := refusingProxy(t, scheme, ca)
				dns := testDNS()
				delete(dns.names, test.unresolved)
				err := readRepo(t, proxiedConn(t, forgeURL, p, dns, ca))
				var fe *Failure
				if !asError(err, &fe) || fe.Code != codes.Unreachable || fe.Message.String() != test.said {
					t.Errorf("a read with %s unresolved = %v, want %q saying %q", test.unresolved, err, codes.Unreachable, test.said)
				}
				if got := p.accepted.Load(); got != 0 {
					t.Errorf("the proxy accepted %d connection(s), want 0", got)
				}
			})
		}
	}
}

// TestAFixedHostIsTunnelledByName holds the one exception to the checked
// address: a host the family names as fixed reaches the proxy as its name,
// unresolved, so a proxy allowing by name admits it.
func TestAFixedHostIsTunnelledByName(t *testing.T) {
	ca := newTestCA(t)
	for _, scheme := range proxySchemes {
		t.Run(scheme, func(t *testing.T) {
			p := refusingProxy(t, scheme, ca)
			dns := testDNS()
			opts := resolvedBy(dns)
			opts.FixedHosts = []string{"forge.example.com"}
			c, err := Open(&Config{WebBaseURL: forgeURL, Proxy: p.url(), CABytes: ca.pem},
				settingsFor(withCredentialSource(stubCredential{}), withRetries(0), withLogger(discardLogger())), opts)
			if err != nil {
				t.Fatalf("Setup: Open: %v", err)
			}
			t.Cleanup(c.Close)
			if err := readRepo(t, c); err == nil {
				t.Fatal("a read the proxy refused = nil, want its failure")
			}
			asks := p.observed()
			if len(asks) != 1 || asks[0].target != forgeAddr || (scheme == schemeSOCKS5 && !asks[0].named) {
				t.Errorf("the proxy was asked %+v, want one tunnel named %s", asks, forgeAddr)
			}
			if slices.Contains(dns.lookups(), "forge.example.com") {
				t.Errorf("the client resolved %v, want the fixed host left to the proxy", dns.lookups())
			}
		})
	}
}

// TestAProxyRefusalReachesTheCallerAsItsReason holds each proxy failure's
// words: the proxy's own text is dropped, and the reason says which part of
// the tunnel failed.
func TestAProxyRefusalReachesTheCallerAsItsReason(t *testing.T) {
	ca := newTestCA(t)
	for _, test := range []struct {
		name, refuse, said string
	}{
		{name: "a_refused_tunnel", refuse: "HTTP/1.1 403 Forbidden\r\n\r\n", said: "cannot reach the forge: the proxy refused the tunnel"},
		{name: "credentials_asked_for", refuse: "HTTP/1.1 407 Proxy Authentication Required\r\n\r\n", said: "cannot reach the forge: the proxy refused the connection's proxy credentials"},
		{name: "a_malformed_answer", refuse: "SMTP ready\r\n\r\n", said: "cannot reach the forge: the proxy's answer to the tunnel request was malformed"},
	} {
		t.Run(test.name, func(t *testing.T) {
			p := startProxy(t, proxySpec{scheme: schemeHTTP, refuse: test.refuse})
			err := readRepo(t, proxiedConn(t, forgeURL, p, testDNS(), ca))
			var fe *Failure
			if !asError(err, &fe) || fe.Code != codes.Unreachable || fe.Message.String() != test.said {
				t.Errorf("a read through the proxy = %v, want %q saying %q", err, codes.Unreachable, test.said)
			}
		})
	}
	t.Run("an_https_proxy_that_hangs_up", func(t *testing.T) {
		p := startProxy(t, proxySpec{scheme: schemeHTTPS, hangUp: true})
		err := readRepo(t, proxiedConn(t, forgeURL, p, testDNS(), ca))
		var fe *Failure
		if !asError(err, &fe) || fe.Code != codes.Unreachable || fe.Message.String() != "cannot reach the forge: the proxy closed the connection" {
			t.Errorf("a read through an https proxy that closes before TLS = %v, want %q saying the proxy closed the connection", err, codes.Unreachable)
		}
	})
	t.Run("an_untrusted_https_proxy", func(t *testing.T) {
		leaf := newTestCA(t).leaf(t, proxyName)
		p := startProxy(t, proxySpec{scheme: schemeHTTPS, leaf: &leaf})
		err := readRepo(t, proxiedConn(t, forgeURL, p, testDNS(), ca))
		var fe *Failure
		if !asError(err, &fe) || fe.Code != codes.TLSRefused || fe.Message.String() != "the proxy's TLS handshake failed" {
			t.Errorf("a read through a proxy signed by another CA = %v, want %q saying the proxy's TLS handshake failed", err, codes.TLSRefused)
		}
	})
}
