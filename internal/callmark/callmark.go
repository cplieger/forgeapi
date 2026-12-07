// Package callmark holds the request-context mark the root package sets and the
// transport spends: the bound of reads one action may pass the mutation reserve
// with. The two packages cannot import each other, so the key lives here.
package callmark

import (
	"context"
	"sync/atomic"
)

// maxActionReads bounds one action's reads past the reserve, so a poller holding
// one long-lived marked context cannot spend the reserve its writes need.
const maxActionReads = 20

type actionKey struct{}

// WithActionReads gives ctx a bound of n reads, clamped to 1..[maxActionReads],
// shared by every request and goroutine under the returned context. A ctx that
// already carries a bound is returned unchanged, so a nested call cannot raise it.
func WithActionReads(ctx context.Context, n int) context.Context {
	if bound(ctx) != nil {
		return ctx
	}
	left := &atomic.Int64{}
	left.Store(int64(min(max(n, 1), maxActionReads)))
	return context.WithValue(ctx, actionKey{}, left)
}

// ActionReadsLeft reports whether ctx carries a bound with a read left in it.
func ActionReadsLeft(ctx context.Context) bool {
	left := bound(ctx)
	return left != nil && left.Load() > 0
}

// TakeActionRead spends one read of ctx's bound, and reports false where ctx
// carries none or it is spent.
func TakeActionRead(ctx context.Context) bool {
	left := bound(ctx)
	if left == nil {
		return false
	}
	for {
		n := left.Load()
		if n <= 0 {
			return false
		}
		if left.CompareAndSwap(n, n-1) {
			return true
		}
	}
}

// ReturnActionRead gives back one read [TakeActionRead] spent on a request
// that was never sent.
func ReturnActionRead(ctx context.Context) {
	if left := bound(ctx); left != nil {
		left.Add(1)
	}
}

func bound(ctx context.Context) *atomic.Int64 {
	left, _ := ctx.Value(actionKey{}).(*atomic.Int64)
	return left
}
