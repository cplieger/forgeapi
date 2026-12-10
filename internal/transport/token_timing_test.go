package transport

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/cplieger/forgeapi/v3/internal/codes"
)

// timedSource counts its Token calls and answers token, or fail, or a
// reconnect refusal once revoked.
type timedSource struct {
	fail    error
	token   string
	state   credState
	calls   atomic.Int32
	revoked atomic.Bool
}

func (s *timedSource) Token(context.Context) (string, error) {
	s.calls.Add(1)
	if s.fail != nil {
		return "", s.fail
	}
	if s.revoked.Load() {
		return "", &SourceRefusal{Failure: Failure{Code: codes.ReconnectRequired, Kind: codes.KindUnauthorized, Message: own("revoked")}}
	}
	return s.token, nil
}
func (*timedSource) Kind() credKind     { return credKindStatic }
func (s *timedSource) State() credState { return s.state }

// receipts answers status to each request, counting them and keeping each
// one's Authorization.
type receipts struct {
	srv    *httptest.Server
	auth   []string
	status []int
	mu     sync.Mutex
}

func newReceipts(t *testing.T, status ...int) *receipts {
	t.Helper()
	r := &receipts{status: status}
	r.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.mu.Lock()
		n := len(r.auth)
		r.auth = append(r.auth, req.Header.Get("Authorization"))
		r.mu.Unlock()
		if n < len(r.status) {
			w.WriteHeader(r.status[n])
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(r.srv.Close)
	return r
}

func (r *receipts) seen() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.auth...)
}

// checkUnsent holds one admitted attempt completed unsent: one Before, one
// After carrying DispatchUnsent and ResultUnsent, its reservation released.
func checkUnsent(t *testing.T, c *Conn, log *attemptLog) {
	t.Helper()
	log.mu.Lock()
	befores, answers := len(log.befores), append([]Answered(nil), log.answers...)
	log.mu.Unlock()
	if befores != 1 || len(answers) != 1 || answers[0].Dispatch != DispatchUnsent || answers[0].Result != ResultUnsent {
		t.Errorf("%d Before, After saw %+v, want one attempt completed DispatchUnsent, ResultUnsent", befores, answers)
	}
	if n := outstanding(c); n != 0 {
		t.Errorf("reservations outstanding = %d, want the unsent attempt's released", n)
	}
}

