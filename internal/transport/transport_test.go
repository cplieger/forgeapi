package transport

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/go/masked"
)

// counterSpy records every counter this library fires, by name, so an assertion names
// the counter rather than a call site.
type counterSpy struct {
	fired map[string]int
	mu    sync.Mutex
}

func newCounterSpy() *counterSpy { return &counterSpy{fired: map[string]int{}} }

func (s *counterSpy) fire(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fired[name]++
}

func (s *counterSpy) times(name string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.fired[name]
}

func (s *counterSpy) timesAny(prefix string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for name, fired := range s.fired {
		if strings.HasPrefix(name, prefix) {
			n += fired
		}
	}
	return n
}

func (s *counterSpy) counters() Counters {
	return Counters{
		Retried:                func(_ Product, op Quoted) { s.fire("Retried:" + op.String()) },
		RateLimited:            func(Product) { s.fire("RateLimited") },
		AddressRefusal:         func(_ Product, kind Quoted) { s.fire("AddressRefusal:" + kind.String()) },
		RedirectHopCapExceeded: func(Product) { s.fire("RedirectHopCapExceeded") },
		RedirectPortRefused:    func(Product) { s.fire("RedirectPortRefused") },
		Deferred:               func(Product, Quoted) { s.fire("Deferred") },
	}
}

// testMapper is a stand-in for a family's own mapping, enough to tell a throttle from
// the rest.
func testMapper(_ string, status int, _ http.Header, _ Member) Verdict {
	if status == http.StatusTooManyRequests {
		return Verdict{Kind: codes.KindRateLimited}
	}
	return Verdict{Kind: codes.KindUpstream}
}

// setRemaining writes n as the Gitea family's RateLimit header, the figure
// testOptions' product reads, with a window of a minute.
func setRemaining(h http.Header, n string) { h.Set("RateLimit", "r="+n+";t=60") }

// setPool writes GitHub's figures for one named pool, which pooledOptions'
// product reads.
func setPool(h http.Header, name, remaining, limit string, reset time.Time) {
	h.Set("X-RateLimit-Resource", name)
	h.Set("X-RateLimit-Remaining", remaining)
	h.Set("X-RateLimit-Limit", limit)
	h.Set("X-RateLimit-Reset", strconv.FormatInt(reset.Unix(), 10))
}

func testOptions() *Options {
	return &Options{
		Mapper:        testMapper,
		DeriveAPIBase: func(web *url.URL) string { return web.String() + "/api/v1" },
		Family:        ProductGitea,
	}
}

// pooledOptions are testOptions on GitHub, the product whose answers name
// their pool.
func pooledOptions() *Options {
	opts := testOptions()
	opts.Family = ProductGitHub
	return opts
}

func settingsFor(opts ...option) *Settings {
	set := resolve(opts...)
	return &set
}

// openTestConn builds one connection's core over a server the caller already has, with
// the two per-connection statements a loopback instance needs.
func openTestConn(t *testing.T, conn Config, extra ...option) *Conn {
	t.Helper()
	return openConnWith(t, conn, testOptions(), extra...)
}

func openConnWith(t *testing.T, conn Config, family *Options, extra ...option) *Conn {
	t.Helper()
	c, err := Open(&conn, settingsFor(loopbackOptions(extra...)...), family)
	if err != nil {
		t.Fatalf("Setup: Open(%q): %v", conn.WebBaseURL, err)
	}
	t.Cleanup(c.Close)
	return c
}

// loopbackOptions are the statements a loopback test instance needs, then extra.
func loopbackOptions(extra ...option) []option {
	return append([]option{
		withWireTransport(&http.Transport{}),
		withCredentialSource(stubCredential{}),
		withPlaintextHTTP(true),
		withPrivateAddresses(true),
		withLogger(discardLogger()),
	}, extra...)
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func jsonAnswer(r *http.Request, status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    r,
	}
}

// TestTheEnvironmentsProxyVariablesAreNeverRead holds the statement that makes a
// connection record the whole truth about where its traffic goes.
//
// net/http's own transport consults six of them by default, so a stack that did not
// overwrite that would route this library's traffic through a proxy nobody stated on
// the connection, invisibly in every connection record. The trap listener is the
// instrument: anything that reaches it fails the test by arriving at all.
func TestTheEnvironmentsProxyVariablesAreNeverRead(t *testing.T) {
	trap := &atomic.Int64{}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Setup: listening for the trap: %v", err)
	}
	stop := make(chan struct{})
	go func() {
		for {
			conn, acceptErr := listener.Accept()
			if acceptErr != nil {
				close(stop)
				return
			}
			trap.Add(1)
			if closeErr := conn.Close(); closeErr != nil {
				return
			}
		}
	}()
	t.Cleanup(func() {
		if err := listener.Close(); err != nil {
			t.Errorf("closing the trap listener: %v", err)
		}
		<-stop
	})

	for _, name := range []string{"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy"} {
		t.Setenv(name, "http://"+listener.Addr().String())
	}
	t.Setenv("NO_PROXY", "")
	t.Setenv("no_proxy", "")

	destination := &atomic.Int64{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		destination.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if _, err := io.WriteString(w, `{}`); err != nil {
			t.Errorf("Setup: writing the answer: %v", err)
		}
	}))
	defer srv.Close()

	// No injected wire here: the point is the transport this library ASSEMBLES,
	// which is the value whose proxy the connection record alone decides.
	c, err := Open(&Config{WebBaseURL: srv.URL}, settingsFor(
		withCredentialSource(stubCredential{}),
		withPlaintextHTTP(true),
		withPrivateAddresses(true),
		withLogger(discardLogger()),
	), testOptions())
	if err != nil {
		t.Fatalf("Setup: Open(%q): %v", srv.URL, err)
	}
	t.Cleanup(c.Close)
	if _, err := c.Do(t.Context(), &Request{Op: "Whoami", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user"}); err != nil {
		t.Fatalf("a read with every proxy variable set = %v, want nil", err)
	}
	if got := trap.Load(); got != 0 {
		t.Errorf("the proxy named by the environment saw %d connection(s), want 0: the connection record is the whole truth about where its traffic goes", got)
	}
	if got := destination.Load(); got != 1 {
		t.Errorf("the destination saw %d request(s), want 1", got)
	}
	// The trap alone cannot fail here and saying so is part of the test: Go's own
	// proxy resolution never proxies a LOOPBACK destination, so a stack that did
	// consult the environment would still reach this server directly. What closes
	// the claim is the resolved transport's own proxy function, which is nil
	// exactly where the connection stated none, and that nil is what makes the
	// variables unreachable at every destination rather than at this one.
	if c.wire.Proxy != nil {
		t.Error("the assembled transport carries a proxy function for a connection that stated no proxy, want none: a fallback there is the whole environment reachable from a connection record that shows nothing")
	}
}

