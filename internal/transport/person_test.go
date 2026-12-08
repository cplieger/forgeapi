package transport

import (
	"context"
	"net/http"
	"sync"
	"testing"

	"github.com/cplieger/forgeapi/v4/internal/callmark"
	"github.com/cplieger/forgeapi/v4/internal/codes"
)

// personConn is a connection with reserve 50 whose every answer reports
// remaining of 5000 on "core", placed there by one read, and the attempts
// Before saw after that read.
func personConn(t *testing.T, remaining string) (*Conn, func() int64, func() []Attempt) {
	t.Helper()
	var mu sync.Mutex
	var seen []Attempt
	hook := withAttemptHook(AttemptHook{Before: func(_ context.Context, a Attempt) error {
		mu.Lock()
		defer mu.Unlock()
		seen = append(seen, a)
		return nil
	}})
	c, sent := pooledConn(t, map[string][3]string{"/pulls": {"core", remaining, "5000"}}, 50, nil, hook)
	if err := personRead(t.Context(), c); err != nil {
		t.Fatalf("Setup: the read placing core at %s = %v, want it sent", remaining, err)
	}
	mu.Lock()
	seen = nil
	mu.Unlock()
	return c, func() int64 { return sent("/pulls") - 1 }, func() []Attempt {
		mu.Lock()
		defer mu.Unlock()
		return append([]Attempt(nil), seen...)
	}
}

func personRead(ctx context.Context, c *Conn) error {
	_, err := c.Do(Call(ctx, "ReadPR"), &Request{
		Op: "ReadPR", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead,
		Path: "/pulls", Row: Row{Name: "GET /pulls", Pool: "core", Estimate: 1},
	})
	return err
}

func personWrite(ctx context.Context, c *Conn) error {
	_, err := c.Do(Call(ctx, "MergePR"), &Request{
		Op: "MergePR", Method: http.MethodPut, Exchange: ExchangeWrite, Replay: ReplayNone,
		Path: "/pulls", Row: Row{Name: "PUT /pulls", Pool: "core", Estimate: 1},
	})
	return err
}

func TestAWriteOutsideAPersonsActionIsHeldAtTheReserve(t *testing.T) {
	c, sent, seen := personConn(t, "40")
	err := personWrite(t.Context(), c)
	var fe *Failure
	if !asError(err, &fe) || fe.Code != codes.ReserveHeld || fe.Status != 0 {
		t.Errorf("a write outside PersonAction at 40 under reserve 50 = %v, want %q with status 0", err, codes.ReserveHeld)
	}
	if got := sent(); got != 0 {
		t.Errorf("the instance saw %d write(s), want 0", got)
	}
	if got := len(seen()); got != 0 {
		t.Errorf("Before ran %d time(s), want 0: a held attempt is never offered", got)
	}
}

func TestAPersonsWriteIsSentOnceMarkedPersonAndWrite(t *testing.T) {
	c, sent, seen := personConn(t, "40")
	if err := personWrite(callmark.WithPersonAction(t.Context(), 0), c); err != nil {
		t.Fatalf("a write inside PersonAction(ctx, 0) at 40 under reserve 50 = %v, want it sent", err)
	}
	if got := sent(); got != 1 {
		t.Errorf("the instance saw %d write(s), want 1", got)
	}
	got := seen()
	if len(got) != 1 || !got[0].Person || !got[0].Write {
		t.Errorf("Before saw %+v, want one attempt with Person and Write both true", got)
	}
}

func TestAPersonsReadsPassTheReserveUpToItsBound(t *testing.T) {
	c, sent, seen := personConn(t, "40")
	action := callmark.WithPersonAction(t.Context(), 1)
	if err := personRead(action, c); err != nil {
		t.Errorf("the first read inside PersonAction(ctx, 1) at 40 under reserve 50 = %v, want it sent", err)
	}
	if err := personRead(action, c); !IsDeferred(err) {
		t.Errorf("the second read inside PersonAction(ctx, 1) = %v, want the deferral", err)
	}
	if got := sent(); got != 1 {
		t.Errorf("the instance saw %d read(s), want 1", got)
	}
	if got := seen(); len(got) != 1 || !got[0].Person || got[0].Write {
		t.Errorf("Before saw %+v, want one attempt with Person true and Write false", got)
	}
}

func TestAPersonsWriteIsHeldAtZero(t *testing.T) {
	c, sent, _ := personConn(t, "0")
	err := personWrite(callmark.WithPersonAction(t.Context(), 20), c)
	var fe *Failure
	if !asError(err, &fe) || fe.Code != codes.ReserveHeld {
		t.Errorf("a write inside PersonAction at remaining 0 = %v, want %q", err, codes.ReserveHeld)
	}
	if got := sent(); got != 0 {
		t.Errorf("the instance saw %d write(s), want 0", got)
	}
}

func TestAnAttemptOutsideAPersonsActionIsNotMarkedPerson(t *testing.T) {
	c, _, seen := personConn(t, "4000")
	if err := personWrite(t.Context(), c); err != nil {
		t.Fatalf("a write outside PersonAction at 4000 = %v, want it sent", err)
	}
	if got := seen(); len(got) != 1 || got[0].Person || !got[0].Write {
		t.Errorf("Before saw %+v, want one attempt with Person false and Write true", got)
	}
}

func TestAPreflightOutsideAPersonsActionIsHeldAtTheReserve(t *testing.T) {
	c, sent, _ := personConn(t, "40")
	req := &Request{
		Op: "MergePR", Method: http.MethodGet, Exchange: ExchangePreflight, Replay: ReplayRead,
		Path: "/pulls", Row: Row{Name: "GET /pulls", Pool: "core", Estimate: 1},
	}
	if _, err := c.Do(Preflights(Call(t.Context(), "MergePR"), 1), req); !IsDeferred(err) {
		t.Errorf("a preflight within its allowance outside PersonAction at 40 under reserve 50 = %v, want the deferral", err)
	}
	if _, err := c.Do(Preflights(Call(callmark.WithPersonAction(t.Context(), 0), "MergePR"), 1), req); err != nil {
		t.Errorf("the same preflight inside PersonAction(ctx, 0) = %v, want it sent", err)
	}
	if got := sent(); got != 1 {
		t.Errorf("the instance saw %d preflight(s), want 1", got)
	}
}

func TestAFoldedReadAtTheReserveIsHeldUnlessAPersonsBoundLasts(t *testing.T) {
	c, _ := placedAtReserve(t)
	if reason, ok := c.AdmitFold(t.Context(), "ReadPR"); ok || reason != PartialReserveHeld {
		t.Errorf("a folded read at the reserve with no mark = (%v, %v), want (%v, false): the governor held it, no instance throttled it", reason, ok, PartialReserveHeld)
	}
	if reason, ok := c.AdmitFold(callmark.WithPersonAction(t.Context(), 1), "ReadPR"); !ok {
		t.Errorf("a folded read at the reserve inside PersonAction(ctx, 1) = (%v, false), want it admitted", reason)
	}
	if reason, ok := c.AdmitFold(callmark.WithPersonAction(t.Context(), 0), "ReadPR"); ok || reason != PartialReserveHeld {
		t.Errorf("a folded read at the reserve inside PersonAction(ctx, 0) = (%v, %v), want (%v, false): the action has no read to pass it", reason, ok, PartialReserveHeld)
	}
}
