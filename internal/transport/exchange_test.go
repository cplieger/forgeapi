package transport

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/cplieger/forgeapi/v3/internal/callmark"
	"github.com/cplieger/forgeapi/v3/internal/codes"
)

func TestARequestDeclaringNoExchangeOrReplayIsRefusedBeforeSending(t *testing.T) {
	for _, test := range []struct {
		name     string
		exchange ExchangeKind
		replay   Replay
	}{
		{name: "no_kind", replay: ReplayRead},
		{name: "no_policy", exchange: ExchangeRead},
		{name: "a_kind_past_the_set", exchange: ExchangeMint + 1, replay: ReplayNone},
		{name: "a_policy_past_the_set", exchange: ExchangeRead, replay: ReplayOnce + 1},
		{name: "a_mint_resent", exchange: ExchangeMint, replay: ReplayOnce},
		{name: "a_write_resent_as_a_read", exchange: ExchangeWrite, replay: ReplayRead},
	} {
		t.Run(test.name, func(t *testing.T) {
			var sent atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { sent.Add(1) }))
			t.Cleanup(srv.Close)
			var befores atomic.Int32
			c := openTestConn(t, Config{WebBaseURL: srv.URL}, withAttemptHook(AttemptHook{
				Before: func(context.Context, Attempt) error { befores.Add(1); return nil },
			}))
			_, err := c.Do(Call(t.Context(), "ReadPR"), &Request{Op: "ReadPR", Method: http.MethodGet, Path: "/pulls/1", Exchange: test.exchange, Replay: test.replay})
			var fe *Failure
			if !asError(err, &fe) || fe.Code != codes.RequestInvalid || fe.Kind != codes.KindUnknown || fe.Status != 0 || fe.Retryable {
				t.Fatalf("the undeclared request = %v, want %q, kind unknown, status 0, not retryable", err, codes.RequestInvalid)
			}
			if fe.DiagID == "" {
				t.Error("the refusal carries no diagnostic id")
			}
			if sent.Load() != 0 || befores.Load() != 0 {
				t.Errorf("the instance saw %d request(s) and Before ran %d time(s), want 0 and 0", sent.Load(), befores.Load())
			}
		})
	}
}

func TestA401IsResentAsItsRowsReplayAllows(t *testing.T) {
	for _, test := range []struct {
		name     string
		exchange ExchangeKind
		replay   Replay
		sends    int
	}{
		{name: "a_read_replayed_as_a_read", exchange: ExchangeRead, replay: ReplayRead, sends: 3},
		{name: "a_read_replayed_once", exchange: ExchangeRead, replay: ReplayOnce, sends: 2},
		{name: "a_write_replayed_once", exchange: ExchangeWrite, replay: ReplayOnce, sends: 2},
		{name: "a_write_never_replayed", exchange: ExchangeWrite, replay: ReplayNone, sends: 1},
		{name: "a_mint", exchange: ExchangeMint, replay: ReplayNone, sends: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				source := &discardingSource{retry: true}
				dc := openDiscardCase(t, source, newScriptedWire(http.StatusUnauthorized))
				_, err := dc.conn.Do(t.Context(), &Request{Op: "Whoami", Method: http.MethodGet, Path: "/user", Exchange: test.exchange, Replay: test.replay})
				var fe *Failure
				if !asError(err, &fe) || fe.Status != http.StatusUnauthorized {
					t.Fatalf("a request answered 401 throughout = %v, want the 401's failure", err)
				}
				if auth, _ := dc.wire.sent(); len(auth) != test.sends {
					t.Errorf("the wire saw %d send(s), want %d", len(auth), test.sends)
				}
				if got := len(source.discarded()); got != test.sends {
					t.Errorf("Discard was told %d time(s), want %d, once per 401", got, test.sends)
				}
			})
		})
	}
}

func preflight(ctx context.Context, c *Conn, n int) error {
	_, err := c.Do(Preflights(Call(ctx, "MergePR"), n), &Request{Op: "MergePR", Method: http.MethodGet, Exchange: ExchangePreflight, Replay: ReplayRead, Path: "/pulls"})
	return err
}

func TestAPreflightPassesTheReserveOnlyWithinItsCallsAllowance(t *testing.T) {
	c, sent := placedAtReserve(t)
	action := callmark.WithPersonAction(t.Context(), 1)
	ctx := Preflights(Call(action, "MergePR"), 1)
	req := Request{Op: "MergePR", Method: http.MethodGet, Exchange: ExchangePreflight, Replay: ReplayRead, Path: "/pulls"}
	first, second := req, req
	if _, err := c.Do(ctx, &first); err != nil {
		t.Fatalf("a preflight within its allowance at the reserve = %v, want it sent", err)
	}
	if _, err := c.Do(ctx, &second); !IsDeferred(err) {
		t.Errorf("a preflight past its allowance at the reserve = %v, want the deferral a read meets", err)
	}
	if err := readUnder(action, c, "ReadPR"); err != nil {
		t.Errorf("the action's read after its call's preflights = %v, want it sent: a preflight never spends PersonAction's reads", err)
	}
	if got := sent("/pulls"); got != 3 {
		t.Errorf("the instance saw %d request(s), want 3: the setup read, one preflight and the action's read", got)
	}
}

