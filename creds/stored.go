package creds

import (
	"context"
	"errors"
	"log/slog"
	"runtime"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/link"
	"github.com/cplieger/forgeapi/v3/internal/observe"
	"github.com/cplieger/forgeapi/v3/internal/transport"
	"github.com/cplieger/go/masked"
)

// maxTurns bounds how often one Token reads the record again after a write
// by someone else replaced it during that Token's refresh.
const maxTurns = 2

const (
	opToken       = "Token"
	opStoredToken = "StoredToken"

	textStoreFailed     = "the credential store failed"
	textGone            = "the stored record is gone"
	textOtherConnection = "the stored record is for another connection"
	textUnopenable      = "the stored credential does not open under the store's keys for this record"
	textSpent           = "the stored credential is spent: the issuer replaced it with one no store can hold"
	textRefusedGrant    = "the issuer refused a refresh of the stored credential"
	textExpired         = "the stored token has expired"
	textKind            = "the stored record is not a credential a stored source serves"
	textLapsed          = "the refresh token is past its own expiry"
	textRefreshing      = "the stored credential is being refreshed"
	textUnreleased      = "a stopped process left a refresh of the stored credential, which the next Token sends again"
	textHeld            = "a refresh of the stored credential waits to be stored"
	textDueExpired      = "the stored token has expired and its refresh is due"
	textReplaced        = "the stored credential was replaced during each refresh of it"
	textNotStored       = "the refreshed credential could not be stored"
	textPlaintext       = "a refresh is sent over https only"
	textNoGrant         = "the family has no refresh grant"
)

// StoredSource is the [forgeapi.CredentialSource] of one stored connection,
// and a [forgeapi.BoundSource] and [forgeapi.Acquirer]. Every Token,
// StoredToken, State and Acquire reads the record through the store's
// custody and refuses, before any token, one whose Binding, Destination,
// WebBaseURL or Family is not this source's. A due record is refreshed under
// a claim the store commits before the refresh is sent, so no two refreshes
// of a record run at once. It is safe for concurrent use.
type StoredSource struct {
	store       Store
	unrefreshed error
	issuer      *issuer
	key         string
	identity    string
	destination string
	want        forgeapi.Destination
	atRest      DestinationDigest
	binding     uint64
	family      forgeapi.Family
}

var (
	_ forgeapi.CredentialSource = (*StoredSource)(nil)
	_ forgeapi.BoundSource      = (*StoredSource)(nil)
	_ forgeapi.Acquirer         = (*StoredSource)(nil)
)

// NewStoredSource builds the source of the record at key in store, saved at
// binding, for conn under opts, sending nothing. Its Destination is
// [forgeapi.DestinationOf](conn, opts...), whose refusal it answers; a conn
// setting Credential, Anonymous or no Family answers
// [forgeapi.CodeConnectionInvalid], an invalid key or zero binding
// [ErrRecordInvalid]. A wrapper forwards Destination, or Open skips its check.
func NewStoredSource(conn forgeapi.Connection, store Store, key string, binding uint64, opts ...forgeapi.Option) (*StoredSource, error) {
	switch {
	case conn.Credential != nil || conn.Anonymous:
		return nil, link.ErrorOf(transport.Local(forgeapi.CodeConnectionInvalid, "a credential's own connection sets neither Credential nor Anonymous"))
	case conn.Family != forgeapi.FamilyGitHub && conn.Family != forgeapi.FamilyGitLab && conn.Family != forgeapi.FamilyGitea:
		return nil, link.ErrorOf(transport.Local(forgeapi.CodeConnectionInvalid, "a credential's own connection names its family"))
	case !validKey(key) || binding == 0:
		return nil, ErrRecordInvalid
	}
	want, err := forgeapi.DestinationOf(conn, opts...)
	if err != nil {
		return nil, err
	}
	atRest, err := DigestDestination(conn, opts...)
	if err != nil {
		return nil, err
	}
	sum := want.Digest()
	s := &StoredSource{
		store: store, want: want, key: key, atRest: atRest, binding: binding, family: conn.Family,
		identity: storedIdentity(store.writer().scope, key, binding, sum), destination: string(sum[:]),
	}
	if err := s.openIssuer(&conn, opts); err != nil {
		return nil, err
	}
	return s, nil
}

