package creds

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/go/core/masked"
)

var errHook = errors.New("the hook refused")

// issuerOptions reach a fake issuer on a loopback address, then opts.
func issuerOptions(opts ...forgeapi.Option) []forgeapi.Option {
	return append([]forgeapi.Option{forgeapi.WithPrivateAddresses(true), forgeapi.WithLogger(slog.New(slog.DiscardHandler))}, opts...)
}

// dueRecord is a GitLab rotating record saved for conn under opts, valid for
// one more minute and so inside its refresh lead.
func dueRecord(t *testing.T, conn forgeapi.Connection, opts []forgeapi.Option) Record {
	t.Helper()
	d, err := forgeapi.DestinationOf(conn, opts...)
	if err != nil {
		t.Fatalf("Setup: DestinationOf = %v", err)
	}
	digest, err := DigestDestination(conn, opts...)
	if err != nil {
		t.Fatalf("Setup: DigestDestination = %v", err)
	}
	now := time.Now()
	return Record{
		Family: conn.Family, WebBaseURL: d.Web(), Kind: forgeapi.CredKindRotatingOAuth,
		Token: masked.NewSecret("access-1"), RefreshToken: masked.NewSecret("refresh-1"), ClientID: "client-1",
		Account: "person", Issued: now.Add(-8 * time.Hour), Expiry: now.Add(time.Minute),
		Destination: digest,
	}
}

// custodyOf is a custody over s that logs nowhere, then opts.
func custodyOf(s Keeper, opts ...Option) *Custody {
	return NewCustody(s, append([]Option{WithLogger(slog.New(slog.DiscardHandler))}, opts...)...)
}

func mustSource(t *testing.T, conn forgeapi.Connection, c *Custody, key string, binding int64, opts []forgeapi.Option) *StoredSource {
	t.Helper()
	src, err := c.Source(conn, key, binding, opts...)
	if err != nil {
		t.Fatalf("Setup: Source = %v", err)
	}
	return src
}

// saved is one due row at "k" over f, its custody and its source.
type saved struct {
	*MemStore
	custody *Custody
	src     *StoredSource
	made    Record
	conn    forgeapi.Connection
	opts    []forgeapi.Option
}

func saveDue(t *testing.T, f *fakeIssuer, edit func(*Record), opts []Option, fopts ...forgeapi.Option) *saved {
	t.Helper()
	s := &saved{MemStore: &MemStore{}, conn: connection(f.srv, forgeapi.FamilyGitLab), opts: issuerOptions(fopts...)}
	s.custody = custodyOf(s.MemStore, opts...)
	rec := dueRecord(t, s.conn, s.opts)
	if edit != nil {
		edit(&rec)
	}
	s.made = s.Seed(t, "k", rec)
	s.src = mustSource(t, s.conn, s.custody, "k", s.made.Binding, s.opts)
	return s
}

func within(t *testing.T, what string, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("%s did not return within five seconds", what)
	}
}

// rotating is a fake issuer whose live refresh token is refresh-1.
func rotating(t *testing.T) (*fakeIssuer, *rotatingIssuer) {
	t.Helper()
	ri := &rotatingIssuer{live: "refresh-1"}
	return newFakeIssuer(t, ri.ServeHTTP), ri
}

// outcomes records each RefreshOutcome a custody counts.
type outcomes struct {
	got []forgeapi.CredState
	mu  sync.Mutex
}

func (o *outcomes) counters() forgeapi.Counters {
	return forgeapi.Counters{RefreshOutcome: func(_ forgeapi.Family, s forgeapi.CredState) {
		o.mu.Lock()
		defer o.mu.Unlock()
		o.got = append(o.got, s)
	}}
}

func (o *outcomes) states() []forgeapi.CredState {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]forgeapi.CredState(nil), o.got...)
}

// endWait ends the wait before k's next refresh.
func (s *saved) endWait(t *testing.T) {
	t.Helper()
	l, err := s.custody.lane("k")
	if err == nil {
		err = l.enter(t.Context())
	}
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	l.hold = unsettled{}
	l.leave()
}

