package transport

import (
	"testing"
	"time"
)

func foldConn(t *testing.T, clock *fakeClock, reads int, allowance time.Duration) *Conn {
	t.Helper()
	opts := testOptions()
	opts.Clock = clock.read
	return openConnWith(t, Config{WebBaseURL: "http://forge.example"}, opts,
		withStatusReadsPerInterval(reads), withStatusTimePerInterval(allowance))
}

func TestAFoldedReadPastTheCountCapWaitsForTheNextInterval(t *testing.T) {
	clock := newFakeClock()
	c := foldConn(t, clock, 2, time.Minute)
	for read := 1; read <= 2; read++ {
		if !c.AdmitFold() {
			t.Fatalf("AdmitFold() for read %d of 2 = false, want it admitted", read)
		}
	}
	if c.AdmitFold() {
		t.Fatal("AdmitFold() for read 3 of 2 = true, want it held to the next interval")
	}
	clock.advance(time.Minute)
	if !c.AdmitFold() {
		t.Error("AdmitFold() one minute into a one-minute interval = false, want it admitted: that minute began the next interval")
	}
}

func TestAFoldedReadIsNotSentOnceTheIntervalsClockIsSpent(t *testing.T) {
	c := foldConn(t, newFakeClock(), 10, time.Minute)
	if !c.AdmitFold() {
		t.Fatal("AdmitFold() for the first read = false, want it admitted")
	}
	c.SpendFold(time.Minute)
	if c.AdmitFold() {
		t.Error("AdmitFold() after a read that took the whole minute = true, want it held")
	}
}

func TestAFoldedReadIsAdmittedOnlyWhereItsMeasuredCostFitsTheIntervalLeft(t *testing.T) {
	clock := newFakeClock()
	c := foldConn(t, clock, 10, time.Minute)
	for read := 1; read <= 2; read++ {
		if !c.AdmitFold() {
			t.Fatalf("AdmitFold() for read %d = false, want it admitted", read)
		}
		c.SpendFold(10 * time.Second)
	}
	clock.advance(50 * time.Second)
	if !c.AdmitFold() {
		t.Error("AdmitFold() for a read costing 10s with 10s of the interval left = false, want it admitted: it fits exactly")
	}
	clock.advance(time.Second)
	if c.AdmitFold() {
		t.Error("AdmitFold() for a read costing 10s with 9s of the interval left = true, want it held")
	}
}

func TestAZeroClockAllowanceAdmitsNoFoldAndKeepsItsInterval(t *testing.T) {
	clock := newFakeClock()
	c := foldConn(t, clock, 1, 0)
	if c.AdmitFold() {
		t.Error("AdmitFold() under a zero clock allowance = true, want no fold admitted")
	}
	c = foldConn(t, clock, 0, time.Minute)
	if c.AdmitFold() {
		t.Error("AdmitFold() under a zero read cap = true, want no fold admitted")
	}
}

func TestTheRotationCursorIsWhereTheLastFoldStopped(t *testing.T) {
	c := foldConn(t, newFakeClock(), 1, time.Minute)
	if got := c.BudgetState().RotationCursor; got != "" {
		t.Fatalf("BudgetState().RotationCursor on a new connection = %q, want empty", got)
	}
	c.Rotate("abc:7")
	if got := c.BudgetState().RotationCursor; got != "abc:7" {
		t.Errorf("BudgetState().RotationCursor after Rotate(%q) = %q, want it", "abc:7", got)
	}
}
