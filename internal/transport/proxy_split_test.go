package transport

import (
	"bytes"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/go/core/masked"
	"github.com/cplieger/go/httpclient/v2"
	"github.com/cplieger/go/ssrf/v2"
)

var proxySchemes = []string{schemeHTTP, schemeHTTPS, schemeSOCKS5}

// TestABaseOutsideTheAddressPolicyIsRefusedAtOpen holds Open's refusal of a
// base outside the address policy on a direct connection and through each
// proxy mode: on a proxied connection the destination's host form is still the
// client's to check.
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
	conn, err := c.wire.open.DialContext(t.Context(), "tcp", l.Addr().String())
	if err == nil {
		_ = conn.Close()
		t.Fatal("a dial to a loopback address on a public connection = connected, want it refused")
	}
	if code := failureOf(err).code; code != codes.PrivateAddressRefused {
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
	return openProxied(t, Config{WebBaseURL: web, Proxy: proxy, CABytes: ca.pem}, dns, extra...)
}

// openProxied opens conn, a proxied connection, as proxiedConn does.
func openProxied(t *testing.T, conn Config, dns *fakeDNS, extra ...option) *Conn {
	t.Helper()
	opts := append([]option{withCredentialSource(stubCredential{}), withRetries(0), withLogger(discardLogger())}, extra...)
	c, err := Open(&conn, settingsFor(opts...), resolvedBy(dns))
	if err != nil {
		t.Fatalf("Setup: Open through %s: %v", conn.Proxy, err)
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
			{name: "the_forge", unresolved: "forge.example.com", said: "cannot reach the forge: The server's name leads to no address."},
			{name: "the_proxy", unresolved: proxyName, said: "cannot reach the forge: " + saysProxy(ssrf.ProxyLookupFailed)},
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

// TestAProxyAnswerNoRetryChangesIsSentOnce holds each proxy answer a retry
// cannot change to CodeProxyRefused, not retryable and sent once with
// retries on, its words fixed per reason and the proxy's own text dropped.
func TestAProxyAnswerNoRetryChangesIsSentOnce(t *testing.T) {
	ca := newTestCA(t)
	untrusted := newTestCA(t).leaf(t, proxyName)
	asked := saysProxy(ssrf.ProxyAuthRequired)
	for _, test := range []struct {
		spec       proxySpec
		name, said string
		login      bool
	}{
		{name: "an_http_proxy_refusing_the_tunnel", spec: proxySpec{scheme: schemeHTTP, refuse: "HTTP/1.1 403 Forbidden\r\n\r\n"}, said: saysProxy(ssrf.ProxyRefused)},
		{name: "an_http_proxy_asking_for_credentials", spec: proxySpec{scheme: schemeHTTP, refuse: "HTTP/1.1 407 Proxy Authentication Required\r\n\r\n"}, said: asked},
		{name: "an_http_proxy_refusing_the_credentials_sent", spec: proxySpec{scheme: schemeHTTP, refuse: "HTTP/1.1 407 Proxy Authentication Required\r\n\r\n"}, said: asked, login: true},
		{name: "an_http_proxy_answering_malformed", spec: proxySpec{scheme: schemeHTTP, refuse: "SMTP ready\r\n\r\n"}, said: saysProxy(ssrf.ProxyBadResponse)},
		{name: "an_https_proxy_signed_by_another_ca", spec: proxySpec{scheme: schemeHTTPS, leaf: &untrusted}, said: saysProxy(ssrf.ProxyTLSFailed)},
		{name: "an_http_proxy_redirecting_the_tunnel", spec: proxySpec{scheme: schemeHTTP, refuse: "HTTP/1.1 302 Found\r\nLocation: http://elsewhere.example\r\n\r\n"}, said: saysProxy(ssrf.ProxyRefused)},
		{name: "a_socks5_proxy_refusing_the_tunnel", spec: proxySpec{scheme: schemeSOCKS5, refuse: "refused"}, said: saysProxy(ssrf.ProxyRefused)},
		{name: "a_socks5_proxy_not_supporting_the_command", spec: proxySpec{scheme: schemeSOCKS5, refuse: "refused", socksReply: 7}, said: saysProxy(ssrf.ProxyRefused)},
		{name: "a_socks5_proxy_not_supporting_the_address_type", spec: proxySpec{scheme: schemeSOCKS5, refuse: "refused", socksReply: 8}, said: saysProxy(ssrf.ProxyRefused)},
		{name: "a_socks5_proxy_asking_for_credentials", spec: proxySpec{scheme: schemeSOCKS5, refuseLogin: true}, said: asked},
		{name: "a_socks5_proxy_refusing_the_credentials_sent", spec: proxySpec{scheme: schemeSOCKS5, refuseLogin: true}, said: asked, login: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			p := startProxy(t, test.spec)
			conn := Config{WebBaseURL: forgeURL, Proxy: p.url(), CABytes: ca.pem}
			if test.login {
				conn.ProxyUsername, conn.ProxyPassword = "forge-client", masked.NewSecret("proxy-secret")
			}
			err := readRepo(t, openProxied(t, conn, testDNS(), withRetries(2)))
			var fe *Failure
			if !asError(err, &fe) {
				t.Fatalf("a read through the proxy = %v, want a *Failure", err)
			}
			if fe.Code != codes.ProxyRefused || fe.Kind != codes.KindUpstream || fe.Retryable || fe.Message.String() != test.said {
				t.Errorf("a read through the proxy = %q, %v, retryable %t, saying %q; want %q, %v, not retryable, saying %q",
					fe.Code, fe.Kind, fe.Retryable, fe.Message, codes.ProxyRefused, codes.KindUpstream, test.said)
			}
			if got := p.accepted.Load(); got != 1 {
				t.Errorf("the proxy took %d connection(s) with 2 retries allowed, want 1", got)
			}
		})
	}
}

// TestAShortConnectionSecretLeavesTheLibrarysWordsWhole holds a proxy failure's
// message and its retry line to the library's fixed words when a proxy password
// or a header value is one of those words: they carry no secret, so no
// redaction may rewrite them.
func TestAShortConnectionSecretLeavesTheLibrarysWordsWhole(t *testing.T) {
	ca := newTestCA(t)
	refuse := proxySpec{scheme: schemeHTTP, refuse: "HTTP/1.1 403 Forbidden\r\n\r\n"}
	hangUp := proxySpec{scheme: schemeHTTP, hangUp: true}
	for _, test := range []struct {
		spec           proxySpec
		name, password string
		header, said   string
		retriedOn      string
	}{
		{name: "a_proxy_password_naming_the_proxy", spec: refuse, password: "proxy", said: saysProxy(ssrf.ProxyRefused)},
		{name: "a_proxy_password_naming_the_tunnel", spec: refuse, password: "tunnel", said: saysProxy(ssrf.ProxyRefused)},
		{name: "a_header_value_naming_the_proxy", spec: refuse, header: "proxy", said: saysProxy(ssrf.ProxyRefused)},
		{
			name: "a_proxy_password_naming_the_proxy_on_a_retried_failure", spec: hangUp, password: "proxy",
			said: "cannot reach the forge: " + saysProxy(ssrf.ProxyClosed), retriedOn: "proxy_closed",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			p := startProxy(t, test.spec)
			conn := Config{WebBaseURL: forgeURL, Proxy: p.url(), CABytes: ca.pem}
			if test.password != "" {
				conn.ProxyUsername, conn.ProxyPassword = "forge-client", masked.NewSecret(test.password)
			}
			if test.header != "" {
				conn.Headers = []Header{{Name: "X-Gateway-Secret", Value: masked.NewSecret(test.header)}}
			}
			var buf bytes.Buffer
			err := readRepo(t, openProxied(t, conn, testDNS(), withRetries(1), withLogger(recordingLogger(&buf))))
			var fe *Failure
			if !asError(err, &fe) {
				t.Fatalf("a read through the proxy = %v, want a *Failure", err)
			}
			if fe.Message.String() != test.said {
				t.Errorf("a read through the proxy says %q, want %q", fe.Message, test.said)
			}
			var retried []string
			for _, line := range records(t, &buf) {
				if on, ok := line["retried_on"].(string); ok {
					retried = append(retried, on)
				}
			}
			if test.retriedOn != "" && !slices.Equal(retried, []string{test.retriedOn}) {
				t.Errorf("the retry lines read retried_on %q, want [%q]", retried, test.retriedOn)
			}
		})
	}
}

