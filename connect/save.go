package connect

import (
	"context"
	"crypto/hmac"
	"errors"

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

// writeAttempts bounds a commit's writes: a write that loses only to a
// token refresh is built again over the refreshed record, and one losing
// three times answers [ErrConnectionChanged] rather than spin.
const writeAttempts = 3

// save is one Save request past its preflight.
type save struct {
	c        *Connector
	caller   *Caller
	cand     *candidate
	ticket   *ticket
	settings creds.Settings
	key      string
	// attempted is the binding a write answered unacknowledged drew, and
	// failed is set once a write answered any error but a refresh in
	// flight: a device sign-in's handle keeps what an unknown outcome
	// rests on.
	attempted uint64
	failed    bool
	scope     [16]byte
}

// Save stores d under its key with settings, where ticket is the one
// [Connector.Check] answered for the same caller and draft and the key still
// holds the entry that check read, and answers the saved [Version]. Nothing
// reaches the forge before the authority, ticket and entry pass, and
// [Config].Commit's run checks them again. The same request sent after it
// landed answers its Version. A refusal is Check's, [ErrCapsInsufficient],
// [ErrConnectionBusy], [ErrGrantConsumed] for another request on a saved device
// sign-in, or [forgeapi.CodeStoreFailed] or [forgeapi.CodeOutcomeUnknown].
func (c *Connector) Save(ctx context.Context, caller Caller, d *Draft, ticket string, settings []byte) (Version, error) {
	v, err := c.save(ctx, &caller, d, ticket, settings)
	c.report(err)
	if err == nil {
		c.devices.endKey(d.Key)
	}
	return v, err
}

func (c *Connector) save(ctx context.Context, caller *Caller, d *Draft, ticket string, settings []byte) (Version, error) {
	if err := c.open(); err != nil {
		return Version{}, err
	}
	if err := ctx.Err(); err != nil {
		return Version{}, err
	}
	cand, err := c.candidateOf(caller, d)
	if err != nil {
		return Version{}, err
	}
	set, err := draftSettings(settings)
	if err != nil {
		return Version{}, err
	}
	err = c.authorize(ctx, caller)
	if err != nil {
		return Version{}, err
	}
	if cand.from == fromDevice {
		return c.saveDevice(ctx, caller, d, ticket, set, &cand)
	}
	s := &save{c: c, caller: caller, cand: &cand, key: d.Key, settings: set, scope: c.cfg.Store.Scope()}
	t, err := c.openTicket(ticket, s.scope, &cand)
	if err != nil {
		return Version{}, err
	}
	s.ticket = &t
	e, err := c.cfg.Store.LoadSettled(d.Key)
	if err != nil {
		return Version{}, readError(opSave, cand.target.family, err)
	}
	if !t.holds(s.scope, e) {
		return s.landed(&e)
	}
	err = gate(caller, d, &cand.target, &e)
	if err != nil {
		return Version{}, err
	}
	ck, account, err := c.read(ctx, opSave, d, &cand, &e)
	if err != nil {
		return Version{}, err
	}
	if err := c.require(ck.Caps.Grant.Support); err != nil {
		return Version{}, err
	}
	in := recordInput{secret: secretOf(d, &cand), account: account.Login, settings: set, target: cand.target, from: cand.from}
	return s.commit(ctx, &in)
}

// secretOf answers the record a supplied credential is saved from, and nil
// for a kept one, which the loaded record holds. An App installation's
// record holds no secret: its key is the consumer's settings'.
func secretOf(d *Draft, cand *candidate) *creds.Record {
	switch {
	case cand.from != fromPerson:
		return nil
	case d.Credential.App != nil:
		return &creds.Record{Kind: forgeapi.CredKindAppInstallation}
	}
	return &creds.Record{Kind: forgeapi.CredKindStatic, Token: d.Credential.Token}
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

// commit writes in's record inside Config.Commit. A write meeting a token
// refresh in flight leaves the commit, waits for the refresh holding
// nothing, and commits once more from the start; meeting one again is
// [ErrConnectionBusy].
func (s *save) commit(ctx context.Context, in *recordInput) (Version, error) {
	v, err := s.attempt(ctx, in)
	if !errors.Is(err, creds.ErrRefreshInFlight) {
		return v, err
	}
	if err = s.c.cfg.Store.AwaitRefresh(ctx, s.key); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return Version{}, ctxErr
		}
		return Version{}, storeError(opSave, in.target.family, err)
	}
	if v, err = s.attempt(ctx, in); errors.Is(err, creds.ErrRefreshInFlight) {
		return Version{}, ErrConnectionBusy
	}
	return v, err
}

