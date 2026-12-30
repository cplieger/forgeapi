package creds

import (
	"context"
	"errors"
	"fmt"
	"io"
	"runtime"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/link"
	"github.com/cplieger/forgeapi/v3/internal/observe"
	"github.com/cplieger/forgeapi/v3/internal/transport"
	"github.com/cplieger/go/core/masked"
)

// readTimeout bounds a read of the store by a call that takes no context.
const readTimeout = 5 * time.Second

const (
	opToken       = "Token"
	opStoredToken = "StoredToken"

	textStoreFailed     = "the credential store failed"
	textGone            = "the stored record is gone"
	textOtherConnection = "the stored record is for another connection"
	textUnopenable      = "the stored credential is missing or does not open"
	textSpent           = "the stored credential is spent: the issuer replaced it with one no store can hold"
	textRefusedGrant    = "the issuer refused a refresh of the stored credential"
	textExpired         = "the stored token has expired"
	textKind            = "the stored record is not a credential a stored source serves"
	textLapsed          = "the refresh token is past its own expiry"
	textRefreshing      = "the stored credential is being refreshed"
	textHeld            = "a refresh of the stored credential waits to be stored"
	textDueExpired      = "the stored token has expired and its refresh is due"
	textNotStored       = "the refreshed credential could not be stored"
	textPlaintext       = "a refresh is sent over https only"
	textNoGrant         = "the family has no refresh grant"
)

// StoredSource is the [forgeapi.CredentialSource] of one stored connection,
// and a [forgeapi.BoundSource] and [forgeapi.Acquirer], built by
// [Custody.Source]. Every call reads the app's row and refuses, before any
// token, one whose Binding, Destination, WebBaseURL or Family is not this
// source's. It is safe for concurrent use.
type StoredSource struct {
	unrefreshed error
	issuer      *issuer
	identity    string
	destination string
	// row holds the destination's digest, so it stands behind a pointer: fmt
	// prints that as an address where the source is a part of something else.
	row *place
}

// Format writes the family alone, for every verb: a source's destination can
// confirm a guessed proxy password.
func (s StoredSource) Format(f fmt.State, _ rune) {
	family := forgeapi.FamilyUnknown
	if s.row != nil {
		family = s.row.family
	}
	_, _ = io.WriteString(f, "creds.StoredSource("+family.String()+")")
}

var (
	_ forgeapi.CredentialSource = (*StoredSource)(nil)
	_ forgeapi.BoundSource      = (*StoredSource)(nil)
	_ forgeapi.Acquirer         = (*StoredSource)(nil)
)

// Source builds the source of the credential saved at key under binding, for
// conn under opts, reading and sending nothing. Its Destination is
// [forgeapi.DestinationOf](conn, opts...), whose refusal it answers; a conn
// setting Credential, Anonymous or no Family answers
// [forgeapi.CodeConnectionInvalid], an invalid key or a binding below 0
// [ErrRecordInvalid]. Binding 0 is a connection with no credential yet: its
// source answers [forgeapi.CodeReconnectRequired]. A wrapper forwards
// Destination, or Open skips its check.
func (c *Custody) Source(conn forgeapi.Connection, key string, binding int64, opts ...forgeapi.Option) (*StoredSource, error) {
	switch {
	case conn.Credential != nil || conn.Anonymous:
		return nil, link.ErrorOf(transport.Local(forgeapi.CodeConnectionInvalid, "a credential's own connection sets neither Credential nor Anonymous"))
	case conn.Family != forgeapi.FamilyGitHub && conn.Family != forgeapi.FamilyGitLab && conn.Family != forgeapi.FamilyGitea:
		return nil, link.ErrorOf(transport.Local(forgeapi.CodeConnectionInvalid, "a credential's own connection names its family"))
	case !validKey(key) || binding < 0:
		return nil, ErrRecordInvalid
	}
	at, err := placeOf(c, conn, key, binding, opts)
	if err != nil {
		return nil, err
	}
	sum := at.want.Digest()
	s := &StoredSource{row: &at, identity: storedIdentity(key, binding, sum), destination: string(sum[:])}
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
		s.unrefreshed = s.row.refusal(opToken, fe.Code, codes.KindUnknown, textNoGrant)
	case fe != nil && fe.Code == forgeapi.CodePlaintextRefused:
		s.unrefreshed = s.row.refusal(opToken, fe.Code, codes.KindUnknown, textPlaintext)
	default:
		return err
	}
	return nil
}