func codeOf(err error) string {
	if fe, ok := errors.AsType[*forgeapi.Error](err); ok {
		return fe.Code
	}
	return ""
}

func TestABeforeRefusalLeavesThePair(t *testing.T) {
	f, ri := rotating(t)
	var o outcomes
	var allowed atomic.Bool
	s := saveDue(t, f, nil, []Option{WithCounters(o.counters())}, forgeapi.WithAttemptHook(forgeapi.AttemptHook{
		Before: func(context.Context, forgeapi.Attempt) error {
			if allowed.Load() {
				return nil
			}
			return errHook
		},
	}))
	tok, err := s.src.Token(t.Context())
	if !errors.Is(err, errHook) || codeOf(err) != forgeapi.CodeAttemptRefused || tok != "" {
		t.Errorf("Token = %q, %v, want no token and CodeAttemptRefused carrying the hook's error", tok, err)
	}
	if n := len(f.requests()); n != 0 {
		t.Errorf("the issuer saw %d request(s), want none", n)
	}
	if r := s.Saved(t, "k"); !r.Equal(&s.made) {
		t.Errorf("the record = %+v, want it unchanged", r)
	}
	if got := o.states(); len(got) != 0 {
		t.Errorf("RefreshOutcome ran with %v, want no outcome for a refused attempt", got)
	}
	allowed.Store(true)
	if tok, err := s.src.Token(t.Context()); err != nil || tok != "access-n" {
		t.Errorf("the next Token = %q, %v, want it refreshed at once", tok, err)
	}
	if rotated, reused := ri.counts(); rotated != 1 || reused != 0 {
		t.Errorf("the issuer rotated %d and saw %d reused, want one refresh", rotated, reused)
	}
}

func TestTheVerdictReachesTheRecord(t *testing.T) {
	cases := []struct {
		answer  http.HandlerFunc
		name    string
		code    string
		token   string
		mark    Usability
		outcome forgeapi.CredState
	}{
		{name: "rotated", answer: answerJSON(http.StatusOK, rotation("Bearer")), token: "access-2", outcome: forgeapi.CredValid},
		{name: "refused", answer: answerJSON(http.StatusBadRequest, `{"error":"invalid_grant"}`), code: forgeapi.CodeReconnectRequired, mark: UsabilityReconnectRequired, outcome: forgeapi.CredReconnectRequired},
		{name: "replaced by a pair no store can hold", answer: answerJSON(http.StatusOK, rotation("mac")), code: forgeapi.CodeReconnectRequired, mark: UsabilitySpent, outcome: forgeapi.CredReconnectRequired},
		{name: "unanswered", answer: answerJSON(http.StatusServiceUnavailable, `{"error":"invalid_grant"}`), token: "access-1", outcome: forgeapi.CredRefreshDue},
		{name: "throttled", answer: answerJSON(http.StatusTooManyRequests, `{}`, "Retry-After", "30"), token: "access-1", outcome: forgeapi.CredRefreshDue},
		{name: "declined", answer: answerJSON(http.StatusBadRequest, `{"error":"invalid_client"}`), token: "access-1", outcome: forgeapi.CredRefreshDue},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeIssuer(t, tc.answer)
			var o outcomes
			s := saveDue(t, f, nil, []Option{WithCounters(o.counters())})
			tok, err := s.src.Token(t.Context())
			if codeOf(err) != tc.code || tok != tc.token {
				t.Errorf("Token = %q, %v, want %q and code %q", tok, err, tc.token, tc.code)
			}
			if r := s.Saved(t, "k"); r.Usability != tc.mark || r.Binding != s.made.Binding || tc.token != "" && r.Token.Reveal() != tc.token {
				t.Errorf("the record = %+v, want it marked %s under binding %d", r, tc.mark, s.made.Binding)
			}
			if got := o.states(); len(got) != 1 || got[0] != tc.outcome {
				t.Errorf("RefreshOutcome ran with %v, want [%v]", got, tc.outcome)
			}
			if tc.mark == UsabilityUnmarked {
				return
			}
			if _, err := s.src.Token(t.Context()); codeOf(err) != forgeapi.CodeReconnectRequired {
				t.Errorf("the next Token = %v, want CodeReconnectRequired", err)
			}
			if got := s.src.State(); got != forgeapi.CredReconnectRequired {
				t.Errorf("State = %v, want reconnect_required", got)
			}
			if n := len(f.requests()); n != 1 {
				t.Errorf("the issuer saw %d request(s), want only the first refresh", n)
			}
		})
	}
}

