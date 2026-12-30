package forgewire

import (
	"cmp"
	"context"
	"errors"
	"strconv"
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
// removed token at the forge, once, best effort: what a sign-in brought, and what a
// person made only where run set [Removing.EndToken]. A ticket that was checked
// before it no longer saves a connection there. A key with no row is handed
// to run too, so a retry completes and a connection that lost its credential
// can go. A row of another version is [ErrConnectionChanged], an invalid key
// [ErrDraftInvalid]; else the authority hook's error, or what [Saving] says of
// run's error.
func (c *Connector) Remove(ctx context.Context, caller Caller, key string, v Version, run func(ctx context.Context, r *Removing) error) (Removed, error) {
	r := &removal{c: c, run: run}
	r.Key, r.Caller = key, caller
	revoked, err := r.remove(ctx, v)
	if fe, ok := errors.AsType[*forgeapi.Error](err); ok && fe.Code == forgeapi.CodeStoreFailed && c.written.has(removalOf(key, v)) {
		err = outcomeUnknown(opRemove, fe.Family, err)
	}
	c.report(err)
	return Removed{Revoked: revoked}, err
}

// removalOf names the removal of v at key among the requests that wrote.
func removalOf(key string, v Version) string { return strconv.FormatInt(v.binding, 10) + " " + key }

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
	if e.Present {
		// The row shows that no earlier attempt landed.
		c.written.drop(removalOf(r.Key, v))
	}
	if e.Present && !e.Unopenable {
		r.Record = e.Record
	}
	if refused := c.authorize(ctx, &r.Caller); refused != nil {
		return false, refused
	}
	handed := r.Removing
	err = r.settled(ctx, e.Present, r.run(ctx, &handed))
	r.note(e.Present, v, err)
	if err != nil {
		return false, err
	}
	c.devices.endKey(r.Key)
	if r.Record.Kind == forgeapi.CredKindUnknown {
		return false, nil
	}
	r.Connection, r.Reach, r.EndToken = handed.Connection, handed.Reach, handed.EndToken
	// The key stays held, so a token saved again meanwhile is not the one
	// this ends.
	ending, cancel := context.WithTimeout(context.WithoutCancel(ctx), revokeTimeout)
	defer cancel()
	return c.revoke(ending, &r.Removing), nil
}

// note remembers a removal of v that went through or may have.
func (r *removal) note(present bool, v Version, err error) {
	if err != nil && !errors.Is(err, ErrOutcomeUnknown) {
		return
	}
	now := r.c.now()
	r.c.written.add(removalOf(r.Key, v), now)
	// Without a row, the connection of a version that had one is gone already, so
	// the request was sent again.
	if present || v.binding == 0 {
		r.c.removed.add(r.Key, now)
	}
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