func TestEachAttemptAsksItsTokenAfterItsBefore(t *testing.T) {
	srv := newReceipts(t, http.StatusServiceUnavailable)
	src := &timedSource{token: "fresh", state: credValid}
	var at []int32
	hook := AttemptHook{Before: func(context.Context, Attempt) error { at = append(at, src.calls.Load()); return nil }}
	c := openTestConn(t, Config{WebBaseURL: srv.srv.URL}, withCredentialSource(src), withRetries(1), withAttemptHook(hook))
	if _, err := c.Do(Call(t.Context(), "ReadRepo"), &Request{Op: "ReadRepo", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/repos/a/b"}); err != nil {
		t.Fatal(err)
	}
	if len(at) != 2 || at[0] != 0 || at[1] != 1 || src.calls.Load() != 2 {
		t.Errorf("Token calls seen at each Before = %v, %d in all, want [0 1] and 2: each attempt asks after its own Before", at, src.calls.Load())
	}
	if got := srv.seen(); len(got) != 2 || got[0] != "Bearer fresh" || got[1] != "Bearer fresh" {
		t.Errorf("the instance saw Authorization %q, want the bearer on both attempts", got)
	}
}

func TestAZeroTokenIsRefusedWithNothingSent(t *testing.T) {
	for name, req := range map[string]*Request{
		"read":  {Op: "ReadRepo", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/repos/a/b"},
		"write": writeRequest(),
	} {
		t.Run(name, func(t *testing.T) {
			srv := newReceipts(t)
			src := &timedSource{state: credValid}
			log := &attemptLog{}
			c := openTestConn(t, Config{WebBaseURL: srv.srv.URL}, withCredentialSource(src), withMutations(true), withRetries(2), withAttemptHook(log.hook()))
			_, err := c.Do(Call(t.Context(), req.Op), req)
			var fe *Failure
			if !asError(err, &fe) || fe.Code != codes.ReconnectRequired || fe.Retryable || fe.Message.String() != "the credential source answered no token" {
				t.Errorf("Do = %v, want %q, not retryable, naming no token", err, codes.ReconnectRequired)
			}
			if got := srv.seen(); len(got) != 0 || src.calls.Load() != 1 {
				t.Errorf("the instance saw %d requests after %d Token calls, want none after one: an authenticated call never goes out anonymous", len(got), src.calls.Load())
			}
			checkUnsent(t, c, log)
		})
	}
}

func TestASourceRevokedWhileAWritesBeforeIsPausedSendsNoWrite(t *testing.T) {
	srv := newReceipts(t)
	src := &timedSource{token: "fresh", state: credValid}
	entered, release := make(chan struct{}), make(chan struct{})
	log := &attemptLog{refuse: func(Attempt) error { close(entered); <-release; return nil }}
	c := openTestConn(t, Config{WebBaseURL: srv.srv.URL}, withCredentialSource(src), withMutations(true), withAttemptHook(log.hook()))
	go func() {
		<-entered
		src.revoked.Store(true)
		close(release)
	}()
	_, err := c.Do(Preflights(Call(t.Context(), "Write"), 1), writeRequest())
	var fe *Failure
	if !asError(err, &fe) || fe.Code != codes.ReconnectRequired {
		t.Errorf("the write = %v, want the source's %q", err, codes.ReconnectRequired)
	}
	if got := srv.seen(); len(got) != 0 {
		t.Errorf("the instance received %d writes, want none", len(got))
	}
	checkUnsent(t, c, log)
}

func TestAWriteAfterAPreflightIsSentOnlyWhileItsSourceIsReady(t *testing.T) {
	for _, test := range []struct {
		name  string
		state credState
		sent  bool
	}{
		{name: "unknown", state: credUnknown, sent: true},
		{name: "valid", state: credValid, sent: true},
		{name: "refresh_due", state: credRefreshDue, sent: true},
		{name: "refreshing", state: credRefreshing},
		{name: "reconnect_required", state: credReconnectRequired},
	} {
		t.Run(test.name, func(t *testing.T) {
			srv := newReceipts(t)
			src := &timedSource{token: "fresh", state: test.state}
			log := &attemptLog{}
			c := openTestConn(t, Config{WebBaseURL: srv.srv.URL}, withCredentialSource(src), withMutations(true), withAttemptHook(log.hook()))
			_, err := c.Do(Preflights(Call(t.Context(), "Write"), 1), writeRequest())
			if test.sent {
				if got := srv.seen(); err != nil || len(got) != 1 || got[0] != "Bearer fresh" || src.calls.Load() != 1 {
					t.Errorf("the write = %v, sent %q after %d Token calls, want it sent once with the bearer", err, got, src.calls.Load())
				}
				return
			}
			var fe *Failure
			if !asError(err, &fe) || fe.Code != codes.SourceFailed || !fe.Retryable {
				t.Errorf("the write = %v, want a retryable %q", err, codes.SourceFailed)
			}
			if got := srv.seen(); len(got) != 0 || src.calls.Load() != 0 {
				t.Errorf("the instance received %d writes after %d Token calls, want none after none", len(got), src.calls.Load())
			}
			checkUnsent(t, c, log)
		})
	}
}

// A write no preflight authorised, and a read, take their token as any read
// does: the source's state is not read for them.
func TestOnlyAPreflightedWriteReadsItsSourcesState(t *testing.T) {
	for name, req := range map[string]*Request{
		"read":  {Op: "ReadRepo", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/repos/a/b"},
		"write": writeRequest(),
	} {
		t.Run(name, func(t *testing.T) {
			srv := newReceipts(t)
			src := &timedSource{token: "fresh", state: credRefreshing}
			c := openTestConn(t, Config{WebBaseURL: srv.srv.URL}, withCredentialSource(src), withMutations(true))
			if _, err := c.Do(Call(t.Context(), req.Op), req); err != nil || len(srv.seen()) != 1 || src.calls.Load() != 1 {
				t.Errorf("Do = %v after %d sends and %d Token calls, want one of each", err, len(srv.seen()), src.calls.Load())
			}
		})
	}
}

// A source's failure is its answer for the attempt, which another attempt
// would only ask again, whatever the failure says of retrying.
func TestASourceFailureIsNeverRetried(t *testing.T) {
	srv := newReceipts(t)
	src := &timedSource{fail: errors.New("store unavailable")}
	log := &attemptLog{}
	c := openTestConn(t, Config{WebBaseURL: srv.srv.URL}, withCredentialSource(src), withRetries(2), withAttemptHook(log.hook()))
	_, err := c.Do(Call(t.Context(), "ReadRepo"), &Request{Op: "ReadRepo", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/repos/a/b"})
	if !asSourceFailed(err) {
		t.Errorf("Do = %v, want the source's retryable %q", err, codes.SourceFailed)
	}
	if got := srv.seen(); len(got) != 0 || src.calls.Load() != 1 {
		t.Errorf("the instance saw %d requests after %d Token calls, want none after one", len(got), src.calls.Load())
	}
	checkUnsent(t, c, log)
}

func asSourceFailed(err error) bool {
	var fe *Failure
	return asError(err, &fe) && fe.Code == codes.SourceFailed && fe.Retryable
}
