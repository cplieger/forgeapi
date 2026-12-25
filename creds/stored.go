package creds

import (
	"context"
	"errors"
	"log/slog"
	"runtime"
	"sync"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/link"
	"github.com/cplieger/forgeapi/v3/internal/observe"
	"github.com/cplieger/forgeapi/v3/internal/transport"
	"github.com/cplieger/go/core/masked"
)

const (
	opToken = "Token"

	textKeepFailed      = "the app could not read the stored credential"
	textGone            = "the stored credential is gone"
	textOtherConnection = "the stored credential is for another connection"
	textReplaced        = "the stored credential was replaced: build a new source"
	textRefusedGrant    = "the issuer refused a refresh of the stored credential"
	textExpired         = "the stored token has expired"
	textKind            = "the stored credential is not one a stored source serves"
	textLapsed          = "the refresh token is past its own expiry"
	textNotStored       = "the refreshed credential could not be stored; the one stored before it no longer works"
	textPlaintext       = "a refresh is sent over https only"
	textNoGrant         = "the family has no refresh grant"
)

// saveLimit bounds one [Keep.Save], which the caller's own end does not cut:
// what it stores is the only copy of a pair the issuer has already changed.
const saveLimit = 30 * time.Second

// ErrNoRecord is a [Keep] that holds no record any more.
var ErrNoRecord = errors.New("creds: no record")

// Keep is where the app keeps the record of one connection, in a store of its
// own and with the tokens sealed. A [StoredSource] never calls it twice at
// once.
type Keep interface {
	// Load answers the record, or [ErrNoRecord].
	Load(ctx context.Context) (Record, error)
	// Save puts next in the place of prev and returns once it is safe on the
	// disk. It answers false, and changes nothing, where the record kept now is
	// not prev by [Record.Same]: somebody signed in again meanwhile.
	Save(ctx context.Context, prev, next Record) (bool, error)
}

// StoredSource is the [forgeapi.CredentialSource] of one connection whose
// record the app keeps, and a [forgeapi.BoundSource] and
// [forgeapi.Acquirer]. It refreshes a token shortly before it expires, one
// refresh at a time: a second caller waits and gets the new token. The new
// pair is stored before anybody gets it. A record saved for another
// destination is refused before anything is sent. It is safe for concurrent
// use. Build one source for each connection and share it: two sources of one
// record would each send its refresh token, and the site may then end the
// sign-in. Build a new one after a new sign-in.
type StoredSource struct { //nolint:govet // fieldalignment: what mu guards stands together
	keep        Keep
	unrefreshed error
	issuer      *issuer
	logger      *slog.Logger
	refreshed   func(forgeapi.Family, forgeapi.CredState)
	turn        chan struct{} // held by the one caller that reads, refreshes and saves
	identity    string
	destination string
	want        forgeapi.Destination
	atRest      DestinationDigest

	// mu guards what State and Kind answer, which only the holder of turn changes.
	mu sync.Mutex
	// last is the record as this source last read or saved it.
	last Record
	// unsaved is a refreshed record the app could not store, in place of last.
	unsaved *Record

	family forgeapi.Family
}

var (
	_ forgeapi.CredentialSource = (*StoredSource)(nil)
	_ forgeapi.BoundSource      = (*StoredSource)(nil)
	_ forgeapi.Acquirer         = (*StoredSource)(nil)
)

