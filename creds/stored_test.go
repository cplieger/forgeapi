package creds

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/leaktest"
	"github.com/cplieger/go/core/masked"
)

// memory is an app's store with one record. onSave, where set, runs before a
// save and may refuse it.
type memory struct {
	onSave func() error
	rec    Record
	none   bool
	saves  int
	mu     sync.Mutex
}

func (m *memory) Load(ctx context.Context) (Record, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.none {
		return Record{}, ErrNoRecord
	}
	return m.rec, ctx.Err()
}

func (m *memory) Save(ctx context.Context, prev, next Record) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.onSave != nil {
		if err := m.onSave(); err != nil {
			return false, err
		}
	}
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if m.none || !m.rec.Same(&prev) {
		return false, nil
	}
	m.rec, m.saves = next, m.saves+1
	return true, nil
}

func (m *memory) refuse(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.onSave = nil
	if err != nil {
		m.onSave = func() error { return err }
	}
}

func (m *memory) put(rec Record) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rec = rec
}

func (m *memory) kept() Record {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.rec
}

// storedAt is a source over f whose record left its issuer at issued with a
// token for 8 hours, beside the app's store holding it.
func storedAt(t *testing.T, f *fakeIssuer, family forgeapi.Family, issued time.Time, opts ...forgeapi.Option) (*StoredSource, *memory) {
	t.Helper()
	conn := connection(f.srv, family)
	opts = append([]forgeapi.Option{forgeapi.WithPrivateAddresses(true), forgeapi.WithLogger(slog.New(slog.DiscardHandler))}, opts...)
	to, err := DigestDestination(conn, opts...)
	if err != nil {
		t.Fatalf("Setup: DigestDestination = %v", err)
	}
	m := &memory{rec: Record{
		Family: family, WebBaseURL: f.srv.URL, Destination: to, Kind: forgeapi.CredKindRotatingOAuth,
		Token: masked.NewSecret("access-1"), RefreshToken: masked.NewSecret("refresh-1"), ClientID: "client-1", Account: "person",
		Issued: issued, Expiry: issued.Add(8 * time.Hour),
	}}
	s, err := NewStoredSource(conn, m, opts...)
	if err != nil {
		t.Fatalf("Setup: NewStoredSource = %v", err)
	}
	return s, m
}

func wantToken(t *testing.T, s *StoredSource, want string) {
	t.Helper()
	if got, err := s.Token(t.Context()); err != nil || got != want {
		t.Errorf("Token = %q, %v, want %q", got, err, want)
	}
}

func wantCode(t *testing.T, s *StoredSource, code string) *forgeapi.Error {
	t.Helper()
	got, err := s.Token(t.Context())
	fe, ok := errors.AsType[*forgeapi.Error](err)
	if !ok || fe.Code != code || !fe.Source || got != "" {
		t.Fatalf("Token = %q, %v, want no token and the source's own %q", got, err, code)
	}
	return fe
}

const aged = -7*time.Hour - 58*time.Minute // two minutes left: due, not expired

func TestAFreshTokenIsServedAsItIs(t *testing.T) {
	f := newFakeIssuer(t, answerJSON(http.StatusOK, rotation("bearer")))
	s, m := storedAt(t, f, forgeapi.FamilyGitHub, time.Now())
	if s.State() != forgeapi.CredUnknown || s.Kind() != forgeapi.CredKindUnknown {
		t.Errorf("before the first Token: %v, %v, want both unknown", s.State(), s.Kind())
	}
	wantToken(t, s, "access-1")
	if len(f.requests()) != 0 || m.saves != 0 || s.State() != forgeapi.CredValid || s.Kind() != forgeapi.CredKindRotatingOAuth {
		t.Errorf("sent %d, saved %d, %v, %v", len(f.requests()), m.saves, s.State(), s.Kind())
	}
}

func TestADueTokenIsRefreshedAndStoredFirst(t *testing.T) {
	f := newFakeIssuer(t, answerJSON(http.StatusOK, rotation("bearer")))
	var reached []forgeapi.CredState
	var s *StoredSource
	s, m := storedAt(t, f, forgeapi.FamilyGitHub, time.Now().Add(aged), forgeapi.WithCounters(forgeapi.Counters{
		RefreshOutcome: func(_ forgeapi.Family, state forgeapi.CredState) {
			reached = append(reached, state)
			_, _ = s.Token(t.Context()) // a handler may call the source
		},
	}))
	wantToken(t, s, "access-2")
	kept := m.kept()
	if kept.Token.Reveal() != "access-2" || kept.RefreshToken.Reveal() != "refresh-2" || kept.Account != "person" || m.saves != 1 {
		t.Errorf("the app keeps %q, %q of %q after %d saves", kept.Token.Reveal(), kept.RefreshToken.Reveal(), kept.Account, m.saves)
	}
	wantToken(t, s, "access-2")
	if len(f.requests()) != 1 || len(reached) != 1 || reached[0] != forgeapi.CredValid {
		t.Errorf("sent %d refreshes, reported %v", len(f.requests()), reached)
	}
}