// TestAnOutageDoesNotEndTheSignIn refreshes at an issuer that is down, then
// back: the pair is kept, its token served while it is good, and the issuer
// asked again once the wait is over.
func TestAnOutageDoesNotEndTheSignIn(t *testing.T) {
	outages := map[string]http.HandlerFunc{
		"unavailable": answerJSON(http.StatusServiceUnavailable, `{}`),
		"bad gateway": answerJSON(http.StatusBadGateway, `<html>`),
		"no answer":   resetAfterRead,
		"an error page at 200": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("<html>maintenance</html>"))
		},
	}
	for name, down := range outages {
		t.Run(name, func(t *testing.T) {
			setRefreshRetry(t, time.Hour)
			f := newFakeIssuer(t, down)
			s := saveDue(t, f, nil, nil)
			for range 3 {
				if tok, err := s.src.Token(t.Context()); err != nil || tok != "access-1" {
					t.Fatalf("Token during the outage = %q, %v, want the stored token", tok, err)
				}
			}
			if tok, state, err := s.src.StoredToken(t.Context()); err != nil || state != forgeapi.CredRefreshDue || tok.Reveal() != "access-1" {
				t.Errorf("StoredToken during the outage = %q, %v, %v, want the stored token, refresh_due", tok.Reveal(), state, err)
			}
			if n := len(f.requests()); n != 1 {
				t.Errorf("the issuer saw %d request(s) inside the wait, want 1", n)
			}

			s.endWait(t)
			f.script(answerJSON(http.StatusOK, rotation("Bearer")))
			if tok, err := s.src.Token(t.Context()); err != nil || tok != "access-2" {
				t.Errorf("Token after the outage = %q, %v, want the refreshed token", tok, err)
			}
			for _, r := range f.requests() {
				if got := r.form.Get("refresh_token"); got != "refresh-1" {
					t.Errorf("a refresh sent %q, want refresh-1", got)
				}
			}
		})
	}
}

func expiredPair(r *Record) { r.Expiry = time.Now().Add(-time.Second) }

func TestAnExpiredTokenWaitsForTheNextRefresh(t *testing.T) {
	setRefreshRetry(t, time.Minute)
	f := newFakeIssuer(t, answerJSON(http.StatusServiceUnavailable, `{}`))
	s := saveDue(t, f, expiredPair, nil)
	last := time.Hour
	for i := range 2 {
		tok, err := s.src.Token(t.Context())
		fe, _ := errors.AsType[*forgeapi.Error](err)
		if tok != "" || fe == nil || !fe.Retryable || fe.Kind != forgeapi.KindTransient || fe.Code != "" || !fe.Source || fe.Status != http.StatusServiceUnavailable {
			t.Fatalf("Token %d = %q, %+v, want no token and the 503's retryable transient error", i, tok, fe)
		}
		if fe.RetryAfter <= 0 || fe.RetryAfter > time.Minute || fe.RetryAfter >= last {
			t.Errorf("Token %d answers RetryAfter %v after %v, want what is left of the minute", i, fe.RetryAfter, last)
		}
		last = fe.RetryAfter
	}
	if n := len(f.requests()); n != 1 {
		t.Errorf("the issuer saw %d request(s), want 1", n)
	}
	if got := s.src.State(); got != forgeapi.CredRefreshDue {
		t.Errorf("State = %v, want refresh_due", got)
	}
}

