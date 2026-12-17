package transport

import (
	"context"
	"testing"
	"testing/synctest"
	"time"
)

func TestResendWait_doubles_with_equal_jitter_and_never_overflows(t *testing.T) {
	t.Parallel()
	for attempt := 1; attempt <= 5; attempt++ {
		ceiling := time.Second << (attempt - 1)
		seen := map[time.Duration]bool{}
		for range 200 {
			got := resendWait(time.Second, attempt)
			if got < ceiling/2 || got > ceiling {
				t.Fatalf("resendWait(1s, %d) = %v, want within [%v, %v]", attempt, got, ceiling/2, ceiling)
			}
			seen[got] = true
		}
		if attempt == 3 && len(seen) < 2 {
			t.Fatalf("resendWait(1s, 3) drew %d distinct waits in 200, want jitter", len(seen))
		}
	}
	for _, attempt := range []int{35, 64, 1000} {
		if got := resendWait(time.Second, attempt); got <= 0 {
			t.Fatalf("resendWait(1s, %d) = %v, want a positive wait", attempt, got)
		}
	}
}

func TestBackOff_refuses_a_wait_the_deadline_cannot_hold_without_sleeping(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		defer cancel()
		start := time.Now()
		if BackOff(ctx, time.Second, 1) {
			t.Fatal("BackOff(100ms deadline, 1s, 1) = true, want false")
		}
		if took := time.Since(start); took != 0 {
			t.Fatalf("BackOff took %v to refuse, want no time: it slept toward the deadline", took)
		}
	})
}
