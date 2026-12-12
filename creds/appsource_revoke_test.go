package creds

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
)

const revokeRoute = "DELETE /api/v3/installation/token"

// revoked is a source holding the cached token ghs_one, GitHub answering its
// revoke with revoke and every later mint with ghs_two.
func revoked(t *testing.T, revoke http.HandlerFunc, opts ...forgeapi.Option) (*appFake, *AppSource) {
	t.Helper()
	f := newAppFake(t, mintedAnswer("ghs_one"))
	f.answer(revokeRoute, revoke)
	s := newApp(t, f, InstallationByID(42), opts...)
	if tok, err := s.Token(t.Context()); err != nil || tok != "ghs_one" {
		t.Fatalf("Setup: Token = %q, %v", tok, err)
	}
	f.script(mintedAnswer("ghs_two"))
	return f, s
}

// mintsAfresh fails t unless s's cache is empty and its next Token mints.
func mintsAfresh(t *testing.T, f *appFake, s *AppSource) {
	t.Helper()
	if got := s.State(); got != forgeapi.CredRefreshDue {
		t.Errorf("State after the revoke = %v, want refresh_due", got)
	}
	if tok, err := s.Token(t.Context()); err != nil || tok != "ghs_two" || f.mints() != 2 {
		t.Errorf("Token after the revoke = %q, %v with %d mint(s), want ghs_two from a second mint", tok, err, f.mints())
	}
}

func TestRevokeOn204(t *testing.T) {
	f, s := revoked(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	if err := s.Revoke(t.Context()); err != nil {
		t.Fatalf("Revoke = %v, want nil on a 204", err)
	}
	if auth, _ := f.sent(revokeRoute); len(auth) != 1 || auth[0] != "Bearer ghs_one" {
		t.Errorf("the revokes carried %q, want one with the cached token", auth)
	}
	mintsAfresh(t, f, s)
}

func TestRevokeOn401(t *testing.T) {
	f, s := revoked(t, answerJSON(http.StatusUnauthorized, `{"message":"Bad credentials"}`))
	if err := s.Revoke(t.Context()); err != nil {
		t.Fatalf("Revoke = %v, want nil on a 401: the token has ended", err)
	}
	if n := f.count(revokeRoute); n != 1 {
		t.Errorf("GitHub saw %d revoke(s), want 1", n)
	}
	mintsAfresh(t, f, s)
}

func TestALostRevokeAnswerDropsTheCache(t *testing.T) {
	tests := []struct {
		answer http.HandlerFunc
		name   string
		status int
	}{
		{name: "a_lost_answer", answer: resetAfterRead},
		{name: "a_500", answer: answerJSON(http.StatusInternalServerError, `{}`), status: http.StatusInternalServerError},
		{name: "a_403", answer: answerJSON(http.StatusForbidden, `{"message":"Forbidden"}`), status: http.StatusForbidden},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			f, s := revoked(t, test.answer)
			err := s.Revoke(t.Context())
			if fe, ok := errors.AsType[*forgeapi.Error](err); !ok || !fe.Source || fe.Status != test.status {
				t.Errorf("Revoke = %v, want the source's own refusal with Status %d", err, test.status)
			}
			if n := f.count(revokeRoute); n != 1 {
				t.Errorf("GitHub saw %d revoke(s), want it sent once", n)
			}
			mintsAfresh(t, f, s)
		})
	}
}