func TestAnUnreachableIssuerIsAskedOnceInTheWait(t *testing.T) {
	setRefreshRetry(t, time.Hour)
	f, _ := rotating(t)
	var o outcomes
	s := saveDue(t, f, nil, []Option{WithCounters(o.counters())})
	f.srv.Close()
	for range 3 {
		if tok, err := s.src.Token(t.Context()); err != nil || tok != "access-1" {
			t.Fatalf("Token with the issuer unreachable = %q, %v, want the stored token", tok, err)
		}
	}
	if got := o.states(); !slices.Equal(got, []forgeapi.CredState{forgeapi.CredRefreshDue}) {
		t.Errorf("RefreshOutcome ran with %v, want one attempt in the wait", got)
	}
}

// TestANewSignInWaitsForNoOtherPairsRefresh replaces a pair whose refresh got
// no answer by another due one: its refresh is sent at once.
func TestANewSignInWaitsForNoOtherPairsRefresh(t *testing.T) {
	setRefreshRetry(t, time.Hour)
	f := newFakeIssuer(t, answerJSON(http.StatusServiceUnavailable, `{}`))
	s := saveDue(t, f, nil, nil)
	if tok, err := s.src.Token(t.Context()); err != nil || tok != "access-1" {
		t.Fatalf("Setup: Token = %q, %v, want the stored token", tok, err)
	}
	next := dueRecord(t, s.conn, s.opts)
	next.Token, next.RefreshToken = masked.NewSecret("access-b"), masked.NewSecret("refresh-b")
	again := s.Seed(t, "k", next)
	f.script(answerJSON(http.StatusOK, rotation("Bearer")))
	if tok, err := mustSource(t, s.conn, s.custody, "k", again.Binding, s.opts).Token(t.Context()); err != nil || tok != "access-2" {
		t.Errorf("Token of the new sign-in = %q, %v, want it refreshed", tok, err)
	}
	if _, err := s.src.Token(t.Context()); codeOf(err) != forgeapi.CodeReconnectRequired {
		t.Errorf("Token of the replaced sign-in's source = %v, want CodeReconnectRequired", err)
	}
}

// A process that stopped during a refresh leaves the pair as it was, and the
// issuer's own refusal of it ends the sign-in.
func TestALostRotationEndsAtTheIssuersRefusal(t *testing.T) {
	setRefreshRetry(t, 0)
	ri := &rotatingIssuer{live: "refresh-1"}
	lose := true
	f := newFakeIssuer(t, func(w http.ResponseWriter, r *http.Request) {
		if lose {
			lose = false
			ri.ServeHTTP(httptest.NewRecorder(), r)
			answerJSON(http.StatusBadGateway, `{}`)(w, r)
			return
		}
		ri.ServeHTTP(w, r)
	})
	s := saveDue(t, f, nil, nil)
	if tok, err := s.src.Token(t.Context()); err != nil || tok != "access-1" {
		t.Fatalf("Token with the rotation lost = %q, %v, want the stored token", tok, err)
	}
	src := mustSource(t, s.conn, custodyOf(s.MemStore), "k", s.made.Binding, s.opts)
	for i := range 2 {
		if _, err := src.Token(t.Context()); codeOf(err) != forgeapi.CodeReconnectRequired {
			t.Errorf("Token %d of the next process = %v, want CodeReconnectRequired", i, err)
		}
	}
	if r := s.Saved(t, "k"); r.Usability != UsabilityReconnectRequired {
		t.Errorf("the record is %s, want reconnect_required", r.Usability)
	}
	if n := len(f.requests()); n != 2 {
		t.Errorf("the issuer saw %d request(s), want 2", n)
	}
}

var errDisk = errors.New("no space left on device")

