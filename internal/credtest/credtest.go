// Package credtest builds the stored credentials the module's external tests
// read, so each carries the destination its connection gives it, never one a
// test invents.
package credtest

import (
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/go/core/masked"
)

// Seed saves rec with put at key under a new Binding and answers it as saved,
// failing t where it is no credential an app can keep.
func Seed(t testing.TB, put func(key string, s creds.Stored), key string, rec creds.Record) creds.Record {
	t.Helper()
	rec.Binding = creds.NewBinding()
	s, err := rec.Stored()
	if err != nil {
		t.Fatalf("Setup: Stored = %v", err)
	}
	put(key, s)
	return rec
}

// Record is a draft of kind for family, saved for conn under opts: its web
// base and destination are the ones a source built from conn under the same
// opts compares, its Binding zero. A rotating draft carries a refresh token
// and expires 8 hours after it was issued, now.
func Record(t testing.TB, family forgeapi.Family, conn forgeapi.Connection, kind forgeapi.CredKind, opts ...forgeapi.Option) creds.Record {
	t.Helper()
	d, err := forgeapi.DestinationOf(conn, opts...)
	if err != nil {
		t.Fatalf("Setup: DestinationOf = %v", err)
	}
	digest, err := creds.DigestDestination(conn, opts...)
	if err != nil {
		t.Fatalf("Setup: DigestDestination = %v", err)
	}
	rec := creds.Record{
		Family: family, WebBaseURL: d.Web(), Kind: kind, Token: masked.NewSecret("access-1"),
		Issued: time.Now(), Account: "person", Destination: digest,
	}
	if kind == forgeapi.CredKindRotatingOAuth {
		rec.RefreshToken, rec.ClientID = masked.NewSecret("refresh-1"), "client-1"
		rec.Expiry = rec.Issued.Add(8 * time.Hour)
	}
	return rec
}