// TestAProxyFailureARetryCanChangeIsRetried holds a proxy that hangs up to
// CodeUnreachable, retryable and retried to the budget.
func TestAProxyFailureARetryCanChangeIsRetried(t *testing.T) {
	ca := newTestCA(t)
	for _, scheme := range proxySchemes {
		t.Run(scheme, func(t *testing.T) {
			p := startProxy(t, proxySpec{scheme: scheme, hangUp: true})
			err := readRepo(t, proxiedConn(t, forgeURL, p, testDNS(), ca, withRetries(2)))
			var fe *Failure
			if !asError(err, &fe) {
				t.Fatalf("a read through a proxy that hangs up = %v, want a *Failure", err)
			}
			said := "cannot reach the forge: " + saysProxy(ssrf.ProxyClosed)
			if fe.Code != codes.Unreachable || fe.Kind != codes.KindTransient || !fe.Retryable || fe.Message.String() != said {
				t.Errorf("a read through a proxy that hangs up = %q, %v, retryable %t, saying %q; want %q, %v, retryable, saying %q",
					fe.Code, fe.Kind, fe.Retryable, fe.Message, codes.Unreachable, codes.KindTransient, said)
			}
			if got := p.accepted.Load(); got != 3 {
				t.Errorf("the proxy took %d connection(s) with 2 retries allowed, want 3", got)
			}
		})
	}
}

