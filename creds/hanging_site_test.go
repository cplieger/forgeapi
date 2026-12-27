package creds_test

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// hanging is a forge whose refresh answers only once release was called.
func hanging(t *testing.T) (f *forge, arrived <-chan struct{}, release func()) {
	t.Helper()
	f = newForge(t, true)
	in, out := make(chan struct{}, 8), make(chan struct{})
	release = sync.OnceFunc(func() { close(out) })
	t.Cleanup(release)
	f.script(func(w http.ResponseWriter, _ *http.Request) {
		in <- struct{}{}
		<-out
		answer(w, http.StatusOK, `{"access_token":"access-2","refresh_token":"refresh-2","expires_in":28800,"token_type":"Bearer"}`)
	})
	return f, in, release
}

// TestAHangingSiteKeepsNoGoodTokenBack has a forge take the refresh and stay
// silent while the stored token is good for another minute.
func TestAHangingSiteKeepsNoGoodTokenBack(t *testing.T) {
	creds.SetGoodWait(t, 50*time.Millisecond)
	f, arrived, release := hanging(t)
	s := newStore()
	made := s.Seed(t, "k", due(t, f.conn(), loopback()...))
	src := source(t, f.conn(), s, made.Binding, loopback()...)
	var callers sync.WaitGroup
	for range 4 {
		callers.Go(func() {
			if tok, err := src.Token(t.Context()); err != nil || tok != "access-1" {
				t.Errorf("Token = %q, %v, want the stored token, which is good for a minute more", tok, err)
			}
		})
	}
	<-arrived
	callers.Wait()
	release()
	// The refresh went on without them: its answer is saved, and handed out.
	for deadline := time.Now().Add(10 * time.Second); s.Saved(t, "k").Token.Reveal() != "access-2"; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the refresh's answer was never saved")
		}
	}
	if tok, err := src.Token(t.Context()); err != nil || tok != "access-2" {
		t.Errorf("Token after the refresh = %q, %v, want its successor", tok, err)
	}
	if _, refreshes := f.seen(); refreshes != 1 {
		t.Errorf("the forge saw %d refreshes, want one", refreshes)
	}
}

// TestCallersWaitForAHangingSiteOnce asks one after the other, as the requests
// of one operation do.
func TestCallersWaitForAHangingSiteOnce(t *testing.T) {
	const wait = 300 * time.Millisecond
	creds.SetGoodWait(t, wait)
	f, _, _ := hanging(t)
	s := newStore()
	made := s.Seed(t, "k", due(t, f.conn(), loopback()...))
	src := source(t, f.conn(), s, made.Binding, loopback()...)
	began := time.Now()
	for i := range 5 {
		if tok, err := src.Token(t.Context()); err != nil || tok != "access-1" {
			t.Fatalf("call %d: Token = %q, %v, want the stored token", i+1, tok, err)
		}
	}
	if took := time.Since(began); took < wait || took >= 3*wait {
		t.Errorf("five calls took %v, want one wait of %v", took, wait)
	}
}

// TestAnAnsweredRefreshEndsTheOldToken has the forge answer at once and the
// app's store take long to save the answer: the old token is spent by then.
func TestAnAnsweredRefreshEndsTheOldToken(t *testing.T) {
	for name, answers := range map[string]struct {
		body string
		want string
		code int
	}{
		"rotated": {`{"access_token":"access-2","refresh_token":"refresh-2","expires_in":28800,"token_type":"Bearer"}`, "access-2", http.StatusOK},
		"refused": {`{"error":"invalid_grant"}`, "", http.StatusBadRequest},
	} {
		t.Run(name, func(t *testing.T) {
			creds.SetGoodWait(t, 400*time.Millisecond)
			f := newForge(t, true)
			f.script(func(w http.ResponseWriter, _ *http.Request) { answer(w, answers.code, answers.body) })
			s := newStore()
			made := s.Seed(t, "k", due(t, f.conn(), loopback()...))
			var updates atomic.Int32
			s.Script(func(_ context.Context, _ creds.Stored, write func() bool) (bool, error) {
				if updates.Add(1) == 2 {
					time.Sleep(800 * time.Millisecond)
				}
				return write(), nil
			})
			src := source(t, f.conn(), s, made.Binding, loopback()...)
			if tok, err := src.Token(t.Context()); tok != answers.want || (err == nil) != (answers.want != "") {
				t.Errorf("Token = %q, %v, want %q: the forge has answered", tok, err, answers.want)
			}
		})
	}
}