// openIssuer opens the token endpoint the source refreshes at. A family
// with no refresh grant, or a web base a refresh is never sent over, keeps
// the refusal for a refresh to answer: a record that never refreshes is still
// served there.
func (s *StoredSource) openIssuer(conn *forgeapi.Connection, opts []forgeapi.Option) error {
	i, err := newIssuer(conn, opts)
	switch fe, _ := errors.AsType[*forgeapi.Error](err); {
	case err == nil:
		s.issuer = i
		runtime.AddCleanup(s, (*issuer).Close, i)
	case fe != nil && fe.Code == forgeapi.CodeGrantUnsupported:
		s.unrefreshed = s.refusal(opToken, fe.Code, codes.KindUnknown, textNoGrant)
	case fe != nil && fe.Code == forgeapi.CodePlaintextRefused:
		s.unrefreshed = s.refusal(opToken, fe.Code, codes.KindUnknown, textPlaintext)
	default:
		return err
	}
	return nil
}

// Token answers the stored token, refreshing it first where it is due. A
// refresh that settled nothing keeps the pair: Token answers the old token
// while it has not expired, then that refresh's error, and a call at least 30
// seconds later asks again, until the issuer refuses the pair or replaces it. A record marked,
// gone or for another connection is [forgeapi.CodeReconnectRequired]; a
// store failure [forgeapi.CodeStoreFailed] with a fresh DiagID, a refreshed
// pair it could not take stored by the next call before anything is sent. A
// call waiting on another's refresh of the key answers its context's error.
func (s *StoredSource) Token(ctx context.Context) (string, error) {
	token, err := s.token(ctx)
	return token.Reveal(), err
}

// Acquire answers Token's token with this source's identity, the same for
// its life, so a client passes every refreshed token of it.
func (s *StoredSource) Acquire(ctx context.Context) (forgeapi.Acquisition, error) {
	token, err := s.token(ctx)
	if err != nil {
		return nil, err
	}
	return newAcquisition(token, s.facts()), nil
}

func (s *StoredSource) facts() forgeapi.SourceFacts {
	return forgeapi.SourceFacts{Identity: s.identity, Destination: s.destination}
}

// Kind answers the stored record's kind, and [forgeapi.CredKindUnknown]
// where the store cannot be read or holds no record of this source's.
func (s *StoredSource) Kind() forgeapi.CredKind {
	var b observe.Batch
	defer s.store.deliver(&b)
	v, err := s.store.writer().peek(&b, s.key)
	if err != nil || s.check(opStoredToken, &v.entry) != nil {
		return forgeapi.CredKindUnknown
	}
	return v.entry.Record.Kind
}

// State answers where the stored record sits, sending and waiting on
// nothing, and [forgeapi.CredUnknown] where the store cannot be read. A
// refreshed pair waiting to be stored is refresh-due.
func (s *StoredSource) State() forgeapi.CredState {
	var b observe.Batch
	defer s.store.deliver(&b)
	v, err := s.store.writer().peek(&b, s.key)
	if err != nil {
		return forgeapi.CredUnknown
	}
	state, _ := s.stateOf(&v, time.Now())
	return state
}

// Destination is DestinationOf the connection the source was built for.
func (s *StoredSource) Destination() forgeapi.Destination { return s.want }

// StoredToken answers the committed token and the state State reports, from
// one read, never refreshing or waiting on a refresh. A record State reads
// reconnect-required answers [forgeapi.CodeReconnectRequired]; one being
// refreshed or left so by a stopped process, a refreshed pair not yet stored and an expired token whose
// refresh is due answer a transient, retryable error. Every refusal answers
// the zero token; a store failure [forgeapi.CodeStoreFailed] and
// [forgeapi.CredUnknown].
func (s *StoredSource) StoredToken() (token masked.Secret, state forgeapi.CredState, err error) {
	var b observe.Batch
	defer s.store.deliver(&b)
	v, err := s.store.writer().peek(&b, s.key)
	if err != nil {
		return masked.Secret{}, forgeapi.CredUnknown, s.failed(&b, opStoredToken, err)
	}
	if state, err = s.stateOf(&v, time.Now()); err != nil {
		return masked.Secret{}, state, err
	}
	return v.entry.Record.Token, state, nil
}

// Committed answers the same source serving its committed token: StoredToken's
// answer, never refreshed, with this source's identity, so a client opened on
// it passes the refreshed token this source stores.
func (s *StoredSource) Committed() *CommittedSource { return &CommittedSource{src: s} }

// CommittedSource serves its [StoredSource]'s committed token, with
// [StoredSource.StoredToken]'s refusals, and never refreshes. Kind, State,
// Destination and the identity Acquire vouches are its StoredSource's.
type CommittedSource struct{ src *StoredSource }