func TestRevokeWithNoTokenSendsNothing(t *testing.T) {
	f := newAppFake(t, mintedAnswer("ghs_one"))
	f.answer(revokeRoute, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	s := newApp(t, f, InstallationByID(42))
	if err := s.Revoke(t.Context()); err != nil {
		t.Errorf("Revoke with nothing minted = %v, want nil", err)
	}
	if _, err := s.Mint(t.Context()); err != nil {
		t.Fatalf("Setup: Mint = %v", err)
	}
	if err := s.Revoke(t.Context()); err != nil {
		t.Errorf("Revoke after a Mint alone = %v, want nil", err)
	}
	if n := f.count(revokeRoute); n != 0 {
		t.Errorf("GitHub saw %d revoke(s), want none: no token was cached", n)
	}
}

func TestARevokesObserversRunAfterItsLock(t *testing.T) {
	var s *AppSource
	ran := 0
	counters := forgeapi.Counters{RateLimited: func(forgeapi.Family) {
		ran++
		_, _ = s.Mint(context.Background())
	}}
	var f *appFake
	f, s = revoked(t, answerJSON(http.StatusTooManyRequests, `{}`, "Retry-After", "60"), forgeapi.WithCounters(counters))
	done := make(chan error, 1)
	go func() { done <- s.Revoke(t.Context()) }()
	select {
	case err := <-done:
		if err == nil || ran != 1 {
			t.Errorf("Revoke = %v with RateLimited run %d time(s), want the throttle's refusal and one count", err, ran)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Revoke did not return: an observer ran under the source's minter")
	}
	if n := f.mints(); n != 2 {
		t.Errorf("GitHub saw %d mint(s), want 2, the observer's Mint included", n)
	}
}

// TestARevokeUnderItsInstallationsHoldSendsNothing: a revoke spends its
// installation's account from its admission, so a hold an earlier answer
// left there answers the next revoke reserve_held before Before runs.
func TestARevokeUnderItsInstallationsHoldSendsNothing(t *testing.T) {
	var befores atomic.Int32
	hook := forgeapi.WithAttemptHook(forgeapi.AttemptHook{Before: func(_ context.Context, a forgeapi.Attempt) error {
		if a.Op == opRevoke {
			befores.Add(1)
		}
		return nil
	}})
	f, s := revoked(t, answerJSON(http.StatusTooManyRequests, `{}`, "Retry-After", "600"), hook)
	if err := s.Revoke(t.Context()); err == nil {
		t.Fatal("Setup: Revoke = nil, want the 429 holding installation 42")
	}
	if tok, err := s.Token(t.Context()); err != nil || tok != "ghs_two" {
		t.Fatalf("Setup: Token = %q, %v", tok, err)
	}
	err := s.Revoke(t.Context())
	if fe := sourceRefusal(t, err, forgeapi.CodeReserveHeld, 0); fe.Kind != forgeapi.KindDeferred || fe.RetryAfter <= 590*time.Second || fe.RetryAfter > 600*time.Second {
		t.Errorf("the revoke under the hold = %v (Kind %v, RetryAfter %v), want deferred for the hold's 600s", err, fe.Kind, fe.RetryAfter)
	}
	if n := f.count(revokeRoute); n != 1 {
		t.Errorf("GitHub saw %d revoke(s), want the first alone", n)
	}
	if n := befores.Load(); n != 1 {
		t.Errorf("Before ran for %d revoke(s), want the first alone: the second is held at its admission", n)
	}
}

// TestARevokeHeldBeforeItsSendKeepsItsToken: a revoke its installation's hold
// defers sends nothing and keeps the cached token, so the retry after the hold
// ends the token at GitHub.
func TestARevokeHeldBeforeItsSendKeepsItsToken(t *testing.T) {
	var revokes atomic.Int32
	f, s := revoked(t, func(w http.ResponseWriter, r *http.Request) {
		if revokes.Add(1) == 1 {
			answerJSON(http.StatusTooManyRequests, `{}`, "Retry-After", "1")(w, r)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	if err := s.Revoke(t.Context()); err == nil {
		t.Fatal("Setup: Revoke = nil, want the 429 holding installation 42")
	}
	if tok, err := s.Token(t.Context()); err != nil || tok != "ghs_two" {
		t.Fatalf("Setup: Token = %q, %v", tok, err)
	}
	fe := sourceRefusal(t, s.Revoke(t.Context()), forgeapi.CodeReserveHeld, 0)
	if got := s.State(); got != forgeapi.CredValid {
		t.Errorf("State after the held revoke = %v, want valid: nothing was sent, so the token is kept", got)
	}
	time.Sleep(fe.RetryAfter)
	if err := s.Revoke(t.Context()); err != nil {
		t.Fatalf("Revoke after the hold = %v, want nil on the 204", err)
	}
	if auth, _ := f.sent(revokeRoute); !slices.Equal(auth, []string{"Bearer ghs_one", "Bearer ghs_two"}) {
		t.Errorf("the revokes carried %q, want ghs_one, then ghs_two once the hold ended", auth)
	}
	if got := s.State(); got != forgeapi.CredRefreshDue {
		t.Errorf("State after the revoke = %v, want refresh_due", got)
	}
}

func noContent(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }

// cancelledRevoke is a source holding ghs_one, minted age earlier, whose
// first revoke runs the during callback in Before, and then ends on its own context with
// nothing sent. GitHub answers a later revoke 204 and a mint ghs_two.
func cancelledRevoke(t *testing.T, age time.Duration, during func(s *AppSource)) (*appFake, *AppSource) {
	t.Helper()
	var cancel atomic.Pointer[context.CancelFunc]
	var s *AppSource
	hook := forgeapi.WithAttemptHook(forgeapi.AttemptHook{Before: func(_ context.Context, a forgeapi.Attempt) error {
		if c := cancel.Swap(nil); a.Op == opRevoke && c != nil {
			during(s)
			(*c)()
		}
		return nil
	}})
	var f *appFake
	f, s = revoked(t, noContent, hook)
	s.mu.Lock()
	s.cached.answered = time.Now().Add(-age)
	s.mu.Unlock()
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	cancel.Store(&stop)
	if err := s.Revoke(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("Revoke cancelled in Before = %v, want context.Canceled", err)
	}
	if n := f.count(revokeRoute); n != 0 {
		t.Errorf("GitHub saw %d revoke(s), want none: the revoke ended before its send", n)
	}
	return f, s
}

// TestARevokeCancelledBeforeItsSendKeepsItsToken: a revoke whose context
// ends before its send keeps the cached token, so the retry ends it.
func TestARevokeCancelledBeforeItsSendKeepsItsToken(t *testing.T) {
	f, s := cancelledRevoke(t, 0, func(*AppSource) {})
	if got := s.State(); got != forgeapi.CredValid {
		t.Errorf("State after the cancelled revoke = %v, want valid: nothing was sent, so the token is kept", got)
	}
	if err := s.Revoke(t.Context()); err != nil {
		t.Fatalf("Revoke after the cancelled one = %v, want nil on the 204", err)
	}
	if auth, _ := f.sent(revokeRoute); !slices.Equal(auth, []string{"Bearer ghs_one"}) {
		t.Errorf("the revokes carried %q, want ghs_one once", auth)
	}
}

// TestARevokeUnsentAfterAnotherSendKeepsItsToken: a request the attempt hook
// or another source sends on a revoke's context is not the revoke's DELETE, so
// a revoke then refused or deferred keeps the cached token for a retry.
func TestARevokeUnsentAfterAnotherSendKeepsItsToken(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(noContent))
	t.Cleanup(other.Close)
	get := func(t *testing.T, ctx context.Context) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, other.URL, http.NoBody)
		if err != nil {
			t.Errorf("Setup: NewRequest = %v", err)
			return
		}
		resp, err := other.Client().Do(req)
		if err != nil {
			t.Errorf("Setup: the hook's GET = %v", err)
			return
		}
		_ = resp.Body.Close()
	}
	errRefused := errors.New("refused")
	var first atomic.Bool
	tests := []struct {
		before func(t *testing.T, ctx context.Context, s2 *AppSource) error
		check  func(t *testing.T, err error) time.Duration
		first  http.HandlerFunc
		name   string
		want   []string
	}{
		{
			name: "refused_after_a_request_of_its_hook", first: noContent, want: []string{"Bearer ghs_one"},
			before: func(t *testing.T, ctx context.Context, _ *AppSource) error {
				get(t, ctx)
				return errRefused
			},
			check: func(t *testing.T, err error) time.Duration {
				if !errors.Is(err, errRefused) {
					t.Errorf("Revoke = %v, want the hook's refusal", err)
				}
				return 0
			},
		},
		{
			name: "deferred_after_another_sources_mint_and_revoke", want: []string{"Bearer ghs_two", "Bearer ghs_one"},
			first: answerJSON(http.StatusTooManyRequests, `{}`, "Retry-After", "1"),
			before: func(t *testing.T, ctx context.Context, s2 *AppSource) error {
				if _, err := s2.Mint(ctx); err != nil {
					t.Errorf("Setup: the other source's Mint = %v", err)
				}
				if err := s2.Revoke(ctx); err == nil {
					t.Error("Setup: the other source's Revoke = nil, want the 429 holding installation 42")
				}
				return nil
			},
			check: func(t *testing.T, err error) time.Duration {
				return sourceRefusal(t, err, forgeapi.CodeReserveHeld, 0).RetryAfter
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			first.Store(true)
			var s2 *AppSource
			hook := forgeapi.WithAttemptHook(forgeapi.AttemptHook{
				Before: func(ctx context.Context, a forgeapi.Attempt) error {
					if a.Op == opRevoke && first.Swap(false) {
						return test.before(t, ctx, s2)
					}
					return nil
				},
				After: func(ctx context.Context, a forgeapi.Attempt, ans forgeapi.Answer) {
					if a.Op == opRevoke && ans.Result == forgeapi.ResultUnsent {
						get(t, ctx)
					}
				},
			})
			var revokes atomic.Int32
			f, s := revoked(t, func(w http.ResponseWriter, r *http.Request) {
				if revokes.Add(1) == 1 {
					test.first(w, r)
					return
				}
				w.WriteHeader(http.StatusNoContent)
			}, hook)
			s2 = newApp(t, f, InstallationByID(42))
			if tok, err := s2.Token(t.Context()); err != nil || tok != "ghs_two" {
				t.Fatalf("Setup: the other source's Token = %q, %v", tok, err)
			}
			time.Sleep(test.check(t, s.Revoke(t.Context())))
			if got := s.State(); got != forgeapi.CredValid {
				t.Errorf("State after the unsent revoke = %v, want valid: its DELETE was not sent, so the token is kept", got)
			}
			if err := s.Revoke(t.Context()); err != nil {
				t.Fatalf("Revoke after the unsent one = %v, want nil on the 204", err)
			}
			if auth, _ := f.sent(revokeRoute); !slices.Equal(auth, test.want) {
				t.Errorf("the revokes carried %q, want %q", auth, test.want)
			}
		})
	}
}

// TestADiscardWhileARevokeWaitsReachesItsToken: a 401 to a token a waiting
// revoke lifted from the cache is Discard's as for the cached token, so a
// revoke that then sends nothing restores no token GitHub refused.
func TestADiscardWhileARevokeWaitsReachesItsToken(t *testing.T) {
	tests := []struct {
		after func(t *testing.T, f *appFake, s *AppSource)
		name  string
		age   time.Duration
		retry bool
	}{
		{name: "inside_the_replication_delay", retry: true, after: func(t *testing.T, f *appFake, s *AppSource) {
			if tok, err := s.Token(t.Context()); err != nil || tok != "ghs_one" || f.mints() != 1 {
				t.Errorf("Token after the cancelled revoke = %q, %v with %d mint(s), want the kept ghs_one", tok, err, f.mints())
			}
		}},
		{name: "inside_its_first_minute", age: 10 * time.Second, after: func(t *testing.T, f *appFake, s *AppSource) {
			_, err := s.Token(t.Context())
			if fe, _ := errors.AsType[*forgeapi.Error](err); fe == nil || fe.Kind != forgeapi.KindUnauthorized || f.mints() != 1 {
				t.Errorf("Token after the early rejection = %v with %d mint(s), want KindUnauthorized held and no mint", err, f.mints())
			}
		}},
		{name: "past_its_first_minute", age: 2 * time.Minute, after: mintsAfresh},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var retry bool
			f, s := cancelledRevoke(t, test.age, func(s *AppSource) { retry = s.Discard("ghs_one") })
			if retry != test.retry {
				t.Errorf("Discard of the revoke's token = %v, want %v", retry, test.retry)
			}
			test.after(t, f, s)
		})
	}
}

// TestADiscardAfterARevokeIsSentFindsNoToken: once a revoke's DELETE is
// written, a 401 to its token may be the revoke's own doing, so Discard finds
// no token to hold the source against and the next Token mints afresh.
func TestADiscardAfterARevokeIsSentFindsNoToken(t *testing.T) {
	for _, test := range []struct {
		name string
		age  time.Duration
	}{
		{name: "inside_the_replication_delay"},
		{name: "inside_its_first_minute", age: 30 * time.Second},
	} {
		t.Run(test.name, func(t *testing.T) {
			var s *AppSource
			var retry atomic.Bool
			var f *appFake
			f, s = revoked(t, func(w http.ResponseWriter, _ *http.Request) {
				retry.Store(s.Discard("ghs_one"))
				w.WriteHeader(http.StatusNoContent)
			})
			s.mu.Lock()
			s.cached.answered = time.Now().Add(-test.age)
			s.mu.Unlock()
			if err := s.Revoke(t.Context()); err != nil {
				t.Fatalf("Revoke = %v, want nil on the 204", err)
			}
			if retry.Load() {
				t.Error("Discard of the sent revoke's token = true, want false")
			}
			mintsAfresh(t, f, s)
		})
	}
}
