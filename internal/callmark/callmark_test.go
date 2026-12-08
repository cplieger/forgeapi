package callmark

import (
	"sync"
	"sync/atomic"
	"testing"
)

// taken spends ctx's bound until it is refused, and reports how many reads it gave.
func taken(t *testing.T, take func() bool) int {
	t.Helper()
	n := 0
	for take() {
		n++
		if n > maxActionReads {
			t.Fatalf("the bound gave more than %d reads", maxActionReads)
		}
	}
	return n
}

func TestTheReadBoundIsClampedToZeroThroughTwenty(t *testing.T) {
	for _, test := range []struct {
		name string
		n    int
		want int
	}{
		{name: "negative", n: -3, want: 0},
		{name: "zero", n: 0, want: 0},
		{name: "one", n: 1, want: 1},
		{name: "two", n: 2, want: 2},
		{name: "twenty", n: 20, want: 20},
		{name: "fifty", n: 50, want: 20},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := WithPersonAction(t.Context(), test.n)
			if got := taken(t, func() bool { return TakeActionRead(ctx) }); got != test.want {
				t.Errorf("WithPersonAction(ctx, %d) gave %d reads, want %d", test.n, got, test.want)
			}
			if !IsPerson(ctx) {
				t.Errorf("IsPerson after WithPersonAction(ctx, %d) spent its bound = false, want the mark kept", test.n)
			}
			if ActionReadsLeft(ctx) {
				t.Errorf("ActionReadsLeft after the bound of %d was spent = true, want false", test.n)
			}
		})
	}
}

func TestANestedBoundCannotRaiseTheOuterOne(t *testing.T) {
	outer := WithPersonAction(t.Context(), 2)
	inner := WithPersonAction(outer, 15)
	if got := taken(t, func() bool { return TakeActionRead(inner) }); got != 2 {
		t.Errorf("WithPersonAction(WithPersonAction(ctx, 2), 15) gave %d reads, want 2", got)
	}
	if TakeActionRead(outer) {
		t.Error("the outer context gave a read after the nested one spent the bound, want one bound shared by both")
	}
}

func TestAContextWithNoMarkIsNoPersonAndGivesNoRead(t *testing.T) {
	if IsPerson(t.Context()) {
		t.Error("IsPerson on a context with no mark = true, want false")
	}
	if ActionReadsLeft(t.Context()) {
		t.Error("ActionReadsLeft on a context with no bound = true, want false")
	}
	if TakeActionRead(t.Context()) {
		t.Error("TakeActionRead on a context with no bound = true, want false")
	}
}

func TestTheReadBound_ConcurrentReadersShareIt(t *testing.T) {
	ctx := WithPersonAction(t.Context(), 5)
	var given atomic.Int64
	var wg sync.WaitGroup
	for range 40 {
		wg.Go(func() {
			if TakeActionRead(ctx) {
				given.Add(1)
			}
		})
	}
	wg.Wait()
	if got := given.Load(); got != 5 {
		t.Errorf("40 concurrent readers under a bound of 5 were given %d reads, want 5", got)
	}
}