// TestWirePingWindowFitsHeaderTimeout holds the invariant that a request on a silent
// HTTP/2 connection ends as a lost connection before its header timeout, so the
// retry dials a new connection rather than waiting on the dead one again.
func TestWirePingWindowFitsHeaderTimeout(t *testing.T) {
	c := openTestConn(t, Config{WebBaseURL: "http://forge.example"})
	if c.wire.HTTP2 == nil {
		t.Fatal("the assembled transport carries no HTTP2 config, want the safe transport's PING health check")
	}
	window := c.wire.HTTP2.SendPingTimeout + c.wire.HTTP2.PingTimeout
	if window <= 0 || window >= c.wire.ResponseHeaderTimeout {
		t.Errorf("SendPingTimeout + PingTimeout = %v, want above 0 and below ResponseHeaderTimeout %v", window, c.wire.ResponseHeaderTimeout)
	}
}

// TestAConnectionsOwnProxyIsTheOneThatIsUsed holds the other half of the proxy rule: the
// proxy a connection STATES is dialled, a plaintext request included, and the
// destination is reached only through the tunnel it opens.
func TestAConnectionsOwnProxyIsTheOneThatIsUsed(t *testing.T) {
	var hosts []string
	var mu sync.Mutex
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hosts = append(hosts, r.Host)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if _, err := io.WriteString(w, `{}`); err != nil {
			t.Errorf("Setup: writing the destination's answer: %v", err)
		}
	}))
	defer origin.Close()
	proxy := startProxy(t, proxySpec{scheme: schemeHTTP, forge: origin.Listener.Addr().String()})

	c, err := Open(&Config{WebBaseURL: "http://forge.example.com", Proxy: proxy.url()}, settingsFor(
		withCredentialSource(stubCredential{}),
		withPlaintextHTTP(true),
		withLogger(discardLogger()),
	), resolvedBy(testDNS()))
	if err != nil {
		t.Fatalf("Setup: Open with a stated proxy: %v", err)
	}
	t.Cleanup(c.Close)
	if _, err := c.Do(t.Context(), &Request{Op: "Whoami", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user"}); err != nil {
		t.Fatalf("a read over a stated proxy = %v, want nil", err)
	}
	if asks := proxy.observed(); len(asks) != 1 || asks[0].target != net.JoinHostPort(forgeIP.String(), "80") {
		t.Errorf("the stated proxy was asked %+v, want one tunnel to %s:80", asks, forgeIP)
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(hosts, []string{"forge.example.com"}) {
		t.Errorf("the destination saw requests for %v, want one for forge.example.com", hosts)
	}
}

// TestAMalformedProxyIsRefusedRatherThanDialledDirect holds the refusal that keeps a
// stated proxy from failing open.
// malformedProxySaid is the one refusal of a proxy URL whose form the proxy
// dial refuses, as docs/migrating.md words it.
const malformedProxySaid = "proxy URL is not scheme://host[:port] with a port from 1 to 65535 and a host that is an address without a zone or an ASCII DNS name whose last label is not a number"

func TestAMalformedProxyIsRefusedRatherThanDialledDirect(t *testing.T) {
	for _, test := range []struct {
		name, proxy, code, said string
	}{
		{name: "no_scheme", proxy: "proxy.example.com:3128", code: codes.ConnectionInvalid, said: "proxy URL does not parse"},
		{name: "unparseable", proxy: "http://[::1", code: codes.ConnectionInvalid, said: "proxy URL does not parse"},
		{name: "a_scheme_this_library_does_not_proxy_over", proxy: "ftp://proxy.example.com", code: codes.ConnectionInvalid, said: "proxy URL carries a scheme this library does not proxy over"},
		{name: "a_username_and_password_in_the_url", proxy: "http://user:proxy-secret@proxy.example.com:3128", code: codes.ConnectionInvalid, said: "proxy URL carries userinfo, which ProxyUsername and ProxyPassword hold instead"},
		{name: "a_username_alone_in_the_url", proxy: "http://user@proxy.example.com:3128", code: codes.ConnectionInvalid, said: "proxy URL carries userinfo, which ProxyUsername and ProxyPassword hold instead"},
		{name: "socks5h", proxy: "socks5h://proxy.example.com:1080", code: codes.ConnectionInvalid, said: "a socks5h proxy resolves the forge's name itself, past the address check; use socks5"},
		{name: "a_path", proxy: "http://proxy.example.com:3128/connect", code: codes.ConnectionInvalid},
		{name: "a_query", proxy: "http://proxy.example.com:3128?via=1", code: codes.ConnectionInvalid},
		{name: "a_fragment", proxy: "http://proxy.example.com:3128#top", code: codes.ConnectionInvalid},
		{name: "port_zero", proxy: "http://proxy.example.com:0", code: codes.ConnectionInvalid},
		{name: "a_port_past_65535", proxy: "http://proxy.example.com:65536", code: codes.ConnectionInvalid},
		{name: "an_empty_host", proxy: "http://:3128", code: codes.ConnectionInvalid},
		{name: "a_lone_dot", proxy: "http://.:3128", code: codes.ConnectionInvalid},
		{name: "a_zoned_address", proxy: "http://[fe80::1%25eth0]:3128", code: codes.ConnectionInvalid},
		{name: "an_empty_label", proxy: "http://a..b:3128", code: codes.ConnectionInvalid},
		{name: "a_label_over_63_bytes", proxy: "http://" + strings.Repeat("a", 64) + ".example:3128", code: codes.ConnectionInvalid},
		{name: "a_name_over_253_bytes", proxy: "http://" + strings.Repeat("a.", 127) + "ab:3128", code: codes.ConnectionInvalid},
		{name: "a_leading_hyphen", proxy: "socks5://-bad.example:1080", code: codes.ConnectionInvalid},
		{name: "a_trailing_hyphen", proxy: "http://bad-.example:3128", code: codes.ConnectionInvalid},
		{name: "a_character_outside_a_label", proxy: "https://a~b.example:3128", code: codes.ConnectionInvalid},
		{name: "a_numeric_last_label", proxy: "http://proxy.123:3128", code: codes.ConnectionInvalid},
		{name: "a_short_ipv4", proxy: "http://127.1:3128", code: codes.ConnectionInvalid},
		{name: "a_decimal_ipv4", proxy: "http://2130706433:3128", code: codes.ConnectionInvalid},
		{name: "a_hex_ipv4", proxy: "http://0x7f000001:3128", code: codes.ConnectionInvalid},
	} {
		t.Run(test.name, func(t *testing.T) {
			conn := Config{WebBaseURL: "https://forge.example.com", Proxy: test.proxy}
			_, err := Open(&conn, settingsFor(
				withCredentialSource(stubCredential{}),
				withLogger(discardLogger()),
			), testOptions())
			var fe *Failure
			if !asError(err, &fe) {
				t.Fatalf("Open with proxy %q = %v, want a refusal", test.proxy, err)
			}
			if fe.Code != test.code {
				t.Errorf("Open with proxy %q = code %q, want %q", test.proxy, fe.Code, test.code)
			}
			said := test.said
			if said == "" {
				said = malformedProxySaid
			}
			if got := fe.Message.String(); got != said {
				t.Errorf("Open with proxy %q says %q, want %q", test.proxy, got, said)
			}
			if strings.Contains(fe.Error(), "proxy-secret") {
				t.Errorf("Open with proxy %q = %q, want a refusal that quotes no part of the URL's password", test.proxy, fe.Error())
			}
		})
	}
}

// TestAProxyHostTheTransportDialsIsAccepted holds the proxy host form check to
// the hosts the transport dials, so it refuses no proxy that would work, a
// private or single-label one included without the private-address opt-in.
func TestAProxyHostTheTransportDialsIsAccepted(t *testing.T) {
	for name, proxy := range map[string]string{
		"a_single_label_name":    "http://proxy:3128",
		"a_trailing_dot":         "http://proxy.example.com.:3128",
		"an_underscore":          "http://proxy_1.lan:3128",
		"a_last_label_not_hex":   "http://proxy.0xg:3128",
		"a_private_ipv4_literal": "http://10.0.0.5:3128",
		"a_private_ipv6_literal": "http://[fd00::1]:3128",
		"a_single_label_socks5":  "socks5://squid:1080",
		"a_loopback_https":       "https://127.0.0.1:3128",
		"a_label_of_63_bytes":    "socks5://" + strings.Repeat("a", 63) + ".lan:1080",
	} {
		t.Run(name, func(t *testing.T) {
			c, err := Open(&Config{WebBaseURL: "https://forge.example.com", Proxy: proxy}, settingsFor(
				withCredentialSource(stubCredential{}),
				withLogger(discardLogger()),
			), testOptions())
			if err != nil {
				t.Fatalf("Open with proxy %q = %v, want nil", proxy, err)
			}
			c.Close()
		})
	}
}

// RFC 7617 section 2: Basic credentials are the base64 of the user-id, a colon
// and the password, sent on the tunnel request alone (RFC 9110 section
// 11.7.2), so the forge inside the tunnel never sees them. RFC 1929 carries a
// SOCKS5 proxy's username and password as they are.
func TestAConnectionsProxyCredentialsReachOnlyTheProxy(t *testing.T) {
	ca := newTestCA(t)
	for _, test := range []struct {
		name     string
		scheme   string
		username string
		password masked.Secret
		want     string
	}{
		{
			name: "a_username_and_password", scheme: schemeHTTP, username: "forge-client", password: masked.NewSecret("proxy-secret"),
			want: "Basic " + base64.StdEncoding.EncodeToString([]byte("forge-client:proxy-secret")),
		},
		{
			name: "a_username_alone", scheme: schemeHTTP, username: "forge-client",
			want: "Basic " + base64.StdEncoding.EncodeToString([]byte("forge-client:")),
		},
		{name: "no_credentials", scheme: schemeHTTP},
		{
			name: "an_https_proxy", scheme: schemeHTTPS, username: "forge-client", password: masked.NewSecret("proxy-secret"),
			want: "Basic " + base64.StdEncoding.EncodeToString([]byte("forge-client:proxy-secret")),
		},
		{name: "a_socks5_proxy", scheme: schemeSOCKS5, username: "forge-client", password: masked.NewSecret("proxy-secret"), want: "forge-client:proxy-secret"},
		{name: "a_socks5_proxy_with_no_credentials", scheme: schemeSOCKS5},
	} {
		t.Run(test.name, func(t *testing.T) {
			var forgeSaw atomic.Pointer[http.Header]
			forge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				forgeSaw.Store(&r.Header)
				w.Header().Set("Content-Type", "application/json")
				if _, err := io.WriteString(w, `{}`); err != nil {
					t.Errorf("Setup: writing the forge's answer: %v", err)
				}
			}))
			defer forge.Close()
			spec := proxySpec{scheme: test.scheme, forge: forge.Listener.Addr().String()}
			if test.scheme == schemeHTTPS {
				leaf := ca.leaf(t, proxyName)
				spec.leaf = &leaf
			}
			proxy := startProxy(t, spec)
			conn := Config{
				WebBaseURL: "http://forge.example.com", Proxy: proxy.url(), CABytes: ca.pem,
				ProxyUsername: test.username, ProxyPassword: test.password,
			}
			c, err := Open(&conn, settingsFor(
				withCredentialSource(stubCredential{}),
				withPlaintextHTTP(true),
				withLogger(discardLogger()),
			), resolvedBy(testDNS()))
			if err != nil {
				t.Fatalf("Setup: Open with proxy credentials: %v", err)
			}
			t.Cleanup(c.Close)
			if _, err := c.Do(t.Context(), &Request{Op: "Whoami", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user"}); err != nil {
				t.Fatalf("a read over a proxy with credentials = %v, want nil", err)
			}
			if asks := proxy.observed(); len(asks) != 1 || asks[0].auth != test.want {
				t.Errorf("the proxy was asked %+v, want one tunnel carrying the login %q", asks, test.want)
			}
			seen := forgeSaw.Load()
			if seen == nil {
				t.Fatal("the forge saw no request")
			}
			if got := seen.Values("Proxy-Authorization"); len(got) != 0 {
				t.Errorf("the forge was sent Proxy-Authorization %q, want none", got)
			}
		})
	}
}

