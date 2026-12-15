//go:build !windows

// Package credtest builds the stored credentials the module's external tests
// read, writing them through a store's own conditional Create, so each record
// carries the Binding, Revision and Destination the store and the connection
// give it, never values a test invents.
package credtest

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/go/masked"
	"github.com/cplieger/go/sealed/v2"
)

// Sealer is a store's sealing key, held in memory for one test.
func Sealer() *sealed.Sealer { return sealed.NewEphemeral() }

// KeyFile creates a key file in a directory of t's and holds it, as a
// running writer does, until t ends; it answers the file's path and the
// writer's Sealer.
func KeyFile(t testing.TB) (path string, s *sealed.Sealer) {
	t.Helper()
	ctx := t.Context()
	path = filepath.Join(t.TempDir(), "keys", "sealing.key")
	kf, err := sealed.OpenKeyFile(ctx, path)
	if err != nil {
		t.Fatalf("Setup: OpenKeyFile = %v", err)
	}
	t.Cleanup(func() { _ = kf.Close() })
	if err := kf.Create(ctx); err != nil {
		t.Fatalf("Setup: Create = %v", err)
	}
	return path, kf.Sealer()
}

// Opener opens the key file at path as a process that only reads does.
func Opener(t testing.TB, path string) *sealed.Opener {
	t.Helper()
	o, err := sealed.OpenKeyFileReadOnly(t.Context(), path)
	if err != nil {
		t.Fatalf("Setup: OpenKeyFileReadOnly = %v", err)
	}
	return o
}

// Seed stores rec at key in s over the absence s holds there, and answers the
// committed record, failing t where the store refuses it.
//
//nolint:gocritic // hugeParam: a record by value, as Create takes it
func Seed(t testing.TB, s creds.Store, key string, rec creds.Record) creds.Record {
	t.Helper()
	e, err := s.Load(key)
	if err != nil {
		t.Fatalf("Setup: Load(%q) = %v", key, err)
	}
	got, ok, err := s.Create(key, e.AbsentAt, rec)
	if err != nil || !ok {
		t.Fatalf("Setup: Create(%q) = %v, %v", key, ok, err)
	}
	return got
}

// Record is a draft of kind for family, saved for conn under opts: its web
// base and destination are the ones a source built from conn under the same
// opts compares, its Settings {} and its Binding and Revision zero. A
// rotating draft carries a refresh token and expires 8 hours after it was
// issued, now.
//
//nolint:gocritic // hugeParam: the connection by value, as DestinationOf takes it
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
	settings, err := creds.NewSettings([]byte("{}"))
	if err != nil {
		t.Fatalf("Setup: NewSettings = %v", err)
	}
	rec := creds.Record{
		Family: family, WebBaseURL: d.Web(), Kind: kind, Token: masked.NewSecret("access-1"),
		Issued: time.Now(), Account: "person", Destination: digest, Settings: settings,
	}
	if kind == forgeapi.CredKindRotatingOAuth {
		rec.RefreshToken, rec.ClientID = masked.NewSecret("refresh-1"), "client-1"
		rec.Expiry = rec.Issued.Add(8 * time.Hour)
	}
	return rec
}
