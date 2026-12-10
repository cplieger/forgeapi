package transport

import (
	"bufio"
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
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/go/httpclient/v2"
	"github.com/cplieger/go/masked"
)

const (
	proxyName = "proxy.example.com"
	proxyAddr = "proxy.example.com:1080"
	proxyURL  = "https://proxy.example.com:1080"
	forgeURL  = "https://forge.example.com"
	forgeAddr = "forge.example.com:443"
)

// testCA is one anchor signing a leaf per peer, so the connection's CABytes
// verify both the proxy and the forge.
type testCA struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
	pem  []byte
}

func newTestCA(t *testing.T) *testCA {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("Setup: generating a CA key: %v", err)
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "forgeapi test CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("Setup: signing the CA: %v", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("Setup: parsing the CA: %v", err)
	}
	return &testCA{cert: cert, key: key, pem: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})}
}

func (ca *testCA) leaf(t *testing.T, host string) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("Setup: generating a leaf key: %v", err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: host},
		DNSNames:     []string{host},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		t.Fatalf("Setup: signing a leaf for %s: %v", host, err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

// helloSeen is what one TLS peer observed of one handshake.
type helloSeen struct {
	serverName string
	protos     []string
	certs      int
}

// tlsProxy is an https CONNECT proxy that asks for a client certificate and
// tunnels every CONNECT to the forge's listener.
type tlsProxy struct {
	l       net.Listener
	mu      sync.Mutex
	seen    []helloSeen
	targets []string
	served  sync.WaitGroup
}

func startTLSProxy(t *testing.T, leaf tls.Certificate, forge string) *tlsProxy {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Setup: listening: %v", err)
	}
	p := &tlsProxy{l: l}
	cfg := &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{leaf}, ClientAuth: tls.RequestClientCert}
	p.served.Go(func() {
		for {
			raw, err := l.Accept()
			if err != nil {
				return
			}
			p.served.Go(func() { p.tunnel(raw, cfg, forge) })
		}
	})
	t.Cleanup(func() { _ = l.Close(); p.served.Wait() })
	return p
}

func (p *tlsProxy) tunnel(raw net.Conn, cfg *tls.Config, forge string) {
	defer func() { _ = raw.Close() }()
	var hello helloSeen
	own := cfg.Clone()
	own.GetConfigForClient = func(h *tls.ClientHelloInfo) (*tls.Config, error) {
		hello.serverName, hello.protos = h.ServerName, slices.Clone(h.SupportedProtos)
		return nil, nil
	}
	server := tls.Server(raw, own)
	_ = server.SetDeadline(time.Now().Add(10 * time.Second))
	if err := server.Handshake(); err != nil {
		return
	}
	hello.certs = len(server.ConnectionState().PeerCertificates)
	req, err := http.ReadRequest(bufio.NewReader(server))
	p.mu.Lock()
	p.seen = append(p.seen, hello)
	if err == nil {
		p.targets = append(p.targets, req.Method+" "+req.Host)
	}
	p.mu.Unlock()
	if err != nil {
		return
	}
	up, err := net.Dial("tcp", forge)
	if err != nil {
		return
	}
	defer func() { _ = up.Close() }()
	if _, err := io.WriteString(server, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
		return
	}
	_ = server.SetDeadline(time.Time{})
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(up, server); done <- struct{}{} }()
	go func() { _, _ = io.Copy(server, up); done <- struct{}{} }()
	<-done
}

func (p *tlsProxy) observed() ([]helloSeen, []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.seen), slices.Clone(p.targets)
}