// TestAProxyThatFailedOnItsSideIsRetried holds a proxy's 5xx answer to the
// tunnel request and a SOCKS5 failure reply other than "not allowed" to
// CodeUnreachable, retryable and retried to the budget, since the proxy or its
// next hop may recover where a refusal would not.
func TestAProxyThatFailedOnItsSideIsRetried(t *testing.T) {
	ca := newTestCA(t)
	for _, test := range []struct {
		name string
		spec proxySpec
	}{
		{name: "an_http_proxy_answering_502", spec: proxySpec{scheme: schemeHTTP, refuse: "HTTP/1.1 502 Bad Gateway\r\n\r\n"}},
		{name: "an_http_proxy_answering_503", spec: proxySpec{scheme: schemeHTTP, refuse: "HTTP/1.1 503 Service Unavailable\r\n\r\n"}},
		{name: "a_socks5_general_failure", spec: proxySpec{scheme: schemeSOCKS5, refuse: "failed", socksReply: 1}},
		{name: "a_socks5_host_unreachable", spec: proxySpec{scheme: schemeSOCKS5, refuse: "unreachable", socksReply: 4}},
		{name: "a_socks5_connection_refused", spec: proxySpec{scheme: schemeSOCKS5, refuse: "refused", socksReply: 5}},
	} {
		t.Run(test.name, func(t *testing.T) {
			p := startProxy(t, test.spec)
			err := readRepo(t, proxiedConn(t, forgeURL, p, testDNS(), ca, withRetries(2)))
			var fe *Failure
			if !asError(err, &fe) {
				t.Fatalf("a read through a failing proxy = %v, want a *Failure", err)
			}
			said := "cannot reach the forge: " + saysProxy(ssrf.ProxyUnavailable)
			if fe.Code != codes.Unreachable || fe.Kind != codes.KindTransient || !fe.Retryable || fe.Message.String() != said {
				t.Errorf("a read through a failing proxy = %q, %v, retryable %t, saying %q; want %q, %v, retryable, saying %q",
					fe.Code, fe.Kind, fe.Retryable, fe.Message, codes.Unreachable, codes.KindTransient, said)
			}
			if got := p.accepted.Load(); got != 3 {
				t.Errorf("the proxy took %d connection(s) with 2 retries allowed, want 3", got)
			}
		})
	}
}

