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
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/go/masked"
	"github.com/cplieger/go/sealed/v2"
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
		Destination: digest, Settings: codecSettings(t, `{"slot":1}`),
	}
}

func mustSource(t *testing.T, conn forgeapi.Connection, s Store, key string, binding uint64, opts []forgeapi.Option) *StoredSource {
	t.Helper()
	src, err := NewStoredSource(conn, s, key, binding, opts...)
	if err != nil {
		t.Fatalf("Setup: NewStoredSource = %v", err)
	}
	return src
}

// rotating is a fake issuer whose live refresh token is refresh-1.
func rotating(t *testing.T) (*fakeIssuer, *rotatingIssuer) {
	t.Helper()
	ri := &rotatingIssuer{live: "refresh-1"}
	return newFakeIssuer(t, ri.ServeHTTP), ri
}

// outcomes records each RefreshOutcome a store counts.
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

// refusing refuses every refresh attempt before it is sent.
func refusing() forgeapi.Option {
	return forgeapi.WithAttemptHook(forgeapi.AttemptHook{Before: func(_ context.Context, a forgeapi.Attempt) error {
		if a.Op == refreshOp {
			return errHook
		}
		return nil
	}})
}

// endWait ends the wait before key's next refresh in s.
func endWait(t *testing.T, s *FileStore, key string) {
	t.Helper()
	c := mustAcquire(t, s, key)
	c.hold = unsettled{}
	s.core.leave(c)
}

// endWriter claims key's record in s and ends s's process as a kill does,
// leaving the claim in the file.
func endWriter(t *testing.T, s *FileStore, key string) Record {
	t.Helper()
	c, claim := mustClaim(t, s, key)
	s.core.leave(c)
	closeStore(t, s)
	return claim
}

func codeOf(err error) string {
	if fe, ok := errors.AsType[*forgeapi.Error](err); ok {
		return fe.Code
	}
	return ""
}