// Token answers the stored token, refreshing it first where it is due. A
// refresh that settled nothing keeps the pair: Token answers the old token
// while it has not expired, then that refresh's error, and a call at least 30
// seconds later asks again, until the issuer refuses the pair or replaces it. A
// record marked, gone or for another connection is
// [forgeapi.CodeReconnectRequired]; a store failure [forgeapi.CodeStoreFailed]
// with a fresh DiagID, and a refreshed pair it did not take is saved by the
// next call before anything is sent. A call whose context ends while a refresh
// of the key runs answers its error, and the refresh goes on. So it does where
// a refresh takes longer than 3 seconds: Token then answers the old token as
// long as that has not expired.
func (s *StoredSource) Token(ctx context.Context) (string, error) {
	rec, err := s.token(ctx)
	return rec.Token.Reveal(), err
}

// Current answers the record whose token Token answers, refreshed first where
// it is due, without its RefreshToken.
func (s *StoredSource) Current(ctx context.Context) (Record, error) {
	rec, err := s.token(ctx)
	rec.RefreshToken = masked.Secret{}
	return rec, err
}

// Family is the family of the connection the source was built for.
func (s *StoredSource) Family() forgeapi.Family { return s.row.family }

// Acquire answers Token's token with this source's identity, the same for
// its life, so a client passes every refreshed token of it.
func (s *StoredSource) Acquire(ctx context.Context) (forgeapi.Acquisition, error) {
	rec, err := s.token(ctx)
	if err != nil {
		return nil, err
	}
	return newAcquisition(rec.Token, s.facts()), nil
}

func (s *StoredSource) facts() forgeapi.SourceFacts {
	return forgeapi.SourceFacts{Identity: s.identity, Destination: s.destination}
}

// Kind answers the stored record's kind, and [forgeapi.CredKindUnknown]
// where the store cannot be read within 5 seconds or holds no record of this
// source's.
func (s *StoredSource) Kind() forgeapi.CredKind {
	v, err := s.peek()
	if err != nil || s.check(opStoredToken, &v.entry) != nil {
		return forgeapi.CredKindUnknown
	}
	return v.entry.Record.Kind
}

// State answers where the stored record sits, sending and waiting on
// nothing, and [forgeapi.CredUnknown] where the store cannot be read within 5
// seconds. A refreshed pair waiting to be stored is refresh-due.
func (s *StoredSource) State() forgeapi.CredState {
	v, err := s.peek()
	if err != nil {
		return forgeapi.CredUnknown
	}
	state, _ := s.stateOf(&v, time.Now())
	return state
}

// peek is the view of a call that takes no context.
func (s *StoredSource) peek() (view, error) {
	ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
	defer cancel()
	return s.row.custody.view(ctx, s.row.key)
}

// Destination is DestinationOf the connection the source was built for.
func (s *StoredSource) Destination() forgeapi.Destination { return s.row.want }

