package transport

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/cplieger/forgeapi/v3/internal/codes"
)

// attemptLog records every Before and After, refusing an attempt where refuse
// answers an error.
type attemptLog struct {
	refuse  func(Attempt) error
	befores []Attempt
	afters  []Attempt
	answers []Answered
	mu      sync.Mutex
}

func (l *attemptLog) hook() AttemptHook {
	return AttemptHook{
		Before: func(_ context.Context, a Attempt) error {
			l.mu.Lock()
			defer l.mu.Unlock()
			l.befores = append(l.befores, a)
			if l.refuse != nil {
				return l.refuse(a)
			}
			return nil
		},
		After: func(_ context.Context, a Attempt, ans Answered) {
			l.mu.Lock()
			defer l.mu.Unlock()
			l.afters = append(l.afters, a)
			l.answers = append(l.answers, ans)
		},
	}
}

func (l *attemptLog) tries(of []Attempt) []int {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]int, 0, len(of))
	for _, a := range of {
		out = append(out, a.Try)
	}
	return out
}

func (l *attemptLog) statuses() []int {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]int, 0, len(l.answers))
	for _, ans := range l.answers {
		out = append(out, ans.Status)
	}
	return out
}

// paired reports whether every Before has one After carrying its Seq, in
// order, and no two attempts share a Seq.
func (l *attemptLog) paired() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.befores) != len(l.afters) {
		return false
	}
	seen := map[uint64]bool{}
	for i, b := range l.befores {
		if seen[b.Seq] || l.afters[i].Seq != b.Seq {
			return false
		}
		seen[b.Seq] = true
	}
	return true
}

// checkPrevious holds a refused retry or replay to the previous attempt's
// answer of status, with the hook's error in Error.Refusal.
func checkPrevious(t *testing.T, err error, status int, refusal error) {
	t.Helper()
	var fe *Failure
	if !asError(err, &fe) || fe.Status != status || fe.Code == codes.AttemptRefused {
		t.Fatalf("the call refused on a later attempt = %v, want the previous attempt's %d", err, status)
	}
	if fe.Refusal != refusal || !errors.Is(err, refusal) {
		t.Errorf("Error.Refusal = %v, want the hook's own error %v, reachable through errors.Is", fe.Refusal, refusal)
	}
}

// outstanding is the estimates the client's account still holds reserved.
func outstanding(c *Conn) int {
	a := c.gov.lock()
	defer a.mu.Unlock()
	n := 0
	for _, p := range a.pools {
		n += p.outstanding
	}
	return n
}

func TestEveryAttemptIsAdmittedHookedAndCompletedOnce(t *testing.T) {
	read := Request{Op: "ReadPR", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/pulls/1"}
	merge := Request{Op: "MergePR", Method: http.MethodPut, Exchange: ExchangeWrite, Replay: ReplayNone, Path: "/pulls/1/merge"}
	comment := Request{Op: "CreateComment", Method: http.MethodPost, Exchange: ExchangeWrite, Replay: ReplayOnce, Path: "/issues/1/comments"}
	for _, test := range []struct {
		name     string
		statuses []int
		req      Request
		want     []int
		retries  int
		discards int
		answer   int
	}{
		{name: "a_read_retried_twice", req: read, retries: 2, statuses: []int{503, 503, 200}, want: []int{503, 503, 200}, answer: 200},
		{name: "a_read_replayed_after_each_401", req: read, statuses: []int{401, 401, 200}, want: []int{401, 401, 200}, discards: 2, answer: 200},
		{name: "a_write_whose_row_permits_one_resend", req: comment, statuses: []int{401}, want: []int{401, 401}, discards: 2, answer: 401},
		{name: "a_merge_row_answered_401_is_sent_once", req: merge, statuses: []int{401}, want: []int{401}, discards: 1, answer: 401},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				log := &attemptLog{}
				source := &discardingSource{retry: true}
				dc := openDiscardCase(t, source, newScriptedWire(test.statuses...), withRetries(test.retries), withAttemptHook(log.hook()))
				req := test.req
				_, err := dc.conn.Do(Call(t.Context(), req.Op), &req)
				var fe *Failure
				switch {
				case test.answer == http.StatusOK && err != nil:
					t.Fatalf("the call = %v, want the last attempt's 200", err)
				case test.answer != http.StatusOK && (!asError(err, &fe) || fe.Status != test.answer):
					t.Fatalf("the call = %v, want the last attempt's %d", err, test.answer)
				}
				want := make([]int, len(test.want))
				for i := range want {
					want[i] = i + 1
				}
				if got := log.tries(log.befores); !slices.Equal(got, want) {
					t.Errorf("Before was told tries %v, want %v: one Before per attempt, numbered in order", got, want)
				}
				if got := log.tries(log.afters); !slices.Equal(got, want) {
					t.Errorf("After was told tries %v, want %v: one After per admitted attempt", got, want)
				}
				if !log.paired() {
					t.Error("Before and After do not pair by Seq, want each After carrying its own attempt's Seq and no Seq shared")
				}
				if got := log.statuses(); !slices.Equal(got, test.want) {
					t.Errorf("After was told statuses %v, want %v", got, test.want)
				}
				if auth, _ := dc.wire.sent(); len(auth) != len(test.want) {
					t.Errorf("the wire saw %d send(s), want %d", len(auth), len(test.want))
				}
				if got := len(source.discarded()); got != test.discards {
					t.Errorf("Discard was told %d time(s), want %d", got, test.discards)
				}
				if got := outstanding(dc.conn); got != 0 {
					t.Errorf("reservations outstanding after the call = %d, want 0: each admission settled at its After", got)
				}
			})
		})
	}
}

