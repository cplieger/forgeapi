package creds

import "github.com/cplieger/forgeapi/v3/internal/observe"

// Events holds the observer calls (counters and log lines) of operations made
// through a [FileStore.Deferred] or [DeviceGrant.Deferred] view, for the
// caller to deliver once it holds no lock of its own. An Events never
// delivered drops its calls. The zero value is ready to use, and it is safe
// for concurrent use.
type Events struct{ b observe.Batch }

// Deliver runs the captured calls in order on the calling goroutine. A second
// Deliver runs nothing, and an operation made through a view of a delivered
// Events delivers its own calls at its return. A call that panics ends the
// delivery: the calls after it are not run.
func (e *Events) Deliver() { e.b.Deliver() }

// take holds an operation's batch for Deliver, or delivers it at once where
// Deliver ran already.
func (e *Events) take(b *observe.Batch) { e.b.Add(b.Deliver) }