// Proxy credentials with no proxy to send them to, a password with no username,
// or credentials the proxy's protocol cannot carry would be ignored, misread or
// refused at every dial, so they are refused at entry. Basic credentials to an
// http or https proxy hold no colon in the user-id and no control character
// (RFC 7617 section 2); a SOCKS5 username or password is at most 255 octets
// (RFC 1929).
func TestProxyCredentialsNoProxyCanReadAreRefused(t *testing.T) {
	const httpProxy, httpsProxy = "http://proxy.example.com:3128", "https://proxy.example.com:3128"
	const socks5Proxy = "socks5://proxy.example.com:1080"
	for _, test := range []struct {
		name, said string
		conn       Config
	}{
		{name: "a_username_with_no_proxy", said: "proxy credentials are set with no proxy to send them to", conn: Config{ProxyUsername: "forge-client"}},
		{name: "a_password_with_no_proxy", said: "proxy credentials are set with no proxy to send them to", conn: Config{ProxyUsername: "forge-client", ProxyPassword: masked.NewSecret("proxy-secret")}},
		{name: "a_password_with_no_username", said: "proxy password is set with no username", conn: Config{Proxy: httpProxy, ProxyPassword: masked.NewSecret("proxy-secret")}},
		{name: "a_colon_in_the_username", said: "proxy username carries a colon, which Basic credentials cannot", conn: Config{Proxy: httpProxy, ProxyUsername: "forge:client", ProxyPassword: masked.NewSecret("proxy-secret")}},
		{name: "a_colon_in_the_username_to_an_https_proxy", said: "proxy username carries a colon, which Basic credentials cannot", conn: Config{Proxy: httpsProxy, ProxyUsername: "forge:client"}},
		{name: "a_tab_in_the_username", said: "proxy username or password carries a control character, which Basic credentials cannot", conn: Config{Proxy: httpProxy, ProxyUsername: "forge\tclient"}},
		{name: "a_line_feed_in_the_password", said: "proxy username or password carries a control character, which Basic credentials cannot", conn: Config{Proxy: httpProxy, ProxyUsername: "forge-client", ProxyPassword: masked.NewSecret("proxy\nsecret")}},
		{name: "a_delete_in_the_password_to_an_https_proxy", said: "proxy username or password carries a control character, which Basic credentials cannot", conn: Config{Proxy: httpsProxy, ProxyUsername: "forge-client", ProxyPassword: masked.NewSecret("proxy\x7fsecret")}},
		{name: "a_socks5_username_over_255_octets", said: "proxy username or password is over the 255 octets SOCKS5 carries", conn: Config{Proxy: socks5Proxy, ProxyUsername: strings.Repeat("u", 256)}},
		{name: "a_socks5_password_over_255_octets", said: "proxy username or password is over the 255 octets SOCKS5 carries", conn: Config{Proxy: socks5Proxy, ProxyUsername: "forge-client", ProxyPassword: masked.NewSecret(strings.Repeat("p", 256))}},
	} {
		t.Run(test.name, func(t *testing.T) {
			test.conn.WebBaseURL = "https://forge.example.com"
			_, err := Open(&test.conn, settingsFor(
				withCredentialSource(stubCredential{}),
				withLogger(discardLogger()),
			), testOptions())
			var fe *Failure
			if !asError(err, &fe) || fe.Code != codes.ConnectionInvalid {
				t.Fatalf("Open with %s = %v, want code %q", test.name, err, codes.ConnectionInvalid)
			}
			if got := fe.Message.String(); got != test.said {
				t.Errorf("Open with %s says %q, want %q", test.name, got, test.said)
			}
			if password := test.conn.ProxyPassword.Reveal(); password != "" && strings.Contains(fe.Error(), password) {
				t.Errorf("Open with %s = %q, want a refusal that quotes no part of the password", test.name, fe.Error())
			}
		})
	}
}

