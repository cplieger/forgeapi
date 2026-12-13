package connect

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"errors"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
)

// saveDevice saves the record d's sign-in granted. It holds the handle's
// save lock for the whole save, so of two requests on one handle the
// second reads what the first did: the same request answers the same
// Version, another [forgeapi.CodeGrantConsumed].
func (c *Connector) saveDevice(ctx context.Context, caller *Caller, d *Draft, ticket string, set creds.Settings, cand *candidate) (Version, error) {
	h, err := c.devices.lookup(caller, d.Credential.Device, c.now())
	if err != nil {
		return Version{}, err
	}
	h.saving.Lock()
	defer h.saving.Unlock()
	digest := c.requestDigest(caller, d.Key, h.id, ticket, set)
	s := &save{c: c, caller: caller, cand: cand, key: d.Key, settings: set, scope: c.cfg.Store.Scope()}
	if v, again, refused := s.replay(h, digest); !again {
		return v, refused
	}
	v, err := s.device(ctx, d, ticket, h)
	return v, h.settle(s, digest, v, err)
}

// requestDigest is the HMAC under the Connector's key of one device save
// request: who sends it, the key, the handle, the ticket and the
// settings' canonical form, so a retry spelling the settings differently
// is the same request.
func (c *Connector) requestDigest(caller *Caller, key, id, ticket string, set creds.Settings) [32]byte {
	h := hmac.New(sha256.New, c.k[:])
	for _, f := range []string{caller.Principal, caller.Session, key, id, ticket, string(set.Reveal())} {
		writeField(h, f)
	}
	return [32]byte(h.Sum(nil))
}

// replay answers a request on a handle past its grant: a pending or ended
// handle its refusal, a saved one the same request's Version, and an
// unknown outcome decided from the key's settled entry: landed where it
// holds the binding the write drew, which no other write of the store
// draws, with the request's settings, since a later save under that
// binding changes only them. It answers again true where the save is to
// run, the handle granted.
func (s *save) replay(h *handle, digest [32]byte) (Version, bool, error) {
	h.mu.Lock()
	state, family := h.state, h.family
	switch {
	case state == handlePolling:
		h.mu.Unlock()
		return Version{}, false, ErrDevicePending
	case state == handleEnded:
		err := h.end
		h.mu.Unlock()
		return Version{}, false, err
	case state == handleSaved && digest == h.digest:
		v := h.version
		h.mu.Unlock()
		return v, false, nil
	case state == handleSaved, state == handleUnknown && digest != h.digest:
		h.mu.Unlock()
		return Version{}, false, grantConsumed(opSave, family)
	}
	h.mu.Unlock()
	if state == handleGranted {
		return Version{}, true, nil
	}
	e, err := s.c.cfg.Store.LoadSettled(s.key)
	if err != nil {
		return Version{}, false, loadError(opSave, family, err)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.state != handleUnknown {
		return Version{}, false, h.end
	}
	if e.Present && e.Record.Binding == h.attempted && e.Record.Settings.Equal(s.settings) {
		h.state, h.version, h.rec = handleSaved, VersionOf(s.scope, e.Record), creds.Record{}
		return h.version, false, nil
	}
	h.state = handleGranted
	return Version{}, true, nil
}

// device runs a granted handle's save: the ticket, the sign-in's key,
// destination and entry, the gate and the credential's own check, then the
// commit of the granted record.
func (s *save) device(ctx context.Context, d *Draft, ticket string, h *handle) (Version, error) {
	t, err := s.c.openTicket(ticket, s.scope, s.cand)
	if err != nil {
		return Version{}, err
	}
	s.ticket = &t
	e, err := s.c.cfg.Store.LoadSettled(s.key)
	if err != nil {
		return Version{}, readError(opSave, s.cand.target.family, err)
	}
	rec, err := h.granted(opSave, d, s.cand, e)
	if err != nil {
		return Version{}, err
	}
	s.cand.granted, s.cand.kind = &rec, rec.Kind
	err = gate(s.caller, d, &s.cand.target, &e)
	if err != nil {
		return Version{}, err
	}
	ck, account, err := s.c.read(ctx, opSave, d, s.cand, &e)
	if err != nil {
		return Version{}, err
	}
	err = s.c.require(ck.Caps.Grant.Support)
	if err != nil {
		return Version{}, err
	}
	in := recordInput{secret: &rec, account: account.Login, settings: s.settings, target: s.cand.target, from: fromDevice}
	return s.commit(ctx, &in)
}

// settle moves h by its save's answer and answers the save's: saved on success; ended where the entry moved or the store is
// lost; unknown, holding the binding the write drew, where its outcome is
// not proven; granted where nothing was written. An unknown outcome whose
// write drew no binding has nothing a retry could match, so it ends the
// handle and answers [ErrConnectionChanged].
func (h *handle) settle(s *save, digest [32]byte, v Version, err error) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	fe, _ := errors.AsType[*forgeapi.Error](err)
	switch {
	case err == nil:
		h.state, h.version, h.digest, h.rec = handleSaved, v, digest, creds.Record{}
	case errors.Is(err, ErrConnectionChanged), fe != nil && fe.Code == forgeapi.CodeStoreFailed && !fe.Retryable:
		h.endLocked(err)
	case fe != nil && fe.Code == forgeapi.CodeOutcomeUnknown && s.failed:
		if s.attempted == 0 {
			h.endLocked(ErrConnectionChanged)
			return ErrConnectionChanged
		}
		h.state, h.digest, h.attempted = handleUnknown, digest, s.attempted
	}
	return err
}
