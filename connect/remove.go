package connect

import (
	"context"

	"github.com/cplieger/forgeapi/v3"
)

// Removed is what a removal did beyond the store.
type Removed struct {
	// Revoked is true where the forge ended the removed token, or answered
	// that it no longer authenticates.
	Revoked bool
}

// Remove hands the connection at key to run, the consumer's own removal, where
// its version is still v, as the person confirmed it; it then revokes the
// removed token at the forge, once, best effort. A key with no row is handed
// to run too, so a retry completes and a connection that lost its credential
// can go. A row of another version is [ErrConnectionChanged], an invalid key
// [ErrDraftInvalid]; else the authority hook's error, or what [Saving] says of
// run's error.
func (c *Connector) Remove(ctx context.Context, caller Caller, key string, v Version, run func(ctx context.Context, r *Removing) error) (Removed, error) {
	r := &Removing{Key: key, Caller: caller}
	err := c.remove(ctx, r, v, run)
	c.report(err)
	if err != nil {
		return Removed{}, err
	}
	c.devices.endKey(key)
	if r.Record.Kind == forgeapi.CredKindUnknown {
		return Removed{}, nil
	}
	return Removed{Revoked: c.revoke(context.WithoutCancel(ctx), r)}, nil
}

func (c *Connector) remove(ctx context.Context, r *Removing, v Version, run func(ctx context.Context, r *Removing) error) error {
	if err := c.open(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := c.authorize(ctx, &r.Caller); err != nil {
		return err
	}
	release, err := c.cfg.Custody.Hold(ctx, r.Key)
	if err != nil {
		return readError(opRemove, forgeapi.FamilyUnknown, err)
	}
	defer release()
	e, err := c.load(ctx, opRemove, r.Key, forgeapi.FamilyUnknown)
	if err != nil {
		return err
	}
	if r.Expected = bindingOf(&e); e.Present && r.Expected != v.binding {
		return ErrConnectionChanged
	}
	if e.Present && !e.Unopenable {
		r.Record = e.Record
	}
	if refused := c.authorize(ctx, &r.Caller); refused != nil {
		return refused
	}
	rec := r.Record
	err = consumerError(opRemove, rec.Family, run(ctx, r))
	r.Record = rec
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
