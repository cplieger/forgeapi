package forgewire

import (
	"context"
	"fmt"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
)

// gate refuses, where d keeps a saved secret of e, key's row,
// before a transport is built: no saved record [ErrConnectionChanged], one
// whose secret does not open [ErrReconnectRequired], a kept credential of
// another form [ErrDraftInvalid], and one saved for another family
// or destination [ErrSecretRetarget] unless caller authorised it. It
// compares with what the record holds, never a digest recomputed under
// today's options, so an option widened since the save is a retarget too.
func gate(caller *Caller, d *Draft, t *target, e *creds.Entry) error {
	if !d.Keep.any() {
		return nil
	}
	switch {
	case !e.Present:
		return ErrConnectionChanged
	case e.Unopenable:
		return ErrReconnectRequired
	case d.Keep.Credential && !keepable(&e.Record):
		return fmt.Errorf("%w: the kept credential is not of the saved connection's form", ErrDraftInvalid)
	case !t.heldBy(&e.Record) && !caller.Retarget:
		return ErrSecretRetarget
	}
	return nil
}

// retargetGate runs [gate] for a check or a device start and, where the
// person's word let a kept secret go to a new destination, asks
// [Config].Authorize too: sending a saved secret elsewhere takes the
// authority a save of it takes. Save asks it in its own preflight.
func (c *Connector) retargetGate(ctx context.Context, caller *Caller, d *Draft, t *target, e *creds.Entry) error {
	if err := gate(caller, d, t, e); err != nil {
		return err
	}
	if d.Keep.any() && !t.heldBy(&e.Record) {
		return c.authorize(ctx, caller)
	}
	return nil
}

// keepable reports whether rec holds a credential a draft may keep.
func keepable(rec *creds.Record) bool {
	switch rec.Kind {
	case forgeapi.CredKindStatic, forgeapi.CredKindRotatingOAuth, forgeapi.CredKindAppJWT:
		return true
	}
	return false
}
