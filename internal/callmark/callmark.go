// Package callmark holds the request-context mark the root package sets and the
// transport spends: a person's action, and the bound of plain reads that action
// may pass the mutation reserve with. The two packages cannot import each other,
// so the key lives here.
package callmark

import (
	"context"
	"sync/atomic"
)

// maxActionReads bounds one action's reads past the reserve, so a poller holding
// one long-lived marked context cannot spend the reserve its writes need.
const maxActionReads = 20

type actionKey struct{}

// WithPersonAction marks ctx as a person's action with a bound of reads, clamped
// to 0..[maxActionReads], shared by every request and goroutine under the
// returned context. A ctx that already carries the mark is returned unchanged, so
// a nested call cannot raise the bound.
func WithPersonAction(ctx context.Context, reads int) context.Context {
	if bound(ctx) != nil {
		return ctx
	}
	left := &atomic.Int64{}
	left.Store(int64(min(max(reads, 0), maxActionReads)))
	return context.WithValue(ctx, actionKey{}, left)
}

// IsPerson reports whether ctx carries a person's action, spent bound or not.
func IsPerson(ctx context.Context) bool {
	return bound(ctx) != nil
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
