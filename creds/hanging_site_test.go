package creds_test

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3/creds"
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

// TestAHangingSiteHoldsAnExpiredTokenBack waits for the refresh as long as
// the caller allows: the old token is worth nothing.
func TestAHangingSiteHoldsAnExpiredTokenBack(t *testing.T) {
	creds.SetGoodWait(t, time.Millisecond)
	f, _, _ := hanging(t)
	s := newStore()
	made := s.Seed(t, "k", pastExpiry(t, f.conn(), loopback()...))
	src := source(t, f.conn(), s, made.Binding, loopback()...)
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if tok, err := src.Token(ctx); tok != "" || !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Token = %q, %v, want the caller's own deadline", tok, err)
	}
}

// TestAConnectionRemovedWhileASiteHangsHandsOutNothing removes the row while a
// caller waits out the refresh.
func TestAConnectionRemovedWhileASiteHangsHandsOutNothing(t *testing.T) {
	creds.SetGoodWait(t, 200*time.Millisecond)
	f, arrived, _ := hanging(t)
	s := newStore()
	made := s.Seed(t, "k", due(t, f.conn(), loopback()...))
	src := source(t, f.conn(), s, made.Binding, loopback()...)
	got := make(chan string, 1)
	go func() {
		tok, err := src.Token(t.Context())
		if err == nil {
			got <- tok
		}
		close(got)
	}()
	<-arrived
	s.Remove("k")
	if tok, ok := <-got; ok {
		t.Errorf("Token = %q for a connection that is gone", tok)
	}
}
