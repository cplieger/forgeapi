//go:build !windows

package creds_test

import (
	"log/slog"
	"path/filepath"
	"slices"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/forgeapi/v3/internal/credtest"
	"github.com/cplieger/go/masked"
	"github.com/cplieger/go/sealed/v2"
)

// storeAt opens the store in dir under sealer and opts, closed at cleanup.
func storeAt(t *testing.T, dir string, sealer *sealed.Sealer, opts ...creds.Option) *creds.FileStore {
	t.Helper()
	s, err := creds.OpenFileStore(dir, append([]creds.Option{creds.WithSealer(sealer), creds.WithLogger(slog.New(slog.DiscardHandler))}, opts...)...)
	if err != nil {
		t.Fatalf("Setup: OpenFileStore = %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func closed(t *testing.T, s *creds.FileStore) {
	t.Helper()
	if err := s.Close(); err != nil {
		t.Fatalf("Setup: Close = %v", err)
	}
}

// account seeds key k in s with a fresh record for f carrying token, and
// answers a stored source over it.
func account(t *testing.T, f *forge, s *creds.FileStore, token string) *creds.StoredSource {
	t.Helper()
	rec := fresh(t, f.conn(), loopback()...)
	rec.Token = masked.NewSecret(token)
	made := credtest.Seed(t, s, "k", rec)
	if made.Binding != 1 {
		t.Fatalf("Setup: the record drew binding %d, want 1", made.Binding)
	}
	return source(t, f.conn(), s, made.Binding, loopback()...)
}

func TestAWrapperSwappingStoresEndsItsClient(t *testing.T) {
	for name, tc := range map[string]struct {
		// second builds the second source over the first store's directory
		// once the first is done with it, or over a store of its own.
		second func(t *testing.T, f *forge, dir string, first *creds.FileStore, sealer *sealed.Sealer) *creds.StoredSource
		floor  bool
		sent   bool
	}{
		"two stores": {second: func(t *testing.T, f *forge, _ string, _ *creds.FileStore, _ *sealed.Sealer) *creds.StoredSource {
			return account(t, f, storeAt(t, filepath.Join(t.TempDir(), "credentials"), credtest.Sealer()), "account-b")
		}},
		"one file reset": {second: func(t *testing.T, f *forge, dir string, first *creds.FileStore, sealer *sealed.Sealer) *creds.StoredSource {
			closed(t, first)
			if err := creds.ResetFileStore(dir, nil); err != nil {
				t.Fatalf("Setup: ResetFileStore = %v", err)
			}
			return account(t, f, storeAt(t, dir, sealer), "account-b")
		}},
		"one file reopened with no floor": {second: func(t *testing.T, f *forge, dir string, first *creds.FileStore, sealer *sealed.Sealer) *creds.StoredSource {
			closed(t, first)
			return source(t, f.conn(), storeAt(t, dir, sealer), 1, loopback()...)
		}},
		"one file reopened with its floor": {floor: true, sent: true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newForge(t, true)
			dir, sealer := filepath.Join(t.TempDir(), "credentials"), credtest.Sealer()
			var opts []creds.Option
			if tc.floor {
				floor, err := creds.OpenFileFloor(filepath.Join(t.TempDir(), "floor"))
				if err != nil {
					t.Fatalf("Setup: OpenFileFloor = %v", err)
				}
				t.Cleanup(func() { _ = floor.Close() })
				opts = append(opts, creds.WithFloor(floor))
				tc.second = func(t *testing.T, f *forge, dir string, first *creds.FileStore, sealer *sealed.Sealer) *creds.StoredSource {
					closed(t, first)
					return source(t, f.conn(), storeAt(t, dir, sealer, opts...), 1, loopback()...)
				}
			}
			first := storeAt(t, dir, sealer, opts...)
			s := &swap{first: account(t, f, first, "account-a").Acquire}
			var u unsent
			w := wrap(s.acquire)
			w.kind = forgeapi.CredKindRotatingOAuth
			c := mustOpen(t, f.conn(), w, loopback(u.hook())...)
			if err := read(t, c); err != nil {
				t.Fatalf("the first read = %v", err)
			}
			s.then = tc.second(t, f, dir, first, sealer).Acquire
			s.swapped.Store(true)
			err := read(t, c)
			auths, _ := f.seen()
			if tc.sent {
				if err != nil || !slices.Equal(auths, []string{"Bearer account-a", "Bearer account-a"}) {
					t.Errorf("the read after the swap = %v, the forge saw %q, want both reads sent with the one record's token", err, auths)
				}
				return
			}
			if codeOf(err) != forgeapi.CodeReconnectRequired || u.count() == 0 {
				t.Errorf("the read after the swap = %v with %d unsent, want CodeReconnectRequired and the attempt unsent", err, u.count())
			}
			if !slices.Equal(auths, []string{"Bearer account-a"}) {
				t.Errorf("the forge saw %q, want the first account's token once", auths)
			}
		})
	}
}
