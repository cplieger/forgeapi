// Package observe holds the batch a credential operation captures its observer
// calls into, so a consumer's counter or log handler runs only after the
// operation has released every lock and custody it took, and may call any
// method of the library, the one that reported the event included.
package observe

import (
	"context"
	"sync"
)

// Batch is an ordered list of captured observer calls. The goroutine that made
// it delivers it; calls may be added from any goroutine the operation uses.
type Batch struct {
	calls     []func()
	mu        sync.Mutex
	delivered bool
}

// Add captures fn, or runs it at once where the batch was delivered already, so
// nothing a later call reports is lost or held past its own operation.
func (b *Batch) Add(fn func()) {
	b.mu.Lock()
	if b.delivered {
		b.mu.Unlock()
		fn()
		return
	}
	b.calls = append(b.calls, fn)
	b.mu.Unlock()
}

// Deliver runs the captured calls in order on the calling goroutine, holding no
// lock. A second Deliver runs nothing. A call that panics ends the delivery: the
// calls after it are not run.
func (b *Batch) Deliver() {
	b.mu.Lock()
	calls := b.calls
	b.calls, b.delivered = nil, true
	b.mu.Unlock()
	for _, fn := range calls {
		fn()
	}
}

type batchKey struct{}

// With answers ctx carrying b, so every observer call made under it is captured.
func With(ctx context.Context, b *Batch) context.Context {
	return context.WithValue(ctx, batchKey{}, b)
}

// Emit captures fn into the batch ctx carries, or runs it at once where ctx
// carries none.
func Emit(ctx context.Context, fn func()) {
	if b, ok := ctx.Value(batchKey{}).(*Batch); ok && b != nil {
		b.Add(fn)
		return
	}
	fn()
}
