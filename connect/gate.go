package connect

import (
	"fmt"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
)

// gate reads key's settled entry and, where d keeps a saved secret, refuses
// before a transport is built: no saved record [ErrConnectionChanged], one
// that opens under no key [ErrReconnectRequired], a kept credential of
// another form [ErrDraftInvalid], and one saved for another family,
// destination or grant [ErrSecretRetarget] unless caller authorised it. It
// compares with what the record holds, never a digest recomputed under
// today's options, so an option widened since the save is a retarget too.
func (c *Connector) gate(caller *Caller, d *Draft, t *target) (creds.Entry, error) {
	e, err := c.cfg.Store.LoadSettled(d.Key)
	if err != nil {
		return creds.Entry{}, err
	}
	if !d.Keep.any() {
		return e, nil
	}
	switch {
	case !e.Present:
		return creds.Entry{}, ErrConnectionChanged
	case e.Unopenable:
		return creds.Entry{}, ErrReconnectRequired
	case d.Keep.Credential && !keepable(&e.Record, d.Credential.App != nil):
		return creds.Entry{}, fmt.Errorf("%w: the kept credential is not of the saved connection's form", ErrDraftInvalid)
	case !t.heldBy(&e.Record) && !caller.Retarget:
		return creds.Entry{}, ErrSecretRetarget
	}
	return e, nil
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