// Ten git commands at once: one refresh, and all get the new token.
func TestManyCallersShareOneRefresh(t *testing.T) {
	issuer := &rotatingIssuer{live: "refresh-1"}
	f := newFakeIssuer(t, issuer.ServeHTTP)
	s, _ := storedAt(t, f, forgeapi.FamilyGitLab, time.Now().Add(aged))
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() { wantToken(t, s, "access-n") })
	}
	wg.Wait()
	if rotated, reused := issuer.counts(); rotated != 1 || reused != 0 {
		t.Errorf("rotated %d times, a used token was sent %d times, want 1 and 0", rotated, reused)
	}
}

func TestAWaitingCallerCanGiveUp(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &StoredSource{turn: make(chan struct{}, 1)}
		s.turn <- struct{}{}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if _, err := s.Token(ctx); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("Token = %v, want the deadline", err)
		}
	})
}

// The site has already changed the pair, and the app's disk is full.
func TestAPairThatCouldNotBeStoredIsGivenToNobody(t *testing.T) {
	issuer := &rotatingIssuer{live: "refresh-1"}
	f := newFakeIssuer(t, issuer.ServeHTTP)
	var log bytes.Buffer
	s, m := storedAt(t, f, forgeapi.FamilyGitLab, time.Now().Add(aged), forgeapi.WithLogger(slog.New(slog.NewTextHandler(&log, nil))))
	full := errors.New("the disk is full")
	m.refuse(full)
	for range 2 {
		if fe := wantCode(t, s, forgeapi.CodeStoreFailed); !errors.Is(fe, full) || !fe.Retryable {
			t.Errorf("Token = %v, want the app's own error, retryable", fe)
		}
	}
	if s.State() != forgeapi.CredRefreshDue || !strings.Contains(log.String(), "no longer works") || leaktest.Leak(log.String(), "access-n") {
		t.Errorf("state %v, log %q, want refresh-due and a loud line without the token", s.State(), log.String())
	}
	m.refuse(nil)
	wantToken(t, s, "access-n")
	kept := m.kept()
	if rotated, reused := issuer.counts(); rotated != 1 || reused != 0 || kept.Token.Reveal() != "access-n" {
		t.Errorf("rotated %d, reused %d, kept %q", rotated, reused, kept.Token.Reveal())
	}
}

// The save reached the disk, and only its answer was lost.
func TestASaveThatLandedIsRecognised(t *testing.T) {
	f := newFakeIssuer(t, answerJSON(http.StatusOK, rotation("bearer")))
	s, m := storedAt(t, f, forgeapi.FamilyGitHub, time.Now().Add(aged))
	m.onSave = func() error {
		m.rec.Token, m.rec.RefreshToken = masked.NewSecret("access-2"), masked.NewSecret("refresh-2")
		m.rec.Expiry = time.Now().Add(8 * time.Hour)
		return errors.New("not sure")
	}
	wantCode(t, s, forgeapi.CodeStoreFailed)
	m.refuse(nil)
	wantToken(t, s, "access-2")
}

// The disk was full for so long that the waiting token has run out.
func TestAnExpiredWaitingPairIsRefreshed(t *testing.T) {
	short := `{"access_token":"access-2","refresh_token":"refresh-2","expires_in":1,"token_type":"bearer"}`
	f := newFakeIssuer(t, answerJSON(http.StatusOK, short))
	s, m := storedAt(t, f, forgeapi.FamilyGitLab, time.Now().Add(aged))
	m.refuse(errors.New("the disk is full"))
	wantCode(t, s, forgeapi.CodeStoreFailed)
	m.refuse(nil)
	time.Sleep(1100 * time.Millisecond)
	f.script(answerJSON(http.StatusOK, strings.NewReplacer("access-2", "access-3", "refresh-2", "refresh-3").Replace(rotation("bearer"))))
	wantToken(t, s, "access-3")
}