// An app that cannot save spends no pair.
func TestARefreshIsSentOnlyWhereTheStoreSaves(t *testing.T) {
	for name, tc := range map[string]struct {
		update func(ctx context.Context, next Stored, write func() bool) (bool, error)
		cause  error
	}{
		"an error": {func(context.Context, Stored, func() bool) (bool, error) { return false, errDisk }, errDisk},
		"an error beside true": {func(_ context.Context, _ Stored, write func() bool) (bool, error) {
			return write(), errDisk
		}, errDisk},
		"false for a row it holds": {func(context.Context, Stored, func() bool) (bool, error) { return false, nil }, errUpdateRefused},
	} {
		t.Run(name, func(t *testing.T) {
			f, _ := rotating(t)
			s := saveDue(t, f, nil, nil)
			s.Script(tc.update)
			if tok, err := s.src.Token(t.Context()); tok != "" || codeOf(err) != forgeapi.CodeStoreFailed || !errors.Is(err, tc.cause) {
				t.Errorf("Token = %q, %v, want no token and CodeStoreFailed reaching %v", tok, err, tc.cause)
			}
			if n := len(f.requests()); n != 0 {
				t.Errorf("the issuer saw %d request(s), want none", n)
			}
			s.Script(nil)
			if tok, err := s.src.Token(t.Context()); err != nil || tok != "access-n" {
				t.Errorf("Token once the store saves = %q, %v, want it refreshed", tok, err)
			}
		})
	}
}

// failSecond scripts the save of a refresh's answer, the second Update of a
// Token, to end as end says.
func (s *saved) failSecond(end func(write func() bool) (bool, error)) {
	n := 0
	s.Script(func(_ context.Context, _ Stored, write func() bool) (bool, error) {
		if n++; n == 2 {
			return end(write)
		}
		return write(), nil
	})
}

func TestAPairTheStoreDidNotTakeIsSavedByTheNextToken(t *testing.T) {
	for name, end := range map[string]func(write func() bool) (bool, error){
		"not saved":                func(func() bool) (bool, error) { return false, errDisk },
		"saved, its answer lost":   func(write func() bool) (bool, error) { write(); return false, errDisk },
		"false for a row it holds": func(func() bool) (bool, error) { return false, nil },
	} {
		t.Run(name, func(t *testing.T) {
			f, ri := rotating(t)
			s := saveDue(t, f, nil, nil)
			s.failSecond(end)
			if tok, err := s.src.Token(t.Context()); tok != "" || codeOf(err) != forgeapi.CodeStoreFailed {
				t.Errorf("Token with the save failing = %q, %v, want no token and CodeStoreFailed", tok, err)
			}
			if got := s.src.State(); got != forgeapi.CredRefreshDue {
				t.Errorf("State with the pair unsaved = %v, want refresh_due", got)
			}
			if tok, _, err := s.src.StoredToken(t.Context()); !tok.IsZero() || err == nil {
				t.Errorf("StoredToken with the pair unsaved = %v, %v, want no token: the saved one is spent", tok, err)
			}
			if tok, err := s.src.Token(t.Context()); err != nil || tok != "access-n" {
				t.Errorf("the next Token = %q, %v, want the new pair's token", tok, err)
			}
			if rotated, reused := ri.counts(); rotated != 1 || reused != 0 {
				t.Errorf("the issuer rotated %d times and saw %d reused, want one refresh", rotated, reused)
			}
			if got := s.src.State(); got != forgeapi.CredValid || s.Saved(t, "k").Token.Reveal() != "access-n" {
				t.Errorf("State = %v, the record %+v, want the new pair saved", got, s.Saved(t, "k"))
			}
		})
	}
}

func TestAnUnsavedMarkReadsReconnectRequired(t *testing.T) {
	f := newFakeIssuer(t, answerJSON(http.StatusOK, rotation("mac")))
	s := saveDue(t, f, nil, nil)
	s.failSecond(func(func() bool) (bool, error) { return false, errDisk })
	if _, err := s.src.Token(t.Context()); codeOf(err) != forgeapi.CodeReconnectRequired {
		t.Errorf("Token = %v, want CodeReconnectRequired with the mark unsaved", err)
	}
	if got := s.src.State(); got != forgeapi.CredReconnectRequired {
		t.Errorf("State with the mark unsaved = %v, want reconnect_required", got)
	}
	if tok, _, err := s.src.StoredToken(t.Context()); !tok.IsZero() || codeOf(err) != forgeapi.CodeReconnectRequired || !strings.Contains(err.Error(), "spent") {
		t.Errorf("StoredToken with the mark unsaved = %v, %v, want no token and CodeReconnectRequired naming the spent pair", tok, err)
	}
	if _, err := s.src.Token(t.Context()); codeOf(err) != forgeapi.CodeReconnectRequired {
		t.Errorf("the next Token = %v, want CodeReconnectRequired", err)
	}
	if r := s.Saved(t, "k"); r.Usability != UsabilitySpent {
		t.Errorf("the record is %s, want the mark saved by the next Token", r.Usability)
	}
	if n := len(f.requests()); n != 1 {
		t.Errorf("the issuer saw %d request(s), want one", n)
	}
}