var (
	_ forgeapi.CredentialSource = (*CommittedSource)(nil)
	_ forgeapi.BoundSource      = (*CommittedSource)(nil)
	_ forgeapi.Acquirer         = (*CommittedSource)(nil)
)

// Token answers StoredToken's token, revealed.
func (c *CommittedSource) Token(context.Context) (string, error) {
	token, _, err := c.src.StoredToken()
	return token.Reveal(), err
}

// Acquire answers StoredToken's token with the StoredSource's identity.
func (c *CommittedSource) Acquire(context.Context) (forgeapi.Acquisition, error) {
	token, _, err := c.src.StoredToken()
	if err != nil {
		return nil, err
	}
	return newAcquisition(token, c.src.facts()), nil
}

// Kind is the StoredSource's.
func (c *CommittedSource) Kind() forgeapi.CredKind { return c.src.Kind() }

// State is the StoredSource's.
func (c *CommittedSource) State() forgeapi.CredState { return c.src.State() }

// Destination is the StoredSource's.
func (c *CommittedSource) Destination() forgeapi.Destination { return c.src.want }

// token answers the token Token reveals, under the key's owner, whose
// observer calls run once it and the store's locks are released.
func (s *StoredSource) token(ctx context.Context) (masked.Secret, error) {
	var b observe.Batch
	defer s.store.deliver(&b)
	w := s.store.writer()
	c, err := w.acquire(ctx, s.key)
	if err != nil {
		return masked.Secret{}, s.failed(&b, opToken, err)
	}
	defer w.leave(c)
	ctx = observe.With(ctx, &b)
	for range maxTurns {
		e, err := w.load(&b, c)
		if err != nil {
			return masked.Secret{}, s.failed(&b, opToken, err)
		}
		if refused := s.check(opToken, &e); refused != nil {
			return masked.Secret{}, refused
		}
		rec, now := e.Record, time.Now()
		switch state, end := rec.Standing(now); {
		case end != EndNone:
			return masked.Secret{}, s.reconnect(opToken, end.text())
		case state == forgeapi.CredValid || c.hold.holds(&rec, now) && !expired(&rec, now):
			return rec.Token, nil
		case c.hold.holds(&rec, now):
			return masked.Secret{}, c.hold.refusal(now)
		}
		token, again, err := s.refresh(ctx, &b, c, &rec)
		if !again {
			return token, err
		}
	}
	return masked.Secret{}, s.refusal(opToken, "", codes.KindTransient, textReplaced)
}

// refresh sends cur's refresh under a claim and settles the claim by its
// verdict. again is a record a public write replaced meanwhile, which the
// caller reads afresh.
func (s *StoredSource) refresh(ctx context.Context, b *observe.Batch, c *custody, cur *Record) (token masked.Secret, again bool, err error) {
	if s.issuer == nil {
		return masked.Secret{}, false, s.unrefreshed
	}
	w := s.store.writer()
	claim, ok, err := w.claim(b, c, cur)
	switch {
	case err != nil:
		return masked.Secret{}, false, s.failed(b, opToken, err)
	case !ok:
		return masked.Secret{}, true, nil
	}
	r := s.issuer.refresh(ctx, &claim)
	switch r.verdict {
	case verdictRotated:
		return s.settle(b, c, &claim, &r)
	case verdictUnsent, verdictDeclined, verdictUnanswered:
		return s.release(b, c, &r)
	case verdictRefused, verdictSpent:
	}
	if _, ok, err := w.owe(b, c, &r.owed); err == nil && !ok {
		return masked.Secret{}, true, nil
	}
	w.outcome(b, &claim, forgeapi.CredReconnectRequired, r.status, r.failure)
	return masked.Secret{}, false, r.err()
}

// settle stores the successor r answered over claim and answers its token.
// A store that refused it holds it for the owner's next read.
func (s *StoredSource) settle(b *observe.Batch, c *custody, claim *Record, r *refreshed) (masked.Secret, bool, error) {
	w := s.store.writer()
	rec, ok, err := w.owe(b, c, &r.owed)
	switch {
	case err != nil:
		w.outcome(b, claim, forgeapi.CredRefreshDue, r.status, textNotStored)
		return masked.Secret{}, false, s.failed(b, opToken, err)
	case !ok:
		return masked.Secret{}, true, nil
	}
	w.outcome(b, &rec, forgeapi.CredValid, r.status, "")
	return rec.Token, false, nil
}

