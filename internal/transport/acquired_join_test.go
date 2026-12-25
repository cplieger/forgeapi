package transport

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/limits"
	"github.com/cplieger/go/core/masked"
)

// installationToken answers one token with the facts naming installation 42.
type installationToken struct{}

func (installationToken) Token(context.Context) (Acquired, error) {
	return Acquired{Token: masked.NewSecret("installation-token"), Facts: SourceFacts{Installation: 42, App: 7}}, nil
}

func (installationToken) Ready() bool { return true }

func reservedOn(a *quotaAccount) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	n := 0
	for _, p := range a.pools {
		n += p.outstanding
	}
	return n
}

func TestATokenNamingAnInstallationJoinsTheReservationItWasAskedFor(t *testing.T) {
	reached, gate := make(chan struct{}), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reached <- struct{}{}
		<-gate
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)
	opts := testOptions()
	opts.Registry = NewRegistry()
	c := openConnWith(t, Config{WebBaseURL: srv.URL}, opts, func(s *Settings) { s.Credential = installationToken{} })
	pending := c.gov.bound.Load().acct
	errs := make(chan error, 1)
	go func() { errs <- handoffRead(t.Context(), c) }()
	<-reached
	q := c.gov.quota()
	if q.Kind != QuotaInstallation || q.ID != 42 {
		t.Errorf("the quota once the token answered = %+v, want installation 42: the installation outranks the App", q)
	}
	if n := reservedOn(opts.Registry.account(q)); n != 1 {
		t.Errorf("reservations on installation 42 while the attempt is in flight = %d, want its 1", n)
	}
	if pending.moved != opts.Registry.account(q) {
		t.Error("the pending account was not moved into installation 42's")
	}
	close(gate)
	if err := <-errs; err != nil {
		t.Fatalf("the read = %v, want answered", err)
	}
	if n := reservedOn(opts.Registry.account(q)); n != 0 {
		t.Errorf("reservations on installation 42 after the answer = %d, want 0: it settled where it was moved", n)
	}
}

// TestATokenJoiningAHeldAccountSendsNothing holds the bind authorize makes:
// a client whose first token names an account another client's answer holds
// rolls its attempt back unsent, with the hold's pool and wait, and its one
// After reads it unsent.
func TestATokenJoiningAHeldAccountSendsNothing(t *testing.T) {
	var sent atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		sent.Add(1)
		w.Header().Set("Retry-After", "600")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	t.Cleanup(srv.Close)
	opts := testOptions()
	opts.Registry = NewRegistry()
	token := func(s *Settings) { s.Credential = installationToken{} }
	if err := readOp(t, openConnWith(t, Config{WebBaseURL: srv.URL}, opts, token), "ListRepos", "/x"); err == nil {
		t.Fatal("Setup: the 429 = nil, want its error")
	}
	var afters []Answered
	hook := withAttemptHook(AttemptHook{
		Before: func(context.Context, Attempt) error { return nil },
		After:  func(_ context.Context, _ Attempt, ans Answered) { afters = append(afters, ans) },
	})
	c := openConnWith(t, Config{WebBaseURL: srv.URL}, opts, token, hook)
	err := readOp(t, c, "ListRepos", "/x")
	var fe *Failure
	if !asError(err, &fe) || fe.Code != codes.ReserveHeld || fe.Kind != codes.KindDeferred {
		t.Fatalf("the first read of a client joining the held installation = %v, want %q", err, codes.ReserveHeld)
	}
	if fe.Pool.String() != limits.PoolService || fe.RetryAfter <= 590*time.Second || fe.RetryAfter > 600*time.Second {
		t.Errorf("the deferral = pool %q, RetryAfter %v, want service and the 600s wait", fe.Pool.String(), fe.RetryAfter)
	}
	if n := sent.Load(); n != 1 {
		t.Errorf("the instance saw %d request(s), want the first client's 1", n)
	}
	if len(afters) != 1 || afters[0].Dispatch != DispatchUnsent {
		t.Errorf("After ran with %+v, want once, unsent", afters)
	}
	if n := reservedOn(opts.Registry.account(c.gov.quota())); n != 0 {
		t.Errorf("reservations left on installation 42 = %d, want 0: the deferral rolled its own back", n)
	}
}

// TestAHoldStatedWhileABoundAttemptWaitsInBeforeSendsNothing holds the check
// at the send for a client already bound: a hold another client's answer
// states while its attempt waits in Before stands against that attempt.
func TestAHoldStatedWhileABoundAttemptWaitsInBeforeSendsNothing(t *testing.T) {
	var sent atomic.Int32
	var throttle atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		sent.Add(1)
		if throttle.Load() {
			w.Header().Set("Retry-After", "600")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)
	opts := testOptions()
	opts.Registry = NewRegistry()
	token := func(s *Settings) { s.Credential = installationToken{} }
	var park atomic.Bool
	parked, release := make(chan struct{}), make(chan struct{})
	var afters []Answered
	hook := withAttemptHook(AttemptHook{
		Before: func(context.Context, Attempt) error {
			if park.Load() {
				parked <- struct{}{}
				<-release
			}
			return nil
		},
		After: func(_ context.Context, _ Attempt, ans Answered) { afters = append(afters, ans) },
	})
	a := openConnWith(t, Config{WebBaseURL: srv.URL}, opts, token)
	b := openConnWith(t, Config{WebBaseURL: srv.URL}, opts, token, hook)
	for _, c := range []*Conn{a, b} {
		if err := readOp(t, c, "ListRepos", "/x"); err != nil {
			t.Fatalf("Setup: the read binding installation 42 = %v", err)
		}
	}
	park.Store(true)
	errs := make(chan error, 1)
	go func() { errs <- readOp(t, b, "ListRepos", "/x") }()
	<-parked
	throttle.Store(true)
	if err := readOp(t, a, "ListRepos", "/x"); err == nil {
		t.Fatal("Setup: the 429 = nil, want its error")
	}
	held := sent.Load()
	close(release)
	err := <-errs
	var fe *Failure
	if !asError(err, &fe) || fe.Code != codes.ReserveHeld || fe.Kind != codes.KindDeferred {
		t.Fatalf("the read parked in Before across the hold = %v, want %q", err, codes.ReserveHeld)
	}
	if fe.Pool.String() != limits.PoolService || fe.RetryAfter <= 590*time.Second || fe.RetryAfter > 600*time.Second {
		t.Errorf("the deferral = pool %q, RetryAfter %v, want service and the 600s wait", fe.Pool.String(), fe.RetryAfter)
	}
	if n := sent.Load() - held; n != 0 {
		t.Errorf("the instance saw %d request(s) after the release, want none under the hold", n)
	}
	if len(afters) != 2 || afters[1].Dispatch != DispatchUnsent {
		t.Errorf("After ran with %+v, want the bind's answer then the held read unsent", afters)
	}
}