// TestARefusedRetryOrReplayAnswersThePreviousAttempt holds FA §4.6's
// previous-error rule: a refused retry or 401 replay answers the exchange's
// previous attempt with the hook's error in Refusal, so a write that was sent
// never reads as unsent; a refused redirect hop answers CodeAttemptRefused.
func TestARefusedRetryOrReplayAnswersThePreviousAttempt(t *testing.T) {
	refusal := &heldRefusal{pool: "core"}
	refuseLater := func(a Attempt) error {
		if a.Try > 1 {
			return refusal
		}
		return nil
	}
	read := Request{Op: "ReadPR", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/pulls/1"}
	comment := Request{Op: "CreateComment", Method: http.MethodPost, Exchange: ExchangeWrite, Replay: ReplayOnce, Path: "/issues/1/comments"}

	t.Run("a_read_refused_on_its_retry_after_a_503", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var sent int
			wire := roundTripFunc(func(r *http.Request) (*http.Response, error) {
				sent++
				resp := jsonAnswer(r, http.StatusServiceUnavailable, `{"message":"busy"}`)
				setRemaining(resp.Header, "4000")
				return resp, nil
			})
			log := &attemptLog{refuse: refuseLater}
			c := openTestConn(t, Config{WebBaseURL: "http://forge.example"}, withWireTransport(wire), withRetries(2), withAttemptHook(log.hook()))
			req := read
			_, err := c.Do(Call(t.Context(), req.Op), &req)
			checkPrevious(t, err, http.StatusServiceUnavailable, refusal)
			var fe *Failure
			if asError(err, &fe) && (fe.Remaining != 4000 || !fe.Retryable) {
				t.Errorf("the 503's failure = remaining %d retryable %t, want 4000 and true: the previous attempt's figures", fe.Remaining, fe.Retryable)
			}
			if sent != 1 || len(log.afters) != 1 {
				t.Errorf("the wire saw %d send(s) and After ran %d time(s), want 1 and 1", sent, len(log.afters))
			}
		})
	})
	t.Run("a_read_refused_on_its_retry_after_a_lost_answer", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			lost := errors.New("connection reset by peer")
			wire := roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, lost })
			c := openTestConn(t, Config{WebBaseURL: "http://forge.example"}, withWireTransport(wire), withRetries(2),
				withAttemptHook((&attemptLog{refuse: refuseLater}).hook()))
			req := read
			_, err := c.Do(Call(t.Context(), req.Op), &req)
			var fe *Failure
			if !asError(err, &fe) || fe.Code != codes.Unreachable || fe.Kind != codes.KindTransient || fe.Status != 0 {
				t.Fatalf("a retry refused after a lost answer = %v, want the lost attempt's %q", err, codes.Unreachable)
			}
			if fe.Refusal != refusal || !errors.Is(err, refusal) {
				t.Errorf("Error.Refusal = %v, want the hook's own error", fe.Refusal)
			}
		})
	})
	for _, test := range []struct {
		name string
		req  Request
	}{
		{name: "a_read_refused_on_its_401_replay", req: read},
		{name: "a_write_refused_on_its_401_resend", req: comment},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				log := &attemptLog{refuse: refuseLater}
				source := &discardingSource{retry: true}
				dc := openDiscardCase(t, source, newScriptedWire(http.StatusUnauthorized, http.StatusOK), withAttemptHook(log.hook()))
				req := test.req
				_, err := dc.conn.Do(Call(t.Context(), req.Op), &req)
				checkPrevious(t, err, http.StatusUnauthorized, refusal)
				if auth, _ := dc.wire.sent(); len(auth) != 1 || len(log.befores) != 2 || len(log.afters) != 1 {
					t.Errorf("sends %d, Before %d, After %d, want 1, 2 and 1: the refused resend sends nothing", len(auth), len(log.befores), len(log.afters))
				}
				if got := outstanding(dc.conn); got != 0 {
					t.Errorf("reservations outstanding after the refused resend = %d, want 0", got)
				}
			})
		})
	}
	t.Run("a_refused_redirect_hop", func(t *testing.T) {
		var sent int
		wire := roundTripFunc(func(r *http.Request) (*http.Response, error) {
			sent++
			if r.URL.Path == "/api/v1/pulls/1" {
				resp := jsonAnswer(r, http.StatusFound, `{}`)
				resp.Header.Set("Location", "/api/v1/pulls/2")
				return resp, nil
			}
			return jsonAnswer(r, http.StatusOK, `{}`), nil
		})
		var offered int
		refuseTheHop := func(Attempt) error {
			if offered++; offered > 1 {
				return refusal
			}
			return nil
		}
		c := openTestConn(t, Config{WebBaseURL: "http://forge.example"}, withWireTransport(wire),
			withAttemptHook((&attemptLog{refuse: refuseTheHop}).hook()))
		req := read
		_, err := c.Do(Call(t.Context(), req.Op), &req)
		checkRefused(t, err, req.Op, refusal)
		if sent != 1 {
			t.Errorf("the wire saw %d send(s), want 1: the refused hop is not sent", sent)
		}
	})
}
