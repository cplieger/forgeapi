package creds

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/go/core/masked"
)

// standingRows are a record for every branch of the standing rule at now,
// each an edit of a GitLab rotating record issued ten hours before now and
// valid for one more hour, under the shipped lead.
var standingRows = []struct {
	edit   func(r *Record, now time.Time)
	name   string
	family forgeapi.Family
	state  forgeapi.CredState
	reason EndReason
}{
	{name: "a static token stating no expiry", edit: static(time.Time{}), state: forgeapi.CredValid},
	{name: "a static token before its expiry", edit: staticFor(time.Second), state: forgeapi.CredValid},
	{name: "a static token at its expiry", edit: staticFor(0), state: forgeapi.CredReconnectRequired, reason: EndExpired},
	{name: "a marked static token", edit: func(r *Record, now time.Time) {
		static(time.Time{})(r, now)
		r.Usability = UsabilitySpent
	}, state: forgeapi.CredReconnectRequired, reason: EndSpent},
	{name: "an installation's token", edit: func(r *Record, _ time.Time) {
		r.Kind = forgeapi.CredKindAppInstallation
	}, state: forgeapi.CredReconnectRequired, reason: EndCannotRefresh},
	{name: "a record of the unknown kind", edit: func(r *Record, _ time.Time) {
		r.Kind = forgeapi.CredKindUnknown
	}, state: forgeapi.CredReconnectRequired, reason: EndCannotRefresh},
	{name: "a rotating record stating no expiry", edit: func(r *Record, _ time.Time) {
		r.Expiry = time.Time{}
	}, state: forgeapi.CredReconnectRequired, reason: EndCannotRefresh},
	{name: "a rotating record outside its lead", edit: func(*Record, time.Time) {}, state: forgeapi.CredValid},
	{name: "a rotating record just outside its lead", edit: expiring(5*time.Minute + time.Nanosecond), state: forgeapi.CredValid},
	{name: "a rotating record at its lead", edit: expiring(5 * time.Minute), state: forgeapi.CredRefreshDue},
	{name: "a rotating record inside its lead", edit: expiring(time.Minute), state: forgeapi.CredRefreshDue},
	{name: "a rotating record past its expiry", edit: expiring(-time.Minute), state: forgeapi.CredRefreshDue},
	{name: "a due rotating record with a live refresh token", edit: func(r *Record, now time.Time) {
		r.Expiry, r.RefreshExpiry = now.Add(time.Minute), now.Add(time.Second)
	}, state: forgeapi.CredRefreshDue},
	{name: "a due rotating record with no refresh token", edit: func(r *Record, now time.Time) {
		r.Expiry, r.RefreshToken = now.Add(time.Minute), masked.Secret{}
	}, state: forgeapi.CredValid},
	{name: "an expired rotating record with no refresh token", edit: func(r *Record, now time.Time) {
		r.Expiry, r.RefreshToken = now, masked.Secret{}
	}, state: forgeapi.CredReconnectRequired, reason: EndExpired},
	{
		name: "a due rotating record on a family with no refresh grant", family: forgeapi.FamilyGitea,
		edit: expiring(time.Minute), state: forgeapi.CredValid,
	},
	{
		name: "an expired rotating record on a family with no refresh grant", family: forgeapi.FamilyGitea,
		edit: expiring(0), state: forgeapi.CredReconnectRequired, reason: EndExpired,
	},
	{name: "a due rotating record whose refresh token lapsed", edit: func(r *Record, now time.Time) {
		r.Expiry, r.RefreshExpiry = now.Add(time.Minute), now
	}, state: forgeapi.CredReconnectRequired, reason: EndGrantLapsed},
	{name: "a fresh rotating record whose refresh token lapsed", edit: func(r *Record, now time.Time) {
		r.RefreshExpiry = now.Add(-time.Hour)
	}, state: forgeapi.CredValid},
	{name: "a short-lived token inside half its life", edit: func(r *Record, now time.Time) {
		r.Issued, r.Expiry = now, now.Add(2*time.Minute)
	}, state: forgeapi.CredValid},
	{name: "a short-lived token past half its life", edit: func(r *Record, now time.Time) {
		r.Issued, r.Expiry = now.Add(-90*time.Second), now.Add(30*time.Second)
	}, state: forgeapi.CredRefreshDue},
	{name: "a token stating no issue instant", edit: func(r *Record, now time.Time) {
		r.Issued, r.Expiry = time.Time{}, now.Add(2*time.Minute)
	}, state: forgeapi.CredRefreshDue},
	{name: "a spent rotating record", edit: func(r *Record, _ time.Time) {
		r.Usability = UsabilitySpent
	}, state: forgeapi.CredReconnectRequired, reason: EndSpent},
	{name: "a rotating record whose refresh was refused", edit: func(r *Record, _ time.Time) {
		r.Usability = UsabilityReconnectRequired
	}, state: forgeapi.CredReconnectRequired, reason: EndRefused},
	{name: "a record carrying an unknown mark", edit: func(r *Record, _ time.Time) {
		r.Usability = UsabilitySpent + 1
	}, state: forgeapi.CredReconnectRequired, reason: EndRefused},
}