// The rules a proxy's protocol sets are its own: RFC 1929 allows any octet in a
// SOCKS5 username or password up to 255 of them, and RFC 7617 allows a colon in
// a Basic password.
func TestProxyCredentialsTheProxysProtocolCarriesAreAccepted(t *testing.T) {
	const socks5Proxy = "socks5://proxy.example.com:1080"
	for _, test := range []struct {
		name string
		conn Config
	}{
		{name: "a_colon_in_a_socks5_username", conn: Config{Proxy: socks5Proxy, ProxyUsername: "forge:client", ProxyPassword: masked.NewSecret("proxy-secret")}},
		{name: "a_control_character_in_a_socks5_password", conn: Config{Proxy: socks5Proxy, ProxyUsername: "forge-client", ProxyPassword: masked.NewSecret("proxy\nsecret")}},
		{name: "a_socks5_username_and_password_of_255_octets", conn: Config{
			Proxy: socks5Proxy, ProxyUsername: strings.Repeat("u", 255), ProxyPassword: masked.NewSecret(strings.Repeat("p", 255)),
		}},
		{name: "a_colon_in_a_basic_password", conn: Config{Proxy: "http://proxy.example.com:3128", ProxyUsername: "forge-client", ProxyPassword: masked.NewSecret("proxy:secret")}},
	} {
		t.Run(test.name, func(t *testing.T) {
			test.conn.WebBaseURL = "https://forge.example.com"
			c, err := Open(&test.conn, settingsFor(
				withCredentialSource(stubCredential{}),
				withLogger(discardLogger()),
			), testOptions())
			if err != nil {
				t.Fatalf("Open with %s = %v, want nil", test.name, err)
			}
			c.Close()
		})
	}
}

