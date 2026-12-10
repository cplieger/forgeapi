package transport

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/codes"
)

// lostAnswerServer reads each request whole and drops its connection without
// answering, counting the requests it read.
func lostAnswerServer(t *testing.T) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	seen := &atomic.Int64{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		seen.Add(1)
		conn, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			_ = conn.Close()
		}
	}))
	t.Cleanup(srv.Close)
	return srv, seen
}

func writeRequest() *Request {
	return &Request{Op: "Write", Method: http.MethodPost, Exchange: ExchangeWrite, Replay: ReplayOnce, Path: "/repos/a/b/comments", Body: map[string]string{"a": "b"}}
}

// checkOutcomeUnknown holds err to CodeOutcomeUnknown, transient and not
// retryable, carrying status.
func checkOutcomeUnknown(t *testing.T, err error, status int) *Failure {
	t.Helper()
	var fe *Failure
	if !asError(err, &fe) || fe.Code != codes.OutcomeUnknown {
		t.Fatalf("the write = %v, want %q: the forge may have acted", err, codes.OutcomeUnknown)
	}
	if fe.Kind != codes.KindTransient || fe.Retryable || fe.Status != status {
		t.Errorf("kind %v, retryable %v, status %d, want transient, not retryable, status %d", fe.Kind, fe.Retryable, fe.Status, status)
	}
	return fe
}

func TestAWriteWhoseAnswerNeverArrivedIsOutcomeUnknownSentOnce(t *testing.T) {
	srv, seen := lostAnswerServer(t)
	log := &attemptLog{}
	c := openTestConn(t, Config{WebBaseURL: srv.URL}, withMutations(true), withRetries(2), withAttemptHook(log.hook()))
	checkOutcomeUnknown(t, func() error { _, err := c.Do(Call(t.Context(), "Write"), writeRequest()); return err }(), 0)
	if got := seen.Load(); got != 1 {
		t.Errorf("the instance read %d writes under two retries, want 1: a write that may have acted is never resent", got)
	}
	if len(log.answers) != 1 || log.answers[0].Dispatch != DispatchPossible || log.answers[0].Result != ResultLost {
		t.Errorf("After saw %+v, want one DispatchPossible, ResultLost", log.answers)
	}

	srv, seen = lostAnswerServer(t)
	c = openTestConn(t, Config{WebBaseURL: srv.URL}, withRetries(1))
	_, err := c.Do(Call(t.Context(), "ReadRepo"), &Request{Op: "ReadRepo", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/repos/a/b"})
	var fe *Failure
	if !asError(err, &fe) || fe.Code != codes.Unreachable || !fe.Retryable || seen.Load() != 2 {
		t.Errorf("a read whose answer was lost = %v after %d requests, want a retried %q after 2", err, seen.Load(), codes.Unreachable)
	}
}

func TestAWriteWhoseCallEndsAfterItsSendIsOutcomeUnknown(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		<-release
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })
	c := openTestConn(t, Config{WebBaseURL: srv.URL}, withMutations(true))
	ctx, cancel := context.WithTimeout(Call(t.Context(), "Write"), 200*time.Millisecond)
	defer cancel()
	_, err := c.Do(ctx, writeRequest())
	fe := checkOutcomeUnknown(t, err, 0)
	if !errors.Is(err, context.DeadlineExceeded) || !errors.Is(fe.Refusal, context.DeadlineExceeded) {
		t.Errorf("Refusal = %v, want the context's own context.DeadlineExceeded, reachable through errors.Is", fe.Refusal)
	}
}

func TestAWriteWhoseCallEndsBeforeItsSendAnswersTheContext(t *testing.T) {
	srv, seen := scriptedServer(t, answerWith(http.StatusCreated, nil, `{}`))
	ctx, cancel := context.WithCancel(Call(t.Context(), "Write"))
	defer cancel()
	var results []Answered
	c := openTestConn(t, Config{WebBaseURL: srv.URL}, withMutations(true), withAttemptHook(AttemptHook{
		Before: func(context.Context, Attempt) error { cancel(); return nil },
		After:  func(_ context.Context, _ Attempt, ans Answered) { results = append(results, ans) },
	}))
	_, err := c.Do(ctx, writeRequest())
	var fe *Failure
	if !errors.Is(err, context.Canceled) || asError(err, &fe) {
		t.Fatalf("a write cancelled before its send = %v, want context.Canceled unchanged: nothing was written", err)
	}
	if seen.Load() != 0 || len(results) != 1 || results[0].Dispatch != DispatchUnsent {
		t.Errorf("the instance saw %d writes, After saw %+v, want none and one DispatchUnsent", seen.Load(), results)
	}
}

