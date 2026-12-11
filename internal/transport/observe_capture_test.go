package transport

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/observe"
)

// countingHandler counts the records it is handed.
type countingHandler struct{ n *atomic.Int64 }

func (h countingHandler) Enabled(context.Context, slog.Level) bool  { return true }
func (h countingHandler) Handle(context.Context, slog.Record) error { h.n.Add(1); return nil }
func (h countingHandler) WithAttrs([]slog.Attr) slog.Handler        { return h }
func (h countingHandler) WithGroup(string) slog.Handler             { return h }

// answerEach serves each request the answer its attempt number picks.
func answerEach(t *testing.T, answer func(w http.ResponseWriter, r *http.Request, attempt int64)) *httptest.Server {
	t.Helper()
	var attempts atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		answer(w, r, attempts.Add(1))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func writeJSON(t *testing.T, w http.ResponseWriter, status int, body string) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if _, err := io.WriteString(w, body); err != nil {
		t.Errorf("Setup: writing the answer: %v", err)
	}
}

// TestACounterUnderABatchRunsOnlyAtDeliver holds each counter and the request
// line the transport emits on a request's path to the batch the request's
// context carries: none has run when Do returns, each runs once at Deliver.
func TestACounterUnderABatchRunsOnlyAtDeliver(t *testing.T) {
	tests := []struct {
		name    string
		counter string
		run     func(t *testing.T, ctx context.Context, extra ...option)
	}{
		{"a retried read", "Retried:Whoami", func(t *testing.T, ctx context.Context, extra ...option) {
			srv := answerEach(t, func(w http.ResponseWriter, _ *http.Request, attempt int64) {
				if attempt == 1 {
					writeJSON(t, w, http.StatusBadGateway, `{"message":"gateway"}`)
					return
				}
				writeJSON(t, w, http.StatusOK, `{}`)
			})
			c := openTestConn(t, Config{WebBaseURL: srv.URL}, append(extra, withRetries(2))...)
			if _, err := c.Do(ctx, &Request{Op: "Whoami", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user"}); err != nil {
				t.Fatalf("Setup: a read retried after a 502 = %v, want nil", err)
			}
		}},
		{"a throttled read", "RateLimited", func(t *testing.T, ctx context.Context, extra ...option) {
			srv := answerEach(t, func(w http.ResponseWriter, _ *http.Request, _ int64) {
				w.Header().Set("Retry-After", "7")
				writeJSON(t, w, http.StatusTooManyRequests, `{"message":"slow down"}`)
			})
			c := openTestConn(t, Config{WebBaseURL: srv.URL}, extra...)
			if _, err := c.Do(ctx, &Request{Op: "Whoami", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user"}); err == nil {
				t.Fatal("Setup: a throttled read = nil, want the throttle")
			}
		}},
		{"a read held at the reserve", "Deferred", func(t *testing.T, ctx context.Context, extra ...option) {
			srv := answerEach(t, func(w http.ResponseWriter, _ *http.Request, _ int64) {
				setPool(w.Header(), "core", "1", "5000", time.Now().Add(time.Minute))
				writeJSON(t, w, http.StatusOK, `{}`)
			})
			c := openConnWith(t, Config{WebBaseURL: srv.URL}, pooledOptions(), append(extra, withMutationReserve(1))...)
			if err := readOp(t, c, "ListPRs", "/x"); err != nil {
				t.Fatalf("Setup: the first read = %v, want nil", err)
			}
			if _, err := c.Do(Call(ctx, "ListPRs"), &Request{Op: "ListPRs", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/x"}); !IsDeferred(err) {
				t.Fatalf("Setup: a read at the reserve = %v, want the deferral", err)
			}
		}},
		{"a redirect chain over the hop cap", "RedirectHopCapExceeded", func(t *testing.T, ctx context.Context, extra ...option) {
			srv := answerEach(t, func(w http.ResponseWriter, r *http.Request, _ int64) {
				http.Redirect(w, r, "/api/v1/user", http.StatusFound)
			})
			c := openTestConn(t, Config{WebBaseURL: srv.URL}, extra...)
			if _, err := c.Do(ctx, &Request{Op: "ReadRepo", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user"}); err == nil {
				t.Fatal("Setup: an endless redirect chain = nil, want the hop cap")
			}
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			spy := newCounterSpy()
			var lines atomic.Int64
			counted := withLogger(slog.New(countingHandler{n: &lines}))
			var b observe.Batch
			test.run(t, observe.With(t.Context(), &b), withCounters(spy.counters()), counted)
			before := lines.Load()
			if got := spy.times(test.counter); got != 0 {
				t.Errorf("%s ran %d time(s) before Deliver, want 0", test.counter, got)
			}
			b.Deliver()
			if got := spy.times(test.counter); got != 1 {
				t.Errorf("%s ran %d time(s) after Deliver, want 1", test.counter, got)
			}
			if lines.Load() == before {
				t.Errorf("the request's line was not captured: %d line(s) before Deliver and none at it", before)
			}
		})
	}
}

// TestACounterWithoutABatchRunsAtOnce holds a request whose context carries no
// batch to today's delivery: the counter has run when Do returns.
func TestACounterWithoutABatchRunsAtOnce(t *testing.T) {
	srv := answerEach(t, func(w http.ResponseWriter, _ *http.Request, _ int64) {
		writeJSON(t, w, http.StatusTooManyRequests, `{"message":"slow down"}`)
	})
	spy := newCounterSpy()
	c := openTestConn(t, Config{WebBaseURL: srv.URL}, withCounters(spy.counters()))
	if _, err := c.Do(t.Context(), &Request{Op: "Whoami", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user"}); err == nil {
		t.Fatal("Setup: a throttled read = nil, want the throttle")
	}
	if got := spy.times("RateLimited"); got != 1 {
		t.Errorf("RateLimited ran %d time(s) when Do returned, want 1", got)
	}
}

// TestADeliveredCounterMayCallTheConnection holds a counter the batch delivers
// to holding nothing of the connection's: it reads BudgetState and sends a
// second request on the same connection.
func TestADeliveredCounterMayCallTheConnection(t *testing.T) {
	srv := answerEach(t, func(w http.ResponseWriter, _ *http.Request, _ int64) {
		writeJSON(t, w, http.StatusTooManyRequests, `{"message":"slow down"}`)
	})
	var c *Conn
	var nested atomic.Int64
	counters := Counters{RateLimited: func(Product) {
		_ = c.BudgetState()
		if nested.Add(1) == 1 {
			_, _ = c.Do(t.Context(), &Request{Op: "Whoami", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user"})
		}
	}}
	c = openTestConn(t, Config{WebBaseURL: srv.URL}, withCounters(counters))
	var b observe.Batch
	if _, err := c.Do(observe.With(t.Context(), &b), &Request{Op: "Whoami", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user"}); err == nil {
		t.Fatal("Setup: a throttled read = nil, want the throttle")
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		b.Deliver()
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Deliver did not return within 5s: the delivered counter waited on the connection")
	}
	if got := nested.Load(); got != 2 {
		t.Errorf("RateLimited ran %d time(s), want 2: the delivered one and the nested request's own", got)
	}
}

// TestARefusedDialIsCountedIntoTheBatch holds the socket's address refusal to
// the batch the request's context carries, which net/http hands the dial.
func TestARefusedDialIsCountedIntoTheBatch(t *testing.T) {
	dns := testDNS()
	dns.names["forge.example.com"] = []netip.Addr{netip.MustParseAddr("10.0.0.5")}
	opts := testOptions()
	opts.Resolver = dns
	spy := newCounterSpy()
	c, err := Open(&Config{WebBaseURL: "https://forge.example.com"}, settingsFor(
		withCredentialSource(stubCredential{}), withCounters(spy.counters()), withLogger(discardLogger()),
	), opts)
	if err != nil {
		t.Fatalf("Setup: Open: %v", err)
	}
	t.Cleanup(c.Close)
	var b observe.Batch
	_, err = c.Do(observe.With(t.Context(), &b), &Request{Op: "ReadRepo", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user"})
	var fe *Failure
	if !asError(err, &fe) || fe.Code != codes.PrivateAddressRefused {
		t.Fatalf("a read of a forge resolving to 10.0.0.5 = %v, want %q", err, codes.PrivateAddressRefused)
	}
	if got := spy.times("AddressRefusal:dial"); got != 0 {
		t.Errorf("AddressRefusal ran %d time(s) before Deliver, want 0", got)
	}
	b.Deliver()
	if got := spy.times("AddressRefusal:dial"); got != 1 {
		t.Errorf("AddressRefusal ran %d time(s) after Deliver, want 1", got)
	}
}

// ssrfLines records the ssrf lines it is handed at or above min.
type ssrfLines struct {
	n   *atomic.Int64
	min slog.Level
}

func (h ssrfLines) Enabled(_ context.Context, l slog.Level) bool { return l >= h.min }
func (h ssrfLines) WithAttrs([]slog.Attr) slog.Handler           { return h }
func (h ssrfLines) WithGroup(string) slog.Handler                { return h }

func (h ssrfLines) Handle(_ context.Context, r slog.Record) error {
	if strings.HasPrefix(r.Message, "ssrf ") {
		h.n.Add(1)
	}
	return nil
}

// refusedDial reads forge.example.com, which resolves to 10.0.0.5, directly or
// through a proxy, with ctx and logger.
func refusedDial(t *testing.T, ctx context.Context, proxied bool, logger *slog.Logger) {
	t.Helper()
	dns := testDNS()
	dns.names["forge.example.com"] = []netip.Addr{netip.MustParseAddr("10.0.0.5")}
	opts := testOptions()
	opts.Resolver = dns
	conn := Config{WebBaseURL: forgeURL}
	if proxied {
		conn.Proxy = "http://" + proxyName + ":3128"
	}
	c, err := Open(&conn, settingsFor(withCredentialSource(stubCredential{}), withLogger(logger)), opts)
	if err != nil {
		t.Fatalf("Setup: Open: %v", err)
	}
	t.Cleanup(c.Close)
	_, err = c.Do(ctx, &Request{Op: "ReadRepo", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user"})
	var fe *Failure
	if !asError(err, &fe) || fe.Code != codes.PrivateAddressRefused {
		t.Fatalf("a read of a forge resolving to 10.0.0.5 = %v, want %q", err, codes.PrivateAddressRefused)
	}
}

// TestARefusedDialsLineIsCapturedIntoTheBatch holds the line ssrf writes for a
// refused dial, direct and through a proxy, to the batch the request's context
// carries.
func TestARefusedDialsLineIsCapturedIntoTheBatch(t *testing.T) {
	for name, proxied := range map[string]bool{"direct": false, "proxied": true} {
		t.Run(name, func(t *testing.T) {
			var lines atomic.Int64
			var b observe.Batch
			refusedDial(t, observe.With(t.Context(), &b), proxied, slog.New(ssrfLines{n: &lines}))
			if got := lines.Load(); got != 0 {
				t.Errorf("%d ssrf line(s) were written before Deliver, want 0", got)
			}
			b.Deliver()
			if lines.Load() == 0 {
				t.Error("no ssrf line was written at Deliver, want the refusal's")
			}
		})
	}
}

// TestADialLineWithoutABatchIsWrittenAtOnce holds a dial with no batch to its
// line written when Do returns, and the consumer's own Enabled to decide it.
func TestADialLineWithoutABatchIsWrittenAtOnce(t *testing.T) {
	var shown, hidden atomic.Int64
	refusedDial(t, t.Context(), false, slog.New(ssrfLines{n: &shown}))
	refusedDial(t, t.Context(), false, slog.New(ssrfLines{n: &hidden, min: slog.LevelError}))
	if shown.Load() == 0 {
		t.Error("no ssrf line was written when Do returned, want the refusal's")
	}
	if got := hidden.Load(); got != 0 {
		t.Errorf("a handler enabled at Error was handed %d ssrf line(s), want 0", got)
	}
}

// TestADerivedDialLoggerKeepsItsAttrsAndGroup holds With and WithGroup on the
// dial logger to the line the batch delivers.
func TestADerivedDialLoggerKeepsItsAttrsAndGroup(t *testing.T) {
	var out strings.Builder
	logger := dialLogger(slog.New(slog.NewTextHandler(&out, nil))).With("peer", "forge").WithGroup("dial")
	var b observe.Batch
	logger.Log(observe.With(t.Context(), &b), slog.LevelWarn, "ssrf dial blocked", "reason", "non_public_ip")
	if out.Len() != 0 {
		t.Fatalf("the line was written before Deliver: %q", out.String())
	}
	b.Deliver()
	if got := out.String(); !strings.Contains(got, "peer=forge") || !strings.Contains(got, "dial.reason=non_public_ip") {
		t.Errorf("the delivered line = %q, want peer=forge and dial.reason=non_public_ip", got)
	}
}
