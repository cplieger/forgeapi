package creds

import (
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/go/masked"
)

// standingRows are a record for every branch of the standing rule at now,
// each an edit of a GitLab rotating record issued ten hours before now and
// valid for one more hour, under the shipped lead. unreachable is a record
// a source's state never reads as it stands, since its peek answers first.
var standingRows = []struct {
	edit        func(r *Record, now time.Time)
	name        string
	family      forgeapi.Family
	state       forgeapi.CredState
	reason      EndReason
	unreachable bool
}{
	{name: "a static token stating no expiry", edit: static(time.Time{}), state: forgeapi.CredValid},
	{name: "a static token before its expiry", edit: staticFor(time.Second), state: forgeapi.CredValid},
	{name: "a static token at its expiry", edit: staticFor(0), state: forgeapi.CredReconnectRequired, reason: EndExpired},
	{name: "a marked static token", edit: func(r *Record, now time.Time) {
		static(time.Time{})(r, now)
		r.Usability = UsabilitySpent
	}, state: forgeapi.CredReconnectRequired, reason: EndSpent},
	{name: "an App installation record", edit: func(r *Record, _ time.Time) {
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
	{name: "a rotating record under a refresh claim", edit: func(r *Record, _ time.Time) {
		r.Usability = UsabilityRefreshing
	}, state: forgeapi.CredRefreshDue, unreachable: true},
	{name: "a record carrying an unknown mark", edit: func(r *Record, _ time.Time) {
		r.Usability = UsabilityRefreshing + 1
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
	return mustSource(t, conn, openStore(t, storeDir(t)), "k", 1, opts), rec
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
		if row.unreachable {
			continue
		}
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

func TestARecordLoadedWhileItsRefreshIsInFlightIsDue(t *testing.T) {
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
		_, err := src.Token(t.Context())
		done <- err
	}()
	select {
	case <-arrived:
	case err := <-done:
		t.Fatalf("Token returned %v before it reached the issuer", err)
	}
	during, loadErr := s.Load("k")
	close(release)
	if err := <-done; err != nil || loadErr != nil {
		t.Fatalf("the refreshing Token = %v, the Load during it = %v", err, loadErr)
	}
	if mark := during.Record.Usability; mark != UsabilityRefreshing {
		t.Fatalf("Setup: the record during the refresh is %s, want refreshing", mark)
	}
	if state, reason := during.Record.Standing(time.Now()); state != forgeapi.CredRefreshDue || reason != EndNone {
		t.Errorf("Standing during the refresh = %v, %v, want refresh_due, none", state, reason)
	}
	after := mustLoad(t, s, "k")
	if state, reason := after.Record.Standing(time.Now()); state != forgeapi.CredValid || reason != EndNone {
		t.Errorf("Standing after the refresh = %v, %v, want valid, none", state, reason)
	}
}

func TestAClaimAnEndedProcessLeftStaysDue(t *testing.T) {
	dir := storeDir(t)
	endedClaim(t, dir, "k")
	s := openStore(t, dir)
	loaded := mustLoad(t, s, "k")
	if state, reason := loaded.Record.Standing(time.Now()); state != forgeapi.CredRefreshDue || reason != EndNone {
		t.Errorf("Standing of the loaded claim = %v, %v, want refresh_due, none", state, reason)
	}
	e, err := ownerLoad(t, s, "k")
	if err != nil {
		t.Fatalf("the owner's load = %v", err)
	}
	if state, reason := e.Record.Standing(time.Now()); state != forgeapi.CredRefreshDue || reason != EndNone || e.Record.Usability != UsabilityUnmarked {
		t.Errorf("Standing after the owner's load = %v, %v, want refresh_due, none, the claim released", state, reason)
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