// TestADialFailureIsLoggedThroughTheConnectionsLogger holds WithLogger's contract
// for the lines the transport beneath writes: a consumer running several connections
// can only attribute a dial failure it receives on that connection's logger. A name
// under .invalid never resolves (RFC 6761 §6.4), so the dial fails whatever the network.
func TestADialFailureIsLoggedThroughTheConnectionsLogger(t *testing.T) {
	var buf bytes.Buffer
	c, err := Open(&Config{WebBaseURL: "https://forge.invalid"}, settingsFor(
		withCredentialSource(stubCredential{}),
		withRetries(0),
		withLogger(recordingLogger(&buf).With("connection", "hub")),
	), testOptions())
	if err != nil {
		t.Fatalf("Setup: Open(https://forge.invalid): %v", err)
	}
	t.Cleanup(c.Close)
	if _, err := c.Do(t.Context(), &Request{Op: "Whoami", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user"}); err == nil {
		t.Fatal("a read from a name that cannot resolve = nil, want a dial failure")
	}
	got := buf.String()
	if !strings.Contains(got, `"msg":"ssrf dial failed"`) || !strings.Contains(got, `"connection":"hub"`) {
		t.Errorf("the connection's logger got %q, want the dial failure carrying connection=hub", got)
	}
}

// TestTheAddressPolicyRefusesAndCountsAtTheSocket holds the containment hook this
// library installs on the transport, which is the position the address verdict is
// taken at, and the counter it fires there for a consumer to alert on. The hook is a
// value rather than a behaviour reachable through a request here, because reaching it
// through one needs a name that resolves privately and so a resolver this test does
// not own.
func TestTheAddressPolicyRefusesAndCountsAtTheSocket(t *testing.T) {
	spy := newCounterSpy()
	counters := spy.counters()
	policy := addressPolicy(settingsFor(), &counters, ProductGitea)
	if policy(netip.MustParseAddr("127.0.0.1")) {
		t.Error("the address policy admitted a loopback address, want a refusal: private ranges are denied without the per-connection opt-in")
	}
	if fired := spy.times("AddressRefusal:dial"); fired != 1 {
		t.Errorf("the refused address fired AddressRefusal %d time(s), want 1: a refusal counted where it is taken is one a consumer can alert on", fired)
	}
	if !policy(netip.MustParseAddr("93.184.216.34")) {
		t.Error("the address policy refused a globally routable address, want it admitted")
	}
	opted := addressPolicy(settingsFor(withPrivateAddresses(true)), &counters, ProductGitea)
	if !opted(netip.MustParseAddr("127.0.0.1")) {
		t.Error("the address policy refused a loopback address under the explicit opt-in, want it admitted")
	}
}

// TestMutationPacingIsBoundedByTheOperationDeadline holds the pacing wait to the one
// bound that reaches every blocking phase.
//
// The per-operation bound is a context deadline, and a timer waited on alone holds the
// serialization lock past it: the caller then gets a cancellation long after its own
// clock expired, which makes the published deadline a figure rather than a bound.
func TestMutationPacingIsBoundedByTheOperationDeadline(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if _, err := io.WriteString(w, `{}`); err != nil {
			t.Errorf("Setup: writing the answer: %v", err)
		}
	}))
	defer srv.Close()
	c := openTestConn(t, Config{WebBaseURL: srv.URL},
		withMutations(true),
		withMutationInterval(2*time.Second),
		withOperationTimeout(50*time.Millisecond),
	)
	mutation := &Request{Op: "CreateIssue", Method: http.MethodPost, Exchange: ExchangeWrite, Replay: ReplayNone, Path: "/x", Body: map[string]any{"a": 1}}
	if _, err := c.Do(t.Context(), mutation); err != nil {
		t.Fatalf("the first mutation = %v, want nil", err)
	}
	started := time.Now()
	_, err := c.Do(t.Context(), mutation)
	elapsed := time.Since(started)
	if err == nil {
		t.Fatal("the second mutation inside the pacing interval = nil, want the deadline")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("the second mutation = %v, want the deadline sentinel returned unchanged", err)
	}
	if elapsed > time.Second {
		t.Errorf("the second mutation returned after %v, want inside the 50ms operation bound: the pacing wait selects on the operation's context, so the bound reaches it", elapsed)
	}
}

// TestANestedCallJoinsTheOperationsDeadline holds the deadline to the operation's
// start across a Call opened inside a Call: a nested operation joins the bound its
// outer one began, rather than renewing it for its own requests.
func TestANestedCallJoinsTheOperationsDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var deadline time.Time
		wire := roundTripFunc(func(r *http.Request) (*http.Response, error) {
			deadline, _ = r.Context().Deadline()
			return jsonAnswer(r, http.StatusOK, `{}`), nil
		})
		c := openTestConn(t, Config{WebBaseURL: "http://forge.example"},
			withWireTransport(wire),
			withOperationTimeout(time.Hour),
		)
		started := time.Now()
		outer := Call(t.Context(), "Outer")
		time.Sleep(20 * time.Minute)
		if _, err := c.Do(Call(outer, "Inner"), &Request{Op: "Inner", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/x"}); err != nil {
			t.Fatalf("the nested call's read = %v, want nil", err)
		}
		if want := started.Add(time.Hour); !deadline.Equal(want) {
			t.Errorf("the nested call's read ran under the deadline %v, want %v: the outer operation's start plus its bound", deadline, want)
		}
	})
}

