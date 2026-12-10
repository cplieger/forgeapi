package transport

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/codes"
)

// redirectingServer answers /api/v1/user 302 to location and every other
// path 200, each answer reporting the core pool at remaining of 5000.
func redirectingServer(t *testing.T, location, remaining string) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var sent atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent.Add(1)
		setPool(w.Header(), "core", remaining, "5000", time.Now().Add(time.Minute))
		if r.URL.Path == "/api/v1/user" {
			w.Header().Set("Location", location)
			w.WriteHeader(http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if _, err := io.WriteString(w, `{}`); err != nil {
			t.Errorf("Setup: writing the answer: %v", err)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &sent
}

func readUser(ctx context.Context, c *Conn) error {
	_, err := c.Do(WithVariant(Call(ctx, "ReadRepo"), "ReadRepo:owner"), &Request{
		Op: "ReadRepo", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead,
		Path: "/user", Row: Row{Name: "GET /user", Pool: "core", Estimate: 1},
	})
	return err
}

// TestAFollowedHopIsAnAttemptOfItsOwn holds FA §4.6: a read answered 302
// inside its boundary, then 200, is two attempts, each with its own Before,
// its own Seq and exactly one After, the hop carrying the exchange's Op,
// Variant, Pool and Try.
func TestAFollowedHopIsAnAttemptOfItsOwn(t *testing.T) {
	srv, sent := redirectingServer(t, "/api/v1/elsewhere", "4000")
	log := &attemptLog{}
	c := openConnWith(t, Config{WebBaseURL: srv.URL}, pooledOptions(), withAttemptHook(log.hook()))
	if err := readUser(t.Context(), c); err != nil {
		t.Fatalf("the read = %v, want the hop followed to its 200", err)
	}
	if got := sent.Load(); got != 2 {
		t.Errorf("the instance saw %d request(s), want 2", got)
	}
	before, after, ans := log.befores, log.afters, log.answers
	if len(before) != 2 || len(after) != 2 {
		t.Fatalf("Before ran %d time(s), After %d, want 2 of each", len(before), len(after))
	}
	first, hop := before[0], before[1]
	if hop.Op != "ReadRepo" || hop.Variant != "ReadRepo:owner" || hop.Pool != "core" || hop.Try != 1 {
		t.Errorf("the hop's Before = Op %q, Variant %q, Pool %q, Try %d, want ReadRepo, ReadRepo:owner, core, 1",
			hop.Op, hop.Variant, hop.Pool, hop.Try)
	}
	if first.Op != hop.Op || first.Variant != hop.Variant || first.Pool != hop.Pool || first.Try != hop.Try {
		t.Errorf("the first Before = %+v, want the hop's Op, Variant, Pool and Try", first)
	}
	if first.Seq == 0 || first.Seq == hop.Seq {
		t.Errorf("the Seqs = %d and %d, want two distinct numbers", first.Seq, hop.Seq)
	}
	if after[0].Seq != first.Seq || after[1].Seq != hop.Seq {
		t.Errorf("After's Seqs = %d, %d, want %d, %d: one After per attempt, in order",
			after[0].Seq, after[1].Seq, first.Seq, hop.Seq)
	}
	if ans[0].Status != http.StatusFound || ans[1].Status != http.StatusOK {
		t.Errorf("After's statuses = %d, %d, want 302 then 200", ans[0].Status, ans[1].Status)
	}
}

// TestAHopToASiblingMountIsNeverAnAttempt holds FA §4.10's boundary with
// §4.6: a 302 to a sibling mount is refused before it is sent, so the
// exchange shows one Before and one After and answers CodeRedirectRefused.
func TestAHopToASiblingMountIsNeverAnAttempt(t *testing.T) {
	srv, sent := redirectingServer(t, "/b/api/v1/elsewhere", "4000")
	log := &attemptLog{}
	c := openConnWith(t, Config{WebBaseURL: srv.URL}, pooledOptions(), withAttemptHook(log.hook()))
	err := readUser(t.Context(), c)
	var fe *Failure
	if !asError(err, &fe) || fe.Code != codes.RedirectRefused {
		t.Errorf("the read = %v, want %q", err, codes.RedirectRefused)
	}
	if got := sent.Load(); got != 1 {
		t.Errorf("the instance saw %d request(s), want the first alone", got)
	}
	before, after, ans := log.befores, log.afters, log.answers
	if len(before) != 1 || len(after) != 1 {
		t.Fatalf("Before ran %d time(s), After %d, want one of each", len(before), len(after))
	}
	if ans[0].Status != http.StatusFound || after[0].Seq != before[0].Seq {
		t.Errorf("the one After = status %d, Seq %d, want the 302's under Before's Seq %d", ans[0].Status, after[0].Seq, before[0].Seq)
	}
}

// TestAFollowedHopIsAdmittedAgainstItsPool holds FA §4.6's admission of a
// hop: a 302 reporting its pool at 40 under a reserve of 50 holds the hop
// it asks for, which is never sent and never offered to Before.
func TestAFollowedHopIsAdmittedAgainstItsPool(t *testing.T) {
	srv, sent := redirectingServer(t, "/api/v1/elsewhere", "40")
	log := &attemptLog{}
	c := openConnWith(t, Config{WebBaseURL: srv.URL}, pooledOptions(), withMutationReserve(50), withAttemptHook(log.hook()))
	err := readUser(t.Context(), c)
	var fe *Failure
	if !asError(err, &fe) || fe.Code != codes.ReserveHeld || fe.Status != 0 {
		t.Errorf("the read = %v, want the hop held with %q at status 0", err, codes.ReserveHeld)
	}
	if got := sent.Load(); got != 1 {
		t.Errorf("the instance saw %d request(s), want the first alone", got)
	}
	if before, after := log.befores, log.afters; len(before) != 1 || len(after) != 1 {
		t.Errorf("Before ran %d time(s), After %d, want one of each: a held hop is never offered", len(before), len(after))
	}
}

// TestARetriedHopNumbersOnFromItsTry holds Try across a hop and its retry:
// the hop keeps Try 1 and its retry after a 503 is Try 2.
func TestARetriedHopNumbersOnFromItsTry(t *testing.T) {
	var hops atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/user":
			w.Header().Set("Location", "/api/v1/elsewhere")
			w.WriteHeader(http.StatusFound)
		case hops.Add(1) == 1:
			w.WriteHeader(http.StatusServiceUnavailable)
		default:
			w.Header().Set("Content-Type", "application/json")
			if _, err := io.WriteString(w, `{}`); err != nil {
				t.Errorf("Setup: writing the answer: %v", err)
			}
		}
	}))
	t.Cleanup(srv.Close)
	log := &attemptLog{}
	c := openConnWith(t, Config{WebBaseURL: srv.URL}, pooledOptions(), withAttemptHook(log.hook()))
	if err := readUser(t.Context(), c); err != nil {
		t.Fatalf("the read = %v, want the retried hop's 200", err)
	}
	before := log.befores
	var tries []int
	for _, a := range before {
		tries = append(tries, a.Try)
	}
	if len(tries) != 3 || tries[0] != 1 || tries[1] != 1 || tries[2] != 2 {
		t.Errorf("Before's Try = %v, want [1 1 2]", tries)
	}
}
