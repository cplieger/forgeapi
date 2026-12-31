package forgewire

import (
	"cmp"
	"context"
	"errors"
	"slices"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
)

const (
	opCheck       = "Check"
	opStartDevice = "StartDevice"
	opSave        = "Save"
	opRemove      = "Remove"
)

// ownOps are the operations whose errors forgewire builds itself.
var ownOps = []string{opCheck, opStartDevice, opSave, opRemove}

// save is one Save request.
type save struct {
	c      *Connector
	d      *Draft
	run    func(ctx context.Context, s *Saving) error
	device *handle
	// refused is why the draft's device sign-in cannot be saved now, which an
	// earlier attempt that landed outlives.
	refused error
	// sent is the ticket as the request has it, and ticket what it holds.
	sent   string
	cand   candidate
	caller Caller
	ticket ticket
}

// Save checks d again and hands it to run, the consumer's own save, where
// ticket is the one [Connector.Check] answered for the same caller and draft
// and the key still holds the row that check read. It answers the saved
// [Version]. No refresh of the key runs from the last read of its row until
// run returned, so the credential saved is the last one the forge gave.
// Nothing reaches the forge before the authority and the ticket pass. A
// refusal is Check's, [ErrCapsInsufficient], [ErrGrantConsumed] for another
// request on a saved device sign-in, or what [Saving] says of run's error.
func (c *Connector) Save(ctx context.Context, caller Caller, d *Draft, ticket string, run func(ctx context.Context, s *Saving) error) (Version, error) {
	s := &save{c: c, d: d, run: run, caller: caller, sent: ticket}
	v, err := s.save(ctx, ticket)
	if fe, ok := errors.AsType[*forgeapi.Error](err); ok && fe.Code == forgeapi.CodeStoreFailed && c.written.has(ticket) {
		err = outcomeUnknown(opSave, s.cand.target.family, err)
	}
	c.report(err)
	return v, err
}

func (s *save) save(ctx context.Context, value string) (Version, error) {
	c := s.c
	if err := c.open(); err != nil {
		return Version{}, err
	}
	if err := ctx.Err(); err != nil {
		return Version{}, err
	}
	cand, err := c.candidateOf(&s.caller, s.d)
	if err != nil {
		return Version{}, err
	}
	s.cand = cand
	if refused := c.authorize(ctx, &s.caller); refused != nil {
		return Version{}, refused
	}
	// What asks the forge ends in time, and the write never does by this limit.
	asking, cancel := context.WithTimeout(ctx, c.within)
	defer cancel()
	if cand.from == fromDevice {
		leave, ended := s.enterDevice(asking)
		if ended != nil {
			return Version{}, ended
		}
		defer leave()
	}
	if s.ticket, err = c.openTicket(value, &s.cand); err != nil {
		return Version{}, cmp.Or(s.refused, err)
	}
	if failed := c.renew(asking, opSave, s.d, &s.cand, &s.ticket); failed != nil {
		return Version{}, failed
	}
	release, err := c.cfg.Custody.Hold(asking, s.d.Key)
	if err != nil {
		return Version{}, readError(asking, opSave, cand.target.family, err)
	}
	defer release()
	v, err := s.held(ctx, asking)
	s.device.settle(v, err)
	return v, err
}

