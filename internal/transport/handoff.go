package transport

import (
	"context"
	"sync"
)

// handoff hands the consumer's gate its bootstrap once the client's pending
// quota becomes known (FA §4.5 "How a client learns its quota"). A Before on
// the known quota waits until no Before carrying the pending quota runs, so
// every reservation a gate makes on the pending binding is recorded before
// the merge; then Befores run one at a time, each carrying the pending quota
// in [Attempt.Joined], until one has returned, whatever it answered.
type handoff struct {
	changed chan struct{}
	pending int
	mu      sync.Mutex
	busy    bool
	done    bool
}

// enter sets a's Quota and Joined for the Before about to run, waiting
// under ctx while the handoff holds it back, and answers the leave the
// caller runs once that Before has returned. A wait cut short answers
// ctx's error, and the caller calls no Before.
func (h *handoff) enter(ctx context.Context, g *governor, a *Attempt) (func(), error) {
	for {
		h.mu.Lock()
		b := g.bound.Load()
		switch {
		case b.quota.Kind == QuotaPending:
			h.pending++
			h.mu.Unlock()
			a.Quota = b.quota
			return h.leavePending, nil
		case b.from == (Quota{}) || h.done:
			h.mu.Unlock()
			a.Quota = b.quota
			return func() {}, nil
		case h.pending == 0 && !h.busy:
			h.busy = true
			h.mu.Unlock()
			a.Quota, a.Joined = b.quota, b.from
			return h.leaveJoined, nil
		}
		if h.changed == nil {
			h.changed = make(chan struct{})
		}
		wake := h.changed
		h.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-wake:
		}
	}
}

func (h *handoff) leavePending() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.pending--
	h.wake()
}

func (h *handoff) leaveJoined() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.busy, h.done = false, true
	h.wake()
}

func (h *handoff) wake() {
	if h.changed != nil {
		close(h.changed)
		h.changed = nil
	}
}
