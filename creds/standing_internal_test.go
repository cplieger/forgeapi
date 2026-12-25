package creds

import (
	"cmp"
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
	{name: "a rotating record whose refresh was refused", edit: func(r *Record, _ time.Time) {
		r.Refused = true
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

func TestStanding(t *testing.T) {
	now := time.Now()
	for _, row := range standingRows {
		t.Run(row.name, func(t *testing.T) {
			rec := Record{
				Family: cmp.Or(row.family, forgeapi.FamilyGitLab), Kind: forgeapi.CredKindRotatingOAuth, Token: masked.NewSecret("a"),
				RefreshToken: masked.NewSecret("r"), Issued: now.Add(-10 * time.Hour), Expiry: now.Add(time.Hour),
			}
			row.edit(&rec, now)
			state, reason := rec.Standing(now)
			if state != row.state || reason != row.reason {
				t.Errorf("Standing = %v, %v, want %v, %v", state, reason, row.state, row.reason)
			}
		})
	}
}

func TestEndReasonString(t *testing.T) {
	want := map[EndReason]string{
		EndNone: "none", EndExpired: "expired", EndCannotRefresh: "cannot_refresh",
		EndGrantLapsed: "grant_lapsed", EndRefused: "refused",
		EndReason(-1): "none", EndRefused + 1: "none",
	}
	for r, name := range want {
		if got := r.String(); got != name {
			t.Errorf("EndReason(%d).String() = %q, want %q", int(r), got, name)
		}
	}
}