func TestABeforeRefusalReleasesTheClaim(t *testing.T) {
	t.Run("the release committed", func(t *testing.T) {
		f, _ := rotating(t)
		var o outcomes
		s := openStore(t, storeDir(t), WithCounters(o.counters()))
		conn, opts := connection(f.srv, forgeapi.FamilyGitLab), issuerOptions(refusing())
		made := mustCreate(t, s, "k", 0, dueRecord(t, conn, opts))
		src := mustSource(t, conn, s, "k", made.Binding, opts)

		tok, err := src.Token(t.Context())
		if !errors.Is(err, errHook) || codeOf(err) != forgeapi.CodeAttemptRefused || tok != "" {
			t.Errorf("Token = %q, %v, want no token and CodeAttemptRefused carrying the hook's error", tok, err)
		}
		if n := len(f.requests()); n != 0 {
			t.Errorf("the issuer saw %d request(s), want none", n)
		}
		if e := mustLoad(t, s, "k"); e.Record.Usability != UsabilityUnmarked || e.Record.Revision != made.Revision+2 || !e.Record.Token.Equal(made.Token) {
			t.Errorf("the record after the release = %+v, want the old pair unmarked at revision %d", e.Record, made.Revision+2)
		}
		if got := o.states(); len(got) != 0 {
			t.Errorf("RefreshOutcome ran with %v, want no outcome for a refused attempt", got)
		}
	})
	t.Run("the release failed", func(t *testing.T) {
		f, ri := rotating(t)
		dir := storeDir(t)
		s := openStore(t, dir)
		refuse := true
		var mu sync.Mutex
		hook := forgeapi.WithAttemptHook(forgeapi.AttemptHook{Before: func(context.Context, forgeapi.Attempt) error {
			mu.Lock()
			defer mu.Unlock()
			if refuse {
				return errHook
			}
			return nil
		}})
		conn, opts := connection(f.srv, forgeapi.FamilyGitLab), issuerOptions(hook)
		made := mustCreate(t, s, "k", 0, dueRecord(t, conn, opts))
		src := mustSource(t, conn, s, "k", made.Binding, opts)
		l := watchPhases(t, dir, "k")
		l.failNext("release", refused)

		if tok, err := src.Token(t.Context()); !errors.Is(err, errHook) || tok != "" {
			t.Errorf("Token with the release failing = %q, %v, want no token and the hook's error", tok, err)
		}
		if got := src.State(); got != forgeapi.CredRefreshDue {
			t.Errorf("State with the release owed = %v, want refresh_due", got)
		}
		mu.Lock()
		refuse = false
		mu.Unlock()
		tok, err := src.Token(t.Context())
		if err != nil || tok != "access-n" {
			t.Errorf("the next Token = %q, %v, want the refreshed token", tok, err)
		}
		if rotated, reused := ri.counts(); rotated != 1 || reused != 0 {
			t.Errorf("the issuer rotated %d and saw %d reused, want one refresh", rotated, reused)
		}
		assertPhases(t, l, "claim", "release", "release", "claim", "settle")
	})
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
			s := openStore(t, storeDir(t), WithCounters(o.counters()))
			conn, opts := connection(f.srv, forgeapi.FamilyGitLab), issuerOptions()
			made := mustCreate(t, s, "k", 0, dueRecord(t, conn, opts))
			src := mustSource(t, conn, s, "k", made.Binding, opts)

			tok, err := src.Token(t.Context())
			if codeOf(err) != tc.code || tok != tc.token {
				t.Errorf("Token = %q, %v, want %q and code %q", tok, err, tc.token, tc.code)
			}
			e := mustLoad(t, s, "k")
			if e.Record.Usability != tc.mark || e.Record.Revision != made.Revision+2 || e.Record.Binding != made.Binding {
				t.Errorf("the record = %+v, want marked %s at revision %d under binding %d", e.Record, tc.mark, made.Revision+2, made.Binding)
			}
			if got := o.states(); len(got) != 1 || got[0] != tc.outcome {
				t.Errorf("RefreshOutcome ran with %v, want [%v]", got, tc.outcome)
			}
			if tc.mark == UsabilityUnmarked {
				return
			}
			if _, err := src.Token(t.Context()); codeOf(err) != forgeapi.CodeReconnectRequired {
				t.Errorf("the next Token = %v, want CodeReconnectRequired", err)
			}
			if got := src.State(); got != forgeapi.CredReconnectRequired {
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
			s := openStore(t, storeDir(t), WithLogger(slog.New(slog.DiscardHandler)))
			conn, opts := connection(f.srv, forgeapi.FamilyGitLab), issuerOptions()
			made := mustCreate(t, s, "k", 0, dueRecord(t, conn, opts))
			src := mustSource(t, conn, s, "k", made.Binding, opts)

			for range 3 {
				if tok, err := src.Token(t.Context()); err != nil || tok != "access-1" {
					t.Fatalf("Token during the outage = %q, %v, want the stored token", tok, err)
				}
			}
			if tok, state, err := src.StoredToken(); err != nil || state != forgeapi.CredRefreshDue || tok.Reveal() != "access-1" {
				t.Errorf("StoredToken during the outage = %q, %v, %v, want the stored token, refresh_due", tok.Reveal(), state, err)
			}
			if n := len(f.requests()); n != 1 {
				t.Errorf("the issuer saw %d request(s) inside the wait, want 1", n)
			}

			setRefreshRetry(t, 0)
			endWait(t, s, "k")
			f.script(answerJSON(http.StatusOK, rotation("Bearer")))
			if tok, err := src.Token(t.Context()); err != nil || tok != "access-2" {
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

func TestAnExpiredTokenWaitsForTheNextRefresh(t *testing.T) {
	setRefreshRetry(t, time.Minute)
	f := newFakeIssuer(t, answerJSON(http.StatusServiceUnavailable, `{}`))
	s := openStore(t, storeDir(t), WithLogger(slog.New(slog.DiscardHandler)))
	conn, opts := connection(f.srv, forgeapi.FamilyGitLab), issuerOptions()
	rec := dueRecord(t, conn, opts)
	rec.Expiry = time.Now().Add(-time.Second)
	made := mustCreate(t, s, "k", 0, rec)
	src := mustSource(t, conn, s, "k", made.Binding, opts)

	last := time.Hour
	for i := range 2 {
		tok, err := src.Token(t.Context())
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
	if got := src.State(); got != forgeapi.CredRefreshDue {
		t.Errorf("State = %v, want refresh_due", got)
	}
}

func TestAnUnreachableIssuerIsAskedOnceInTheWait(t *testing.T) {
	setRefreshRetry(t, time.Hour)
	f, _ := rotating(t)
	var o outcomes
	s := openStore(t, storeDir(t), WithLogger(slog.New(slog.DiscardHandler)), WithCounters(o.counters()))
	conn, opts := connection(f.srv, forgeapi.FamilyGitLab), issuerOptions()
	made := mustCreate(t, s, "k", 0, dueRecord(t, conn, opts))
	src := mustSource(t, conn, s, "k", made.Binding, opts)
	f.srv.Close()
	for range 3 {
		if tok, err := src.Token(t.Context()); err != nil || tok != "access-1" {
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
	s := openStore(t, storeDir(t), WithLogger(slog.New(slog.DiscardHandler)))
	conn, opts := connection(f.srv, forgeapi.FamilyGitLab), issuerOptions()
	made := mustCreate(t, s, "k", 0, dueRecord(t, conn, opts))
	if tok, err := mustSource(t, conn, s, "k", made.Binding, opts).Token(t.Context()); err != nil || tok != "access-1" {
		t.Fatalf("Setup: Token = %q, %v, want the stored token", tok, err)
	}
	next := dueRecord(t, conn, opts)
	next.Token, next.RefreshToken = masked.NewSecret("access-b"), masked.NewSecret("refresh-b")
	again, ok, err := s.Replace("k", mustLoad(t, s, "k").Record, next)
	if err != nil || !ok {
		t.Fatalf("Setup: Replace = %v, %v", ok, err)
	}
	f.script(answerJSON(http.StatusOK, rotation("Bearer")))
	if tok, err := mustSource(t, conn, s, "k", again.Binding, opts).Token(t.Context()); err != nil || tok != "access-2" {
		t.Errorf("Token of the new sign-in = %q, %v, want it refreshed", tok, err)
	}
}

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
	s := openStore(t, storeDir(t), WithLogger(slog.New(slog.DiscardHandler)))
	conn, opts := connection(f.srv, forgeapi.FamilyGitLab), issuerOptions()
	made := mustCreate(t, s, "k", 0, dueRecord(t, conn, opts))
	src := mustSource(t, conn, s, "k", made.Binding, opts)

	if tok, err := src.Token(t.Context()); err != nil || tok != "access-1" {
		t.Fatalf("Token with the rotation lost = %q, %v, want the stored token", tok, err)
	}
	if _, err := src.Token(t.Context()); codeOf(err) != forgeapi.CodeReconnectRequired {
		t.Errorf("the next Token = %v, want CodeReconnectRequired", err)
	}
	if e := mustLoad(t, s, "k"); e.Record.Usability != UsabilityReconnectRequired {
		t.Errorf("the record is %s, want reconnect_required", e.Record.Usability)
	}
	if _, err := src.Token(t.Context()); codeOf(err) != forgeapi.CodeReconnectRequired {
		t.Errorf("the third Token = %v, want CodeReconnectRequired", err)
	}
	if n := len(f.requests()); n != 2 {
		t.Errorf("the issuer saw %d request(s), want 2", n)
	}
}

func TestAClaimOfAnEndedProcessIsAskedAgain(t *testing.T) {
	f, ri := rotating(t)
	dir := storeDir(t)
	first := openStore(t, dir)
	conn, opts := connection(f.srv, forgeapi.FamilyGitLab), issuerOptions()
	made := mustCreate(t, first, "k", 0, dueRecord(t, conn, opts))
	claim := endWriter(t, first, "k")

	var o outcomes
	s := openStore(t, dir, WithCounters(o.counters()))
	src := mustSource(t, conn, s, "k", made.Binding, opts)
	tok, state, err := src.StoredToken()
	if fe, _ := errors.AsType[*forgeapi.Error](err); !tok.IsZero() || state != forgeapi.CredRefreshDue || fe == nil || !fe.Retryable || fe.Code != "" {
		t.Errorf("StoredToken over an ended writer's claim = %v, %v, %v, want no token, refresh_due and a retryable error", tok, state, err)
	}
	if e := mustLoad(t, s, "k"); !e.Record.Equal(&claim) {
		t.Errorf("StoredToken wrote %+v, want the claim left as it is", e.Record)
	}
	if tok, err := src.Token(t.Context()); err != nil || tok != "access-n" {
		t.Errorf("Token = %q, %v, want the refreshed token", tok, err)
	}
	if rotated, reused := ri.counts(); rotated != 1 || reused != 0 {
		t.Errorf("the issuer rotated %d and saw %d reused, want one refresh", rotated, reused)
	}
	if got := o.states(); !slices.Equal(got, []forgeapi.CredState{forgeapi.CredRefreshDue, forgeapi.CredValid}) {
		t.Errorf("RefreshOutcome ran with %v, want the release, then the refresh", got)
	}
}

func TestAPowerLossWithoutAFloorResendsOnce(t *testing.T) {
	f, ri := rotating(t)
	dir := storeDir(t)
	m := &medium{flushes: true}
	m.install(t)
	s := openStore(t, dir, WithLogger(slog.New(slog.DiscardHandler)))
	conn, opts := connection(f.srv, forgeapi.FamilyGitLab), issuerOptions()
	made := mustCreate(t, s, "k", 0, dueRecord(t, conn, opts))
	m.flushes = false
	if tok, err := mustSource(t, conn, s, "k", made.Binding, opts).Token(t.Context()); err != nil || tok != "access-n" {
		t.Fatalf("Setup: the first Token = %q, %v, want the refreshed token", tok, err)
	}
	closeStore(t, s)
	m.powerLoss(t, dir)

	s = openStore(t, dir)
	_, err := mustSource(t, conn, s, "k", made.Binding, opts).Token(t.Context())
	if codeOf(err) != forgeapi.CodeReconnectRequired {
		t.Errorf("the Token after the power loss = %v, want CodeReconnectRequired", err)
	}
	if rotated, reused := ri.counts(); rotated != 1 || reused != 1 {
		t.Errorf("the issuer rotated %d and saw %d reused, want the pre-claim refresh token sent once more", rotated, reused)
	}
	if e := mustLoad(t, s, "k"); e.Record.Usability != UsabilityReconnectRequired {
		t.Errorf("the record is %s, want reconnect_required", e.Record.Usability)
	}
}

func TestAPowerLossWithAFloorSendsNothing(t *testing.T) {
	f, ri := rotating(t)
	dir := storeDir(t)
	fl := openFloor(t, floorDir(t))
	m := &medium{flushes: true}
	m.install(t)
	s := openFloored(t, dir, fl)
	conn, opts := connection(f.srv, forgeapi.FamilyGitLab), issuerOptions()
	made := mustCreate(t, s, "k", 0, dueRecord(t, conn, opts))
	m.flushes = false
	if _, err := mustSource(t, conn, s, "k", made.Binding, opts).Token(t.Context()); codeOf(err) != forgeapi.CodeStoreFailed {
		t.Errorf("Token over a claim not proved durable = %v, want CodeStoreFailed", err)
	}
	if n := len(f.requests()); n != 0 {
		t.Errorf("the issuer saw %d request(s) behind an unacknowledged claim, want none", n)
	}
	closeStore(t, s)
	m.powerLoss(t, dir)
	m.flushes = true

	s = openFloored(t, dir, fl)
	if tok, err := mustSource(t, conn, s, "k", made.Binding, opts).Token(t.Context()); err != nil || tok != "access-n" {
		t.Errorf("the Token after the power loss = %q, %v, want one refresh", tok, err)
	}
	if rotated, reused := ri.counts(); rotated != 1 || reused != 0 {
		t.Errorf("the issuer rotated %d and saw %d reused, want one refresh", rotated, reused)
	}
}

func TestAHeldPairIsStoredByTheNextToken(t *testing.T) {
	for name, fail := range map[string]func(publishFunc) publishFunc{
		"published nothing":               refused,
		"not acknowledged and landed":     renameUnknown(true),
		"not acknowledged and not landed": renameUnknown(false),
	} {
		t.Run(name, func(t *testing.T) {
			f, ri := rotating(t)
			dir := storeDir(t)
			s := openStore(t, dir)
			conn, opts := connection(f.srv, forgeapi.FamilyGitLab), issuerOptions()
			made := mustCreate(t, s, "k", 0, dueRecord(t, conn, opts))
			src := mustSource(t, conn, s, "k", made.Binding, opts)
			l := watchPhases(t, dir, "k")
			l.failNext("settle", fail)

			if tok, err := src.Token(t.Context()); tok != "" || codeOf(err) != forgeapi.CodeStoreFailed {
				t.Errorf("Token with the settlement failing = %q, %v, want no token and CodeStoreFailed", tok, err)
			}
			if got := src.State(); got != forgeapi.CredRefreshDue {
				t.Errorf("State with the pair held = %v, want refresh_due", got)
			}
			if tok, err := src.Token(t.Context()); err != nil || tok != "access-n" {
				t.Errorf("the next Token = %q, %v, want the held pair's token", tok, err)
			}
			if rotated, _ := ri.counts(); rotated != 1 {
				t.Errorf("the issuer rotated %d times, want one refresh", rotated)
			}
			if got := src.State(); got != forgeapi.CredValid {
				t.Errorf("State after the pair was stored = %v, want valid", got)
			}
		})
	}
}

func TestAStoredSourceHandsOutNoTokenOfASupersededClaim(t *testing.T) {
	cases := []struct {
		name   string
		before bool
		code   string
	}{
		{name: "a Before refusal", before: true, code: forgeapi.CodeAttemptRefused},
		{name: "a refused connection", code: forgeapi.CodeReconnectRequired},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, _ := rotating(t)
			s := openStore(t, storeDir(t))
			conn := connection(f.srv, forgeapi.FamilyGitLab)
			var removed error
			hook := forgeapi.WithAttemptHook(forgeapi.AttemptHook{Before: func(context.Context, forgeapi.Attempt) error {
				e, err := s.Load("k")
				if err == nil {
					_, err = s.Remove("k", e.Record)
				}
				removed = err
				if tc.before {
					return errHook
				}
				return nil
			}})
			opts := issuerOptions(hook)
			made := mustCreate(t, s, "k", 0, dueRecord(t, conn, opts))
			src := mustSource(t, conn, s, "k", made.Binding, opts)
			if !tc.before {
				f.srv.Close()
			}
			tok, err := src.Token(t.Context())
			if removed != nil {
				t.Fatalf("Setup: the Remove in the hook = %v", removed)
			}
			if tok != "" || codeOf(err) != tc.code {
				t.Errorf("Token = %q, %v, want no token and %q", tok, err, tc.code)
			}
			if e := mustLoad(t, s, "k"); e.Present {
				t.Errorf("the record = %+v, want the removal kept", e.Record)
			}
		})
	}
}

func TestAnInconclusiveReleaseHandsOutNoToken(t *testing.T) {
	f, _ := rotating(t)
	dir := storeDir(t)
	s := openStore(t, dir)
	conn := connection(f.srv, forgeapi.FamilyGitLab)
	opts := issuerOptions()
	made := mustCreate(t, s, "k", 0, dueRecord(t, conn, opts))
	src := mustSource(t, conn, s, "k", made.Binding, opts)
	f.srv.Close()
	l := watchPhases(t, dir, "k")
	l.failNext("release", refused)

	if tok, err := src.Token(t.Context()); tok != "" || codeOf(err) != forgeapi.CodeStoreFailed {
		t.Errorf("Token with the release failing = %q, %v, want no token and CodeStoreFailed", tok, err)
	}
	if tok, err := src.Token(t.Context()); tok != "access-1" || err != nil {
		t.Errorf("the next Token = %q, %v, want the old token once the owed release committed", tok, err)
	}
	assertPhases(t, l, "claim", "release", "release")
	if e := mustLoad(t, s, "k"); e.Record.Usability != UsabilityUnmarked {
		t.Errorf("the record is %s, want released", e.Record.Usability)
	}
}

func TestARefreshOutcomeMayCallTheSourceAndStore(t *testing.T) {
	for name, answer := range map[string]http.HandlerFunc{
		"rotated": answerJSON(http.StatusOK, rotation("bearer")),
		"refused": answerJSON(http.StatusBadRequest, `{"error":"invalid_grant"}`),
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeIssuer(t, answer)
			var src *StoredSource
			var s *FileStore
			ran := 0
			counters := forgeapi.Counters{RefreshOutcome: func(forgeapi.Family, forgeapi.CredState) {
				ran++
				_ = src.State()
				_, _, _ = src.StoredToken()
				_, _ = s.Load("k")
				ctx, cancel := context.WithTimeout(context.Background(), time.Second)
				defer cancel()
				_ = s.AwaitRefresh(ctx, "k")
			}}
			s = openObserved(t, WithCounters(counters))
			conn, opts := connection(f.srv, forgeapi.FamilyGitLab), issuerOptions()
			made := mustCreate(t, s, "k", 0, dueRecord(t, conn, opts))
			src = mustSource(t, conn, s, "k", made.Binding, opts)
			if p := within(t, func() { _, _ = src.Token(t.Context()) }); p != nil {
				t.Fatalf("Token panicked: %v", p)
			}
			if ran != 1 {
				t.Errorf("RefreshOutcome ran %d times, want once", ran)
			}
		})
	}
}

func TestStoredTokenWhileARefreshIsInFlight(t *testing.T) {
	arrived, release := make(chan struct{}), make(chan struct{})
	f := newFakeIssuer(t, func(w http.ResponseWriter, r *http.Request) {
		close(arrived)
		<-release
		answerJSON(http.StatusOK, rotation("bearer"))(w, r)
	})
	s := openStore(t, storeDir(t))
	conn, opts := connection(f.srv, forgeapi.FamilyGitLab), issuerOptions()
	made := mustCreate(t, s, "k", 0, dueRecord(t, conn, opts))
	src := mustSource(t, conn, s, "k", made.Binding, opts)
	done := make(chan error, 1)
	go func() {
		_, err := src.Token(context.Background())
		done <- err
	}()
	<-arrived
	if got := src.State(); got != forgeapi.CredRefreshing {
		t.Errorf("State during the refresh = %v, want refreshing", got)
	}
	tok, state, err := src.StoredToken()
	if fe, _ := errors.AsType[*forgeapi.Error](err); !tok.IsZero() || state != forgeapi.CredRefreshing || fe == nil || !fe.Retryable || fe.Kind != forgeapi.KindTransient {
		t.Errorf("StoredToken during the refresh = %v, %v, %v, want no token and a transient, retryable refusal", tok, state, err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("the refreshing Token = %v", err)
	}
	if tok, state, err := src.StoredToken(); err != nil || state != forgeapi.CredValid || tok.Reveal() != "access-2" {
		t.Errorf("StoredToken after the refresh = %v, %v, %v, want the successor and valid", tok.Reveal(), state, err)
	}
}

func TestAnOwedMarkReadsReconnectRequired(t *testing.T) {
	f := newFakeIssuer(t, answerJSON(http.StatusOK, rotation("mac")))
	dir := storeDir(t)
	s := openStore(t, dir, WithLogger(slog.New(slog.DiscardHandler)))
	conn, opts := connection(f.srv, forgeapi.FamilyGitLab), issuerOptions()
	made := mustCreate(t, s, "k", 0, dueRecord(t, conn, opts))
	src := mustSource(t, conn, s, "k", made.Binding, opts)
	l := watchPhases(t, dir, "k")
	l.failNext("mark", refused)
	if _, err := src.Token(t.Context()); codeOf(err) != forgeapi.CodeReconnectRequired {
		t.Errorf("Token = %v, want CodeReconnectRequired with the mark owed", err)
	}
	if got := src.State(); got != forgeapi.CredReconnectRequired {
		t.Errorf("State with the spent mark owed = %v, want reconnect_required", got)
	}
	if tok, _, err := src.StoredToken(); !tok.IsZero() || codeOf(err) != forgeapi.CodeReconnectRequired || !strings.Contains(err.Error(), "spent") {
		t.Errorf("StoredToken with the spent mark owed = %v, %v, want no token and CodeReconnectRequired naming the spent pair", tok, err)
	}
	if _, err := src.Token(t.Context()); codeOf(err) != forgeapi.CodeReconnectRequired {
		t.Errorf("the next Token = %v, want CodeReconnectRequired", err)
	}
	if e := mustLoad(t, s, "k"); e.Record.Usability != UsabilitySpent {
		t.Errorf("the record is %s, want the owed mark written by the next Token", e.Record.Usability)
	}
	if n := len(f.requests()); n != 1 {
		t.Errorf("the issuer saw %d request(s), want one", n)
	}
}

func TestARecordUnderNoKeyIsReconnectRequired(t *testing.T) {
	f, _ := rotating(t)
	dir := storeDir(t)
	first := openStore(t, dir)
	conn, opts := connection(f.srv, forgeapi.FamilyGitLab), issuerOptions()
	made := mustCreate(t, first, "k", 0, dueRecord(t, conn, opts))
	closeStore(t, first)
	data := fileOf(t, dir)
	st := decoded(t, codecSealer(), data)
	foreign := sealFor(t, sealed.NewEphemeral(), st.store, "k", made.Binding, made.Family, made.WebBaseURL, fieldToken, made.Token.Reveal())
	putFile(t, dir, edit(t, data, st.records["k"].sealed[fieldToken], foreign))

	s := openStore(t, dir)
	src := mustSource(t, conn, s, "k", made.Binding, opts)
	if tok, err := src.Token(t.Context()); tok != "" || codeOf(err) != forgeapi.CodeReconnectRequired {
		t.Errorf("Token = %q, %v, want no token and CodeReconnectRequired", tok, err)
	}
	if got := src.State(); got != forgeapi.CredReconnectRequired {
		t.Errorf("State = %v, want reconnect_required", got)
	}
	if n := len(f.requests()); n != 0 {
		t.Errorf("the issuer saw %d request(s), want none", n)
	}
}

func TestAShortLivedTokenIsDueOnlyPastHalfItsLife(t *testing.T) {
	f, _ := rotating(t)
	s := openStore(t, storeDir(t))
	conn, opts := connection(f.srv, forgeapi.FamilyGitLab), issuerOptions()
	rec := dueRecord(t, conn, opts)
	rec.Issued, rec.Expiry = time.Now(), time.Now().Add(2*time.Minute)
	made := mustCreate(t, s, "k", 0, rec)
	src := mustSource(t, conn, s, "k", made.Binding, opts)
	if got := src.State(); got != forgeapi.CredValid {
		t.Errorf("State of a two-minute token just issued = %v, want valid: the lead is capped at half its life", got)
	}
	if tok, err := src.Token(t.Context()); err != nil || tok != "access-1" || len(f.requests()) != 0 {
		t.Errorf("Token = %q, %v, want the stored token with no refresh", tok, err)
	}
}

func TestASupersededRotationIsDroppedAndNotRevoked(t *testing.T) {
	var logged strings.Builder
	s := openStore(t, storeDir(t), WithLogger(slog.New(slog.NewTextHandler(&logged, nil))))
	removed := make(chan error, 1)
	f := newFakeIssuer(t, func(w http.ResponseWriter, r *http.Request) {
		e, err := s.Load("k")
		if err == nil {
			_, err = s.Remove("k", e.Record)
		}
		removed <- err
		answerJSON(http.StatusOK, rotation("bearer"))(w, r)
	})
	conn, opts := connection(f.srv, forgeapi.FamilyGitLab), issuerOptions()
	made := mustCreate(t, s, "k", 0, dueRecord(t, conn, opts))
	tok, err := mustSource(t, conn, s, "k", made.Binding, opts).Token(t.Context())
	if err := <-removed; err != nil {
		t.Fatalf("Setup: the Remove during the refresh = %v", err)
	}
	if tok != "" || codeOf(err) != forgeapi.CodeReconnectRequired {
		t.Errorf("Token = %q, %v, want no token and CodeReconnectRequired for the removed record", tok, err)
	}
	if n := len(f.requests()); n != 1 {
		t.Errorf("the issuer saw %d request(s), want the refresh alone and no revocation", n)
	}
	if out := logged.String(); !strings.Contains(out, "refreshed credential dropped") || strings.Contains(out, "access-2") || strings.Contains(out, "refresh-2") {
		t.Errorf("the log = %q, want the dropped line and no token", out)
	}
	if e := mustLoad(t, s, "k"); e.Present {
		t.Errorf("the record = %+v, want the removal kept", e.Record)
	}
}