// A person's own save or removal during a refresh wins: the new pair is
// dropped and never handed out.
func TestARowChangedDuringItsRefreshKeepsTheChange(t *testing.T) {
	for name, change := range map[string]func(t *testing.T, s *saved){
		"removed":  func(_ *testing.T, s *saved) { s.Remove("k") },
		"replaced": func(t *testing.T, s *saved) { s.Seed(t, "k", s.made) },
	} {
		t.Run(name, func(t *testing.T) {
			var logged strings.Builder
			var s *saved
			f := newFakeIssuer(t, func(w http.ResponseWriter, r *http.Request) {
				change(t, s)
				answerJSON(http.StatusOK, rotation("bearer"))(w, r)
			})
			s = saveDue(t, f, nil, []Option{WithLogger(slog.New(slog.NewTextHandler(&logged, nil)))})
			if tok, err := s.src.Token(t.Context()); tok != "" || codeOf(err) != forgeapi.CodeReconnectRequired {
				t.Errorf("Token = %q, %v, want no token and CodeReconnectRequired", tok, err)
			}
			if out := logged.String(); !strings.Contains(out, "refreshed credential dropped") || strings.Contains(out, "access-2") || strings.Contains(out, "refresh-2") {
				t.Errorf("the log = %q, want the dropped line and no token", out)
			}
			if r := s.Saved(t, "k"); name == "removed" && r.Kind != forgeapi.CredKindUnknown || name == "replaced" && r.Token.Reveal() != "access-1" {
				t.Errorf("the record = %+v, want the change kept", r)
			}
			if n := len(f.requests()); n != 1 {
				t.Errorf("the issuer saw %d request(s), want the refresh alone", n)
			}
		})
	}
}

// The token of a connection removed during a refresh that got no answer is
// not handed out either.
func TestARemovedRowHandsOutNoOldToken(t *testing.T) {
	var s *saved
	f := newFakeIssuer(t, func(w http.ResponseWriter, r *http.Request) {
		s.Remove("k")
		answerJSON(http.StatusServiceUnavailable, `{}`)(w, r)
	})
	s = saveDue(t, f, nil, nil)
	if tok, err := s.src.Token(t.Context()); tok != "" || codeOf(err) != forgeapi.CodeReconnectRequired {
		t.Errorf("Token = %q, %v, want no token and CodeReconnectRequired", tok, err)
	}
}

func TestARefreshOutcomeMayCallTheSourceAndCustody(t *testing.T) {
	for name, answer := range map[string]http.HandlerFunc{
		"rotated": answerJSON(http.StatusOK, rotation("bearer")),
		"refused": answerJSON(http.StatusBadRequest, `{"error":"invalid_grant"}`),
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeIssuer(t, answer)
			var s *saved
			ran := 0
			var held error
			counters := forgeapi.Counters{RefreshOutcome: func(forgeapi.Family, forgeapi.CredState) {
				ran++
				_ = s.src.State()
				_, _, _ = s.src.StoredToken(context.Background())
				_, _ = s.custody.Load(context.Background(), "k")
				ctx, cancel := context.WithTimeout(context.Background(), time.Second)
				defer cancel()
				var release func()
				if release, held = s.custody.Hold(ctx, "k"); held == nil {
					release()
				}
			}}
			s = saveDue(t, f, nil, []Option{WithCounters(counters)})
			done := make(chan struct{})
			go func() { defer close(done); _, _ = s.src.Token(t.Context()) }()
			within(t, "Token", done)
			if ran != 1 || held != nil {
				t.Errorf("RefreshOutcome ran %d times, its Hold = %v, want once and the key free", ran, held)
			}
		})
	}
}

