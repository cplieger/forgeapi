package forgeapi_test

import (
	"context"
	"crypto/tls"
	"encoding/pem"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
)

// countingAttempts is an attempt hook counting every attempt sent.
func countingAttempts() (forgeapi.Option, *atomic.Int32) {
	var n atomic.Int32
	return forgeapi.WithAttemptHook(forgeapi.AttemptHook{
		Before: func(context.Context, forgeapi.Attempt) error { n.Add(1); return nil },
	}), &n
}

// A failure before any of the request reached the instance says nothing about
// any family, and every family's read would meet it the same way: the walk ends
// after the first family's read and answers that failure's own code, so the
// caller is told the instance cannot be reached rather than asked to correct
// its family.
func TestOpenEndsTheWalkOnAFailureBeforeTheRequestReachedTheInstance(t *testing.T) {
	quiet := forgeapi.WithLogger(slog.New(slog.DiscardHandler))
	t.Run("a_dial_nothing_accepts", func(t *testing.T) {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("Setup: listening: %v", err)
		}
		addr := l.Addr().String()
		_ = l.Close()
		count, sent := countingAttempts()
		opts := []forgeapi.Option{forgeapi.WithRetries(0), forgeapi.WithPrivateAddresses(true), count, quiet}
		_, _, err = openFamily(t.Context(), withStatic(t, forgeapi.Connection{WebBaseURL: "https://" + addr}, opts...), opts...)
		assertWalkEnded(t, err, forgeapi.CodeUnreachable, forgeapi.KindTransient, true)
		if got := sent.Load(); got != 1 {
			t.Errorf("Open sent %d attempt(s) at an address nothing accepts, want 1: no later family's read", got)
		}
	})
	t.Run("a_tls_handshake_with_an_instance_answering_plain_http", func(t *testing.T) {
		srv := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		var conns atomic.Int32
		srv.Config.ConnState = func(_ net.Conn, s http.ConnState) {
			if s == http.StateNew {
				conns.Add(1)
			}
		}
		srv.Start()
		t.Cleanup(srv.Close)
		opts := []forgeapi.Option{forgeapi.WithRetries(2), forgeapi.WithPrivateAddresses(true), quiet}
		conn := withStatic(t, forgeapi.Connection{WebBaseURL: strings.Replace(srv.URL, "http://", "https://", 1)}, opts...)
		_, _, err := openFamily(t.Context(), conn, opts...)
		assertWalkEnded(t, err, forgeapi.CodeTLSRefused, forgeapi.KindUpstream, false)
		if got := conns.Load(); got != 1 {
			t.Errorf("Open opened %d connection(s) to an instance answering plain HTTP, want 1: no later family's read", got)
		}
	})
	t.Run("a_tls_handshake_an_instance_refuses_for_want_of_a_client_certificate", func(t *testing.T) {
		srv := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		srv.TLS = &tls.Config{ClientAuth: tls.RequireAnyClientCert, MinVersion: tls.VersionTLS13}
		srv.StartTLS()
		t.Cleanup(srv.Close)
		cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
		for range 20 {
			count, sent := countingAttempts()
			opts := []forgeapi.Option{forgeapi.WithRetries(0), forgeapi.WithPrivateAddresses(true), count, quiet}
			_, _, err := openFamily(t.Context(), withStatic(t, forgeapi.Connection{WebBaseURL: srv.URL, CABytes: cert}, opts...), opts...)
			assertWalkEnded(t, err, forgeapi.CodeTLSRefused, forgeapi.KindUpstream, false)
			if got := sent.Load(); got != 1 {
				t.Fatalf("Open sent %d attempt(s) to an instance refusing the handshake, want 1: no later family's read", got)
			}
		}
	})
	t.Run("a_proxy_that_could_not_reach_the_forge", func(t *testing.T) {
		proxy := startRefusingProxy(t, "502 Bad Gateway")
		opts := []forgeapi.Option{forgeapi.WithRetries(0), quiet}
		_, _, err := openFamily(t.Context(), withStatic(t, forgeapi.Connection{WebBaseURL: "https://93.184.216.34", Proxy: proxy.url}, opts...), opts...)
		assertWalkEnded(t, err, forgeapi.CodeUnreachable, forgeapi.KindTransient, true)
		if got := proxy.targets(); len(got) != 1 {
			t.Errorf("the proxy was asked for %v, want one tunnel: no later family's read", got)
		}
	})
}

func assertWalkEnded(t *testing.T, err error, code string, kind forgeapi.ErrorKind, retryable bool) {
	t.Helper()
	fe, ok := errors.AsType[*forgeapi.Error](err)
	if !ok || fe.Code != code || fe.Kind != kind || fe.Retryable != retryable {
		t.Fatalf("Open = %v, want code %q, %v, retryable %t", err, code, kind, retryable)
	}
}

// A connection the instance closed after the request went out is one path's
// failure, which a middlebox cutting one product's path can cause, so the walk
// still asks the next family and ends in family_undetected when none answers.
func TestOpenAsksTheNextFamilyWhereTheInstanceClosedTheConnectionAfterTheRequest(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.URL.EscapedPath())
		mu.Unlock()
		_, _ = io.Copy(io.Discard, r.Body)
		c, _, err := http.NewResponseController(w).Hijack()
		if err == nil {
			_ = c.Close()
		}
	}))
	t.Cleanup(srv.Close)
	opts := append(openOptions(srv), forgeapi.WithRetries(0))
	_, _, err := openFamily(t.Context(), withStatic(t, forgeapi.Connection{WebBaseURL: srv.URL}, opts...), opts...)
	fe, ok := errors.AsType[*forgeapi.Error](err)
	if !ok || fe.Code != forgeapi.CodeFamilyUndetected {
		t.Fatalf("Open on an instance closing every connection after the request = %v, want code %q", err, forgeapi.CodeFamilyUndetected)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, first := range []string{"/api/v4/metadata", "/api/v3/meta", "/api/v1/version"} {
		found := false
		for _, p := range seen {
			found = found || p == first
		}
		if !found {
			t.Errorf("Open sent %v, want every family's first read, %s among them", seen, first)
		}
	}
}

// An operation deadline that ends a detection read before any of its request
// was written is the caller's budget spent on a host that did not take the
// request, and the next family's read has the same host and a budget of the
// same size: Open makes
// one family's attempt and answers the deadline's sentinel, never spending the
// deadline once per family.
func TestOpenAnswersTheOperationDeadlineThatEndedADetectionReadBeforeItsRequest(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Setup: listening: %v", err)
	}
	t.Cleanup(func() { _ = l.Close() })
	count, sent := countingAttempts()
	const deadline = 300 * time.Millisecond
	opts := []forgeapi.Option{
		forgeapi.WithRetries(0), forgeapi.WithOperationTimeout(deadline),
		forgeapi.WithPrivateAddresses(true), count, forgeapi.WithLogger(slog.New(slog.DiscardHandler)),
	}
	conn := withStatic(t, forgeapi.Connection{WebBaseURL: "https://" + l.Addr().String()}, opts...)
	started := time.Now()
	_, _, err = openFamily(t.Context(), conn, opts...)
	elapsed := time.Since(started)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Open on a host that takes no TLS handshake = %v, want %v", err, context.DeadlineExceeded)
	}
	if got := sent.Load(); got != 1 {
		t.Errorf("Open sent %d attempt(s) to a host that takes no TLS handshake, want 1: no later family's read", got)
	}
	if elapsed >= 2*deadline {
		t.Errorf("Open took %v with an operation deadline of %v, want one deadline, not one per family", elapsed, deadline)
	}
}