// enterDevice finds the draft's device sign-in and waits for another save of
// it, no longer than ctx allows. One that is gone, ended or not approved yet
// leaves its refusal for a save that finds no earlier attempt.
func (s *save) enterDevice(ctx context.Context) (leave func(), err error) {
	h, gone := s.c.devices.lookup(&s.caller, s.d.Credential.Device, s.c.now())
	if gone != nil {
		s.refused = gone
		return func() {}, nil
	}
	select {
	case h.saving <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	s.device, s.refused = h, h.refusal()
	return func() { <-h.saving }, nil
}

// held is the save while no refresh of its key runs. A row the save's own
// ticket names was written by an earlier attempt of the same request.
func (s *save) held(ctx, asking context.Context) (Version, error) {
	e, err := s.c.load(asking, opSave, s.d.Key, s.cand.target.family)
	if err != nil {
		return Version{}, err
	}
	in := &Saving{Expected: bindingOf(&e), Record: e.Record}
	if s.ticket.next != s.ticket.expected && in.Expected == s.ticket.next {
		err := s.write(ctx, in)
		if errors.Is(err, ErrNothingSaved) {
			// The credential stands already, whatever this attempt left.
			err = outcomeUnknown(opSave, s.cand.target.family, err)
		}
		return versionIf(err, in)
	}
	if s.ticket.next != s.ticket.expected {
		// The row shows that no earlier attempt landed.
		s.c.written.drop(s.sent)
	}
	if s.refused != nil {
		return Version{}, s.refused
	}
	if err := s.check(asking, &e, in); err != nil {
		return Version{}, err
	}
	return versionIf(s.write(ctx, in), in)
}

// versionIf answers the version in leaves, and none beside an error.
func versionIf(err error, in *Saving) (Version, error) {
	if err != nil {
		return Version{}, err
	}
	return VersionOf(in.Record.Binding), nil
}

// check reads at the forge what the credential can do, over e, the row the
// ticket was checked over, and sets in to what the save leaves there.
func (s *save) check(ctx context.Context, e *creds.Entry, in *Saving) error {
	if s.device != nil {
		rec, err := s.device.granted(opSave, s.d, &s.cand, e)
		if err != nil {
			return err
		}
		s.cand.granted = &rec
	}
	if in.Expected != s.ticket.expected || in.Expected == 0 && s.c.removed.since(s.d.Key, s.ticket.removals) {
		return ErrConnectionChanged
	}
	if err := s.c.retargetGate(ctx, &s.caller, s.d, &s.cand.target, e); err != nil {
		return err
	}
	ck, account, err := s.c.read(ctx, opSave, s.d, &s.cand, e)
	if err != nil {
		return err
	}
	if accountDigest(&account) != s.ticket.account {
		return ErrConnectionChanged
	}
	if lacking := s.c.require(ck.Caps.Grant.Support); lacking != nil {
		return lacking
	}
	if s.ticket.next == s.ticket.expected {
		return nil
	}
	if in.Record, err = s.next(&e.Record, &account); err != nil {
		return err
	}
	stored, err := in.Record.Stored()
	if err != nil {
		return storeFailed(opSave, s.cand.target.family, err, false)
	}
	in.Stored = &stored
	return nil
}

// write asks the caller's authority, the ticket's expiry and the device
// sign-in once more, since the check took its time, and runs the consumer's
// save. A new credential ends the key's other sign-ins, which started from
// the row it replaced.
func (s *save) write(ctx context.Context, in *Saving) error {
	if err := s.c.authorize(ctx, &s.caller); err != nil {
		return err
	}
	if s.ticket.expired(s.c.now()) {
		return ErrConnectionChanged
	}
	if in.Stored != nil && s.device != nil {
		if cancelled := s.device.refusal(); cancelled != nil {
			return cancelled
		}
	}
	in.Key, in.Caller, in.Connection, in.Reach = s.d.Key, s.caller, s.d.Connection, s.d.Reach
	err := consumerError(opSave, s.cand.target.family, s.run(ctx, in))
	if err == nil || errors.Is(err, ErrOutcomeUnknown) {
		s.c.written.add(s.sent, s.c.now())
	}
	if err == nil && in.Stored != nil {
		s.c.devices.endKey(s.d.Key)
	}
	return err
}

// next is the record a save writes over old: the person's or the device
// sign-in's credential, or old's own, its refresh token included, at another
// destination or for an account whose number or login old does not name; each
// under the ticket's new Binding.
func (s *save) next(old *creds.Record, account *forgeapi.Account) (creds.Record, error) {
	var from creds.Record
	switch {
	case s.cand.granted != nil:
		if from = *s.cand.granted; from.Destination != s.cand.target.dest {
			return creds.Record{}, ErrConnectionChanged
		}
	case s.cand.from == fromStore:
		from = *old
	case s.d.Credential.App != nil:
		app := s.d.Credential.App
		rec, err := creds.NewAppRecord(s.d.Connection, creds.AppCredential{ID: account.ID, Slug: account.Login, ClientID: app.Issuer, PEM: app.PEM}, s.c.options(s.d.Reach)...)
		if err != nil {
			return creds.Record{}, err
		}
		from = rec
	default:
		from.Kind, from.Token = forgeapi.CredKindStatic, s.d.Credential.Token
	}
	t := &s.cand.target
	from.Family, from.WebBaseURL, from.Destination = t.family, t.web, t.dest
	from.Account, from.AccountID, from.Binding, from.Scopes = account.Login, account.ID, s.ticket.next, slices.Clone(from.Scopes)
	return from, nil
}

// renew brings a kept token that stays at its destination up to date before
// its key is held, since a refresh waits for a hold. Every other credential
// is sent as it is, and so is a row t, the ticket of a save, was not checked
// over, which that save refuses.
func (c *Connector) renew(ctx context.Context, op string, d *Draft, cand *candidate, t *ticket) error {
	if cand.from != fromStore {
		return nil
	}
	e, err := c.load(ctx, op, d.Key, cand.target.family)
	if err != nil {
		return err
	}
	if !e.Present || e.Unopenable || e.Record.Kind == forgeapi.CredKindAppJWT || !cand.target.heldBy(&e.Record) || t != nil && bindingOf(&e) != t.expected {
		return nil
	}
	src, err := c.cfg.Custody.Source(d.Connection, d.Key, e.Record.Binding, c.options(d.Reach)...)
	if err == nil {
		_, err = src.Current(ctx)
	}
	return err
}

// load reads key's row ahead of any write of the request.
func (c *Connector) load(ctx context.Context, op, key string, family forgeapi.Family) (creds.Entry, error) {
	e, err := c.cfg.Custody.Load(ctx, key)
	if err != nil {
		return creds.Entry{}, readError(ctx, op, family, err)
	}
	return e, nil
}

// bindingOf is the Binding of e's row, 0 where there is none.
func bindingOf(e *creds.Entry) int64 {
	if !e.Present {
		return 0
	}
	return e.Record.Binding
}

func (c *Connector) authorize(ctx context.Context, caller *Caller) error {
	if c.cfg.Authorize == nil {
		return nil
	}
	if err := c.cfg.Authorize(ctx, caller.Principal); err != nil {
		return &authorityError{err: err}
	}
	return nil
}

// authorityError is a [Config].Authorize error, which a row answers by
// [ErrNotAuthorized] alone, never by a code or sentinel the hook's error
// carries.
type authorityError struct{ err error }

func (e *authorityError) Error() string { return "forgewire: Authorize: " + e.err.Error() }

func (e *authorityError) Unwrap() error { return e.err }

// require refuses where support, the check's grant answer, reads any
// [Config].Require grant as [forgeapi.SupportNo], naming each such grant.
func (c *Connector) require(support func(forgeapi.GrantCap) (forgeapi.Support, forgeapi.Evidence)) error {
	var missing []forgeapi.GrantCap
	for _, g := range c.cfg.Require {
		if s, _ := support(g); s == forgeapi.SupportNo {
			missing = append(missing, g)
		}
	}
	if missing != nil {
		return &MissingGrantsError{Grants: missing}
	}
	return nil
}

// settle moves h, nil for a save of another credential, by its save's answer:
// saved on success and ended where the row moved. Any other answer leaves it
// as it was, for the same request sent again.
func (h *handle) settle(v Version, err error) {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	switch {
	case err == nil:
		h.state, h.version, h.rec = handleSaved, v, creds.Record{}
	case errors.Is(err, ErrConnectionChanged) && h.state != handleSaved:
		h.endLocked(err)
	}
}