// The caller hangs up in the middle; what the site answered is stored all the same.
func TestACallerThatEndsDoesNotLoseThePair(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	f := newFakeIssuer(t, func(w http.ResponseWriter, r *http.Request) {
		cancel()
		answerJSON(http.StatusOK, rotation("bearer"))(w, r)
	})
	s, m := storedAt(t, f, forgeapi.FamilyGitHub, time.Now().Add(aged))
	_, _ = s.Token(ctx)
	if got := m.kept(); got.Token.Reveal() != "access-2" {
		t.Errorf("the app keeps %q, want the new pair", got.Token.Reveal())
	}
}

func TestALostAnswerIsAskedForAgain(t *testing.T) {
	f := newFakeIssuer(t, resetAfterRead)
	s, m := storedAt(t, f, forgeapi.FamilyGitHub, time.Now().Add(aged))
	if fe := wantCode(t, s, forgeapi.CodeUnreachable); !fe.Retryable {
		t.Errorf("a lost answer = %v, want retryable", fe)
	}
	if m.saves != 0 || s.State() != forgeapi.CredRefreshDue {
		t.Errorf("a lost answer saved %d times and reads %v", m.saves, s.State())
	}
	f.script(answerJSON(http.StatusOK, rotation("bearer")))
	wantToken(t, s, "access-2")
}

func TestARefusedRefreshAsksForANewSignIn(t *testing.T) {
	for _, test := range []struct {
		name   string
		answer http.HandlerFunc
		family forgeapi.Family
	}{
		{"github", answerJSON(http.StatusOK, `{"error":"bad_refresh_token"}`), forgeapi.FamilyGitHub},
		{"gitlab", answerJSON(http.StatusBadRequest, `{"error":"invalid_grant"}`), forgeapi.FamilyGitLab},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newFakeIssuer(t, test.answer)
			s, m := storedAt(t, f, test.family, time.Now().Add(aged))
			m.refuse(errors.New("the disk is full")) // the source remembers it without the app
			wantCode(t, s, forgeapi.CodeReconnectRequired)
			m.refuse(nil)
			wantCode(t, s, forgeapi.CodeReconnectRequired)
			if len(f.requests()) != 1 || s.State() != forgeapi.CredReconnectRequired {
				t.Errorf("sent %d refreshes, reads %v", len(f.requests()), s.State())
			}
			s, m = storedAt(t, f, test.family, time.Now().Add(aged))
			wantCode(t, s, forgeapi.CodeReconnectRequired)
			if !m.kept().Refused {
				t.Error("the app's record does not say that the sign-in has ended")
			}
		})
	}
}

// Everything that is not a clear "this token is dead" leaves the sign-in alive.
func TestOtherAnswersSettleNothing(t *testing.T) {
	for _, test := range []struct {
		name, code string
		answer     http.HandlerFunc
		kind       forgeapi.ErrorKind
	}{
		{"throttled", "", answerJSON(http.StatusTooManyRequests, `{}`, "Retry-After", "30"), forgeapi.KindRateLimited},
		{"server_error", "", answerJSON(http.StatusBadGateway, `<html>`), forgeapi.KindTransient},
		{"wrong_application", forgeapi.CodeValidation, answerJSON(http.StatusUnauthorized, `{"error":"invalid_client"}`), forgeapi.KindUpstream},
		{"dead_token_with_another_status", forgeapi.CodeValidation, answerJSON(http.StatusForbidden, `{"error":"invalid_grant"}`), forgeapi.KindUpstream},
		{"another_token_type", forgeapi.CodeValidation, answerJSON(http.StatusOK, rotation("mac")), forgeapi.KindUpstream},
		{"half_an_answer", forgeapi.CodeValidation, answerJSON(http.StatusOK, strings.TrimSuffix(rotation("bearer"), "}")+`,"created_at":"late"}`), forgeapi.KindUpstream},
		{"half_a_refusal", "", answerJSON(http.StatusBadRequest, `{"error":"invalid_grant","expires_in":"late"}`), forgeapi.KindTransient},
		{"no_token", forgeapi.CodeValidation, answerJSON(http.StatusOK, `{}`), forgeapi.KindUpstream},
		{"a_token_with_a_line_end", forgeapi.CodeValidation, answerJSON(http.StatusOK, strings.Replace(rotation("bearer"), "access-2", `a\nb`, 1)), forgeapi.KindUpstream},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newFakeIssuer(t, test.answer)
			s, m := storedAt(t, f, forgeapi.FamilyGitLab, time.Now().Add(aged))
			if fe := wantCode(t, s, test.code); fe.Kind != test.kind {
				t.Errorf("kind = %v, want %v", fe.Kind, test.kind)
			}
			if m.saves != 0 || m.kept().Refused {
				t.Error("the record changed")
			}
		})
	}
}

