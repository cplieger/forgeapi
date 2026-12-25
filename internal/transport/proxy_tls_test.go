package transport

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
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
	"github.com/cplieger/go/core/masked"
)

// TestTheForgesClientCertificateGoesOnlyToTheForge: through an https proxy
// asking for a client certificate, the proxy is verified against the
// connection's anchors and shown none, its hello names the proxy and offers no
// ALPN, and the forge is shown the connection's own.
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
			var proxy *testProxy
			if proxied {
				leaf := ca.leaf(t, proxyName)
				proxy = startProxy(t, proxySpec{scheme: schemeHTTPS, leaf: &leaf, forge: forge.Listener.Addr().String()})
				conn.Proxy = proxy.url()
			}
			c, err := Open(&conn, settingsFor(withCredentialSource(stubCredential{}), withRetries(0), withLogger(discardLogger())), resolvedBy(testDNS()))
			if err != nil {
				t.Fatalf("Setup: Open: %v", err)
			}
			t.Cleanup(c.Close)
			if !proxied {
				c.wire.open.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
					if addr != forgeAddr {
						return nil, errors.New("no route to " + addr)
					}
					return (&net.Dialer{}).DialContext(ctx, network, forge.Listener.Addr().String())
				}
			}
			if err := readRepo(t, c); err != nil {
				t.Fatalf("a read = %v, want nil", err)
			}
			if got := forgeCerts.Load(); got != 1 {
				t.Errorf("the forge saw %d client certificate(s), want 1", got)
			}
			if !proxied {
				return
			}
			asks := proxy.observed()
			if len(asks) != 1 {
				t.Fatalf("the proxy saw %d tunnel request(s), want 1", len(asks))
			}
			if asks[0].hello.certs != 0 {
				t.Errorf("the proxy saw %d client certificate(s), want none", asks[0].hello.certs)
			}
			if asks[0].hello.serverName != proxyName {
				t.Errorf("the proxy's hello named %q, want the proxy's host %q", asks[0].hello.serverName, proxyName)
			}
			if len(asks[0].hello.protos) != 0 {
				t.Errorf("the proxy's hello offered ALPN %v, want none", asks[0].hello.protos)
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

// stalledConn opens a connection to the forge whose every dial reaches peer.
func stalledConn(t *testing.T, peer *stalledPeer, hook AttemptHook, extra ...option) *Conn {
	t.Helper()
	conn := Config{WebBaseURL: forgeURL}
	opts := append([]option{withCredentialSource(stubCredential{}), withLogger(discardLogger()), withAttemptHook(hook)}, extra...)
	c, err := Open(&conn, settingsFor(opts...), testOptions())
	if err != nil {
		t.Fatalf("Setup: Open: %v", err)
	}
	t.Cleanup(c.Close)
	c.wire.open.DialContext = peer.dial
	return c
}

// TestAStalledHandshakeIsUnreachable: under Retries 1 and a 30-second budget
// the phase timer ends each attempt, so a read takes two TLS attempts and a
// write one, each closed at the 10-second handshake bound, nothing sent,
// answered unreachable and retryable, never a context sentinel.
func TestAStalledHandshakeIsUnreachable(t *testing.T) {
	for _, write := range []bool{false, true} {
		name := map[bool]string{false: "read", true: "write"}[write]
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
				c := stalledConn(t, peer, hook, withRetries(1), withOperationTimeout(30*time.Second))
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
				if !fe.TimedOut {
					t.Errorf("a stalled handshake = TimedOut false, want true: its own bound ended it")
				}
				synctest.Wait()
				dialed, closed := peer.observed()
				if len(dialed) != attempts {
					t.Errorf("the client dialed %d time(s), want %d", len(dialed), attempts)
				}
				for _, addr := range dialed {
					if addr != forgeAddr {
						t.Errorf("the client dialed %s, want only %s", addr, forgeAddr)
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

// TestAnAbandonedHandshakeEndsAtItsPhaseBound tells the detached dial from one
// bound to the request: a 2-second caller deadline and a 3-second operation
// budget return at their own deadline, and the dial they abandon is closed at
// the 10-second handshake bound, never earlier or later.
func TestAnAbandonedHandshakeEndsAtItsPhaseBound(t *testing.T) {
	for _, test := range []struct {
		name           string
		caller, budget time.Duration
		wantReturnedAt time.Duration
	}{
		{name: "a_caller_deadline", caller: 2 * time.Second, budget: 30 * time.Second, wantReturnedAt: 2 * time.Second},
		{name: "an_operation_budget", budget: 3 * time.Second, wantReturnedAt: 3 * time.Second},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				peer := &stalledPeer{}
				c := stalledConn(t, peer, AttemptHook{}, withRetries(1), withOperationTimeout(test.budget))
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
				if len(dialed) != 1 || dialed[0] != forgeAddr {
					t.Errorf("the client dialed %v, want one dial to %s", dialed, forgeAddr)
				}
				if !slices.Equal(closed, []time.Duration{handshakeTimeout}) {
					t.Errorf("the abandoned connection closed after %v, want once at the %v handshake bound", closed, handshakeTimeout)
				}
			})
		})
	}
}

// TestAStalledHandshakeInATunnelIsUnreachable holds the forge's handshake
// inside a proxy tunnel to the wire's TLSHandshakeTimeout, read at the dial:
// a forge that never answers its hello ends the attempt unreachable and
// retryable, never as a context sentinel.
func TestAStalledHandshakeInATunnelIsUnreachable(t *testing.T) {
	ca := newTestCA(t)
	silent, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Setup: listening: %v", err)
	}
	var held sync.WaitGroup
	held.Go(func() {
		for {
			conn, err := silent.Accept()
			if err != nil {
				return
			}
			held.Go(func() { _, _ = io.Copy(io.Discard, conn); _ = conn.Close() })
		}
	})
	t.Cleanup(func() { _ = silent.Close(); held.Wait() })
	p := startProxy(t, proxySpec{scheme: schemeHTTP, forge: silent.Addr().String()})
	c := proxiedConn(t, forgeURL, p, testDNS(), ca)
	c.wire.open.TLSHandshakeTimeout = 200 * time.Millisecond
	started := time.Now()
	err = readRepo(t, c)
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		t.Fatalf("a stalled handshake = %v, want the phase's failure, not a context sentinel", err)
	}
	var fe *Failure
	if !asError(err, &fe) || fe.Code != codes.Unreachable || fe.Kind != codes.KindTransient || !fe.Retryable {
		t.Errorf("a stalled handshake = %v, want %q, kind transient, retryable", err, codes.Unreachable)
	}
	if elapsed := time.Since(started); elapsed >= handshakeTimeout {
		t.Errorf("the read returned after %v, want the 200ms bound set on the wire, not the %v one it was built with", elapsed, handshakeTimeout)
	}
}

func TestAProxyNamedOutsideASCIIIsRefusedAtOpen(t *testing.T) {
	for _, scheme := range proxySchemes {
		_, err := Open(&Config{WebBaseURL: forgeURL, Proxy: scheme + "://pröxy.example.com"},
			settingsFor(withCredentialSource(stubCredential{}), withLogger(discardLogger())), testOptions())
		var fe *Failure
		if !asError(err, &fe) || fe.Code != codes.ConnectionInvalid {
			t.Errorf("Open with a non-ASCII %s proxy host = %v, want %q", scheme, err, codes.ConnectionInvalid)
		}
	}
}