// NewStoredSource builds the source of the record in keep for conn under
// opts, sending and reading nothing. Its Destination is
// [forgeapi.DestinationOf](conn, opts...), whose refusal it answers; a conn
// setting Credential, Anonymous or no Family answers
// [forgeapi.CodeConnectionInvalid].
//
//nolint:gocritic // hugeParam: the connection record is the published signature's own parameter, as DestinationOf takes it
func NewStoredSource(conn forgeapi.Connection, keep Keep, opts ...forgeapi.Option) (*StoredSource, error) {
	switch {
	case conn.Credential != nil || conn.Anonymous:
		return nil, link.ErrorOf(transport.Local(forgeapi.CodeConnectionInvalid, "a credential's own connection sets neither Credential nor Anonymous"))
	case conn.Family != forgeapi.FamilyGitHub && conn.Family != forgeapi.FamilyGitLab && conn.Family != forgeapi.FamilyGitea:
		return nil, link.ErrorOf(transport.Local(forgeapi.CodeConnectionInvalid, "a credential's own connection names its family"))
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
	logger, counters := link.Observers(opts)
	s := &StoredSource{
		keep: keep, want: want, atRest: atRest, family: conn.Family, turn: make(chan struct{}, 1),
		identity: storedIdentity(), destination: string(sum[:]), logger: logger,
	}
	if count := counters.RefreshOutcome; count != nil {
		s.refreshed = func(f forgeapi.Family, reached forgeapi.CredState) { count(transport.Product(f), int(reached)) }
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
		s.unrefreshed = s.refusal(fe.Code, codes.KindUnknown, textNoGrant)
	case fe != nil && fe.Code == forgeapi.CodePlaintextRefused:
		s.unrefreshed = s.refusal(fe.Code, codes.KindUnknown, textPlaintext)
	default:
		return err
	}
	return nil
}

// Token answers the stored token, refreshing it first where it is due.
//
//   - [forgeapi.CodeReconnectRequired]: the person has to sign in again. The
//     issuer refused the refresh, or the record is gone, has expired, or
//     belongs to another connection.
//   - [forgeapi.CodeStoreFailed]: the app's own store failed. Where a refresh
//     had already happened, the new pair waits in this source and every later
//     call saves it first; it is lost if the program ends before that.
//   - [forgeapi.CodeCredentialChanged]: somebody signed in again. Build a new
//     source.
//   - any other failure is the refresh's own, and the next call tries again.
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
	return newAcquisition(token, forgeapi.SourceFacts{Identity: s.identity, Destination: s.destination}), nil
}

// Kind answers the kind of the record as last read, and
// [forgeapi.CredKindUnknown] before the first Token.
func (s *StoredSource) Kind() forgeapi.CredKind {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.last.Kind
}

// State answers where the record stood when it was last read, reading and
// sending nothing, and [forgeapi.CredUnknown] before the first Token. A
// refreshed pair that waits to be stored is refresh-due.
func (s *StoredSource) State() forgeapi.CredState {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.last.Kind == forgeapi.CredKindUnknown:
		return forgeapi.CredUnknown
	case s.unsaved != nil:
		return forgeapi.CredRefreshDue
	}
	state, _ := s.last.Standing(time.Now())
	return state
}

// Destination is DestinationOf the connection the source was built for.
func (s *StoredSource) Destination() forgeapi.Destination { return s.want }

// token answers the token Token reveals. Counters and log lines run once the
// turn is given back, so a handler may call the source.
func (s *StoredSource) token(ctx context.Context) (masked.Secret, error) {
	select {
	case s.turn <- struct{}{}:
	case <-ctx.Done():
		return masked.Secret{}, ctx.Err()
	}
	var b observe.Batch
	defer b.Deliver()
	defer func() { <-s.turn }()
	ctx = observe.With(ctx, &b)

	if s.unsaved != nil {
		if _, err := s.store(ctx, &b, s.unsaved, 0); err != nil {
			return masked.Secret{}, err
		}
	}
	rec, err := s.read(ctx)
	if err != nil {
		return masked.Secret{}, err
	}
	switch state, end := rec.Standing(time.Now()); {
	case end != EndNone:
		return masked.Secret{}, s.reconnect(end.text())
	case state == forgeapi.CredValid:
		return rec.Token, nil
	case s.issuer == nil:
		return masked.Secret{}, s.unrefreshed
	}
	return s.refresh(ctx, &b, &rec)
}

// read answers the record the app keeps, refusing one that is not this
// source's to serve.
func (s *StoredSource) read(ctx context.Context) (Record, error) {
	rec, err := s.keep.Load(ctx)
	switch {
	case errors.Is(err, ErrNoRecord):
		return Record{}, s.reconnect(textGone)
	case err != nil:
		return Record{}, s.failed(err, textKeepFailed)
	case rec.Destination != s.atRest || rec.WebBaseURL != s.want.Web() || rec.Family != s.family:
		return Record{}, s.reconnect(textOtherConnection)
	}
	known := s.last.Kind != forgeapi.CredKindUnknown
	if known && !rec.Same(&s.last) {
		return Record{}, s.replaced()
	}
	if known && s.last.Refused {
		rec.Refused = true // learned from the issuer, whether or not the app could store it
	}
	s.keepLast(&rec, nil)
	return rec, nil
}

func (s *StoredSource) keepLast(rec, unsaved *Record) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.last, s.unsaved = *rec, unsaved
}

