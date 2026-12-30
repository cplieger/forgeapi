package forgewire

import (
	"cmp"
	"context"
	"errors"
	"time"

	"github.com/cplieger/forgeapi/v3"
)

// revokeTimeout bounds the revoke after a removal, while the key is held.
const revokeTimeout = 15 * time.Second

// Removed is what a removal did beyond the store.
type Removed struct {
	// Revoked is true where the forge ended the removed token, or answered
	// that it no longer authenticates.
	Revoked bool
}

// Remove hands the connection at key to run, the consumer's own removal, where
// its version is still v, as the person confirmed it; it then revokes the
// removed token at the forge, once, best effort. A ticket that was checked
// before it no longer saves a connection there. A key with no row is handed
// to run too, so a retry completes and a connection that lost its credential
// can go. A row of another version is [ErrConnectionChanged], an invalid key
// [ErrDraftInvalid]; else the authority hook's error, or what [Saving] says of
// run's error.
func (c *Connector) Remove(ctx context.Context, caller Caller, key string, v Version, run func(ctx context.Context, r *Removing) error) (Removed, error) {
	r := &removal{c: c, run: run}
	r.Key, r.Caller = key, caller
	revoked, err := r.remove(ctx, v)
	if fe, ok := errors.AsType[*forgeapi.Error](err); ok && fe.Code == forgeapi.CodeStoreFailed && c.removed.since(key, 0) {
		err = outcomeUnknown(opRemove, fe.Family, err)
	}
	c.report(err)
	return Removed{Revoked: revoked}, err
}

// removal is one Remove request.
type removal struct {
	c   *Connector
	run func(ctx context.Context, r *Removing) error
	Removing
}

func (r *removal) remove(ctx context.Context, v Version) (revoked bool, err error) {
	c := r.c
	if stopped := cmp.Or(c.open(), ctx.Err()); stopped != nil {
		return false, stopped
	}
	if refused := c.authorize(ctx, &r.Caller); refused != nil {
		return false, refused
	}
	release, err := c.cfg.Custody.Hold(ctx, r.Key)
	if err != nil {
		return false, readError(ctx, opRemove, forgeapi.FamilyUnknown, err)
	}
	defer release()
	e, err := c.load(ctx, opRemove, r.Key, forgeapi.FamilyUnknown)
	if err != nil {
		return false, err
	}
	if r.Expected = bindingOf(&e); e.Present && r.Expected != v.binding {
		return false, ErrConnectionChanged
	}
	if e.Present && !e.Unopenable {
		r.Record = e.Record
	}
	if refused := c.authorize(ctx, &r.Caller); refused != nil {
		return false, refused
	}
	handed := r.Removing
	err = r.settled(ctx, e.Present, r.run(ctx, &handed))
	if err == nil || errors.Is(err, ErrOutcomeUnknown) {
		c.removed.add(r.Key, c.now())
	}
	if err != nil {
		return false, err
	}
	c.devices.endKey(r.Key)
	if r.Record.Kind == forgeapi.CredKindUnknown {
		return false, nil
	}
	r.Connection, r.Reach = handed.Connection, handed.Reach
	// The key stays held, so a token saved again meanwhile is not the one
	// this ends.
	ending, cancel := context.WithTimeout(context.WithoutCancel(ctx), revokeTimeout)
	defer cancel()
	return c.revoke(ending, &r.Removing), nil
}

// settled answers err, the consumer's, as its class. A removal of unknown
// outcome whose row is gone did land.
func (r *removal) settled(ctx context.Context, present bool, err error) error {
	err = consumerError(opRemove, r.Record.Family, err)
	if !present || !errors.Is(err, ErrOutcomeUnknown) {
		return err
	}
	if e, unread := r.c.cfg.Custody.Load(ctx, r.Key); unread == nil && !e.Present {
		return nil
	}
	return err
}

// revokeAt is where r's credential is ended.
func revokeAt(r *Removing) forgeapi.Connection {
	if r.Connection.WebBaseURL == "" {
		return forgeapi.Connection{WebBaseURL: r.Record.WebBaseURL, Family: r.Record.Family}
	}
	conn := r.Connection
	conn.Credential, conn.Anonymous = nil, false
	return conn
}