// blocking is an issuer that reports each refresh on arrived and answers it
// once release is closed.
func blocking(t *testing.T, answer http.HandlerFunc) (f *fakeIssuer, arrived chan struct{}, release func()) {
	t.Helper()
	arrived = make(chan struct{}, 8)
	hold := make(chan struct{})
	release = sync.OnceFunc(func() { close(hold) })
	f = newFakeIssuer(t, func(w http.ResponseWriter, r *http.Request) {
		arrived <- struct{}{}
		<-hold
		answer(w, r)
	})
	t.Cleanup(release)
	return f, arrived, release
}

func TestStoredTokenWhileARefreshIsInFlight(t *testing.T) {
	f, arrived, release := blocking(t, answerJSON(http.StatusOK, rotation("bearer")))
	s := saveDue(t, f, nil, nil)
	done := make(chan error, 1)
	go func() {
		_, err := s.src.Token(context.Background())
		done <- err
	}()
	<-arrived
	if got := s.src.State(); got != forgeapi.CredRefreshing {
		t.Errorf("State during the refresh = %v, want refreshing", got)
	}
	tok, state, err := s.src.StoredToken(t.Context())
	if fe, _ := errors.AsType[*forgeapi.Error](err); !tok.IsZero() || state != forgeapi.CredRefreshing || fe == nil || !fe.Retryable || fe.Kind != forgeapi.KindTransient {
		t.Errorf("StoredToken during the refresh = %v, %v, %v, want no token and a transient, retryable refusal", tok, state, err)
	}
	release()
	if err := <-done; err != nil {
		t.Fatalf("the refreshing Token = %v", err)
	}
	if tok, state, err := s.src.StoredToken(t.Context()); err != nil || state != forgeapi.CredValid || tok.Reveal() != "access-2" {
		t.Errorf("StoredToken after the refresh = %v, %v, %v, want the successor and valid", tok.Reveal(), state, err)
	}
}

// A caller that leaves gets its context's error at once, and the answer of the
// refresh it started is saved.
func TestALeavingCallerLosesNoPair(t *testing.T) {
	f, arrived, release := blocking(t, answerJSON(http.StatusOK, rotation("bearer")))
	var o outcomes
	s := saveDue(t, f, nil, []Option{WithCounters(o.counters())})
	s.Script(func(ctx context.Context, _ Stored, write func() bool) (bool, error) {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		return write(), nil
	})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	var tok string
	var err error
	go func() { defer close(done); tok, err = s.src.Token(ctx) }()
	<-arrived
	cancel()
	within(t, "a Token whose caller left", done)
	if tok != "" || !errors.Is(err, context.Canceled) {
		t.Errorf("Token = %q, %v, want its context's error", tok, err)
	}
	release()
	free, err := s.custody.Hold(t.Context(), "k")
	if err != nil {
		t.Fatalf("Hold = %v", err)
	}
	free()
	if r := s.Saved(t, "k"); r.Token.Reveal() != "access-2" {
		t.Errorf("the record holds %q, want the new pair", r.Token.Reveal())
	}
	for end := time.Now().Add(5 * time.Second); len(o.states()) == 0 && time.Now().Before(end); {
		time.Sleep(time.Millisecond)
	}
	if got := o.states(); !slices.Equal(got, []forgeapi.CredState{forgeapi.CredValid}) {
		t.Errorf("RefreshOutcome ran with %v, want the refresh counted though its caller left", got)
	}
}

