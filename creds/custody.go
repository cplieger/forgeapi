package creds

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/observe"
	"github.com/cplieger/forgeapi/v3/internal/transport"
	"github.com/cplieger/go/sealed/v2"
)

// custody is one key's refresh custody in one store: the owner a refresh of
// the key runs under, and the claim that refresh committed before its send
// with the write still owed over it. Only this store's owner of the key
// writes a claim, so a claim the file holds that is not this one was made by
// a writer that has ended.
type custody struct {
	slot chan struct{}
	// claim, owed and stamped are guarded by fileStore.mu. claim is the claim
	// as the store stamped it, nil where none is held; owed is the record due
	// over it, nil while its exchange is in flight; stamped is owed as the
	// store stamped it where that write was not acknowledged, the record a
	// later read compares, since the store set its revision.
	claim, owed, stamped *Record
	// hold keeps the owner from sending another refresh so soon after one that
	// settled nothing, guarded by slot.
	hold unsettled
	key  string
}

// unsettled is a refresh that settled nothing: the pair's binding, the error it
// answered, when, and the instant the next may be sent.
type unsettled struct {
	at, until time.Time
	err       error
	binding   uint64
}

// holds reports whether no other refresh of rec may be sent at now.
func (h *unsettled) holds(rec *Record, now time.Time) bool {
	return h.binding == rec.Binding && now.Before(h.until)
}

// refusal is the held refresh's error with the wait left at now.
func (h *unsettled) refusal(now time.Time) error {
	fe, ok := errors.AsType[*forgeapi.Error](h.err)
	if !ok {
		return h.err
	}
	left := *fe
	left.RetryAfter = max(fe.RetryAfter-now.Sub(h.at), h.until.Sub(now))
	return &left
}

