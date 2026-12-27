package creds

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/link"
	"github.com/cplieger/forgeapi/v3/internal/observe"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// saveTimeout bounds the save of a refresh's answer, which no caller's
// context ends: the answer is the only copy of the new pair.
const saveTimeout = 30 * time.Second

// Custody refreshes the credentials an app keeps, one refresh at a time for
// each key. An app builds one over its [Keeper] and uses it for the life of
// the process: a second one over the same rows could send one refresh token
// twice. Never call it, or a source of it, inside a transaction of the app's
// own store, since a refresh in flight waits for that store.
type Custody struct {
	keeper   Keeper
	logger   *slog.Logger
	lanes    map[string]*lane
	counters forgeapi.Counters
	mu       sync.Mutex
	closing  bool
}

// lane is one key's place in line. Whoever has the slot is the only one to
// refresh or change the key's row.
type lane struct {
	slot chan struct{}
	// owed is a refresh's answer the keeper has not saved yet, nil for none,
	// and sending a refresh in flight. Both are guarded by Custody.mu.
	owed *Record
	key  string
	// hold is guarded by slot.
	hold    unsettled
	sending bool
}

// unsettled is a refresh that settled nothing: the pair's binding, the error it
// answered, when, and the instant the next may be sent.
type unsettled struct {
	at, until time.Time
	failure   transport.Failure
	binding   int64
}

// holds reports whether no other refresh of rec may be sent at now.
func (h *unsettled) holds(rec *Record, now time.Time) bool {
	return h.binding == rec.Binding && now.Before(h.until)
}

// refusal is the held refresh's error with the wait left at now.
func (h *unsettled) refusal(now time.Time) error {
	f := h.failure
	f.RetryAfter = max(f.RetryAfter-now.Sub(h.at), h.until.Sub(now))
	return link.ErrorOf(&f)
}

// NewCustody builds the custody of k's credentials, reading and sending
// nothing. k must not be nil.
func NewCustody(k Keeper, opts ...Option) *Custody {
	c := &Custody{keeper: k, lanes: map[string]*lane{}}
	for _, opt := range opts {
		if opt != nil {
			opt.applyOption(c)
		}
	}
	return c
}

// Load answers key's entry as last saved. An invalid key answers
// [ErrRecordInvalid], and a Keeper's error is answered as it gave it.
func (c *Custody) Load(ctx context.Context, key string) (Entry, error) {
	if !validKey(key) {
		return Entry{}, ErrRecordInvalid
	}
	stored, present, err := c.keeper.Load(ctx, key)
	if err != nil {
		return Entry{}, err
	}
	return entryOf(&stored, present), nil
}

// Hold keeps every refresh of key from beginning until release is called. It
// first waits for one in flight, bounded by ctx, and saves what a refresh left
// unsaved. An app holds a key from the read of its row until the save or
// removal of it returned, so the pair it read is the last one the forge gave.
// A token that needs no refresh is handed out during a hold; one that does
// waits for release, so its holder never asks for it. A second release does
// nothing.
func (c *Custody) Hold(ctx context.Context, key string) (release func(), err error) {
	l, err := c.lane(key)
	if err != nil {
		return nil, err
	}
	if err := c.take(ctx, l); err != nil {
		return nil, err
	}
	var b observe.Batch
	defer b.Deliver()
	if _, err := c.settle(ctx, &b, l); err != nil {
		l.leave()
		return nil, err
	}
	return sync.OnceFunc(l.leave), nil
}

// Shutdown refuses every later refresh and hold with [ErrClosed], waits for
// those in flight and saves what a refresh left unsaved, each bounded by ctx.
// An app calls it before it closes its store. It answers an error where a new
// pair is still unsaved or a holder did not finish; calling it again tries
// again.
func (c *Custody) Shutdown(ctx context.Context) error {
	c.mu.Lock()
	c.closing = true
	lanes := slices.Collect(maps.Values(c.lanes))
	c.mu.Unlock()
	var b observe.Batch
	defer b.Deliver()
	var errs []error
	for _, l := range lanes {
		if err := l.enter(ctx); err != nil {
			errs = append(errs, err)
			continue
		}
		if _, err := c.settle(ctx, &b, l); err != nil {
			errs = append(errs, fmt.Errorf("creds: a renewed credential is not saved: %w", err))
		}
		l.leave()
	}
	return errors.Join(errs...)
}