func TestASecondMutationWaitsOutOnlyWhatIsLeftOfTheInterval(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		wire := roundTripFunc(func(r *http.Request) (*http.Response, error) { return jsonAnswer(r, http.StatusOK, `{}`), nil })
		c := openTestConn(t, Config{WebBaseURL: "http://forge.example"},
			withWireTransport(wire),
			withMutations(true),
			withMutationInterval(time.Minute),
			withOperationTimeout(time.Hour),
		)
		mutation := &Request{Op: "CreateIssue", Method: http.MethodPost, Exchange: ExchangeWrite, Replay: ReplayNone, Path: "/x", Body: map[string]any{"a": 1}}
		if _, err := c.Do(t.Context(), mutation); err != nil {
			t.Fatalf("the first mutation = %v, want nil", err)
		}
		time.Sleep(20 * time.Second)
		started := time.Now()
		if _, err := c.Do(t.Context(), mutation); err != nil {
			t.Fatalf("the second mutation = %v, want nil", err)
		}
		if waited := time.Since(started); waited != 40*time.Second {
			t.Errorf("a mutation 20s after the last one under a one-minute interval waited %v, want 40s", waited)
		}
	})
}

// TestARetriedRequestIsCountedAndRecorded holds the retry seam, which is the only
// place this library learns that an attempt was repeated: the counter names the
// operation, and the per-request record carries the attempt the request reached.
func TestARetriedRequestIsCountedAndRecorded(t *testing.T) {
	attempts := &atomic.Int64{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if attempts.Add(1) == 1 {
			w.WriteHeader(http.StatusBadGateway)
			if _, err := io.WriteString(w, `{"message":"gateway"}`); err != nil {
				t.Errorf("Setup: writing the gateway answer: %v", err)
			}
			return
		}
		if _, err := io.WriteString(w, `{}`); err != nil {
			t.Errorf("Setup: writing the answer: %v", err)
		}
	}))
	defer srv.Close()
	spy := newCounterSpy()
	c := openTestConn(t, Config{WebBaseURL: srv.URL},
		withCounters(spy.counters()),
		withRetries(2),
	)
	if _, err := c.Do(t.Context(), &Request{Op: "Whoami", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user"}); err != nil {
		t.Fatalf("a read whose first attempt answered 502 = %v, want nil after the retry", err)
	}
	if got := attempts.Load(); got != 2 {
		t.Errorf("the instance saw %d attempt(s), want 2", got)
	}
	if fired := spy.times("Retried:Whoami"); fired != 1 {
		t.Errorf("the retry fired the Retried counter for Whoami %d time(s), want 1: the counter names the operation the repeated attempt belongs to", fired)
	}
}

// TestATransportRefusalIsNotReportedAsAThrottleFromTheStatusAlone holds the throttle
// rule: a 429 reaches the mapper with its duration rather than arriving as a deadline
// cancellation, which needs a retry predicate that never retries that status.
func TestATransportRefusalIsNotReportedAsAThrottleFromTheStatusAlone(t *testing.T) {
	seen := &atomic.Int64{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		seen.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Retry-After", "7")
		w.WriteHeader(http.StatusTooManyRequests)
		if _, err := io.WriteString(w, `{"message":"slow down"}`); err != nil {
			t.Errorf("Setup: writing the throttle: %v", err)
		}
	}))
	defer srv.Close()
	spy := newCounterSpy()
	c := openTestConn(t, Config{WebBaseURL: srv.URL}, withCounters(spy.counters()))
	_, err := c.Do(t.Context(), &Request{Op: "Whoami", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user"})
	var fe *Failure
	if !asError(err, &fe) {
		t.Fatalf("a throttled read = %v, want a *forgeapi.Error", err)
	}
	if fe.Kind != codes.KindRateLimited {
		t.Errorf("the throttle = kind %v, want %v", fe.Kind, codes.KindRateLimited)
	}
	if fe.RetryAfter != 7*time.Second {
		t.Errorf("the throttle = retry after %v, want %v: the duration upstream named is what the caller waits", fe.RetryAfter, 7*time.Second)
	}
	if got := seen.Load(); got != 1 {
		t.Errorf("the instance saw %d attempt(s), want 1: a throttle ends the cycle rather than consuming the retry budget", got)
	}
	if fired := spy.times("RateLimited"); fired != 1 {
		t.Errorf("the throttle fired the RateLimited counter %d time(s), want 1", fired)
	}
}

// TestANotModifiedAnswerIsMappedAsTheUnexpectedStatusItIs holds a 304 to a read
// that is not revalidated, which nothing asked for: it is mapped like any other
// unmapped status, the upstream kind carrying the real status, rather than handed
// back as a success with an empty body a caller would decode into the zero value.
func TestANotModifiedAnswerIsMappedAsTheUnexpectedStatusItIs(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotModified)
	}))
	defer srv.Close()
	c := openTestConn(t, Config{WebBaseURL: srv.URL})
	_, err := c.Do(t.Context(), &Request{Op: "Whoami", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user"})
	var fe *Failure
	if !asError(err, &fe) {
		t.Fatalf("a read the instance answered 304 = %v, want a *forgeapi.Error: a nil error there hands the caller an empty answer to decode", err)
	}
	if fe.Kind != codes.KindUpstream {
		t.Errorf("the not-modified answer = kind %v, want %v: nothing asked for it, so it is unmapped and never guessed into another kind", fe.Kind, codes.KindUpstream)
	}
	if fe.Status != http.StatusNotModified {
		t.Errorf("the not-modified answer = status %d, want %d: the status is the real one always", fe.Status, http.StatusNotModified)
	}
}

// TestTheHeaderDenylistIsRefusedAtConnectTime holds the refusal an operator relies on:
// a name something beneath the consumer writes is refused by NAME rather than dropped,
// because an operator whose setting was ignored believes something false about their
// traffic.
func TestTheHeaderDenylistIsRefusedAtConnectTime(t *testing.T) {
	for _, name := range ReservedHeaders() {
		for _, spelling := range []string{name, mixedCase(name)} {
			conn := Config{
				WebBaseURL: "https://forge.example.com",
				Headers:    []Header{{Name: spelling, Value: masked.NewSecret("v")}},
			}
			_, err := Open(&conn, settingsFor(
				withCredentialSource(stubCredential{}),
				withLogger(discardLogger()),
			), testOptions())
			var fe *Failure
			if !asError(err, &fe) {
				t.Errorf("Open with header %q = %v, want a refusal", spelling, err)
				continue
			}
			if fe.Code != codes.HeaderReserved {
				t.Errorf("Open with header %q = code %q, want %q", spelling, fe.Code, codes.HeaderReserved)
			}
		}
	}
}

// TestAProxyCredentialHeaderIsRefusedBesideTheProxyCredentials holds the proxy's
// credential header to the connection's proxy credentials: net/http writes it from
// them, so a consumer's own would reach the proxy as a second line, or ride an
// https tunnel to the instance.
func TestAProxyCredentialHeaderIsRefusedBesideTheProxyCredentials(t *testing.T) {
	conn := Config{
		WebBaseURL: "https://forge.example.com", Proxy: "http://proxy.example.com:3128",
		ProxyUsername: "forge-client", ProxyPassword: masked.NewSecret("proxy-secret"),
		Headers: []Header{{Name: "proxy-authorization", Value: masked.NewSecret("Basic other")}},
	}
	_, err := Open(&conn, settingsFor(
		withCredentialSource(stubCredential{}),
		withLogger(discardLogger()),
	), testOptions())
	var fe *Failure
	if !asError(err, &fe) || fe.Code != codes.HeaderReserved {
		t.Errorf("Open with a Proxy-Authorization header = %v, want a %q refusal", err, codes.HeaderReserved)
	}
}

// RFC 9110 section 5.5: a field value is visible bytes, spaces and tabs; any other
// control byte splits a header or smuggles a second one.
func TestAHeaderValueIsRefusedOnlyForAControlByte(t *testing.T) {
	for _, test := range []struct {
		name    string
		value   string
		refused bool
	}{
		{name: "a_space", value: "gateway literal"},
		{name: "a_tab", value: "gateway\tliteral"},
		{name: "the_last_visible_byte", value: "gateway~"},
		{name: "a_carriage_return", value: "gateway\rliteral", refused: true},
		{name: "a_line_feed", value: "gateway\nliteral", refused: true},
		{name: "a_nul", value: "gateway\x00literal", refused: true},
		{name: "the_last_control_byte_below_space", value: "gateway\x1fliteral", refused: true},
		{name: "a_delete", value: "gateway\x7fliteral", refused: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			conn := Config{
				WebBaseURL: "https://forge.example.com",
				Headers:    []Header{{Name: "X-Gateway-Secret", Value: masked.NewSecret(test.value)}},
			}
			_, err := Open(&conn, settingsFor(
				withCredentialSource(stubCredential{}),
				withLogger(discardLogger()),
			), testOptions())
			if !test.refused {
				if err != nil {
					t.Errorf("Open with header value %q = %v, want it accepted", test.value, err)
				}
				return
			}
			var fe *Failure
			if !asError(err, &fe) || fe.Code != codes.ConnectionInvalid {
				t.Errorf("Open with header value %q = %v, want code %q", test.value, err, codes.ConnectionInvalid)
			}
		})
	}
}