// TestTheForgesClientCertificateGoesOnlyToTheForge is FA §4.10's two-peer
// case: through an https proxy asking for a client certificate, the proxy is
// shown none, its hello names the proxy and offers no ALPN, and the forge is
// shown the connection's own. Device starts and refreshes are the credential
// track's and absent here.
func TestTheForgesClientCertificateGoesOnlyToTheForge(t *testing.T) {
	ca := newTestCA(t)
	certPEM, keyPEM := clientPair(t)
	for _, proxied := range []bool{true, false} {
		name := map[bool]string{true: "through_an_https_proxy", false: "direct"}[proxied]
		t.Run(name, func(t *testing.T) {
			var forgeCerts atomic.Int64
			forge := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				forgeCerts.Store(int64(len(r.TLS.PeerCertificates)))
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{}`)
			}))
			forge.TLS = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{ca.leaf(t, "forge.example.com")}, ClientAuth: tls.RequireAnyClientCert}
			forge.StartTLS()
			t.Cleanup(forge.Close)
			conn := Config{WebBaseURL: forgeURL, CABytes: ca.pem, ClientCert: certPEM, ClientKey: masked.NewSecret(string(keyPEM))}
			routes := map[string]string{forgeAddr: forge.Listener.Addr().String()}
			var proxy *tlsProxy
			if proxied {
				proxy = startTLSProxy(t, ca.leaf(t, proxyName), forge.Listener.Addr().String())
				conn.Proxy = proxyURL
				routes = map[string]string{proxyAddr: proxy.l.Addr().String()}
			}
			c, err := Open(&conn, settingsFor(withCredentialSource(stubCredential{}), withRetries(0), withLogger(discardLogger())), testOptions())
			if err != nil {
				t.Fatalf("Setup: Open: %v", err)
			}
			t.Cleanup(c.Close)
			var mu sync.Mutex
			var dialed []string
			c.wire.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
				mu.Lock()
				dialed = append(dialed, addr)
				mu.Unlock()
				to, ok := routes[addr]
				if !ok {
					return nil, errors.New("no route to " + addr)
				}
				return (&net.Dialer{}).DialContext(ctx, network, to)
			}
			if _, err := c.Do(Call(t.Context(), "ReadRepo"), &Request{Op: "ReadRepo", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/repos/o/r"}); err != nil {
				t.Fatalf("a read = %v, want nil", err)
			}
			if got := forgeCerts.Load(); got != 1 {
				t.Errorf("the forge saw %d client certificate(s), want 1", got)
			}
			mu.Lock()
			defer mu.Unlock()
			if !proxied {
				if !slices.Equal(dialed, []string{forgeAddr}) {
					t.Errorf("the client dialed %v, want only %s", dialed, forgeAddr)
				}
				return
			}
			if !slices.Equal(dialed, []string{proxyAddr}) {
				t.Errorf("the client dialed %v, want only the proxy, %s", dialed, proxyAddr)
			}
			seen, targets := proxy.observed()
			if len(seen) != 1 {
				t.Fatalf("the proxy saw %d handshake(s), want 1", len(seen))
			}
			if seen[0].certs != 0 {
				t.Errorf("the proxy saw %d client certificate(s), want none", seen[0].certs)
			}
			if seen[0].serverName != proxyName {
				t.Errorf("the proxy's hello named %q, want the proxy's host %q", seen[0].serverName, proxyName)
			}
			if len(seen[0].protos) != 0 {
				t.Errorf("the proxy's hello offered ALPN %v, want none", seen[0].protos)
			}
			if !slices.Equal(targets, []string{"CONNECT " + forgeAddr}) {
				t.Errorf("the proxy was asked %v, want one CONNECT to %s", targets, forgeAddr)
			}
		})
	}
}

// stalledPeer accepts each dial on a pipe and never answers the handshake,
// recording how long after its accept the client closed it.
type stalledPeer struct {
	mu     sync.Mutex
	closed []time.Duration
	dialed []string
}

func (s *stalledPeer) dial(_ context.Context, _, addr string) (net.Conn, error) {
	client, server := net.Pipe()
	accepted := time.Now()
	s.mu.Lock()
	s.dialed = append(s.dialed, addr)
	s.mu.Unlock()
	go func() {
		_, _ = io.Copy(io.Discard, server)
		_ = server.Close()
		s.mu.Lock()
		s.closed = append(s.closed, time.Since(accepted))
		s.mu.Unlock()
	}()
	return client, nil
}

func (s *stalledPeer) observed() (dialed []string, closed []time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.dialed), slices.Clone(s.closed)
}

// stalledConn opens a connection to the forge, through an https proxy when
// proxied, whose every dial reaches peer.
func stalledConn(t *testing.T, proxied bool, peer *stalledPeer, hook AttemptHook, extra ...option) *Conn {
	t.Helper()
	conn := Config{WebBaseURL: forgeURL}
	if proxied {
		conn.Proxy = proxyURL
	}
	opts := append([]option{withCredentialSource(stubCredential{}), withLogger(discardLogger()), withAttemptHook(hook)}, extra...)
	c, err := Open(&conn, settingsFor(opts...), testOptions())
	if err != nil {
		t.Fatalf("Setup: Open: %v", err)
	}
	t.Cleanup(c.Close)
	c.wire.DialContext = peer.dial
	return c
}

// stallAddr is the one address a stalled case dials.
func stallAddr(proxied bool) string {
	if proxied {
		return proxyAddr
	}
	return forgeAddr
}

// TestAStalledHandshakeIsUnreachableProxiedAsDirect holds FA §4.10's stalled
// handshake: under Retries 1 and a 30-second budget the phase timer ends each
// attempt, so a read takes two TLS attempts and a write one, each closed at
// the 10-second handshake bound, nothing sent, answered unreachable and
// retryable, never a context sentinel; an https proxy answers as an origin.
func TestAStalledHandshakeIsUnreachableProxiedAsDirect(t *testing.T) {
	for _, proxied := range []bool{true, false} {
		for _, write := range []bool{false, true} {
			name := map[bool]string{true: "proxied", false: "direct"}[proxied] + map[bool]string{false: "_read", true: "_write"}[write]
			t.Run(name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					var befores atomic.Int32
					var mu sync.Mutex
					var ends []Answered
					hook := AttemptHook{
						Before: func(context.Context, Attempt) error { befores.Add(1); return nil },
						After: func(_ context.Context, _ Attempt, ans Answered) {
							mu.Lock()
							ends = append(ends, ans)
							mu.Unlock()
						},
					}
					peer := &stalledPeer{}
					c := stalledConn(t, proxied, peer, hook, withRetries(1), withOperationTimeout(30*time.Second))
					req := &Request{Op: "ReadRepo", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/repos/o/r"}
					attempts := 2
					if write {
						req = &Request{Op: "UpdateRepo", Method: http.MethodPatch, Exchange: ExchangeWrite, Replay: ReplayNone, Path: "/repos/o/r", Body: map[string]string{"description": "x"}}
						attempts = 1
					}
					_, err := c.Do(Call(t.Context(), req.Op), req)
					if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
						t.Fatalf("a stalled handshake = %v, want the phase's failure, not a context sentinel", err)
					}
					var fe *Failure
					if !asError(err, &fe) || fe.Code != codes.Unreachable || fe.Kind != codes.KindTransient || fe.Status != 0 || !fe.Retryable {
						t.Fatalf("a stalled handshake = %v, want %q, kind transient, status 0, retryable", err, codes.Unreachable)
					}
					synctest.Wait()
					dialed, closed := peer.observed()
					if len(dialed) != attempts {
						t.Errorf("the client dialed %d time(s), want %d", len(dialed), attempts)
					}
					for _, addr := range dialed {
						if addr != stallAddr(proxied) {
							t.Errorf("the client dialed %s, want only %s", addr, stallAddr(proxied))
						}
					}
					if len(closed) != attempts {
						t.Errorf("%d connection(s) closed, want %d", len(closed), attempts)
					}
					for _, after := range closed {
						if after != handshakeTimeout {
							t.Errorf("a stalled connection closed %v after its accept, want the %v handshake bound", after, handshakeTimeout)
						}
					}
					if got := befores.Load(); got != int32(attempts) {
						t.Errorf("Before ran %d time(s), want %d", got, attempts)
					}
					mu.Lock()
					defer mu.Unlock()
					if len(ends) != attempts {
						t.Fatalf("After ran %d time(s), want %d", len(ends), attempts)
					}
					for _, ans := range ends {
						if ans.Dispatch != DispatchUnsent || ans.Status != 0 {
							t.Errorf("After was told dispatch %d, status %d, want unsent and 0", ans.Dispatch, ans.Status)
						}
					}
				})
			})
		}
	}
}

// TestAnAbandonedHandshakeEndsAtItsPhaseBound tells the detached dial from one
// bound to the request: a 2-second caller deadline and a 3-second operation
// budget return at their own deadline, and the dial they abandon is closed at
// the 10-second handshake bound, never earlier or later, proxied as direct.
func TestAnAbandonedHandshakeEndsAtItsPhaseBound(t *testing.T) {
	for _, proxied := range []bool{true, false} {
		for _, test := range []struct {
			name           string
			caller, budget time.Duration
			wantReturnedAt time.Duration
		}{
			{name: "a_caller_deadline", caller: 2 * time.Second, budget: 30 * time.Second, wantReturnedAt: 2 * time.Second},
			{name: "an_operation_budget", budget: 3 * time.Second, wantReturnedAt: 3 * time.Second},
		} {
			t.Run(map[bool]string{true: "proxied_", false: "direct_"}[proxied]+test.name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					peer := &stalledPeer{}
					c := stalledConn(t, proxied, peer, AttemptHook{}, withRetries(1), withOperationTimeout(test.budget))
					ctx := t.Context()
					if test.caller > 0 {
						var cancel context.CancelFunc
						ctx, cancel = context.WithTimeout(ctx, test.caller)
						defer cancel()
					}
					started := time.Now()
					_, err := c.Do(Call(ctx, "ReadRepo"), &Request{Op: "ReadRepo", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/repos/o/r"})
					if !errors.Is(err, context.DeadlineExceeded) {
						t.Errorf("a read past its deadline = %v, want context.DeadlineExceeded", err)
					}
					if got := time.Since(started); got != test.wantReturnedAt {
						t.Errorf("the read returned after %v, want %v", got, test.wantReturnedAt)
					}
					time.Sleep(handshakeTimeout + time.Second)
					synctest.Wait()
					dialed, closed := peer.observed()
					if len(dialed) != 1 || dialed[0] != stallAddr(proxied) {
						t.Errorf("the client dialed %v, want one dial to %s", dialed, stallAddr(proxied))
					}
					if !slices.Equal(closed, []time.Duration{handshakeTimeout}) {
						t.Errorf("the abandoned connection closed after %v, want once at the %v handshake bound", closed, handshakeTimeout)
					}
				})
			})
		}
	}
}

func TestAProxyHandshakeTimeoutIsATimeoutAndNoContextSentinel(t *testing.T) {
	var err error = proxyHandshakeTimeoutError{}
	var ne net.Error
	if !errors.As(err, &ne) || !ne.Timeout() || !(proxyHandshakeTimeoutError{}).Temporary() {
		t.Errorf("the proxy's handshake timeout = %v, want a net.Error whose Timeout and Temporary are true", err)
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		t.Errorf("the proxy's handshake timeout matches a context sentinel, want neither")
	}
	wrapped := &net.OpError{Op: "proxyconnect", Net: "tcp", Err: err}
	if got := httpclient.CauseOf(wrapped); got != httpclient.CauseTimeout {
		t.Errorf("httpclient.CauseOf(the wrapped timeout) = %v, want CauseTimeout", got)
	}
	if code, kind, _ := failureOf(wrapped); code != codes.Unreachable || kind != codes.KindTransient {
		t.Errorf("failureOf(the wrapped timeout) = %q, %v, want %q, transient", code, kind, codes.Unreachable)
	}
}

func TestOnlyAnHTTPSProxyGetsItsOwnTLSDialer(t *testing.T) {
	wire := &http.Transport{}
	origin := &tls.Config{MinVersion: tls.VersionTLS12}
	for _, proxy := range []string{"", "http://proxy.example.com:3128", "socks5://proxy.example.com:1080", "socks5h://proxy.example.com:1080"} {
		if proxyDialTLS(proxy, origin, wire) != nil {
			t.Errorf("proxyDialTLS(%q) set a TLS dialer, want Go's own handshake", proxy)
		}
	}
	dial := proxyDialTLS("https://proxy.example.com", origin, wire)
	if dial == nil {
		t.Fatal("proxyDialTLS for an https proxy = nil, want its dialer")
	}
	wire.DialContext = func(context.Context, string, string) (net.Conn, error) {
		t.Error("the TLS dialer dialed an address other than the proxy's")
		return nil, errors.New("unreachable")
	}
	if _, err := dial(t.Context(), "tcp", forgeAddr); !errors.Is(err, errNotTheProxy) {
		t.Errorf("the TLS dialer asked for the forge = %v, want errNotTheProxy", err)
	}
}

func TestAnHTTPSProxyNamedOutsideASCIIIsRefusedAtOpen(t *testing.T) {
	_, err := Open(&Config{WebBaseURL: forgeURL, Proxy: "https://pröxy.example.com"},
		settingsFor(withCredentialSource(stubCredential{}), withPrivateAddresses(true), withLogger(discardLogger())), testOptions())
	var fe *Failure
	if !asError(err, &fe) || fe.Code != codes.ConnectionInvalid {
		t.Errorf("Open with a non-ASCII https proxy host = %v, want %q", err, codes.ConnectionInvalid)
	}
}
