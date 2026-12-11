package connect

import (
	"fmt"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
)

// gate refuses, where d keeps a saved secret of e, key's settled entry,
// before a transport is built: no saved record [ErrConnectionChanged], one
// that opens under no key [ErrReconnectRequired], a kept credential of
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

// keepable reports whether a draft may keep rec's credential: an App
// installation's with the App key the consumer's settings hold, a token's
// with no key, since the record holds the token.
func keepable(rec *creds.Record, app bool) bool {
	if app {
		return rec.Kind == forgeapi.CredKindAppInstallation
	}
	return rec.Kind == forgeapi.CredKindStatic || rec.Kind == forgeapi.CredKindRotatingOAuth
}