// refresh sends rec's refresh token once. Only an issuer that says the token
// is dead ends the record; an answer that was lost is asked for again by the
// next call, which then learns the truth.
func (s *StoredSource) refresh(ctx context.Context, b *observe.Batch, rec *Record) (masked.Secret, error) {
	r := s.issuer.refresh(ctx, rec)
	switch r.verdict {
	case verdictRotated:
		return s.store(ctx, b, &r.next, r.status)
	case verdictRefused:
		ended := *rec
		ended.Refused = true
		s.keepLast(&ended, nil)
		switch stored, err := s.save(ctx, rec, &ended); {
		case err == nil && !stored:
			return masked.Secret{}, s.replaced()
		case err != nil:
			b.Add(func() {
				s.logger.Warn("forgeapi credential ended, and the app could not store that", "family", s.family.String())
			})
		}
		s.outcome(b, forgeapi.CredReconnectRequired, r.status, r.failure)
		return masked.Secret{}, r.err
	case verdictOpen:
	}
	if !attemptRefused(r.err) {
		s.outcome(b, forgeapi.CredRefreshDue, r.status, r.failure)
	}
	if r.unsent && !attemptRefused(r.err) && time.Now().Before(rec.Expiry) {
		return rec.Token, nil
	}
	return masked.Secret{}, r.err
}

// store saves next over the record last read and answers its token. A pair
// the app could not store is held for the next call and given to nobody: a
// program that ends then would have used a token its store does not know.
func (s *StoredSource) store(ctx context.Context, b *observe.Batch, next *Record, status int) (masked.Secret, error) {
	stored, err := s.save(ctx, &s.last, next)
	switch {
	case err != nil:
		s.keepLast(&s.last, next)
		s.outcome(b, forgeapi.CredRefreshDue, status, textNotStored)
		return masked.Secret{}, s.failed(err, textNotStored)
	case !stored:
		s.keepLast(&s.last, nil)
		return masked.Secret{}, s.replaced()
	}
	s.keepLast(next, nil)
	s.outcome(b, forgeapi.CredValid, status, "")
	return next.Token, nil
}

// save has the app put next in the place of prev. A save that landed although
// it answered an error is found when it is tried again: next is there already.
func (s *StoredSource) save(ctx context.Context, prev, next *Record) (bool, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), saveLimit)
	defer cancel()
	stored, err := s.keep.Save(ctx, *prev, *next)
	if err != nil || stored {
		return stored, err
	}
	kept, err := s.keep.Load(ctx)
	if errors.Is(err, ErrNoRecord) {
		return false, nil
	}
	return err == nil && kept.Same(next) && kept.Refused == next.Refused, err
}

// outcome counts and logs one refresh that ended at reached, never naming a
// token.
func (s *StoredSource) outcome(b *observe.Batch, reached forgeapi.CredState, status int, failure string) {
	level := slog.LevelWarn
	if reached == forgeapi.CredValid {
		level = slog.LevelInfo
	}
	b.Add(func() {
		if s.refreshed != nil {
			s.refreshed(s.family, reached)
		}
		s.logger.Log(context.Background(), level, "forgeapi credential refresh", "family", s.family.String(),
			"instance", s.want.Web(), "state", reached.String(), "status", status, "failure", failure)
	})
}

func attemptRefused(err error) bool {
	fe, ok := errors.AsType[*forgeapi.Error](err)
	return ok && fe.Code == forgeapi.CodeAttemptRefused
}

// failed answers the app's own err, which errors.Is reaches; a context's
// error is answered unchanged.
func (s *StoredSource) failed(err error, text string) error {
	if text == textKeepFailed && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
		return err
	}
	return link.ErrorOf(&transport.Failure{
		Op: opToken, Code: forgeapi.CodeStoreFailed, Family: transport.Product(s.family), Source: true,
		Kind: codes.KindTransient, Retryable: true, Message: transport.Own(text), Refusal: err,
	})
}

func (s *StoredSource) replaced() error {
	return s.refusal(forgeapi.CodeCredentialChanged, codes.KindConflict, textReplaced)
}

func (s *StoredSource) reconnect(text string) error {
	return s.refusal(forgeapi.CodeReconnectRequired, codes.KindUnauthorized, text)
}

func (s *StoredSource) refusal(code string, kind codes.Kind, text string) error {
	return link.ErrorOf(&transport.Failure{
		Op: opToken, Code: code, Family: transport.Product(s.family), Source: true,
		Kind: kind, Retryable: transport.Retryable(kind, 0), Message: transport.Own(text),
	})
}