// StoredToken answers the saved token and the state State reports, from one
// read, never refreshing or waiting on a refresh. A record State reads
// reconnect-required answers [forgeapi.CodeReconnectRequired]; one being
// refreshed, a refreshed pair not yet stored and an expired token whose
// refresh is due answer a transient, retryable error. Every refusal answers
// the zero token; a store failure [forgeapi.CodeStoreFailed] and
// [forgeapi.CredUnknown].
func (s *StoredSource) StoredToken(ctx context.Context) (token masked.Secret, state forgeapi.CredState, err error) {
	var b observe.Batch
	defer b.Deliver()
	v, err := s.row.custody.view(ctx, s.row.key)
	if err != nil {
		return masked.Secret{}, forgeapi.CredUnknown, s.row.failed(ctx, &b, opStoredToken, err)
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
func (c *CommittedSource) Token(ctx context.Context) (string, error) {
	token, _, err := c.src.StoredToken(ctx)
	return token.Reveal(), err
}

// Acquire answers StoredToken's token with the StoredSource's identity.
func (c *CommittedSource) Acquire(ctx context.Context) (forgeapi.Acquisition, error) {
	token, _, err := c.src.StoredToken(ctx)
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
func (c *CommittedSource) Destination() forgeapi.Destination { return c.src.row.want }

// token answers the record whose token Token reveals. A good one is read
// alone; any other waits for the key's lane, no longer than ctx allows.
// Observer calls run once the lane is left.
func (s *StoredSource) token(ctx context.Context) (Record, error) {
	var b observe.Batch
	defer b.Deliver()
	c := s.row.custody
	l, err := c.lane(s.row.key)
	if err != nil {
		return Record{}, s.row.failed(ctx, &b, opToken, err)
	}
	v, err := c.view(ctx, s.row.key)
	switch {
	case err != nil:
		return Record{}, s.row.failed(ctx, &b, opToken, err)
	case v.owed == nil && !v.sending && s.check(opToken, &v.entry) == nil:
		if state, _ := v.entry.Record.Standing(time.Now()); state == forgeapi.CredValid {
			return v.entry.Record, nil
		}
	}
	// waiting ends with ctx, and for a token that is still good at goodUntil.
	waiting, stop := ctx, func() {}
	if s.good(&v) {
		waiting, stop = context.WithDeadline(ctx, l.goodUntil(time.Now()))
	}
	defer stop()
	if err = c.take(waiting, l); err != nil {
		return s.meanwhile(ctx, &b, err)
	}
	done, left := make(chan answered), make(chan struct{})
	defer close(left)
	go s.inLane(ctx, l, done, left)
	select {
	case a := <-done:
		defer a.calls.Deliver()
		return a.rec, a.err
	case <-waiting.Done():
		return s.meanwhile(ctx, &b, waiting.Err())
	}
}

// good reports a token that is due and has not expired, of a record that has
// not ended.
func (s *StoredSource) good(v *view) bool {
	if v.owed != nil || s.check(opToken, &v.entry) != nil {
		return false
	}
	now := time.Now()
	state, _ := v.entry.Record.Standing(now)
	return state != forgeapi.CredReconnectRequired && !expired(&v.entry.Record, now)
}

// meanwhile answers a caller that waited long enough for a refresh: err at the
// end of ctx, the stored token where that is still good, and otherwise what a
// caller with no good token gets.
func (s *StoredSource) meanwhile(ctx context.Context, b *observe.Batch, err error) (Record, error) {
	if ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded) {
		v, failed := s.row.custody.view(ctx, s.row.key)
		if failed != nil {
			return Record{}, s.row.failed(ctx, b, opToken, failed)
		}
		if s.good(&v) {
			return v.entry.Record, nil
		}
		return s.token(ctx)
	}
	return Record{}, s.row.failed(ctx, b, opToken, err)
}

// answered is what a source's turn in its key's lane ended with, and the
// observer calls it made.
type answered struct {
	calls *observe.Batch
	err   error
	rec   Record
}

// inLane is a caller's turn in the lane it took, which it leaves. It runs on
// a goroutine of its own, since a refresh that was sent goes on after its
// caller left; then it makes the observer calls itself.
func (s *StoredSource) inLane(ctx context.Context, l *lane, done chan<- answered, left <-chan struct{}) {
	a := answered{calls: &observe.Batch{}}
	under := observe.With(ctx, a.calls)
	var again bool
	a.rec, again, a.err = s.turn(under, a.calls, l, false)
	if again {
		a.rec, _, a.err = s.turn(under, a.calls, l, true)
	}
	l.leave()
	select {
	case done <- a:
	case <-left:
		a.calls.Deliver()
	}
}

// turn reads the row in the key's lane and answers its token, refreshing it
// first where it is due and asked is false. again is a refresh after which the
// row is read once more: one that settled nothing, or whose row was replaced
// or removed.
func (s *StoredSource) turn(ctx context.Context, b *observe.Batch, l *lane, asked bool) (rec Record, again bool, err error) {
	if _, err = s.row.custody.settle(ctx, b, l); err != nil {
		return Record{}, false, s.row.failed(ctx, b, opToken, err)
	}
	e, err := s.row.custody.Load(ctx, s.row.key)
	if err != nil {
		return Record{}, false, s.row.failed(ctx, b, opToken, err)
	}
	if refused := s.check(opToken, &e); refused != nil {
		return Record{}, false, refused
	}
	now := time.Now()
	state, end := e.Record.Standing(now)
	held := asked || l.hold.holds(&e.Record, now)
	switch {
	case end != EndNone:
		return Record{}, false, s.row.reconnect(opToken, end.text())
	case state == forgeapi.CredValid || held && !expired(&e.Record, now):
		return e.Record, false, nil
	case held:
		return Record{}, false, l.hold.refusal(now)
	}
	return s.refresh(ctx, b, l, &e.Record)
}

// refresh sends cur's refresh and saves its answer. It first writes cur's row
// as it stands, which proves the app can save before the pair is spent.
func (s *StoredSource) refresh(ctx context.Context, b *observe.Batch, l *lane, cur *Record) (rec Record, again bool, err error) {
	if s.issuer == nil {
		return Record{}, false, s.unrefreshed
	}
	c := s.row.custody
	ok, err := c.update(ctx, s.row.key, cur)
	switch {
	case err != nil:
		return Record{}, false, s.row.failed(ctx, b, opToken, err)
	case !ok:
		return Record{}, true, nil
	}
	c.progressed(l, true, nil)
	r := s.issuer.refresh(ctx, cur)
	switch r.verdict {
	case verdictUnsent, verdictDeclined, verdictUnanswered:
		c.progressed(l, false, nil)
		return s.unsettled(b, l, cur, &r)
	case verdictRotated, verdictRefused, verdictSpent:
	}
	c.progressed(l, false, &r.owed)
	saving, cancel := context.WithTimeout(context.WithoutCancel(ctx), saveTimeout)
	defer cancel()
	ok, err = c.settle(saving, b, l)
	switch {
	case err == nil && !ok:
		return Record{}, true, nil
	case r.verdict != verdictRotated:
		c.outcome(b, cur, forgeapi.CredReconnectRequired, r.status, r.failure)
		return Record{}, false, r.err()
	case err != nil:
		c.outcome(b, cur, forgeapi.CredRefreshDue, r.status, textNotStored)
		return Record{}, false, s.row.failed(ctx, b, opToken, err)
	}
	c.outcome(b, cur, forgeapi.CredValid, r.status, "")
	return r.owed, false, nil
}

// unsettled holds the next refresh off for refreshRetry after r, which left
// the pair as it was. An attempt hook's refusal is answered unchanged, holds
// nothing off and counts no outcome.
func (s *StoredSource) unsettled(b *observe.Batch, l *lane, cur *Record, r *refreshed) (rec Record, again bool, err error) {
	if attemptRefused(r.err()) {
		return Record{}, false, r.err()
	}
	now := time.Now()
	l.hold = unsettled{at: now, until: now.Add(time.Duration(refreshRetry.Load())), failure: *r.refusal, binding: cur.Binding}
	s.row.custody.outcome(b, cur, forgeapi.CredRefreshDue, r.status, r.failure)
	return Record{}, true, nil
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
		return forgeapi.CredRefreshing, s.row.refusal(opStoredToken, "", codes.KindTransient, textRefreshing)
	case v.owed != nil && v.owed.Usability == UsabilitySpent:
		return forgeapi.CredReconnectRequired, s.row.reconnect(opStoredToken, textSpent)
	case v.owed != nil && v.owed.Usability != UsabilityUnmarked:
		return forgeapi.CredReconnectRequired, s.row.reconnect(opStoredToken, textRefusedGrant)
	case v.owed != nil:
		return forgeapi.CredRefreshDue, s.row.refusal(opStoredToken, "", codes.KindTransient, textHeld)
	}
	rec := &v.entry.Record
	state, end := rec.Standing(now)
	switch {
	case end != EndNone:
		return state, s.row.reconnect(opStoredToken, end.text())
	case state == forgeapi.CredRefreshDue && expired(rec, now):
		return state, s.row.refusal(opStoredToken, "", codes.KindTransient, textDueExpired)
	}
	return state, nil
}

// check is the place's, and refuses a GitHub App's key, which is no token:
// [Custody.AppKey] serves it.
func (s *StoredSource) check(op string, e *Entry) error {
	if err := s.row.check(op, e); err != nil {
		return err
	}
	if e.Record.Kind == forgeapi.CredKindAppJWT {
		return s.row.reconnect(op, textKind)
	}
	return nil
}