// A read that a whole refresh overtakes is read again: the token it found is
// dead by then.
func TestAReadOvertakenByARefreshIsReadAgain(t *testing.T) {
	f, _ := rotating(t)
	s := saveDue(t, f, nil, nil)
	s.AfterLoad(func() {
		if tok, err := s.src.Token(t.Context()); err != nil || tok != "access-n" {
			t.Errorf("Setup: the overtaking Token = %q, %v", tok, err)
		}
	})
	if tok, state, err := s.src.StoredToken(t.Context()); err != nil || state != forgeapi.CredValid || tok.Reveal() != "access-n" {
		t.Errorf("StoredToken = %q, %v, %v, want the new pair's token", tok.Reveal(), state, err)
	}
}

func TestManyCallersShareOneRefresh(t *testing.T) {
	f, ri := rotating(t)
	s := saveDue(t, f, nil, nil)
	second := mustSource(t, s.conn, s.custody, "k", s.made.Binding, s.opts)
	var wg sync.WaitGroup
	for i := range 20 {
		src := s.src
		if i%2 == 0 {
			src = second
		}
		wg.Go(func() {
			if tok, err := src.Token(t.Context()); err != nil || tok != "access-n" {
				t.Errorf("Token = %q, %v, want the refreshed token", tok, err)
			}
		})
	}
	wg.Wait()
	if rotated, reused := ri.counts(); rotated != 1 || reused != 0 {
		t.Errorf("the issuer rotated %d and saw %d reused, want one refresh", rotated, reused)
	}
}

func TestAGoodTokenNeedsNoSave(t *testing.T) {
	f, _ := rotating(t)
	s := saveDue(t, f, func(r *Record) { r.Issued, r.Expiry = time.Now(), time.Now().Add(2*time.Minute) }, nil)
	if got := s.src.State(); got != forgeapi.CredValid {
		t.Errorf("State of a two-minute token just issued = %v, want valid: the lead is capped at half its life", got)
	}
	if tok, err := s.src.Token(t.Context()); err != nil || tok != "access-1" || len(f.requests()) != 0 || s.Updates() != 0 {
		t.Errorf("Token = %q, %v with %d save(s), want the stored token, no refresh and no save", tok, err, s.Updates())
	}
}

func TestARowThatDoesNotOpenIsReconnectRequired(t *testing.T) {
	f, _ := rotating(t)
	s := saveDue(t, f, nil, nil)
	s.Put("k", Stored{Binding: s.made.Binding})
	if tok, err := s.src.Token(t.Context()); tok != "" || codeOf(err) != forgeapi.CodeReconnectRequired {
		t.Errorf("Token = %q, %v, want no token and CodeReconnectRequired", tok, err)
	}
	if got := s.src.State(); got != forgeapi.CredReconnectRequired {
		t.Errorf("State = %v, want reconnect_required", got)
	}
	if n := len(f.requests()) + s.Updates(); n != 0 {
		t.Errorf("%d request(s) and saves, want none", n)
	}
}

func TestASourceWithoutACredentialAsksForASignIn(t *testing.T) {
	f, _ := rotating(t)
	s := saveDue(t, f, nil, nil)
	for _, key := range []string{"none", "k"} { // no row, and a row saved since
		src := mustSource(t, s.conn, s.custody, key, 0, s.opts)
		if tok, err := src.Token(t.Context()); tok != "" || codeOf(err) != forgeapi.CodeReconnectRequired {
			t.Errorf("Token at %q = %q, %v, want CodeReconnectRequired", key, tok, err)
		}
	}
	if n := len(f.requests()); n != 0 {
		t.Errorf("the issuer saw %d request(s), want none", n)
	}
}

func TestCurrentAnswersNoRefreshToken(t *testing.T) {
	f, _ := rotating(t)
	s := saveDue(t, f, nil, nil)
	rec, err := s.src.Current(t.Context())
	if err != nil || rec.Token.Reveal() != "access-n" || !rec.RefreshToken.IsZero() || rec.Account != "person" || rec.Expiry.IsZero() {
		t.Errorf("Current = %+v, %v, want the refreshed record without its refresh token", rec, err)
	}
	if got := s.src.Family(); got != forgeapi.FamilyGitLab {
		t.Errorf("Family = %v, want gitlab", got)
	}
}