// TestEachProxyReasonIsAnsweredByWhatARetryCanChange holds every reason ssrf
// names to an entry of its own: a retry-proof one to CodeProxyRefused, the
// rest, an unnamed reason included, to CodeUnreachable.
func TestEachProxyReasonIsAnsweredByWhatARetryCanChange(t *testing.T) {
	for _, test := range []struct {
		name, code, said string
		reason           ssrf.ProxyReason
	}{
		{name: "func_failed", reason: ssrf.ProxyFuncFailed, code: codes.ProxyRefused, said: saysProxy(ssrf.ProxyFuncFailed)},
		{name: "invalid_url", reason: ssrf.ProxyInvalidURL, code: codes.ProxyRefused, said: saysProxy(ssrf.ProxyInvalidURL)},
		{name: "scheme_refused", reason: ssrf.ProxySchemeRefused, code: codes.ProxyRefused, said: saysProxy(ssrf.ProxySchemeRefused)},
		{name: "fixed_host_invalid", reason: ssrf.ProxyFixedHostInvalid, code: codes.ProxyRefused, said: saysProxy(ssrf.ProxyFixedHostInvalid)},
		{name: "auth_required", reason: ssrf.ProxyAuthRequired, code: codes.ProxyRefused, said: saysProxy(ssrf.ProxyAuthRequired)},
		{name: "refused", reason: ssrf.ProxyRefused, code: codes.ProxyRefused, said: saysProxy(ssrf.ProxyRefused)},
		{name: "bad_response", reason: ssrf.ProxyBadResponse, code: codes.ProxyRefused, said: saysProxy(ssrf.ProxyBadResponse)},
		{name: "lookup_failed", reason: ssrf.ProxyLookupFailed, code: codes.Unreachable, said: saysProxy(ssrf.ProxyLookupFailed)},
		{name: "dial_failed", reason: ssrf.ProxyDialFailed, code: codes.Unreachable, said: saysProxy(ssrf.ProxyDialFailed)},
		{name: "timeout", reason: ssrf.ProxyTimeout, code: codes.Unreachable, said: saysProxy(ssrf.ProxyTimeout)},
		{name: "closed", reason: ssrf.ProxyClosed, code: codes.Unreachable, said: saysProxy(ssrf.ProxyClosed)},
		{name: "unavailable", reason: ssrf.ProxyUnavailable, code: codes.Unreachable, said: saysProxy(ssrf.ProxyUnavailable)},
		{name: "tls_failed_with_no_tls_verdict", reason: ssrf.ProxyTLSFailed, code: codes.Unreachable, said: saysProxy(ssrf.ProxyClosed)},
		{name: "the_zero_reason", reason: 0, code: codes.Unreachable, said: saysProxy(0)},
		{name: "a_reason_ssrf_does_not_name", reason: 1 << 20, code: codes.Unreachable, said: saysProxy(0)},
	} {
		t.Run(test.name, func(t *testing.T) {
			v := failureOf(&url.Error{Op: "Get", URL: forgeURL, Err: &ssrf.ProxyError{Reason: test.reason}})
			code, kind, said := v.code, v.kind, v.why
			wantKind := codes.KindUpstream
			if test.code == codes.Unreachable {
				wantKind = codes.KindTransient
			}
			if code != test.code || kind != wantKind || said != test.said {
				t.Errorf("failureOf(%v) = %q, %v, %q; want %q, %v, %q", test.reason, code, kind, said, test.code, wantKind, test.said)
			}
			if got, want := Retryable(kind, 0), test.code == codes.Unreachable; got != want {
				t.Errorf("Retryable(%v) = %t, want %t", kind, got, want)
			}
		})
	}
	t.Run("every_reason_ssrf_names_has_an_entry", func(t *testing.T) {
		named := 0
		for r := ssrf.ProxyReason(1); !strings.HasPrefix(r.String(), "ProxyReason("); r++ {
			named++
			if _, ok := proxyFailures[r]; !ok {
				t.Errorf("proxyFailures has no entry for %v", r)
			}
		}
		if named == 0 {
			t.Error("ssrf named no proxy reason, want the reasons from 1 up")
		}
	})
}

// saysProxy is what every library of the family says of a proxy's failure.
func saysProxy(reason ssrf.ProxyReason) string {
	return httpclient.Describe(&ssrf.ProxyError{Reason: reason})
}