// RFC 9110 section 5.6.2: a field name is a token, so a name with any other byte
// is refused at construction rather than failing at the wire.
func TestAHeaderNameIsRefusedOutsideTheTokenAlphabet(t *testing.T) {
	for _, test := range []struct {
		name    string
		field   string
		refused bool
	}{
		{name: "letters_digits_and_a_hyphen", field: "X-Gateway-Secret-2"},
		{name: "every_token_punctuation_byte", field: "X!#$%&'*+-.^_`|~"},
		{name: "a_parenthesis", field: "X-Gateway(Secret)", refused: true},
		{name: "an_at_sign", field: "X-Gateway@Secret", refused: true},
		{name: "a_slash", field: "X-Gateway/Secret", refused: true},
		{name: "a_quote", field: `X-"Gateway"`, refused: true},
		{name: "a_non_ascii_letter", field: "X-Gat\u00e9way", refused: true},
		{name: "a_space", field: "X Gateway", refused: true},
		{name: "a_colon", field: "X-Gateway:", refused: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			conn := Config{
				WebBaseURL: "https://forge.example.com",
				Headers:    []Header{{Name: test.field, Value: masked.NewSecret("v")}},
			}
			_, err := Open(&conn, settingsFor(
				withCredentialSource(stubCredential{}),
				withLogger(discardLogger()),
			), testOptions())
			if !test.refused {
				if err != nil {
					t.Errorf("Open with header name %q = %v, want it accepted", test.field, err)
				}
				return
			}
			var fe *Failure
			if !asError(err, &fe) || fe.Code != codes.ConnectionInvalid {
				t.Errorf("Open with header name %q = %v, want code %q", test.field, err, codes.ConnectionInvalid)
			}
		})
	}
}

// TestAZeroConcurrencyLimitIsRefusedAtConstruction holds the two budget knobs
// whose zero is refused rather than installed, against the doc comments that
// publish that: a zero concurrency limit admits no request, so the named code at
// construction says which option did it.
func TestAZeroConcurrencyLimitIsRefusedAtConstruction(t *testing.T) {
	for _, test := range []struct {
		name   string
		option option
	}{
		{name: "a_zero_read_limit", option: withReadConcurrency(0)},
		{name: "a_zero_mutation_limit", option: withMutationConcurrency(0)},
	} {
		t.Run(test.name, func(t *testing.T) {
			conn := Config{WebBaseURL: "https://forge.example.com"}
			core, err := Open(&conn, settingsFor(
				withCredentialSource(stubCredential{}),
				withLogger(discardLogger()),
				test.option,
			), testOptions())
			if core != nil {
				t.Errorf("Open answered a core beside the refusal, want nothing: a client that admits no request has no working operation on it")
			}
			var fe *Failure
			if !asError(err, &fe) {
				t.Fatalf("Open = %v, want a refusal: a zero concurrency limit admits no request", err)
			}
			if fe.Code != codes.BudgetInvalid {
				t.Errorf("Open = code %q, want %q: the option's own doc names this code, and a consumer names the remedy from it", fe.Code, codes.BudgetInvalid)
			}
			if fe.Status != 0 {
				t.Errorf("Open = status %d, want 0: nothing was sent, so there is no status to carry", fe.Status)
			}
		})
	}
}

