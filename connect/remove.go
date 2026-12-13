package connect

import (
	"context"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
)

// Removed is what a removal did beyond the store.
type Removed struct {
	// Revoked is true where the forge ended the removed token, or answered
	// that it no longer authenticates.
	Revoked bool
}

// Remove removes the connection at key where its version is still v, as the
// person confirmed it, asking the caller's authority before any read and again
// inside [Config].Commit; it then revokes the removed token at the forge, once,
// best effort. An absence left by v's record or a later one answers success
// with Revoked false and nothing sent, so a retry completes. Any other entry
// is [ErrConnectionChanged], a version naming no saved state [ErrVersionInvalid],
// a key the store refuses [ErrDraftInvalid]; else the authority hook's error,
// [forgeapi.CodeStoreFailed] or [forgeapi.CodeOutcomeUnknown].
func (c *Connector) Remove(ctx context.Context, caller Caller, key string, v Version) (Removed, error) {
	r := &removal{c: c, caller: &caller, key: key, v: v, scope: c.cfg.Store.Scope()}
	err := c.remove(ctx, r)
	c.report(err)
	if err != nil {
		return Removed{}, err
	}
	c.devices.endKey(key)
	if r.removed == nil {
		return Removed{}, nil
	}
	return Removed{Revoked: c.revoke(context.WithoutCancel(ctx), r.removed)}, nil
}

func (c *Connector) remove(ctx context.Context, r *removal) error {
	if err := c.open(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.v.binding == 0 || r.v.settingsRevision == 0 {
		return ErrVersionInvalid
	}
	if err := c.authorize(ctx, r.caller); err != nil {
		return err
	}
	ev := &creds.Events{}
	defer ev.Deliver()
	out := c.commit(ctx, r.key, ev, r.commit)
	return c.settle(opRemove, r.family, &out)
}

// removal is one Remove request inside its commit; family is the loaded
// record's, for the outcome's log line, and removed the record this request
// removed.
type removal struct {
	c       *Connector
	caller  *Caller
	removed *creds.Record
	key     string
	v       Version
	family  forgeapi.Family
	scope   [16]byte
}

func (r *removal) commit(ctx context.Context, store creds.Store) error {
	e, err := store.LoadSettled(r.key)
	if err != nil {
		return loadError(opRemove, r.family, err)
	}
	if e.Present {
		r.family = e.Record.Family
	}
	if err := r.c.authorize(ctx, r.caller); err != nil {
		return err
	}
	for range writeAttempts {
		switch {
		case !e.Present && r.v.scope == r.scope && e.AbsentAt >= r.v.binding:
			return nil
		case !e.Present || VersionOf(r.scope, e.Record) != r.v:
			return ErrConnectionChanged
		}
		ok, err := store.Remove(r.key, e.Record)
		switch {
		case err != nil:
			return storeError(opRemove, r.family, err)
		case ok:
			r.removed = &e.Record
			return nil
		}
		if e, err = store.LoadSettled(r.key); err != nil {
			return loadError(opRemove, r.family, err)
		}
	}
	return ErrConnectionChanged
}
