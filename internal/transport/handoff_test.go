package transport

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"
)

// handoffRead is the read every handoff case sends.
func handoffRead(ctx context.Context, c *Conn) error {
	req := Request{Op: "ReadPR", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/pulls/1"}
	_, err := c.Do(Call(ctx, req.Op), &req)
	return err
}

// handoffConn is a connection whose instance answers every request 200,
// after reached is told of it and gate, when not nil, lets it go on.
func handoffConn(t *testing.T, hook AttemptHook, reached chan<- struct{}, gate <-chan struct{}) *Conn {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if reached != nil {
			reached <- struct{}{}
		}
		if gate != nil {
			<-gate
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)
	return openTestConn(t, Config{WebBaseURL: srv.URL}, withAttemptHook(hook))
}

// quiet fails t when another attempt reaches Before within a short wait.
func quiet(t *testing.T, entered <-chan Attempt, why string) {
	t.Helper()
	select {
	case a := <-entered:
		t.Fatalf("a Before ran (%+v) %s, want it waiting", a, why)
	case <-time.After(100 * time.Millisecond):
	}
}

// TestTheHandoffCarriesJoinedUntilOneBeforeHasReturned holds FA §4.5 "How
// a client learns its quota" (the external gate's bootstrap) and §4.6
// Attempt.Joined: once the pending quota is known, Befores run one at a
// time, and only after every Before on the pending quota returned, each
// carrying the pending quota in Joined until one has returned.
func TestTheHandoffCarriesJoinedUntilOneBeforeHasReturned(t *testing.T) {
	t.Run("two_concurrent_first_admissions_the_second_waits", func(t *testing.T) {
		entered, release := make(chan Attempt, 2), make(chan struct{})
		let := sync.OnceFunc(func() { close(release) })
		t.Cleanup(let)
		c := handoffConn(t, AttemptHook{Before: func(_ context.Context, a Attempt) error {
			entered <- a
			if a.Joined != (Quota{}) {
				<-release
			}
			return nil
		}}, nil, nil)
		pending := c.gov.quota()
		c.Bind(QuotaAccount, 42)
		errs := make(chan error, 2)
		for range 2 {
			go func() { errs <- handoffRead(t.Context(), c) }()
		}
		first := <-entered
		if first.Joined != pending || first.Quota.Kind != QuotaAccount || first.Quota.ID != 42 {
			t.Errorf("the first Before after the quota became known = quota %+v joined %+v, want account 42 joined from %+v", first.Quota, first.Joined, pending)
		}
		quiet(t, entered, "while the first Before carrying Joined had not returned")
		let()
		if second := <-entered; second.Joined != (Quota{}) || second.Quota != first.Quota {
			t.Errorf("the second Before = quota %+v joined %+v, want %+v and no Joined", second.Quota, second.Joined, first.Quota)
		}
		for range 2 {
			if err := <-errs; err != nil {
				t.Errorf("a read = %v, want answered", err)
			}
		}
	})
	t.Run("a_refused_first_before_completes_the_handoff", func(t *testing.T) {
		var joined []Quota
		refusal := errors.New("held at the gate")
		c := handoffConn(t, AttemptHook{Before: func(_ context.Context, a Attempt) error {
			joined = append(joined, a.Joined)
			if a.Joined != (Quota{}) {
				return refusal
			}
			return nil
		}}, nil, nil)
		pending := c.gov.quota()
		c.Bind(QuotaAccount, 42)
		if err := handoffRead(t.Context(), c); !errors.Is(err, refusal) {
			t.Fatalf("the first read = %v, want the gate's refusal", err)
		}
		for range 2 {
			if err := handoffRead(t.Context(), c); err != nil {
				t.Fatalf("a later read = %v, want answered", err)
			}
		}
		if len(joined) != 3 || joined[0] != pending || joined[1] != (Quota{}) || joined[2] != (Quota{}) {
			t.Errorf("Joined on each Before = %+v, want %+v once, then none", joined, pending)
		}
	})
	t.Run("a_before_paused_on_the_pending_quota_holds_the_handoff", func(t *testing.T) {
		entered, release := make(chan Attempt, 3), make(chan struct{})
		let := sync.OnceFunc(func() { close(release) })
		t.Cleanup(let)
		c := handoffConn(t, AttemptHook{Before: func(_ context.Context, a Attempt) error {
			entered <- a
			if a.Quota.Kind == QuotaPending {
				<-release
			}
			return nil
		}}, nil, nil)
		errs := make(chan error, 3)
		go func() { errs <- handoffRead(t.Context(), c) }()
		paused := <-entered
		c.Bind(QuotaAccount, 42)
		cut, cancel := context.WithCancel(t.Context())
		go func() { errs <- handoffRead(cut, c) }()
		quiet(t, entered, "on the known quota while a Before on the pending quota was paused")
		cancel()
		if err := <-errs; !errors.Is(err, context.Canceled) {
			t.Errorf("a read whose context ended while it waited = %v, want %v", err, context.Canceled)
		}
		go func() { errs <- handoffRead(t.Context(), c) }()
		quiet(t, entered, "on the known quota while a Before on the pending quota was paused")
		let()
		if err := <-errs; err != nil {
			t.Errorf("the paused read = %v, want answered", err)
		}
		if next := <-entered; next.Joined != paused.Quota || next.Quota.Kind != QuotaAccount {
			t.Errorf("the first Before after the paused one = quota %+v joined %+v, want the account joined from %+v: a wait cut short carried nothing", next.Quota, next.Joined, paused.Quota)
		}
		if err := <-errs; err != nil {
			t.Errorf("the read after the handoff = %v, want answered", err)
		}
	})
	t.Run("a_late_after_on_the_pending_binding_keeps_its_attempt", func(t *testing.T) {
		var befores, afters []Attempt
		reached, gate := make(chan struct{}, 1), make(chan struct{})
		let := sync.OnceFunc(func() { close(gate) })
		t.Cleanup(let)
		var mu sync.Mutex
		c := handoffConn(t, AttemptHook{
			Before: func(_ context.Context, a Attempt) error {
				mu.Lock()
				defer mu.Unlock()
				befores = append(befores, a)
				return nil
			},
			After: func(_ context.Context, a Attempt, _ Answered) {
				mu.Lock()
				defer mu.Unlock()
				afters = append(afters, a)
			},
		}, reached, gate)
		errs := make(chan error, 1)
		go func() { errs <- handoffRead(t.Context(), c) }()
		<-reached
		c.Bind(QuotaAccount, 42)
		let()
		if err := <-errs; err != nil {
			t.Fatalf("the read in flight across the join = %v, want answered", err)
		}
		for range 2 {
			go func() { <-reached }()
			if err := handoffRead(t.Context(), c); err != nil {
				t.Fatalf("a read after the join = %v, want answered", err)
			}
		}
		mu.Lock()
		defer mu.Unlock()
		if len(befores) != 3 || len(afters) != 3 {
			t.Fatalf("Before ran %d and After %d time(s), want 3 each", len(befores), len(afters))
		}
		if afters[0] != befores[0] || afters[0].Quota.Kind != QuotaPending {
			t.Errorf("the late After = %+v, want its Before's attempt %+v on the pending quota", afters[0], befores[0])
		}
		if befores[1].Joined != befores[0].Quota || befores[2].Joined != (Quota{}) {
			t.Errorf("Joined on the two Befores after the join = %+v, %+v, want %+v then none", befores[1].Joined, befores[2].Joined, befores[0].Quota)
		}
	})
}

// TestAnAttemptAdmittedPendingWhoseBeforeRunsAfterTheJoin holds FA §4.5:
// the attempt carries the known quota and Joined, and settles on the
// account the join moved its reservation to.
func TestAnAttemptAdmittedPendingWhoseBeforeRunsAfterTheJoin(t *testing.T) {
	clock := newFakeClock()
	reset := clock.read().Add(time.Hour)
	reg, q := NewRegistry(), accountOf("https://host", 42)
	known := joinedGovernor(clock, 50, reg, q)
	known.settle(mustTake(t, known, 1, 0), "ListRepos", "core", answered(51, reset))
	g := ledgerGovernor(clock, 50)
	g.bound.Store(&binding{acct: g.bound.Load().acct, quota: pendingQuota(&url.URL{Scheme: "https", Host: "host"})})
	pending := g.quota()
	res := mustTake(t, g, 1, 0)
	g.join(q, reg.account(q))
	var a Attempt
	leave, err := g.handoff.enter(t.Context(), g, &a)
	if err != nil {
		t.Fatalf("enter = %v", err)
	}
	leave()
	if a.Quota != q || a.Joined != pending {
		t.Errorf("the attempt's Before = quota %+v joined %+v, want %+v joined from %+v", a.Quota, a.Joined, q, pending)
	}
	g.settle(res, "ListRepos", "core", answered(4000, reset))
	if admittedAt(known, 50) {
		t.Error("the known client's read at 51 after the moved attempt settled = admitted, want held")
	}
}