// Every dial lands on serve over an in-memory pipe; call it inside a synctest bubble,
// where the pipe's waits advance the bubble's clock.
func openPipedConn(t *testing.T, web string, serve func(net.Conn), extra ...option) *Conn {
	t.Helper()
	opts := append([]option{
		withCredentialSource(stubCredential{}),
		withPlaintextHTTP(true),
		withLogger(discardLogger()),
	}, extra...)
	conn := Config{WebBaseURL: web}
	c, err := Open(&conn, settingsFor(opts...), testOptions())
	if err != nil {
		t.Fatalf("Setup: Open(%q): %v", web, err)
	}
	c.wire.DialContext = func(context.Context, string, string) (net.Conn, error) {
		client, server := net.Pipe()
		go serve(server)
		return client, nil
	}
	t.Cleanup(c.Close)
	return c
}

func drain(server net.Conn) {
	defer server.Close()
	_, _ = io.Copy(io.Discard, server)
}

func TestAnInstanceStallingOnePhaseFailsTheRequestAtThatPhasesBound(t *testing.T) {
	for _, test := range []struct {
		name  string
		web   string
		serve func(net.Conn)
		want  time.Duration
	}{
		{name: "a_handshake_never_answered", web: "https://forge.example", serve: drain, want: 10 * time.Second},
		{
			name: "a_request_never_answered",
			web:  "http://forge.example",
			serve: func(server net.Conn) {
				defer server.Close()
				if _, err := http.ReadRequest(bufio.NewReader(server)); err != nil {
					return
				}
				_, _ = io.Copy(io.Discard, server)
			},
			want: 15 * time.Second,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c := openPipedConn(t, test.web, test.serve,
					withRetries(0),
					withOperationTimeout(time.Hour),
				)
				started := time.Now()
				if _, err := c.Do(t.Context(), &Request{Op: "Whoami", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user"}); err == nil {
					t.Fatalf("Do against a stalled instance = nil error, want the phase's failure")
				}
				if waited := time.Since(started); waited != test.want {
					t.Errorf("Do against a stalled instance failed after %v, want %v under a one-hour operation deadline", waited, test.want)
				}
			})
		})
	}
}

// A redirect's location is upstream input, so only an address on the API root's own
// origin and beneath its own path names a route on the connection: another host,
// scheme or port is another instance, and a path beside the root is not this
// instance's API.
func TestUnderAPI_names_a_route_only_beneath_the_API_root_on_its_own_origin(t *testing.T) {
	for _, test := range []struct {
		name    string
		web     string
		address string
		want    string
		ok      bool
	}{
		{name: "beneath_the_root", web: "http://forge.example:3000/first", address: "http://forge.example:3000/first/api/v1/repos/o/n/labels?page=1", want: "/repos/o/n/labels", ok: true},
		{name: "the_host_in_capitals", web: "http://forge.example:3000/first", address: "http://FORGE.example:3000/first/api/v1/repos/o/n", want: "/repos/o/n", ok: true},
		{name: "the_default_port_spelled_out", web: "https://forge.example", address: "https://forge.example:443/api/v1/repos/o/n", want: "/repos/o/n", ok: true},
		{name: "an_escaped_segment_kept_escaped", web: "https://forge.example", address: "https://forge.example/api/v1/repos/ex%20ample/n", want: "/repos/ex%20ample/n", ok: true},
		{name: "another_host", web: "http://forge.example:3000/first", address: "http://other.example:3000/first/api/v1/repos/o/n"},
		{name: "a_host_outside_ASCII_that_lowercases_to_it", web: "http://git.example:3000", address: "http://gİt.example:3000/api/v1/repos/o/n"},
		{name: "another_scheme", web: "http://forge.example:3000/first", address: "https://forge.example:3000/first/api/v1/repos/o/n"},
		{name: "another_port", web: "http://forge.example:3000/first", address: "http://forge.example:3001/first/api/v1/repos/o/n"},
		{name: "beside_the_root", web: "http://forge.example:3000/first", address: "http://forge.example:3000/api/v1/repos/o/n"},
		{name: "a_longer_segment_sharing_the_roots_prefix", web: "http://forge.example:3000/first", address: "http://forge.example:3000/first/api/v10/repos/o/n"},
		{name: "a_relative_address", web: "http://forge.example:3000/first", address: "/first/api/v1/repos/o/n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			c := openTestConn(t, Config{WebBaseURL: test.web})
			got, ok := c.UnderAPI(test.address)
			if got != test.want || ok != test.ok {
				t.Errorf("UnderAPI(%q) on %q = (%q, %v), want (%q, %v)", test.address, c.APIBase(), got, ok, test.want, test.ok)
			}
		})
	}
}

func TestParseOriginAndPath_answers_only_an_origin_and_a_path(t *testing.T) {
	for _, test := range []struct {
		name string
		raw  string
		ok   bool
	}{
		{name: "an_origin_and_a_path", raw: "https://forge.example:8443/first", ok: true},
		{name: "userinfo", raw: "https://user@forge.example/first"},
		{name: "a_query", raw: "https://forge.example/first?tab=1"},
		{name: "an_empty_query", raw: "https://forge.example/first?"},
		{name: "an_empty_fragment", raw: "https://forge.example/first#"},
		{name: "unparseable", raw: "https://[::1"},
	} {
		t.Run(test.name, func(t *testing.T) {
			u, ok := ParseOriginAndPath(test.raw)
			if ok != test.ok {
				t.Fatalf("ParseOriginAndPath(%q) = ok %v, want %v", test.raw, ok, test.ok)
			}
			if ok && u.String() != test.raw {
				t.Errorf("ParseOriginAndPath(%q) = %q, want the base unchanged", test.raw, u)
			}
		})
	}
}

// mixedCase spells a header name in a case no canonical form uses, because names are
// compared case-insensitively as HTTP does.
func mixedCase(name string) string {
	out := []byte(name)
	for i := range out {
		if out[i] >= 'a' && out[i] <= 'z' {
			out[i] -= 'a' - 'A'
		} else if out[i] >= 'A' && out[i] <= 'Z' {
			out[i] += 'a' - 'A'
		}
	}
	return string(out)
}