// acquire makes the caller key's refresh owner, waiting no longer than ctx
// allows, and answers its custody, which the caller hands to leave. A store
// whose Close began answers ErrClosed; one that began while the caller
// waited admits it, and refuses every call it then makes.
func (s *fileStore) acquire(ctx context.Context, key string) (*custody, error) {
	if !validKey(key) {
		return nil, ErrRecordInvalid
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.cmu.Lock()
	if s.closing {
		s.cmu.Unlock()
		return nil, ErrClosed
	}
	c := s.custodies[key]
	if c == nil {
		c = &custody{slot: make(chan struct{}, 1), key: key}
		s.custodies[key] = c
	}
	s.cmu.Unlock()
	select {
	case c.slot <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		<-c.slot
		return nil, err
	}
	s.cmu.Lock()
	defer s.cmu.Unlock()
	s.owners++
	return c, nil
}

// leave ends the caller's ownership of c. A claim whose exchange the owner
// left without an outcome is owed its release.
func (s *fileStore) leave(c *custody) {
	s.mu.Lock()
	if c.claim != nil && c.owed == nil {
		released := *c.claim
		released.Usability = UsabilityUnmarked
		c.owed = &released
	}
	s.mu.Unlock()
	<-c.slot
	s.cmu.Lock()
	defer s.cmu.Unlock()
	s.owners--
	if s.owners == 0 {
		s.drained.Broadcast()
	}
}

// view is a key's entry as a read that writes no custody record sees it.
type view struct {
	entry Entry
	// owed is a write the custody owes and has not committed: a held pair, a
	// release or a mark, which owedMark names. sending is a refresh of this
	// store in flight.
	owed, sending bool
	owedMark      Usability
}

// peek answers key's entry with what its custody holds, without taking the
// key's owner or writing a custody record.
func (s *fileStore) peek(b *observe.Batch, key string) (view, error) {
	if !validKey(key) {
		return view{}, ErrRecordInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e, err := s.entryHeld(b, key, false)
	if err != nil {
		return view{}, err
	}
	s.cmu.Lock()
	c := s.custodies[key]
	s.cmu.Unlock()
	v := view{entry: e}
	if c != nil {
		v.owed, v.sending = c.owed != nil, c.claim != nil && c.owed == nil
		if v.owed {
			v.owedMark = c.owed.Usability
		}
	}
	return v, nil
}

// load answers c's key's entry to its owner, writing first what the custody
// owes; one that fails answers its error and no entry. A claim the file holds
// that this store did not make was left by a writer that has ended, and is
// released.
func (s *fileStore) load(b *observe.Batch, c *custody) (Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.isClosing() {
		return Entry{}, ErrClosed
	}
	if c.owed != nil {
		if _, _, err := s.settleOwed(b, c); err != nil {
			return Entry{}, err
		}
	}
	st, err := s.state(false, c.key)
	if err != nil {
		return Entry{}, err
	}
	r, ok := st.records[c.key]
	switch {
	case !ok:
		return Entry{AbsentAt: st.absent[c.key]}, nil
	case r.count(openUnopenable) > 0:
		return Entry{Record: r.rec, Present: true, Unopenable: true}, nil
	case r.rec.Usability == UsabilityRefreshing:
		return s.releaseForeign(b, st, c.key, r)
	}
	if s.out == nil {
		_, _ = s.reseal(b, st, c.key)
	}
	return Entry{Record: r.rec, Present: true}, nil
}

func (s *fileStore) releaseForeign(b *observe.Batch, st *fileState, key string, r *row) (Entry, error) {
	next := r.rec
	next.Usability = UsabilityUnmarked
	next.Revision++
	st.records[key] = r.with(&next)
	if err := s.commit(b, st, key, next.Family, maxFileBytes, false); err != nil {
		return Entry{}, err
	}
	s.outcome(b, &next, forgeapi.CredRefreshDue, 0, "a refresh of an ended process left no outcome")
	return Entry{Record: next, Present: true}, nil
}

// outcome counts and logs, through b, one refresh of rec ending at reached:
// at Info where it reached CredValid, else at Warn naming failure. The line
// names the family, the instance and the status, never a key or a token.
func (s *fileStore) outcome(b *observe.Batch, rec *Record, reached forgeapi.CredState, status int, failure string) {
	family := rec.Family
	if c := s.counters; c.RefreshOutcome != nil {
		b.Add(func() { c.RefreshOutcome(family, reached) })
	}
	level, instance := slog.LevelWarn, rec.WebBaseURL
	if reached == forgeapi.CredValid {
		level = slog.LevelInfo
	}
	s.log(b, func(l *slog.Logger) {
		l.Log(context.Background(), level, "forgeapi credential refresh", "family", family.String(), "instance", instance,
			"state", reached.String(), "status", status, "failure", failure)
	})
}

// claim writes cur, the record the owner read, marked refreshing, before its
// refresh is sent, and answers the claim as committed; false is a record that
// changed since the read. It refuses a refresh that would leave the claim no
// room to settle. Where it answers any error nothing may be sent: a claim not
// acknowledged is released by the owner's next read.
func (s *fileStore) claim(b *observe.Batch, c *custody, cur *Record) (Record, bool, error) {
	if cur.Usability != UsabilityUnmarked {
		return Record{}, false, ErrRecordInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if c.claim != nil {
		return Record{}, false, ErrRecordInvalid
	}
	st, err := s.state(true, "")
	if err != nil {
		return Record{}, false, err
	}
	stored, held := st.records[c.key]
	switch {
	case !held || !stored.rec.Equal(cur):
		return Record{}, false, nil
	case stored.count(openUnopenable) > 0:
		return Record{}, false, ErrRecordInvalid
	}
	next := stored.rec
	next.Usability = UsabilityRefreshing
	next.Revision++
	st.records[c.key] = stored.with(&next)
	err = s.commit(b, st, c.key, next.Family, maxFileBytes, true)
	switch {
	case err == nil:
		c.claim = &next
	case errors.Is(err, ErrNotAcknowledged):
		released := next
		released.Usability = UsabilityUnmarked
		c.claim, c.owed = &next, &released
	default:
		return Record{}, false, err
	}
	answer := next
	answer.Scopes = slices.Clone(next.Scopes)
	return answer, true, err
}

// owe settles the owner's claim with next once its exchange ended: the claim
// released, unmarked over the same pair, where nothing settled the pair; the
// successor; or a mark. It answers the committed record; false is a claim a
// public write replaced or removed, after which nothing is owed. A write
// that fails leaves next owed to the owner's next read, and one not
// acknowledged holds it as the store stamped it.
func (s *fileStore) owe(b *observe.Batch, c *custody, next *Record) (Record, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c.claim == nil || c.owed != nil || !custodial(c.claim, next) {
		return Record{}, false, ErrRecordInvalid
	}
	owed := *next
	owed.Scopes = slices.Clone(next.Scopes)
	c.owed = &owed
	rec, ok, err := s.settleOwed(b, c)
	if errors.Is(err, ErrRecordInvalid) {
		// A record the file cannot hold never becomes owed: the owner may
		// still settle its claim with a mark.
		c.owed = nil
	}
	return rec, ok, err
}

// custodial reports whether next is a write the custody may make over claim:
// another pair, its times, scopes and mark, under the claim's lineage.
func custodial(claim, next *Record) bool {
	if next.Usability == UsabilityRefreshing || next.Binding != 0 && next.Binding != claim.Binding {
		return false
	}
	c := *next
	c.Token, c.RefreshToken, c.Scopes, c.Usability = claim.Token, claim.RefreshToken, claim.Scopes, claim.Usability
	c.Issued, c.IssuerCreated, c.Expiry, c.RefreshExpiry = claim.Issued, claim.IssuerCreated, claim.Expiry, claim.RefreshExpiry
	c.Binding, c.Revision, c.SettingsRevision = claim.Binding, claim.Revision, claim.SettingsRevision
	return c.Equal(claim)
}

// settleOwed writes c's owed record over its claim inside the caller's hold
// of mu, through served, so an owner admitted before Close writes it. A
// stored record equal to the stamped one is that write landed; a stored
// record that is neither it nor the claim ends the custody.
func (s *fileStore) settleOwed(b *observe.Batch, c *custody) (Record, bool, error) {
	st, err := s.served(true, "")
	if err != nil {
		return Record{}, false, err
	}
	stored, held := st.records[c.key]
	switch {
	case held && c.stamped != nil && stored.rec.Equal(c.stamped):
		done := stored.rec
		c.claim, c.owed, c.stamped = nil, nil, nil
		return done, true, nil
	case !held || !stored.rec.Equal(c.claim):
		s.dropped(b, c)
		c.claim, c.owed, c.stamped = nil, nil, nil
		return Record{}, false, nil
	}
	next := *c.owed
	next.Binding, next.Revision, next.SettingsRevision = c.claim.Binding, c.claim.Revision+1, c.claim.SettingsRevision
	c.stamped = nil
	st.records[c.key] = stored.with(&next)
	err = s.commit(b, st, c.key, next.Family, maxFileBytes, false)
	switch {
	case err == nil:
		c.claim, c.owed = nil, nil
	case errors.Is(err, ErrNotAcknowledged):
		stamped := next
		c.stamped = &stamped
	default:
		return Record{}, false, err
	}
	next.Scopes = slices.Clone(next.Scopes)
	return next, true, err
}

// dropped logs a successor the custody drops because its claim was replaced
// or removed: the pair was never written, so no copy of it remains.
func (s *fileStore) dropped(b *observe.Batch, c *custody) {
	if c.owed.Usability != UsabilityUnmarked || c.owed.Token.Equal(c.claim.Token) {
		return
	}
	family, instance := c.claim.Family.String(), c.claim.WebBaseURL
	s.log(b, func(l *slog.Logger) {
		l.Warn("forgeapi refreshed credential dropped: its connection was replaced during the refresh",
			"family", family, "instance", instance)
	})
}

// log hands line the store's logger through b. A line names no key, path or
// secret.
func (s *fileStore) log(b *observe.Batch, line func(*slog.Logger)) {
	logger := s.logger
	b.Add(func() {
		if logger == nil {
			logger = slog.Default()
		}
		line(logger)
	})
}

// awaitRefresh waits for key's refresh in flight, bounded by ctx, and
// finishes what its custody owes.
func (s *fileStore) awaitRefresh(ctx context.Context, b *observe.Batch, key string) error {
	c, err := s.acquire(ctx, key)
	if err != nil {
		return err
	}
	defer s.leave(c)
	_, err = s.load(b, c)
	return err
}

// AwaitRefresh returns once no refresh of key is in flight in this store: it
// waits for one, bounded by ctx, writes what a refresh left owed, and
// releases a claim a writer that has ended made. It sends nothing. It answers
// ctx's error where ctx ends first, and a store error where that write
// fails.
func (s *FileStore) AwaitRefresh(ctx context.Context, key string) error {
	var b observe.Batch
	defer s.deliver(&b)
	return s.core.awaitRefresh(ctx, &b, key)
}

// claimed answers the rows of st that are claims still owing a write: each
// key's claim this store holds where st holds it as stamped, and key's where
// claiming is set.
func (s *fileStore) claimed(st *fileState, key string, claiming bool) []*row {
	s.cmu.Lock()
	defer s.cmu.Unlock()
	var out []*row
	for k, c := range s.custodies {
		r, held := st.records[k]
		if held && (claiming && k == key || c.claim != nil && r.rec.Equal(c.claim)) {
			out = append(out, r)
		}
	}
	return out
}

// revisionsLeft reports whether every claim's owed write has a revision
// left.
func revisionsLeft(claims []*row) bool {
	for _, r := range claims {
		if r.rec.Revision+1 > transport.MaxSafeInteger {
			return false
		}
	}
	return true
}

// growth answers the bytes the claims' owed writes may add to the file, each
// counted at its largest successor.
func growth(claims []*row) int {
	n := 0
	for _, r := range claims {
		n += max(0, successorBytes(r)-rowBytes(r))
	}
	return n
}

var (
	// longestScopes is the 4 KiB scope bound spent on one-byte scopes, the
	// spelling that costs the most bytes in the file.
	longestScopes = slices.Repeat([]string{"s"}, maxScopeBytes)
	// latestInstant has the longest spelling the file writes.
	latestInstant = time.Date(9999, 12, 31, 23, 59, 59, 999_999_999, time.UTC)
	longestToken  = strings.Repeat("A", sealed.AtRestLen(maxTokenBytes))
)

// successorBytes answers the bytes the largest write a claim may owe takes:
// both tokens at their bound, the scopes and every time at their longest,
// and the longest mark. A successor, a release and a mark are no larger.
func successorBytes(r *row) int {
	m := *r
	m.rec.Scopes = longestScopes
	m.rec.Issued, m.rec.IssuerCreated, m.rec.Expiry, m.rec.RefreshExpiry = latestInstant, latestInstant, latestInstant, latestInstant
	m.rec.Usability = UsabilityReconnectRequired
	m.sealed[fieldToken], m.sealed[fieldRefreshToken] = longestToken, longestToken
	return rowBytes(&m)
}

// rowBytes answers the bytes r's record takes in the file. A sealed value's
// length follows from its payload's alone (sealed.AtRestLen), so a value not
// sealed yet is measured as one of that length.
func rowBytes(r *row) int {
	m := *r
	for f := range fieldCount {
		if n := payloadLen(&m.rec, f); m.sealed[f] == "" && n > 0 {
			m.sealed[f] = strings.Repeat("A", sealed.AtRestLen(n))
		}
	}
	var buf bytes.Buffer
	w := fileWriter{enc: jsontext.NewEncoder(&buf)}
	w.record("", &m)
	return buf.Len()
}

func payloadLen(rec *Record, f field) int {
	switch f {
	case fieldToken:
		return len(rec.Token.Reveal())
	case fieldRefreshToken:
		return len(rec.RefreshToken.Reveal())
	case fieldDestination:
		if rec.Destination.IsZero() {
			return 0
		}
		return len(rec.Destination.sum)
	default:
		return len(rec.Settings.Reveal())
	}
}
