package connect

import (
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

// connectOps are the operations whose errors connect builds itself.
var connectOps = []string{opCheck, opStartDevice, opSave, opRemove}

// save is one Save request.
type save struct {
	c      *Connector
	d      *Draft
	run    func(ctx context.Context, s *Saving) error
	device *handle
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
	s := &save{c: c, d: d, run: run, caller: caller}
	v, err := s.save(ctx, ticket)
	c.report(err)
	if err == nil {
		c.devices.endKey(d.Key)
	}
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
	if cand.from == fromDevice {
		h, unknown := c.devices.lookup(&s.caller, s.d.Credential.Device, c.now())
		if unknown != nil {
			return Version{}, unknown
		}
		h.saving.Lock()
		defer h.saving.Unlock()
		if refused := h.refusal(); refused != nil {
			return Version{}, refused
		}
		s.device = h
	}
	if s.ticket, err = c.openTicket(value, &s.cand); err != nil {
		return Version{}, err
	}
	if failed := c.renew(ctx, opSave, s.d, &s.cand); failed != nil {
		return Version{}, failed
	}
	release, err := c.cfg.Custody.Hold(ctx, s.d.Key)
	if err != nil {
		return Version{}, readError(opSave, cand.target.family, err)
	}
	defer release()
	v, err := s.held(ctx)
	s.device.settle(v, err)
	return v, err
}

// held is the save while no refresh of its key runs. A row the save's own
// ticket names was written by an earlier attempt of the same request.
func (s *save) held(ctx context.Context) (Version, error) {
	e, err := s.c.load(ctx, opSave, s.d.Key, s.cand.target.family)
	if err != nil {
		return Version{}, err
	}
	in := &Saving{Expected: bindingOf(&e), Record: e.Record}
	if s.ticket.next == s.ticket.expected || in.Expected != s.ticket.next {
		if err := s.check(ctx, &e, in); err != nil {
			return Version{}, err
		}
	}
	return s.write(ctx, in)
}

// check reads at the forge what the credential can do, over e, the row the
// ticket was checked over, and sets in to what the save leaves there.
func (s *save) check(ctx context.Context, e *creds.Entry, in *Saving) error {
	if s.device != nil {
		rec, err := s.device.granted(opSave, s.d, &s.cand, e)
		if err != nil {
			return err
		}
		s.cand.granted, s.cand.kind = &rec, rec.Kind
	}
	if in.Expected != s.ticket.expected {
		return ErrConnectionChanged
	}
	if err := gate(&s.caller, s.d, &s.cand.target, e); err != nil {
		return err
	}
	ck, account, err := s.c.read(ctx, opSave, s.d, &s.cand, e)
	if err != nil {
		return err
	}
	if lacking := s.c.require(ck.Caps.Grant.Support); lacking != nil {
		return lacking
	}
	if s.cand.from == fromStore && s.cand.target.heldBy(&e.Record) {
		return nil
	}
	if in.Record, err = s.next(&e.Record, account.Login); err != nil {
		return err
	}
	stored, err := in.Record.Stored()
	if err != nil {
		return storeFailed(opSave, s.cand.target.family, err, false)
	}
	in.Stored = &stored
	return nil
}

// write asks the caller's authority and the ticket's expiry once more, since
// the check took its time, and runs the consumer's save.
func (s *save) write(ctx context.Context, in *Saving) (Version, error) {
	if err := s.c.authorize(ctx, &s.caller); err != nil {
		return Version{}, err
	}
	if s.ticket.expired(s.c.now()) {
		return Version{}, ErrConnectionChanged
	}
	in.Key, in.Caller, in.Connection = s.d.Key, s.caller, s.d.Connection
	if err := consumerError(opSave, s.cand.target.family, s.run(ctx, in)); err != nil {
		return Version{}, err
	}
	return VersionOf(in.Record.Binding), nil
}

// next is the record a save writes over old: the person's or the device
// sign-in's credential, or old's own at another destination, its refresh
// token included, each under the ticket's new Binding.
func (s *save) next(old *creds.Record, account string) (creds.Record, error) {
	var from creds.Record
	switch {
	case s.cand.granted != nil:
		if from = *s.cand.granted; from.Destination != s.cand.target.dest {
			return creds.Record{}, ErrConnectionChanged
		}
	case s.cand.from == fromStore:
		from = *old
	case s.d.Credential.App != nil:
		from.Kind = forgeapi.CredKindAppInstallation
	default:
		from.Kind, from.Token = forgeapi.CredKindStatic, s.d.Credential.Token
	}
	t := &s.cand.target
	from.Family, from.WebBaseURL, from.Destination, from.GrantDigest = t.family, t.web, t.dest, t.grant
	from.Account, from.Binding, from.Scopes = account, s.ticket.next, slices.Clone(from.Scopes)
	return from, nil
}

// renew brings a kept token that stays at its destination up to date before
// its key is held, since a refresh waits for a hold. Every other credential
// is sent as it is.
func (c *Connector) renew(ctx context.Context, op string, d *Draft, cand *candidate) error {
	if cand.from != fromStore || d.Credential.App != nil {
		return nil
	}
	e, err := c.load(ctx, op, d.Key, cand.target.family)
	if err != nil {
		return err
	}
	if !e.Present || e.Unopenable || !cand.target.heldBy(&e.Record) {
		return nil
	}
	src, err := c.cfg.Custody.Source(d.Connection, d.Key, e.Record.Binding, c.cfg.ClientOptions...)
	if err == nil {
		_, err = src.Current(ctx)
	}
	return err
}

// load reads key's row ahead of any write of the request.
func (c *Connector) load(ctx context.Context, op, key string, family forgeapi.Family) (creds.Entry, error) {
	e, err := c.cfg.Custody.Load(ctx, key)
	if err != nil {
		return creds.Entry{}, readError(op, family, err)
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

func (e *authorityError) Error() string { return "connect: Authorize: " + e.err.Error() }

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
