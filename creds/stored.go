package creds

import (
	"context"
	"errors"
	"log/slog"
	"runtime"
	"sync/atomic"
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

// refreshLead is how long before its expiry a rotating record is due. It is
// a variable so a test can move a record from fresh to due without waiting.
var refreshLead = func() *atomic.Int64 {
	var lead atomic.Int64
	lead.Store(int64(5 * time.Minute))
	return &lead
}()

const (
	opToken       = "Token"
	opStoredToken = "StoredToken"

	textStoreFailed     = "the credential store failed"
	textGone            = "the stored record is gone"
	textOtherConnection = "the stored record is for another connection"
	textUnopenable      = "the stored credential opens under no key the store holds"
	textForeignClaim    = "a refresh of an ended process may have been processed"
	textSpent           = "the stored credential is spent: the issuer rotated it and the pair it issued was lost"
	textRefusedGrant    = "the issuer refused a refresh of the stored credential"
	textExpired         = "the stored token has expired"
	textKind            = "the stored record is not a credential a stored source serves"
	textLapsed          = "the refresh token is past its own expiry"
	textRefreshing      = "the stored credential is being refreshed"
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
// a claim the store commits before the refresh is sent, so no refresh token
// is sent twice. It is safe for concurrent use.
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
//
//nolint:gocritic // hugeParam: the connection record is the published signature's own parameter, as DestinationOf takes it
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
	if err = s.openIssuer(&conn, opts); err != nil {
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
// refresh that was not sent answers the old token while it has not expired;
// one the issuer may have processed marks the record spent. A record marked,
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
// refreshed, a refreshed pair not yet stored and an expired token whose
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
		e, foreign, err := w.load(&b, c)
		switch {
		case err != nil:
			return masked.Secret{}, s.failed(&b, opToken, err)
		case foreign:
			return masked.Secret{}, s.reconnect(opToken, textForeignClaim)
		}
		if refused := s.check(opToken, &e); refused != nil {
			return masked.Secret{}, refused
		}
		rec := e.Record
		switch st, text := standingOf(&rec, time.Now()); st {
		case standValid:
			return rec.Token, nil
		case standEnded:
			return masked.Secret{}, s.reconnect(opToken, text)
		case standDue:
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
	case verdictUnsent, verdictDeclined:
		return s.release(b, c, &r)
	case verdictRefused, verdictSpent:
	}
	if _, ok, err := w.owe(b, c, &r.owed); err == nil && !ok {
		return masked.Secret{}, true, nil
	}
	w.outcome(b, &claim, forgeapi.CredReconnectRequired, r.status, r.failure)
	return masked.Secret{}, false, r.err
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

// release gives back the claim of a refresh that issued nothing. Only a
// committed release hands out a token: one that failed or compared false
// proves nothing of the record now stored. An attempt hook's refusal is
// answered unchanged and counts no outcome.
func (s *StoredSource) release(b *observe.Batch, c *custody, r *refreshed) (masked.Secret, bool, error) {
	w := s.store.writer()
	rec, ok, err := w.owe(b, c, &r.owed)
	refused := attemptRefused(r.err)
	switch {
	case refused:
		return masked.Secret{}, false, r.err
	case err != nil && r.verdict == verdictDeclined:
		return masked.Secret{}, false, r.err
	case err != nil:
		return masked.Secret{}, false, s.failed(b, opToken, err)
	case !ok:
		return masked.Secret{}, true, nil
	}
	w.outcome(b, &rec, forgeapi.CredRefreshDue, r.status, r.failure)
	if r.verdict == verdictUnsent && time.Now().Before(rec.Expiry) {
		return rec.Token, false, nil
	}
	return masked.Secret{}, false, r.err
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
	case v.foreign:
		return forgeapi.CredReconnectRequired, s.reconnect(opStoredToken, textForeignClaim)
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
	switch st, text := standingOf(rec, now); {
	case st == standEnded:
		return forgeapi.CredReconnectRequired, s.reconnect(opStoredToken, text)
	case st == standDue && expired(rec, now):
		return forgeapi.CredRefreshDue, s.refusal(opStoredToken, "", codes.KindTransient, textDueExpired)
	case st == standDue:
		return forgeapi.CredRefreshDue, nil
	}
	return forgeapi.CredValid, nil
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

// standing is where a stored record sits against its kind and expiry.
type standing int

const (
	standValid standing = iota
	standDue
	standEnded
)

// standingOf reads rec at now, with the reason an ended record names. A
// marked record is never handed out or refreshed. A rotating record states
// its expiry, so one stating none reads as ended; with no refresh token, or
// on a family with no refresh grant, it is valid until it expires.
func standingOf(rec *Record, now time.Time) (st standing, reason string) {
	switch {
	case rec.Usability == UsabilitySpent:
		return standEnded, textSpent
	case rec.Usability != UsabilityUnmarked:
		return standEnded, textRefusedGrant
	case rec.Kind == forgeapi.CredKindStatic && expired(rec, now):
		return standEnded, textExpired
	case rec.Kind == forgeapi.CredKindStatic:
		return standValid, ""
	case rec.Kind != forgeapi.CredKindRotatingOAuth || rec.Expiry.IsZero():
		return standEnded, textKind
	case fresh(rec, now):
		return standValid, ""
	}
	if _, ok := tokenPath(rec.Family); !ok || rec.RefreshToken.IsZero() {
		if expired(rec, now) {
			return standEnded, textExpired
		}
		return standValid, ""
	}
	if !rec.RefreshExpiry.IsZero() && !now.Before(rec.RefreshExpiry) {
		return standEnded, textLapsed
	}
	return standDue, ""
}

func expired(rec *Record, now time.Time) bool {
	return !rec.Expiry.IsZero() && !now.Before(rec.Expiry)
}

// fresh reports whether rec's token is outside its refresh lead at now: the
// lead, or half the token's lifetime where that is shorter, so a short-lived
// token is not due on arrival.
func fresh(rec *Record, now time.Time) bool {
	lead := time.Duration(refreshLead.Load())
	if life := rec.Expiry.Sub(rec.Issued); !rec.Issued.IsZero() && life > 0 {
		lead = min(lead, life/2)
	}
	return rec.Expiry.Sub(now) > lead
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
