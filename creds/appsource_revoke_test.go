package creds

import (
	"context"
	"errors"
	"net/http"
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