func TestAPreflightsRetrySpendsItsAllowance(t *testing.T) {
	for _, test := range []struct {
		name      string
		allowance int
		sends     int32
		held      bool
	}{
		{name: "an_allowance_of_one", allowance: 1, sends: 2, held: true},
		{name: "an_allowance_of_two", allowance: 2, sends: 3},
	} {
		t.Run(test.name, func(t *testing.T) {
			var sent atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				setRemaining(w.Header(), "10")
				w.Header().Set("Content-Type", "application/json")
				if sent.Add(1) == 2 {
					w.WriteHeader(http.StatusBadGateway)
				}
				_, _ = io.WriteString(w, `{}`)
			}))
			t.Cleanup(srv.Close)
			c := openTestConn(t, Config{WebBaseURL: srv.URL}, withRetries(1), withMutationReserve(50))
			if err := readUnder(t.Context(), c, "ReadPR"); err != nil {
				t.Fatalf("Setup: the read placing the pool at the reserve = %v", err)
			}
			err := preflight(callmark.WithPersonAction(t.Context(), 0), c, test.allowance)
			if test.held != IsDeferred(err) || (!test.held && err != nil) {
				t.Errorf("a preflight answered 502 then retried = %v, want deferred %t", err, test.held)
			}
			if got := sent.Load(); got != test.sends {
				t.Errorf("the instance saw %d request(s), want %d", got, test.sends)
			}
		})
	}
}

func TestAReadOnlyClientRefusesAPreflight(t *testing.T) {
	var sent atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { sent.Add(1) }))
	t.Cleanup(srv.Close)
	c := openTestConn(t, Config{WebBaseURL: srv.URL}, withMutations(false))
	err := preflight(t.Context(), c, 2)
	var fe *Failure
	if !asError(err, &fe) || fe.Code != codes.MutationsDisabled {
		t.Errorf("a preflight on a read-only client = %v, want %q", err, codes.MutationsDisabled)
	}
	if sent.Load() != 0 {
		t.Errorf("the instance saw %d request(s), want 0", sent.Load())
	}
}

// attemptEnds records each attempt's Dispatch and Result as After is told them.
type attemptEnds struct {
	seen []Answered
	mu   sync.Mutex
}

func (e *attemptEnds) hook() option {
	return withAttemptHook(AttemptHook{After: func(_ context.Context, _ Attempt, ans Answered) {
		e.mu.Lock()
		e.seen = append(e.seen, ans)
		e.mu.Unlock()
	}})
}

func (e *attemptEnds) all() []Answered {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.seen)
}

func (e *attemptEnds) only(t *testing.T) Answered {
	t.Helper()
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.seen) != 1 {
		t.Fatalf("After ran %d time(s), want 1", len(e.seen))
	}
	return e.seen[0]
}

