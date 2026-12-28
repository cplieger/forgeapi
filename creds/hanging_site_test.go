package creds_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// goodWait is how long a caller with a good token waits for its renewal.
const goodWait = 3 * time.Second

const rotatedPair = `{"access_token":"access-2","refresh_token":"refresh-2","expires_in":28800,"token_type":"Bearer"}`

// slowForge is a forge that takes each renewal and answers it after takes, on
// the clock of a bubble.
type slowForge struct {
	body   string
	takes  time.Duration
	status int
	sent   atomic.Int32
}

func (f *slowForge) RoundTrip(r *http.Request) (*http.Response, error) {
	f.sent.Add(1)
	select {
	case <-time.After(f.takes):
	case <-r.Context().Done():
		return nil, r.Context().Err()
	}
	return &http.Response{
		StatusCode: f.status, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(f.body)), Request: r, ContentLength: -1,
	}, nil
}

// slowly is a source over rec's row at f, and the store that holds it.
func slowly(t *testing.T, f *slowForge, rec func(*testing.T, forgeapi.Connection, ...forgeapi.Option) creds.Record, opts ...creds.Option) (*creds.StoredSource, *store) {
	t.Helper()
	conn := forgeapi.Connection{WebBaseURL: "https://gitlab.com", Family: forgeapi.FamilyGitLab}
	wired := loopback(forgeapi.WithWireTransport(f))
	s := newStore(opts...)
	made := s.Seed(t, "k", rec(t, conn, wired...))
	return source(t, conn, s, made.Binding, wired...), s
}

// TestAHangingSiteKeepsNoGoodTokenBack has a forge take the renewal and stay
// silent while the stored token is good for another minute.
func TestAHangingSiteKeepsNoGoodTokenBack(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &slowForge{takes: 10 * time.Second, status: http.StatusOK, body: rotatedPair}
		src, s := slowly(t, f, due)
		began := time.Now()
		var callers sync.WaitGroup
		for range 4 {
			callers.Go(func() {
				for range 3 {
					if tok, err := src.Token(t.Context()); err != nil || tok != "access-1" {
						t.Errorf("Token = %q, %v, want the stored token, which is good for a minute more", tok, err)
					}
				}
			})
		}
		callers.Wait()
		if took := time.Since(began); took != goodWait {
			t.Errorf("four callers of three calls waited %v, want %v once", took, goodWait)
		}
		// The renewal went on without them: its answer is saved, and handed out.
		time.Sleep(10 * time.Second)
		synctest.Wait()
		if tok, err := src.Token(t.Context()); err != nil || tok != "access-2" || s.Saved(t, "k").Token.Reveal() != "access-2" {
			t.Errorf("Token after the renewal = %q, %v, want its successor, saved", tok, err)
		}
		if n := f.sent.Load(); n != 1 {
			t.Errorf("the forge saw %d renewals, want one", n)
		}
	})
}

// TestAnAnsweredRefreshEndsTheOldToken has the forge answer at once and the
// app's store take long to save the answer: the old token is spent by then.
func TestAnAnsweredRefreshEndsTheOldToken(t *testing.T) {
	for name, test := range map[string]struct {
		f    *slowForge
		want string
	}{
		"rotated": {&slowForge{status: http.StatusOK, body: rotatedPair}, "access-2"},
		"refused": {&slowForge{status: http.StatusBadRequest, body: `{"error":"invalid_grant"}`}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				src, s := slowly(t, test.f, due)
				var updates atomic.Int32
				s.Script(func(_ context.Context, _ creds.Stored, write func() bool) (bool, error) {
					if updates.Add(1) == 2 {
						time.Sleep(2 * goodWait)
					}
					return write(), nil
				})
				if tok, err := src.Token(t.Context()); tok != test.want || (err == nil) != (test.want != "") {
					t.Errorf("Token = %q, %v, want %q: the forge has answered", tok, err, test.want)
				}
			})
		})
	}
}

