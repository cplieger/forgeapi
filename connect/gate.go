package connect

import (
	"context"
	"fmt"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
)

// gate refuses, where d keeps a saved secret of e, key's settled entry,
// before a transport is built: no saved record [ErrConnectionChanged], one
// whose secret does not open [ErrReconnectRequired], a kept credential of
// another form [ErrDraftInvalid], and one saved for another family,
// destination or grant [ErrSecretRetarget] unless caller authorised it. It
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
	case d.Keep.Credential && !keepable(&e.Record, d.Credential.App != nil):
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

// keepable reports whether a draft may keep rec's credential: an App
// installation's with the App key the consumer's settings hold, a token's
// with no key, since the record holds the token.
func keepable(rec *creds.Record, app bool) bool {
	if app {
		return rec.Kind == forgeapi.CredKindAppInstallation
	}
	return rec.Kind == forgeapi.CredKindStatic || rec.Kind == forgeapi.CredKindRotatingOAuth
}
