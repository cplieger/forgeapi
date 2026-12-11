package observe

import (
	"slices"
	"sync"
	"testing"
)

func TestABatchDeliversInOrderOnce(t *testing.T) {
	var b Batch
	var got []int
	ctx := With(t.Context(), &b)
	for i := range 3 {
		Emit(ctx, func() { got = append(got, i) })
	}
	if len(got) != 0 {
		t.Fatalf("calls run before Deliver = %v, want none", got)
	}
	b.Deliver()
	b.Deliver()
	if want := []int{0, 1, 2}; !slices.Equal(got, want) {
		t.Errorf("delivered calls = %v, want %v once each", got, want)
	}
}

func TestABatchDeliveredRunsALaterCallAtOnce(t *testing.T) {
	var b Batch
	b.Deliver()
	ran := 0
	Emit(With(t.Context(), &b), func() { ran++ })
	if ran != 1 {
		t.Fatalf("a call added after Deliver ran %d times, want 1 at once", ran)
	}
	b.Deliver()
	if ran != 1 {
		t.Errorf("a second Deliver ran the late call again: %d runs, want 1", ran)
	}
}

func TestEmitWithoutABatchRunsAtOnce(t *testing.T) {
	ran := 0
	Emit(t.Context(), func() { ran++ })
	Emit(With(t.Context(), nil), func() { ran++ })
	if ran != 2 {
		t.Errorf("calls with no batch ran %d times, want 2 at once", ran)
	}
}

func TestACallMayUseTheBatchItWasDeliveredFrom(t *testing.T) {
	var b Batch
	ctx := With(t.Context(), &b)
	var got []string
	Emit(ctx, func() {
		got = append(got, "outer")
		Emit(ctx, func() { got = append(got, "inner") })
	})
	b.Deliver()
	if want := []string{"outer", "inner"}; !slices.Equal(got, want) {
		t.Errorf("a call emitting during delivery = %v, want %v", got, want)
	}
}

func TestAPanickingCallEndsTheDelivery(t *testing.T) {
	var b Batch
	ctx := With(t.Context(), &b)
	ran := false
	Emit(ctx, func() { panic("observer") })
	Emit(ctx, func() { ran = true })
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("Deliver recovered the observer's panic, want it to reach the caller")
			}
		}()
		b.Deliver()
	}()
	b.Deliver()
	if ran {
		t.Error("a call after the panicking one ran, want the delivery ended")
	}
}

func TestCallsMayBeAddedFromManyGoroutines(t *testing.T) {
	var b Batch
	ctx := With(t.Context(), &b)
	var mu sync.Mutex
	n := 0
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			Emit(ctx, func() { mu.Lock(); n++; mu.Unlock() })
		})
	}
	wg.Wait()
	b.Deliver()
	if n != 8 {
		t.Errorf("delivered %d calls, want 8", n)
	}
}
