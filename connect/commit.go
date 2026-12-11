package connect

import (
	"context"
	"sync"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
)

// keyLocks is the per-key mutex a nil [Config].Commit runs fn under. An
// entry lives while a request holds or waits on it, so a removed key leaves
// nothing behind.
type keyLocks struct {
	held map[string]*keyLock
	mu   sync.Mutex
}

type keyLock struct {
	users int
	mu    sync.Mutex
}

func (l *keyLocks) lock(key string) func() {
	l.mu.Lock()
	if l.held == nil {
		l.held = map[string]*keyLock{}
	}
	k := l.held[key]
	if k == nil {
		k = &keyLock{}
		l.held[key] = k
	}
	k.users++
	l.mu.Unlock()
	k.mu.Lock()
	return func() {
		k.mu.Unlock()
		l.mu.Lock()
		k.users--
		if k.users == 0 {
			delete(l.held, key)
		}
		l.mu.Unlock()
	}
}

// committed is what one Commit call did: whether fn ran, fn's answer, and
// Commit's own.
type committed struct {
	fn     error
	commit error
	ran    bool
	misuse bool
}

// commit runs fn once through Config.Commit, or under key's own lock where
// Commit is nil, with store a view of the Store whose observer calls wait in
// ev. A run of fn after the first, or after Commit returned, answers
// [ErrCommitMisuse] and does nothing.
func (c *Connector) commit(ctx context.Context, key string, ev *creds.Events, fn func(ctx context.Context, store creds.Store) error) committed {
	var (
		mu       sync.Mutex
		out      committed
		returned bool
	)
	store := c.cfg.Store.Deferred(ev)
	once := func(ctx context.Context) error {
		mu.Lock()
		if out.ran || returned {
			out.misuse = true
			mu.Unlock()
			return ErrCommitMisuse
		}
		out.ran = true
		mu.Unlock()
		err := fn(ctx, store)
		mu.Lock()
		out.fn = err
		mu.Unlock()
		return err
	}
	var err error
	if c.cfg.Commit == nil {
		unlock := c.locks.lock(key)
		err = once(ctx)
		unlock()
	} else {
		err = c.cfg.Commit(ctx, once)
	}
	mu.Lock()
	defer mu.Unlock()
	returned = true
	out.commit = err
	return out
}

// settle answers what a commit's outcome is to its caller, logging what the
// consumer should see: fn's answer where it ran, whatever Commit answered
// after it; and Commit's own refusal as a store failure where fn never ran.
func (c *Connector) settle(op string, family forgeapi.Family, out *committed) error {
	if out.misuse {
		c.logger().Error("connect Commit ran its function twice or after it returned", "op", op, "family", family.String())
	}
	switch {
	case !out.ran:
		return c.storeFailed(op, family, out.commit, true)
	case out.fn == nil && out.commit != nil:
		c.logger().Warn("connect Commit answered an error after the write was acknowledged", "op", op, "family", family.String())
	}
	return out.fn
}