// attempt runs one Config.Commit of the save, delivering the store's
// observer calls once it returned.
func (s *save) attempt(ctx context.Context, in *recordInput) (Version, error) {
	var v Version
	ev := &creds.Events{}
	defer ev.Deliver()
	out := s.c.commit(ctx, s.key, ev, func(ctx context.Context, store creds.Store) error {
		var err error
		v, err = s.write(ctx, store, in)
		return err
	})
	return v, s.c.settle(opSave, in.target.family, &out)
}

// write is a save's commit: it reads the key's settled entry, checks the
// caller's authority and the ticket's expiry as they stand now, and writes
// the record where the entry is still the one the ticket names, else
// answers as [save.landed] decides.
func (s *save) write(ctx context.Context, store creds.Store, in *recordInput) (Version, error) {
	family := in.target.family
	e, err := store.LoadSettled(s.key)
	if err != nil {
		return Version{}, loadError(opSave, family, err)
	}
	if err := s.c.authorize(ctx, s.caller); err != nil {
		return Version{}, err
	}
	if s.ticket.expired(s.c.now()) {
		return Version{}, ErrConnectionChanged
	}
	if !s.ticket.holds(s.scope, e) {
		return s.landed(&e)
	}
	for range writeAttempts {
		in.loaded = nil
		if e.Present {
			in.loaded = &e.Record
		}
		next, err := nextRecord(in)
		if err != nil {
			return Version{}, err
		}
		rec, ok, err := s.put(store, &e, &next)
		switch {
		case errors.Is(err, creds.ErrRefreshInFlight):
			return Version{}, err
		case err != nil:
			return Version{}, s.refused(&rec, err)
		case ok:
			return VersionOf(s.scope, rec), nil
		}
		if e, err = store.LoadSettled(s.key); err != nil {
			return Version{}, loadError(opSave, family, err)
		}
		if !s.ticket.holds(s.scope, e) {
			return Version{}, ErrConnectionChanged
		}
	}
	return Version{}, ErrConnectionChanged
}

// refused answers a write's refusal err as its outcome class, keeping the
// binding an unacknowledged write drew.
func (s *save) refused(rec *creds.Record, err error) error {
	s.failed = true
	if errors.Is(err, creds.ErrNotAcknowledged) {
		s.attempted = rec.Binding
	}
	return storeError(opSave, s.cand.target.family, err)
}

// put writes next over e: a Create at its absence, a Replace of its
// record.
func (s *save) put(store creds.Store, e *creds.Entry, next *creds.Record) (creds.Record, bool, error) {
	if e.Present {
		return store.Replace(s.key, e.Record, *next)
	}
	return store.Create(s.key, e.AbsentAt, *next)
}

// landed decides a save whose ticket's entry moved: where e's record holds
// exactly what this request asks, an earlier attempt or another tab saved
// it, and the save answers its Version; otherwise [ErrConnectionChanged].
// A supplied token is told by its print; an App installation's record
// holds no key, so its settings, where the consumer keeps the key, and its
// grant tell it. A kept credential is told by the binding the check read,
// or, after a retarget drew another, by the print of the secret it read.
func (s *save) landed(e *creds.Entry) (Version, error) {
	r, t, tg := &e.Record, s.ticket, &s.cand.target
	if !e.Present || r.Family != tg.family || r.Destination != tg.dest || r.GrantDigest != t.grant || !r.Settings.Equal(s.settings) {
		return Version{}, ErrConnectionChanged
	}
	same := false
	switch s.cand.from {
	case fromPerson:
		same = r.Kind == s.cand.kind && (r.Kind == forgeapi.CredKindAppInstallation || s.printed(r, t.cred))
	case fromStore:
		same = r.Kind == t.kind && (r.Binding == t.expected.binding || r.Kind != forgeapi.CredKindAppInstallation && s.printed(r, t.stored))
	case fromDevice:
		// A device save's resend is decided by [save.replay], so an entry
		// that moved under this attempt holds another write.
	}
	if !same {
		return Version{}, ErrConnectionChanged
	}
	return VersionOf(s.scope, *r), nil
}

// printed reports whether r's token carries print p, compared in
// constant time.
func (s *save) printed(r *creds.Record, p [32]byte) bool {
	q := s.c.tokenPrint(r.Kind, r.Token, r.RefreshToken, r.ClientID)
	return hmac.Equal(q[:], p[:])
}