// TestARefreshWhoseCallerLeftEnds waits out neither a caller without a
// deadline nor its goroutine: it is counted once and saved.
func TestARefreshWhoseCallerLeftEnds(t *testing.T) {
	creds.SetGoodWait(t, time.Millisecond)
	var outcomes atomic.Int32
	f, arrived, release := hanging(t)
	s := newStore(creds.WithCounters(forgeapi.Counters{RefreshOutcome: func(forgeapi.Family, forgeapi.CredState) { outcomes.Add(1) }}))
	made := s.Seed(t, "k", due(t, f.conn(), loopback()...))
	src := source(t, f.conn(), s, made.Binding, loopback()...)
	if tok, err := src.Token(context.WithoutCancel(t.Context())); err != nil || tok != "access-1" {
		t.Fatalf("Token = %q, %v, want the stored token", tok, err)
	}
	<-arrived
	release()
	for deadline := time.Now().Add(10 * time.Second); outcomes.Load() == 0; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the refresh was never counted: its goroutine still waits for the caller that left")
		}
	}
	if err := s.custody.Shutdown(t.Context()); err != nil || outcomes.Load() != 1 || s.Saved(t, "k").Token.Reveal() != "access-2" {
		t.Errorf("Shutdown = %v after %d outcomes, want the pair saved and counted once", err, outcomes.Load())
	}
}

// TestAHangingSiteHoldsAnExpiredTokenBack waits for the refresh as long as
// the caller allows: the old token is worth nothing.
func TestAHangingSiteHoldsAnExpiredTokenBack(t *testing.T) {
	creds.SetGoodWait(t, time.Millisecond)
	f, arrived, release := hanging(t)
	s := newStore()
	made := s.Seed(t, "k", pastExpiry(t, f.conn(), loopback()...))
	src := source(t, f.conn(), s, made.Binding, loopback()...)
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if tok, err := src.Token(ctx); tok != "" || !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Token = %q, %v, want the caller's own deadline", tok, err)
	}
	<-arrived
	got := make(chan string, 1)
	go func() {
		tok, err := src.Token(t.Context())
		if err != nil {
			t.Errorf("Token = %v, want the renewed token", err)
		}
		got <- tok
	}()
	release()
	if tok := <-got; tok != "access-2" {
		t.Errorf("Token = %q, want the renewed token alone", tok)
	}
}

// TestASpentPairIsNeverHandedOutMeanwhile waits for a key somebody holds whose
// token, not expired yet, belongs to a sign-in the forge ended.
func TestASpentPairIsNeverHandedOutMeanwhile(t *testing.T) {
	creds.SetGoodWait(t, time.Millisecond)
	f := newForge(t, true)
	s := newStore()
	rec := due(t, f.conn(), loopback()...)
	rec.Usability = creds.UsabilitySpent
	made := s.Seed(t, "k", rec)
	src := source(t, f.conn(), s, made.Binding, loopback()...)
	release, err := s.custody.Hold(t.Context(), "k")
	if err != nil {
		t.Fatalf("Setup: Hold = %v", err)
	}
	defer release()
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if tok, err := src.Token(ctx); tok != "" || err == nil {
		t.Errorf("Token = %q, %v, want none of an ended sign-in", tok, err)
	}
}

// TestARefreshHasATimeOfItsOwn renews a token in the middle of an operation
// that has nearly spent its own time.
func TestARefreshHasATimeOfItsOwn(t *testing.T) {
	f, arrived, release := hanging(t)
	s := newStore()
	opts := append(loopback(), forgeapi.WithOperationTimeout(time.Second))
	made := s.Seed(t, "k", pastExpiry(t, f.conn(), opts...))
	src := source(t, f.conn(), s, made.Binding, opts...)
	go func() {
		<-arrived
		time.Sleep(400 * time.Millisecond)
		release()
	}()
	late := transport.Call(t.Context(), "ReadRepo")
	time.Sleep(900 * time.Millisecond)
	if tok, err := src.Token(late); err != nil || tok != "access-2" {
		t.Errorf("Token late in an operation = %q, %v, want the renewed token", tok, err)
	}
}

// TestAConnectionRemovedWhileASiteHangsHandsOutNothing removes the row while a
// caller waits out the refresh.
func TestAConnectionRemovedWhileASiteHangsHandsOutNothing(t *testing.T) {
	creds.SetGoodWait(t, time.Second)
	f, arrived, release := hanging(t)
	s := newStore()
	made := s.Seed(t, "k", due(t, f.conn(), loopback()...))
	src := source(t, f.conn(), s, made.Binding, loopback()...)
	type answered struct {
		err error
		tok string
	}
	got := make(chan answered, 1)
	go func() {
		tok, err := src.Token(t.Context())
		got <- answered{err, tok}
	}()
	<-arrived
	s.Remove("k")
	time.AfterFunc(1200*time.Millisecond, release)
	if a := <-got; a.tok != "" || codeOf(a.err) != forgeapi.CodeReconnectRequired {
		t.Errorf("Token = %q, %v for a connection that is gone, want %s", a.tok, a.err, forgeapi.CodeReconnectRequired)
	}
}
