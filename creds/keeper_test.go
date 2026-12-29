package creds_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/forgeapi/v3/creds/credstest"
	"github.com/cplieger/go/core/filesafe"
	"github.com/cplieger/go/core/sealed"
)

func TestTheExampleOverAFileIsAKeeper(t *testing.T) {
	credstest.TestKeeper(t, func(t *testing.T) credstest.Subject {
		dir, sealer := filepath.Join(t.TempDir(), "credentials"), sealed.NewEphemeral()
		k, err := openFileKeeper(t.Context(), dir, sealer)
		if err != nil {
			t.Fatalf("Setup: openFileKeeper = %v", err)
		}
		t.Cleanup(func() { _ = k.Close() })
		return credstest.Subject{
			Keeper: k, Put: k.Put, Remove: k.Remove, Close: k.Close,
			Spoil: func(ctx context.Context, key string) error {
				rows, err := k.read(ctx)
				if err != nil {
					return err
				}
				rows[key] = fileRow{Binding: rows[key].Binding}
				return k.write(ctx, rows)
			},
			FailSaves: func(fail bool) error {
				k.mu.Lock()
				defer k.mu.Unlock()
				k.save = filesafe.WriteFile
				if fail {
					k.save = func(context.Context, string, []byte, ...filesafe.WriteOption) (filesafe.Result, error) {
						return filesafe.Result{}, errors.New("no space left on device")
					}
				}
				return nil
			},
			Reopen: func() (creds.Keeper, error) {
				if err := k.Close(); err != nil {
					return nil, err
				}
				again, err := openFileKeeper(t.Context(), dir, sealer)
				if err == nil {
					t.Cleanup(func() { _ = again.Close() })
				}
				return again, err
			},
			Bytes: func() ([]byte, error) { return os.ReadFile(k.path) },
		}
	})
}

// A damaged file answers an error to every call and is never written over.
func TestTheExampleKeepsAFileItCannotRead(t *testing.T) {
	for name, damaged := range map[string]string{"cut short": `{"k":{"text":"`, "null": "null", "empty": ""} {
		t.Run(name, func(t *testing.T) {
			k, err := openFileKeeper(t.Context(), filepath.Join(t.TempDir(), "credentials"), sealed.NewEphemeral())
			if err != nil {
				t.Fatalf("Setup: openFileKeeper = %v", err)
			}
			t.Cleanup(func() { _ = k.Close() })
			if err := os.WriteFile(k.path, []byte(damaged), 0o600); err != nil {
				t.Fatalf("Setup: %v", err)
			}
			if _, _, err := k.Load(t.Context(), "k"); err == nil {
				t.Error("Load of a damaged file = nil, want an error")
			}
			if err := k.Put(t.Context(), "other", creds.Stored{Binding: 1}); err == nil {
				t.Error("Put into a damaged file = nil, want an error")
			}
			if got, err := os.ReadFile(k.path); err != nil || string(got) != damaged {
				t.Errorf("the file = %q, %v, want it left as it was", got, err)
			}
		})
	}
}

func TestNewBindingFitsASignedColumn(t *testing.T) {
	seen := map[int64]bool{}
	for range 1000 {
		n := creds.NewBinding()
		if n <= 0 || seen[n] {
			t.Fatalf("NewBinding = %d, drawn before %v, want a new number above 0", n, seen[n])
		}
		seen[n] = true
	}
}

func TestCustodyLoadReadsTheRow(t *testing.T) {
	m := &credstest.Memory{}
	c := creds.NewCustody(m)
	if e, err := c.Load(t.Context(), "k"); err != nil || e.Present {
		t.Errorf("Load of no row = %+v, %v, want nothing", e, err)
	}
	m.Put("k", creds.Stored{Binding: 7})
	if e, err := c.Load(t.Context(), "k"); err != nil || !e.Present || !e.Unopenable || e.Record.Binding != 7 {
		t.Errorf("Load of a row with no text = %+v, %v, want it unopenable under binding 7", e, err)
	}
	for name, key := range map[string]string{"empty": "", "too long": strings.Repeat("k", 257), "a control character": "a\nb"} {
		if _, err := c.Load(t.Context(), key); err == nil {
			t.Errorf("Load of a key that is %s = nil, want an error", name)
		}
	}
	m.Close()
	if _, err := c.Load(t.Context(), "k"); err == nil {
		t.Error("Load of a closed store = nil, want its error")
	}
}