func TestAfterIsToldWhetherTheRequestLeftAndHowTheAttemptReads(t *testing.T) {
	read := Request{Op: "ReadPR", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/pulls/1"}
	write := Request{Op: "MergePR", Method: http.MethodPut, Exchange: ExchangeWrite, Replay: ReplayNone, Path: "/pulls/1/merge"}
	mutation := Request{Op: "MergePR", Method: http.MethodPost, Exchange: ExchangeWrite, Replay: ReplayNone, Path: "/graphql", Document: true, Body: map[string]string{"query": "mutation{m}"}}
	for _, test := range []struct {
		name     string
		body     string
		req      Request
		status   int
		answers  []int
		dispatch Dispatch
		result   Result
	}{
		{name: "a_read_answered", req: read, status: http.StatusOK, dispatch: DispatchAnswered, result: ResultOK},
		{name: "a_read_refused", req: read, status: http.StatusNotFound, dispatch: DispatchAnswered, result: ResultError},
		{name: "a_read_answered_a_listed_status", req: read, status: http.StatusNotFound, answers: []int{http.StatusNotFound}, dispatch: DispatchAnswered, result: ResultOK},
		{name: "a_read_answered_5xx", req: read, status: http.StatusInternalServerError, dispatch: DispatchAnswered, result: ResultError},
		{name: "a_read_limited", req: read, status: http.StatusTooManyRequests, dispatch: DispatchAnswered, result: ResultLimited},
		{name: "a_read_whose_body_is_refused", req: read, status: http.StatusOK, body: `{"a":1,"a":2}`, dispatch: DispatchAnswered, result: ResultError},
		{name: "a_write_answered", req: write, status: http.StatusOK, dispatch: DispatchAnswered, result: ResultOK},
		{name: "a_write_refused", req: write, status: http.StatusUnprocessableEntity, dispatch: DispatchAnswered, result: ResultError},
		{name: "a_write_limited", req: write, status: http.StatusTooManyRequests, dispatch: DispatchAnswered, result: ResultLimited},
		{name: "a_write_answered_5xx", req: write, status: http.StatusBadGateway, dispatch: DispatchAnswered, result: ResultUnknown},
		{name: "a_write_answered_a_redirect", req: write, status: http.StatusMultipleChoices, dispatch: DispatchAnswered, result: ResultUnknown},
		{name: "a_write_whose_body_is_refused", req: write, status: http.StatusOK, body: `{"a":1,"a":2}`, dispatch: DispatchAnswered, result: ResultUnknown},
		{name: "a_mutation_answered_no_envelope", req: mutation, status: http.StatusOK, body: `<html>`, dispatch: DispatchAnswered, result: ResultUnknown},
		{name: "a_mutation_answered", req: mutation, status: http.StatusOK, body: `{"data":{"m":{"ok":true}}}`, dispatch: DispatchAnswered, result: ResultOK},
		{name: "a_mutation_refused_before_it_ran", req: mutation, status: http.StatusOK, body: `{"errors":[{"message":"Variable $id of type ID! was provided invalid value"}]}`, dispatch: DispatchAnswered, result: ResultError},
		{name: "a_mutation_erring_beside_its_data", req: mutation, status: http.StatusOK, body: `{"data":{"m":null},"errors":[{"type":"FORBIDDEN","message":"Resource not accessible"}]}`, dispatch: DispatchAnswered, result: ResultUnknown},
		{name: "a_mutation_erring_with_null_data", req: mutation, status: http.StatusOK, body: `{"data":null,"errors":[{"type":"FORBIDDEN","message":"Resource not accessible"}]}`, dispatch: DispatchAnswered, result: ResultUnknown},
	} {
		t.Run(test.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if test.status == http.StatusTooManyRequests {
					w.Header().Set("Retry-After", "1")
				}
				w.WriteHeader(test.status)
				body := test.body
				if body == "" {
					body = `{}`
				}
				_, _ = io.WriteString(w, body)
			}))
			t.Cleanup(srv.Close)
			e := &attemptEnds{}
			c := openTestConn(t, Config{WebBaseURL: srv.URL}, withRetries(0), e.hook())
			req := test.req
			req.Answers = test.answers
			_, _ = c.Do(Call(t.Context(), req.Op), &req)
			got := e.only(t)
			if got.Dispatch != test.dispatch || got.Result != test.result || got.Status != test.status {
				t.Errorf("After was told dispatch %d, result %d, status %d, want %d, %d, %d",
					got.Dispatch, got.Result, got.Status, test.dispatch, test.result, test.status)
			}
		})
	}
}

func TestAnAttemptThatNeverLeftIsUnsentAndOneLostAfterItsWriteIsPossible(t *testing.T) {
	t.Run("a_refused_dial", func(t *testing.T) {
		srv := httptest.NewServer(http.NotFoundHandler())
		addr := srv.URL
		srv.Close()
		e := &attemptEnds{}
		c := openTestConn(t, Config{WebBaseURL: addr}, withRetries(0), e.hook())
		if _, err := c.Do(Call(t.Context(), "ReadPR"), &Request{Op: "ReadPR", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/pulls/1"}); err == nil {
			t.Fatal("a read to a closed listener = nil error")
		}
		if got := e.only(t); got.Dispatch != DispatchUnsent || got.Result != ResultUnsent || got.Status != 0 {
			t.Errorf("After was told dispatch %d, result %d, status %d, want unsent, unsent, 0", got.Dispatch, got.Result, got.Status)
		}
	})
	for name, kind := range map[string]ExchangeKind{"a_read_reset_after_its_request": ExchangeRead, "a_write_reset_after_its_request": ExchangeWrite} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				conn, _, err := http.NewResponseController(w).Hijack()
				if err != nil {
					t.Errorf("Setup: hijack: %v", err)
					return
				}
				_ = conn.Close()
			}))
			t.Cleanup(srv.Close)
			e := &attemptEnds{}
			c := openTestConn(t, Config{WebBaseURL: srv.URL}, withRetries(0), e.hook())
			replay := ReplayRead
			if kind == ExchangeWrite {
				replay = ReplayNone
			}
			if _, err := c.Do(Call(t.Context(), "MergePR"), &Request{Op: "MergePR", Method: http.MethodPut, Exchange: kind, Replay: replay, Path: "/pulls/1/merge"}); err == nil {
				t.Fatal("a request whose connection was closed unanswered = nil error")
			}
			seen := e.all()
			if len(seen) == 0 || !slices.ContainsFunc(seen, func(a Answered) bool {
				return a.Dispatch == DispatchPossible && a.Result == ResultLost && a.Status == 0
			}) {
				t.Errorf("After was told %+v, want an attempt dispatch possible, result lost, status 0", seen)
			}
		})
	}
}