func TestSomebodySignedInAgain(t *testing.T) {
	again := func(m *memory) {
		rec := m.kept()
		rec.Token, rec.RefreshToken, rec.Account = masked.NewSecret("other-1"), masked.NewSecret("other-r"), "somebody"
		m.put(rec)
	}
	t.Run("between_two_calls", func(t *testing.T) {
		s, m := storedAt(t, newFakeIssuer(t, resetAfterRead), forgeapi.FamilyGitHub, time.Now())
		wantToken(t, s, "access-1")
		again(m)
		wantCode(t, s, forgeapi.CodeCredentialChanged)
	})
	t.Run("during_the_refresh", func(t *testing.T) {
		var m *memory
		f := newFakeIssuer(t, func(w http.ResponseWriter, r *http.Request) {
			again(m)
			answerJSON(http.StatusOK, rotation("bearer"))(w, r)
		})
		s, m2 := storedAt(t, f, forgeapi.FamilyGitHub, time.Now().Add(aged))
		m = m2
		wantCode(t, s, forgeapi.CodeCredentialChanged)
		if got := m.kept(); got.Token.Reveal() != "other-1" {
			t.Errorf("the new sign-in was overwritten with %q", got.Token.Reveal())
		}
	})
	t.Run("before_a_refusal_arrives", func(t *testing.T) {
		var m *memory
		f := newFakeIssuer(t, func(w http.ResponseWriter, r *http.Request) {
			again(m)
			answerJSON(http.StatusBadRequest, `{"error":"invalid_grant"}`)(w, r)
		})
		s, m2 := storedAt(t, f, forgeapi.FamilyGitLab, time.Now().Add(aged))
		m = m2
		wantCode(t, s, forgeapi.CodeCredentialChanged)
		if m.kept().Refused {
			t.Error("the new sign-in was marked as ended")
		}
	})
}

func TestARecordThatIsNotThisSourcesIsRefused(t *testing.T) {
	for name, change := range map[string]func(*Record){
		"another_address":     func(r *Record) { r.WebBaseURL = "https://evil.example" },
		"another_destination": func(r *Record) { r.Destination = ParseDestinationDigest(strings.Repeat("ab", 32)) },
		"another_site":        func(r *Record) { r.Family = forgeapi.FamilyGitLab },
		"an_expired_static":   func(r *Record) { r.Kind, r.Expiry = forgeapi.CredKindStatic, time.Now().Add(-time.Second) },
		"no_kind":             func(r *Record) { r.Kind = forgeapi.CredKindUnknown },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeIssuer(t, answerJSON(http.StatusOK, rotation("bearer")))
			s, m := storedAt(t, f, forgeapi.FamilyGitHub, time.Now().Add(aged))
			rec := m.kept()
			change(&rec)
			m.put(rec)
			wantCode(t, s, forgeapi.CodeReconnectRequired)
			if len(f.requests()) != 0 {
				t.Error("a token left for a record that is not this source's")
			}
		})
	}
	s, m := storedAt(t, newFakeIssuer(t, resetAfterRead), forgeapi.FamilyGitHub, time.Now())
	m.none = true
	wantCode(t, s, forgeapi.CodeReconnectRequired)
}

func TestADigestSurvivesTheAppsStore(t *testing.T) {
	d := DestinationDigest{sum: [32]byte{1, 2, 3}}
	if got := ParseDestinationDigest(d.Reveal()); got != d {
		t.Error("the digest changed on its way through the store")
	}
	for _, bad := range []string{"", "xyz", "abcd"} {
		if !ParseDestinationDigest(bad).IsZero() {
			t.Errorf("%q was read as a destination", bad)
		}
	}
}

func TestNewStoredSourceRefuses(t *testing.T) {
	for name, conn := range map[string]forgeapi.Connection{
		"anonymous": {WebBaseURL: "https://a.example", Family: forgeapi.FamilyGitHub, Anonymous: true},
		"no_family": {WebBaseURL: "https://a.example"},
		"no_url":    {Family: forgeapi.FamilyGitHub},
	} {
		if _, err := NewStoredSource(conn, &memory{}); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}