// release gives back the claim of a refresh that settled nothing and holds
// the next one off for refreshRetry. Only a committed release hands out a
// token: one that failed or compared false proves nothing of the record now
// stored. An attempt hook's refusal is answered unchanged, holds nothing off
// and counts no outcome.
func (s *StoredSource) release(b *observe.Batch, c *custody, r *refreshed) (masked.Secret, bool, error) {
	w := s.store.writer()
	refused := attemptRefused(r.err())
	if !refused {
		now := time.Now()
		c.hold = unsettled{at: now, until: now.Add(time.Duration(refreshRetry.Load())), failure: *r.refusal, binding: s.binding}
	}
	rec, ok, err := w.owe(b, c, &r.owed)
	switch {
	case refused:
		return masked.Secret{}, false, r.err()
	case err != nil && r.verdict == verdictDeclined:
		return masked.Secret{}, false, r.err()
	case err != nil:
		return masked.Secret{}, false, s.failed(b, opToken, err)
	case !ok:
		return masked.Secret{}, true, nil
	}
	w.outcome(b, &rec, forgeapi.CredRefreshDue, r.status, r.failure)
	now := time.Now()
	if now.Before(rec.Expiry) {
		return rec.Token, false, nil
	}
	return masked.Secret{}, false, c.hold.refusal(now)
}

func attemptRefused(err error) bool {
	fe, ok := errors.AsType[*forgeapi.Error](err)
	return ok && fe.Code == forgeapi.CodeAttemptRefused
}

// stateOf is where v's record sits at now, with the refusal StoredToken
// answers for it.
func (s *StoredSource) stateOf(v *view, now time.Time) (forgeapi.CredState, error) {
	if err := s.check(opStoredToken, &v.entry); err != nil {
		return forgeapi.CredReconnectRequired, err
	}
	switch {
	case v.sending:
		return forgeapi.CredRefreshing, s.refusal(opStoredToken, "", codes.KindTransient, textRefreshing)
	case v.owed && v.owedMark == UsabilitySpent:
		return forgeapi.CredReconnectRequired, s.reconnect(opStoredToken, textSpent)
	case v.owed && v.owedMark != UsabilityUnmarked:
		return forgeapi.CredReconnectRequired, s.reconnect(opStoredToken, textRefusedGrant)
	case v.owed:
		return forgeapi.CredRefreshDue, s.refusal(opStoredToken, "", codes.KindTransient, textHeld)
	}
	rec := &v.entry.Record
	state, end := rec.Standing(now)
	switch {
	case rec.Usability == UsabilityRefreshing:
		return state, s.refusal(opStoredToken, "", codes.KindTransient, textUnreleased)
	case end != EndNone:
		return state, s.reconnect(opStoredToken, end.text())
	case state == forgeapi.CredRefreshDue && expired(rec, now):
		return state, s.refusal(opStoredToken, "", codes.KindTransient, textDueExpired)
	}
	return state, nil
}

// check refuses an entry that holds no credential of this source's: none,
// one whose secrets open under no key, or one saved for another connection.
func (s *StoredSource) check(op string, e *Entry) error {
	r := &e.Record
	switch {
	case !e.Present:
		return s.reconnect(op, textGone)
	case e.Unopenable:
		return s.reconnect(op, textUnopenable)
	case r.Binding != s.binding || r.Destination != s.atRest || r.WebBaseURL != s.want.Web() || r.Family != s.family:
		return s.reconnect(op, textOtherConnection)
	}
	return nil
}

// failed answers a store's err as the source does, logging its DiagID
// through b; a context's own error is answered unchanged.
func (s *StoredSource) failed(b *observe.Batch, op string, err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	id, family := transport.DiagID(), s.family
	s.store.writer().log(b, func(l *slog.Logger) {
		l.Warn("forgeapi credential store failed", "op", op, "family", family.String(),
			"code", forgeapi.CodeStoreFailed, "diag_id", id)
	})
	return link.ErrorOf(&transport.Failure{
		Op: op, Code: forgeapi.CodeStoreFailed, Family: transport.Product(family), Source: true,
		Kind: codes.KindTransient, Retryable: true, Message: transport.Own(textStoreFailed), DiagID: id,
		Refusal: err,
	})
}

func (s *StoredSource) reconnect(op, text string) error {
	return s.refusal(op, forgeapi.CodeReconnectRequired, codes.KindUnauthorized, text)
}

func (s *StoredSource) refusal(op, code string, kind codes.Kind, text string) error {
	return link.ErrorOf(&transport.Failure{
		Op: op, Code: code, Family: transport.Product(s.family), Source: true,
		Kind: kind, Retryable: transport.Retryable(kind, 0), Message: transport.Own(text),
	})
}