// lane answers key's lane, made at its first use.
func (c *Custody) lane(key string) (*lane, error) {
	if !validKey(key) {
		return nil, ErrRecordInvalid
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closing {
		return nil, ErrClosed
	}
	l := c.lanes[key]
	if l == nil {
		l = &lane{slot: make(chan struct{}, 1), key: key}
		c.lanes[key] = l
	}
	return l, nil
}

// take is [lane.enter] for a call a Shutdown refuses.
func (c *Custody) take(ctx context.Context, l *lane) error {
	if err := l.enter(ctx); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closing {
		l.leave()
		return ErrClosed
	}
	return nil
}

// enter waits for the lane's slot, no longer than ctx allows.
func (l *lane) enter(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case l.slot <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (l *lane) leave() { <-l.slot }

// view is a key's entry with what its lane holds.
type view struct {
	owed    *Record
	entry   Entry
	sending bool
}

// view answers key's entry without waiting for its lane. The lane is read
// first, so a pair a refresh rotates meanwhile is never read as settled.
func (c *Custody) view(ctx context.Context, key string) (view, error) {
	var v view
	c.mu.Lock()
	if l := c.lanes[key]; l != nil {
		v.owed, v.sending = l.owed, l.sending
	}
	c.mu.Unlock()
	var err error
	v.entry, err = c.Load(ctx, key)
	return v, err
}

func (c *Custody) setSending(l *lane, sending bool, owed *Record) {
	c.mu.Lock()
	defer c.mu.Unlock()
	l.sending, l.owed = sending, owed
}

// update saves rec at key. False is a row that was replaced or removed, which
// a second read proves, so a keeper's wrong false drops no pair.
func (c *Custody) update(ctx context.Context, key string, rec *Record) (bool, error) {
	stored, err := rec.Stored()
	if err != nil {
		return false, err
	}
	ok, err := c.keeper.Update(ctx, key, stored)
	if ok || err != nil {
		return ok && err == nil, err
	}
	now, present, err := c.keeper.Load(ctx, key)
	switch {
	case err != nil:
		return false, err
	case present && now.Binding == rec.Binding:
		return false, errUpdateRefused
	}
	return false, nil
}

// settle saves what l's last refresh left unsaved, for the holder of its
// slot. It answers false where the row was replaced or removed, and then
// nothing is owed; an error leaves it owed.
func (c *Custody) settle(ctx context.Context, b *observe.Batch, l *lane) (bool, error) {
	c.mu.Lock()
	owed := l.owed
	c.mu.Unlock()
	if owed == nil {
		return true, nil
	}
	ok, err := c.update(ctx, l.key, owed)
	if err != nil {
		return false, err
	}
	c.setSending(l, false, nil)
	if !ok && owed.Usability == UsabilityUnmarked {
		family, instance := owed.Family.String(), owed.WebBaseURL
		c.log(b, func(log *slog.Logger) {
			log.Warn("forgeapi refreshed credential dropped: its connection was replaced during the refresh",
				"family", family, "instance", instance)
		})
	}
	return ok, nil
}

// outcome counts and logs, through b, one refresh of rec ending at reached:
// at Info where it reached CredValid, else at Warn naming failure.
func (c *Custody) outcome(b *observe.Batch, rec *Record, reached forgeapi.CredState, status int, failure string) {
	family, instance := rec.Family, rec.WebBaseURL
	if n := c.counters; n.RefreshOutcome != nil {
		b.Add(func() { n.RefreshOutcome(family, reached) })
	}
	level := slog.LevelWarn
	if reached == forgeapi.CredValid {
		level = slog.LevelInfo
	}
	c.log(b, func(log *slog.Logger) {
		log.Log(context.Background(), level, "forgeapi credential refresh", "family", family.String(), "instance", instance,
			"state", reached.String(), "status", status, "failure", failure)
	})
}

// log hands line the custody's logger through b.
func (c *Custody) log(b *observe.Batch, line func(*slog.Logger)) {
	logger := c.logger
	b.Add(func() {
		if logger == nil {
			logger = slog.Default()
		}
		line(logger)
	})
}