func static(expiry time.Time) func(*Record, time.Time) {
	return func(r *Record, _ time.Time) {
		r.Kind, r.RefreshToken, r.Expiry = forgeapi.CredKindStatic, masked.Secret{}, expiry
	}
}

func staticFor(left time.Duration) func(*Record, time.Time) {
	return func(r *Record, now time.Time) { static(now.Add(left))(r, now) }
}

func expiring(left time.Duration) func(*Record, time.Time) {
	return func(r *Record, now time.Time) { r.Expiry = now.Add(left) }
}

// standingSource is a source for family at binding 1, and a record its check
// passes, edited by edit at now.
func standingSource(t *testing.T, family forgeapi.Family, now time.Time, edit func(*Record, time.Time)) (*StoredSource, Record) {
	t.Helper()
	f := newFakeIssuer(t, answerJSON(http.StatusServiceUnavailable, `{}`))
	conn, opts := connection(f.srv, family), issuerOptions()
	rec := dueRecord(t, conn, opts)
	rec.Binding, rec.Issued, rec.Expiry = 1, now.Add(-10*time.Hour), now.Add(time.Hour)
	edit(&rec, now)
	return mustSource(t, conn, custodyOf(&MemStore{}), "k", 1, opts), rec
}

func TestStanding(t *testing.T) {
	now := time.Now()
	for _, row := range standingRows {
		t.Run(row.name, func(t *testing.T) {
			_, rec := standingSource(t, familyOf(row.family), now, row.edit)
			state, reason := rec.Standing(now)
			if state != row.state || reason != row.reason {
				t.Errorf("Standing = %v, %v, want %v, %v", state, reason, row.state, row.reason)
			}
		})
	}
}

// refusal is the fields of a source's refusal a reader branches on, zero
// for no refusal.
type refusal struct {
	code string
	text string
	kind forgeapi.ErrorKind
}

func refusalOf(err error) refusal {
	if err == nil {
		return refusal{}
	}
	fe, ok := errors.AsType[*forgeapi.Error](err)
	if !ok {
		return refusal{text: err.Error()}
	}
	return refusal{code: fe.Code, text: fe.Message, kind: fe.Kind}
}

func TestAStoredSourceReadsARecordAsStandingDoes(t *testing.T) {
	now := time.Now()
	for _, row := range standingRows {
		t.Run(row.name, func(t *testing.T) {
			src, rec := standingSource(t, familyOf(row.family), now, row.edit)
			state, reason := rec.Standing(now)
			got, err := src.stateOf(&view{entry: Entry{Present: true, Record: rec}}, now)
			if got != state {
				t.Errorf("the source's state = %v, Standing's %v", got, state)
			}
			var want refusal
			switch {
			case reason != EndNone:
				want = refusal{code: forgeapi.CodeReconnectRequired, text: reason.text(), kind: forgeapi.KindUnauthorized}
			case state == forgeapi.CredRefreshDue && !now.Before(rec.Expiry):
				want = refusal{text: textDueExpired, kind: forgeapi.KindTransient}
			}
			if r := refusalOf(err); r != want {
				t.Errorf("the source's refusal = %+v, want %+v", r, want)
			}
		})
	}
}