func TestAWriteAnswerThatCannotBeReadIsOutcomeUnknown(t *testing.T) {
	for _, test := range []struct {
		answer   func(http.ResponseWriter)
		name     string
		answers  []int
		status   int
		maxBytes int64
		into     bool
		unknown  bool
	}{
		{name: "a_201_over_its_cap", answer: answerWith(http.StatusCreated, nil, `{"id":"`+strings.Repeat("a", 64)+`"}`), maxBytes: 16, status: 201, unknown: true},
		{name: "a_201_that_does_not_decode", answer: answerWith(http.StatusCreated, nil, `{"id":`), into: true, status: 201, unknown: true},
		{name: "a_201_whose_object_repeats_a_member", answer: answerWith(http.StatusCreated, nil, `{"id":1,"id":2}`), into: true, status: 201, unknown: true},
		{name: "a_500_cut_short", answer: cutShortWith(http.StatusInternalServerError), status: 500, unknown: true},
		{name: "a_declared_404_cut_short", answer: cutShortWith(http.StatusNotFound), answers: []int{404}, status: 404, unknown: true},
		{name: "a_422_cut_short", answer: cutShortWith(http.StatusUnprocessableEntity), status: 422},
	} {
		t.Run(test.name, func(t *testing.T) {
			srv, seen := scriptedServer(t, test.answer, answerWith(http.StatusCreated, nil, `{}`))
			c := openTestConn(t, Config{WebBaseURL: srv.URL}, withMutations(true), withRetries(2))
			req := writeRequest()
			req.MaxBytes, req.Answers = test.maxBytes, test.answers
			if test.into {
				req.Into = &struct{ ID int }{}
			}
			_, err := c.Do(Call(t.Context(), "Write"), req)
			if test.unknown {
				checkOutcomeUnknown(t, err, test.status)
			} else if fe := (*Failure)(nil); !asError(err, &fe) || fe.Code == codes.OutcomeUnknown || fe.Status != test.status {
				t.Errorf("the write = %v, want the %d without %q: the forge refused it", err, test.status, codes.OutcomeUnknown)
			}
			if got := seen.Load(); got != 1 {
				t.Errorf("the instance saw %d writes, want 1", got)
			}
		})
	}
}

// cutShortWith promises 100 bytes of status's answer, writes ten and drops the
// connection.
func cutShortWith(status int) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Length", "100")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, `{"name":"a`)
		w.(http.Flusher).Flush()
		panic(http.ErrAbortHandler)
	}
}

func TestAWriteWhoseRowPermitsTheResendIsTwoAttempts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		log := &attemptLog{}
		source := &discardingSource{retry: true}
		dc := openDiscardCase(t, source, newScriptedWire(http.StatusUnauthorized, http.StatusCreated), withAttemptHook(log.hook()))
		req := &Request{Op: "Comment", Method: http.MethodPost, Exchange: ExchangeWrite, Replay: ReplayOnce, Path: "/comments", Body: map[string]string{}}
		if _, err := dc.conn.Do(Call(t.Context(), req.Op), req); err != nil {
			t.Fatalf("a write answered 401 then 201 = %v, want nil: the 401 changed nothing", err)
		}
		if got, want := log.tries(log.befores), []int{1, 2}; !slices.Equal(got, want) {
			t.Errorf("Before was told tries %v, want %v", got, want)
		}
		if got, want := log.tries(log.afters), []int{1, 2}; !slices.Equal(got, want) {
			t.Errorf("After was told tries %v, want %v", got, want)
		}
		if got, want := log.statuses(), []int{401, 201}; !slices.Equal(got, want) || !log.paired() {
			t.Errorf("After was told statuses %v, paired %v, want %v, paired", got, log.paired(), want)
		}
		if got := len(source.discarded()); got != 1 {
			t.Errorf("Discard was told %d time(s), want 1", got)
		}
	})
}
