//go:build linux

package creds

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

const reachWarning = "forgeapi credential directory reachable by others"

// records keeps every record it handles, at any level, running then, where
// set, as the reach warning is handled.
type records struct {
	mu   sync.Mutex
	got  []slog.Record
	then func()
}

func (*records) Enabled(context.Context, slog.Level) bool { return true }
func (*records) WithAttrs([]slog.Attr) slog.Handler       { panic("unused") }
func (*records) WithGroup(string) slog.Handler            { panic("unused") }

func (h *records) Handle(_ context.Context, r slog.Record) error {
	if h.then != nil && r.Message == reachWarning {
		h.then()
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.got = append(h.got, r.Clone())
	return nil
}

// reaches answers the reach warnings handled so far.
func (h *records) reaches() []slog.Record {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []slog.Record
	for i := range h.got {
		if h.got[i].Message == reachWarning {
			out = append(out, h.got[i])
		}
	}
	return out
}

func defaultTo(t *testing.T, h slog.Handler) {
	t.Helper()
	was := slog.Default()
	slog.SetDefault(slog.New(h))
	t.Cleanup(func() { slog.SetDefault(was) })
}

func TestEachOpenWarnsOnceOfADirectoryOthersCanReach(t *testing.T) {
	const marker = "place-only-the-caller-knows"
	opens := []struct {
		name string
		// viaOption: the open takes its logger from WithLogger, else from slog.Default().
		viaOption bool
		open      func(t *testing.T, dir string, mkdir func(), option, dflt *records, warns int)
	}{
		{"writer", true, func(t *testing.T, dir string, mkdir func(), option, _ *records, _ int) {
			mkdir()
			closeStore(t, openStore(t, dir, WithLogger(slog.New(option))))
		}},
		{"reader", false, func(t *testing.T, dir string, mkdir func(), _, _ *records, _ int) {
			mkdir()
			openReader(t, dir)
		}},
		{"reader_at_its_first_snapshot", false, func(t *testing.T, dir string, mkdir func(), _, dflt *records, warns int) {
			// Closed only after the bounded calls: a Snapshot left blocked holds r.mu.
			r, err := openReadOnly(dir, codecSealer())
			if err != nil {
				t.Fatalf("Setup: openReadOnly = %v", err)
			}
			if got := dflt.reaches(); len(got) != 0 {
				t.Fatalf("the open before the directory exists warned %d times, want none", len(got))
			}
			mkdir()
			var calls int
			var again error
			dflt.then = func() { calls++; _, again = r.Snapshot(t.Context()) }
			if p := within(t, func() { _, err = r.Snapshot(t.Context()) }); p != nil || err != nil {
				t.Fatalf("Snapshot = %v, panicked %v, want the empty state", err, p)
			}
			dflt.then = nil
			if calls != warns || again != nil {
				t.Errorf("the handler read the reader %d times, the last answering %v, want %d with no error", calls, again, warns)
			}
			if _, err := r.Snapshot(t.Context()); err != nil {
				t.Errorf("a later Snapshot = %v, want the empty state", err)
			}
			if err := r.Close(); err != nil {
				t.Errorf("Close = %v", err)
			}
		}},
		{"floor", false, func(t *testing.T, dir string, mkdir func(), _, _ *records, _ int) {
			mkdir()
			f, err := OpenFileFloor(dir)
			if err != nil {
				t.Fatalf("OpenFileFloor = %v, want the floor", err)
			}
			if err := f.Close(); err != nil {
				t.Errorf("Close = %v", err)
			}
		}},
		{"reset", false, func(t *testing.T, dir string, mkdir func(), _, _ *records, _ int) {
			mkdir()
			if err := ResetFileStore(dir, nil); err != nil {
				t.Fatalf("ResetFileStore = %v, want the store reset", err)
			}
		}},
	}
	modes := []struct {
		name    string
		mode    os.FileMode
		reaches []string
	}{
		{"owner_only", 0o700, nil},
		// Where filesafe decodes the directory's access-control list, its
		// group:: and other:: entries name the owning group and everyone.
		{"group", 0o750, []string{"reachable by group bits", "reachable by the owning group"}},
		{"group_and_others", 0o755, []string{"reachable by group bits, other bits", "reachable by the owning group, everyone"}},
	}
	for _, o := range opens {
		for _, m := range modes {
			t.Run(o.name+"/"+m.name, func(t *testing.T) {
				dir := filepath.Join(t.TempDir(), marker)
				mkdir := func() {
					if err := os.Mkdir(dir, 0o700); err != nil {
						t.Fatalf("Setup: %v", err)
					}
					if err := os.Chmod(dir, m.mode); err != nil {
						t.Fatalf("Setup: %v", err)
					}
				}
				option, dflt := &records{}, &records{}
				defaultTo(t, dflt)
				warns := min(len(m.reaches), 1)
				o.open(t, dir, mkdir, option, dflt, warns)
				for _, h := range []*records{option, dflt} {
					for i := range h.got {
						h.got[i].Attrs(func(a slog.Attr) bool {
							if strings.Contains(a.Key, marker) || strings.Contains(a.Value.String(), marker) {
								t.Errorf("a %q record's attribute %s = %q names the directory", h.got[i].Message, a.Key, a.Value)
							}
							return true
						})
					}
				}
				want, other := dflt, option
				if o.viaOption {
					want, other = option, dflt
				}
				if got := other.reaches(); len(got) != 0 {
					t.Errorf("the other logger got %d reach warnings, want none", len(got))
				}
				got := want.reaches()
				if len(got) != warns {
					t.Fatalf("the open warned %d times, want %d", len(got), warns)
				}
				for i := range got {
					var attrs []string
					got[i].Attrs(func(a slog.Attr) bool {
						attrs = append(attrs, a.Key+"="+a.Value.String())
						return true
					})
					if got[i].Level != slog.LevelWarn || len(attrs) != 1 || !slices.ContainsFunc(m.reaches, func(s string) bool { return attrs[0] == "reach="+s }) {
						t.Errorf("the warning is at %v with %q, want Warn with one reach attribute naming one of %q", got[i].Level, attrs, m.reaches)
					}
				}
			})
		}
	}
}