func TestEveryEndedRecordNamesItsReason(t *testing.T) {
	texts := map[EndReason]string{
		EndExpired: textExpired, EndCannotRefresh: textKind, EndGrantLapsed: textLapsed,
		EndSpent: textSpent, EndRefused: textRefusedGrant,
	}
	ended := map[EndReason]bool{}
	for _, row := range standingRows {
		if (row.state == forgeapi.CredReconnectRequired) != (row.reason != EndNone) {
			t.Errorf("row %q reads %v with reason %v, want a reason exactly where it ended", row.name, row.state, row.reason)
		}
		ended[row.reason] = true
	}
	for r, text := range texts {
		if got := r.text(); got != text {
			t.Errorf("%v maps to %q, want %q", r, got, text)
		}
		if !ended[r] {
			t.Errorf("no row ends with %v, want a row for every member", r)
		}
	}
	past := EndRefused + 1
	if EndNone.text() != "" || past.text() != "" {
		t.Errorf("EndNone maps to %q and the value past the members to %q, want neither to map", EndNone.text(), past.text())
	}
}

func TestEndReasonString(t *testing.T) {
	want := map[EndReason]string{
		EndNone: "none", EndExpired: "expired", EndCannotRefresh: "cannot_refresh",
		EndGrantLapsed: "grant_lapsed", EndSpent: "spent", EndRefused: "refused",
		EndReason(-1): "none", EndRefused + 1: "none",
	}
	for r, name := range want {
		if got := r.String(); got != name {
			t.Errorf("EndReason(%d).String() = %q, want %q", int(r), got, name)
		}
	}
}

func familyOf(f forgeapi.Family) forgeapi.Family {
	if f == forgeapi.FamilyUnknown {
		return forgeapi.FamilyGitLab
	}
	return f
}

// TestAnAppsKeyStandsAndIsNoToken holds a stored App's key valid on its own,
// and a source of tokens built over its row to refusing it: it would hand out
// an empty token.
func TestAnAppsKeyStandsAndIsNoToken(t *testing.T) {
	conn := forgeapi.Connection{WebBaseURL: "https://github.com", Family: forgeapi.FamilyGitHub}
	dest, err := DigestDestination(conn)
	if err != nil {
		t.Fatalf("Setup: DigestDestination = %v", err)
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("Setup: rsa.GenerateKey = %v", err)
	}
	rec := Record{
		Family: forgeapi.FamilyGitHub, WebBaseURL: "https://github.com", Kind: forgeapi.CredKindAppJWT, Destination: dest,
		AppKey: masked.NewSecret(string(x509.MarshalPKCS1PrivateKey(key))), ClientID: "1", AccountID: 1, Binding: 9,
	}
	if state, end := rec.Standing(time.Now()); state != forgeapi.CredValid || end != EndNone {
		t.Errorf("Standing = %v, %v, want valid for good", state, end)
	}
	bare := rec
	bare.AppKey = masked.Secret{}
	if state, end := bare.Standing(time.Now()); state != forgeapi.CredReconnectRequired || end != EndCannotRefresh {
		t.Errorf("Standing without the key = %v, %v, want %v", state, end, EndCannotRefresh)
	}
	src, err := NewCustody(oneRow{rec: rec}).Source(conn, "app", 9)
	if err != nil {
		t.Fatalf("Setup: Source = %v", err)
	}
	tok, err := src.Token(t.Context())
	fe, ok := errors.AsType[*forgeapi.Error](err)
	if tok != "" || !ok || fe.Code != forgeapi.CodeReconnectRequired || src.State() != forgeapi.CredReconnectRequired {
		t.Errorf("Token = %q, %v in state %v, want a refusal", tok, err, src.State())
	}
	if _, _, err := src.StoredToken(t.Context()); err == nil {
		t.Error("StoredToken answered an App's key as a token")
	}
}

// oneRow is a Keeper of one row that is never written.
type oneRow struct{ rec Record }

func (k oneRow) Load(context.Context, string) (Stored, bool, error) {
	s, err := k.rec.Stored()
	return s, true, err
}

func (oneRow) Update(context.Context, string, Stored) (bool, error) { return false, nil }