// TestARefreshWhoseCallerLeftEnds has a caller without a deadline leave. The
// bubble fails where a goroutine still waits for that caller at its end.
func TestARefreshWhoseCallerLeftEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var outcomes atomic.Int32
		count := creds.WithCounters(forgeapi.Counters{RefreshOutcome: func(forgeapi.Family, forgeapi.CredState) { outcomes.Add(1) }})
		src, s := slowly(t, &slowForge{takes: 10 * time.Second, status: http.StatusOK, body: rotatedPair}, due, count)
		if tok, err := src.Token(context.WithoutCancel(t.Context())); err != nil || tok != "access-1" {
			t.Fatalf("Token = %q, %v, want the stored token", tok, err)
		}
		if err := s.custody.Shutdown(t.Context()); err != nil || s.Saved(t, "k").Token.Reveal() != "access-2" {
			t.Errorf("Shutdown = %v, want it to wait for the pair and save it", err)
		}
		synctest.Wait()
		if n := outcomes.Load(); n != 1 {
			t.Errorf("the renewal was counted %d times, want once", n)
		}
	})
}

// TestAHangingSiteHoldsAnExpiredTokenBack waits for the renewal as long as
// the caller allows: the old token is worth nothing.
func TestAHangingSiteHoldsAnExpiredTokenBack(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src, _ := slowly(t, &slowForge{takes: 10 * time.Second, status: http.StatusOK, body: rotatedPair}, pastExpiry)
		ctx, cancel := context.WithTimeout(t.Context(), 2*goodWait)
		defer cancel()
		if tok, err := src.Token(ctx); tok != "" || !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("Token = %q, %v, want the caller's own deadline", tok, err)
		}
		if tok, err := src.Token(t.Context()); err != nil || tok != "access-2" {
			t.Errorf("Token = %q, %v, want the renewed token alone", tok, err)
		}
	})
}

// TestASpentPairIsNeverHandedOutMeanwhile waits for a key somebody holds whose
// token, not expired yet, belongs to a sign-in the forge ended.
func TestASpentPairIsNeverHandedOutMeanwhile(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src, s := slowly(t, &slowForge{}, func(t *testing.T, conn forgeapi.Connection, opts ...forgeapi.Option) creds.Record {
			rec := due(t, conn, opts...)
			rec.Usability = creds.UsabilitySpent
			return rec
		})
		release, err := s.custody.Hold(t.Context(), "k")
		if err != nil {
			t.Fatalf("Setup: Hold = %v", err)
		}
		defer release()
		ctx, cancel := context.WithTimeout(t.Context(), 2*goodWait)
		defer cancel()
		if tok, err := src.Token(ctx); tok != "" || err == nil {
			t.Errorf("Token = %q, %v, want none of an ended sign-in", tok, err)
		}
	})
}

// TestARefreshHasATimeOfItsOwn renews a token in the middle of an operation
// that has nearly spent its own time.
func TestARefreshHasATimeOfItsOwn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src, _ := slowly(t, &slowForge{takes: 10 * time.Second, status: http.StatusOK, body: rotatedPair}, pastExpiry)
		late := transport.Call(t.Context(), "ReadRepo")
		time.Sleep(forgeapi.DefaultOperationTimeout - time.Second)
		if tok, err := src.Token(late); err != nil || tok != "access-2" {
			t.Errorf("Token late in an operation = %q, %v, want the renewed token", tok, err)
		}
	})
}

// TestAConnectionRemovedWhileASiteHangsHandsOutNothing removes the row while a
// caller waits out the renewal.
func TestAConnectionRemovedWhileASiteHangsHandsOutNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src, s := slowly(t, &slowForge{takes: 10 * time.Second, status: http.StatusOK, body: rotatedPair}, due)
		time.AfterFunc(goodWait/2, func() { s.Remove("k") })
		if tok, err := src.Token(t.Context()); tok != "" || codeOf(err) != forgeapi.CodeReconnectRequired {
			t.Errorf("Token = %q, %v for a connection that is gone, want %s", tok, err, forgeapi.CodeReconnectRequired)
		}
	})
}
