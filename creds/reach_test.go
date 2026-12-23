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

	"github.com/cplieger/go/sealed/v2"
)

const reachWarning = "forgeapi credential directory reachable by others"

type records struct {
	then func()
	got  []slog.Record
	mu   sync.Mutex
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

func readOnlyKey(t *testing.T) *sealed.Opener {
	t.Helper()
	path := filepath.Join(t.TempDir(), "keys", "sealing.key")
	kf, err := sealed.OpenKeyFile(t.Context(), path)
	if err != nil {
		t.Fatalf("Setup: OpenKeyFile = %v", err)
	}
	t.Cleanup(func() { _ = kf.Close() })
	if err := kf.Create(t.Context()); err != nil {
		t.Fatalf("Setup: Create = %v", err)
	}
	o, err := sealed.OpenKeyFileReadOnly(t.Context(), path)
	if err != nil {
		t.Fatalf("Setup: OpenKeyFileReadOnly = %v", err)
	}
	return o
}

func TestEachOpenWarnsOnceOfADirectoryOthersCanReach(t *testing.T) {
	const marker = "place-only-the-caller-knows"
	opens := []struct {
		name string
		open func(t *testing.T, dir string, mkdir func(), opts []Option, log *records, warns int)
	}{
		{"writer", func(t *testing.T, dir string, mkdir func(), opts []Option, log *records, _ int) {
			mkdir()
			s := openStore(t, dir, opts...)
			opened := len(log.reaches())
			closeStore(t, s)
			if n := len(log.reaches()); n != opened {
				t.Errorf("Close logged %d reach warnings, want none", n-opened)
			}
		}},
		{"reader", func(t *testing.T, dir string, mkdir func(), opts []Option, log *records, _ int) {
			mkdir()
			r, err := OpenFileStoreReadOnly(dir, readOnlyKey(t), opts...)
			if err != nil {
				t.Fatalf("OpenFileStoreReadOnly = %v, want the reader", err)
			}
			opened := len(log.reaches())
			if err := r.Close(); err != nil {
				t.Errorf("Close = %v", err)
			}
			if n := len(log.reaches()); n != opened {
				t.Errorf("Close logged %d reach warnings, want none", n-opened)
			}
		}},
		{"reader_at_its_first_snapshot", func(t *testing.T, dir string, mkdir func(), opts []Option, log *records, warns int) {
			// Closed only after the bounded calls: a Snapshot left blocked holds r.mu.
			r, err := OpenFileStoreReadOnly(dir, readOnlyKey(t), opts...)
			if err != nil {
				t.Fatalf("Setup: OpenFileStoreReadOnly = %v", err)
			}
			if got := log.reaches(); len(got) != 0 {
				t.Fatalf("the open before the directory exists warned %d times, want none", len(got))
			}
			mkdir()
			var calls int
			var again error
			log.then = func() { calls++; _, again = r.Snapshot(t.Context()) }
			if p := within(t, func() { _, err = r.Snapshot(t.Context()) }); p != nil || err != nil {
				t.Fatalf("Snapshot = %v, panicked %v, want the empty state", err, p)
			}
			log.then = nil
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
		{"floor", func(t *testing.T, dir string, mkdir func(), opts []Option, log *records, _ int) {
			mkdir()
			f, err := OpenFileFloor(dir, opts...)
			if err != nil {
				t.Fatalf("OpenFileFloor = %v, want the floor", err)
			}
			opened := len(log.reaches())
			if err := f.Close(); err != nil {
				t.Errorf("Close = %v", err)
			}
			if n := len(log.reaches()); n != opened {
				t.Errorf("Close logged %d reach warnings, want none", n-opened)
			}
		}},
		{"reset", func(t *testing.T, dir string, mkdir func(), opts []Option, _ *records, _ int) {
			mkdir()
			if err := ResetFileStore(dir, nil, opts...); err != nil {
				t.Fatalf("ResetFileStore = %v, want the store reset", err)
			}
		}},
		{"reseal_hook_pending", func(t *testing.T, dir string, mkdir func(), opts []Option, _ *records, _ int) {
			mkdir()
			if _, err := ResealHook(dir, opts...).Pending(t.Context(), inputOf(codecSealer())); err != nil {
				t.Fatalf("Pending = %v, want nothing pending", err)
			}
		}},
		{"reseal_hook_reseal", func(t *testing.T, dir string, mkdir func(), opts []Option, _ *records, _ int) {
			mkdir()
			if n, err := ResealHook(dir, opts...).Reseal(t.Context(), inputOf(codecSealer())); n != 0 || err != nil {
				t.Fatalf("Reseal = %d, %v, want 0 with nothing stale", n, err)
			}
		}},
	}
	vias := []struct {
		name     string
		opts     func(option *records) []Option
		toOption bool
	}{
		{"option", func(h *records) []Option { return []Option{WithLogger(slog.New(h))} }, true},
		{"nil_logger_last", func(h *records) []Option { return []Option{WithLogger(slog.New(h)), WithLogger(nil)} }, false},
		{"no_option", func(*records) []Option { return nil }, false},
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
		t.Run(o.name, func(t *testing.T) {
			for _, v := range vias {
				t.Run(v.name, func(t *testing.T) {
					for _, m := range modes {
						t.Run(m.name, func(t *testing.T) {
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
							want, other := dflt, option
							if v.toOption {
								want, other = option, dflt
							}
							warns := min(len(m.reaches), 1)
							o.open(t, dir, mkdir, v.opts(option), want, warns)
							for _, h := range []*records{option, dflt} {
								for i := range h.got {
									if strings.Contains(h.got[i].Message, marker) {
										t.Errorf("a record's message %q names the directory", h.got[i].Message)
									}
									h.got[i].Attrs(func(a slog.Attr) bool {
										if strings.Contains(a.Key, marker) || strings.Contains(a.Value.String(), marker) {
											t.Errorf("a %q record's attribute %s = %q names the directory", h.got[i].Message, a.Key, a.Value)
										}
										return true
									})
								}
							}
							if got := other.reaches(); len(got) != 0 {
								t.Errorf("the other logger got %d reach warnings, want none", len(got))
							}
							got := want.reaches()
							if len(got) != warns {
								t.Fatalf("the open warned %d times, want %d", len(got), warns)
							}
							for i := range got {
								var attrs []slog.Attr
								got[i].Attrs(func(a slog.Attr) bool {
									attrs = append(attrs, a)
									return true
								})
								named := len(attrs) == 1 && attrs[0].Key == "reach" && attrs[0].Value.Kind() == slog.KindString &&
									slices.Contains(m.reaches, attrs[0].Value.String())
								if got[i].Level != slog.LevelWarn || !named {
									t.Errorf("the warning is at %v with %v, want Warn with one string reach attribute naming one of %q", got[i].Level, attrs, m.reaches)
								}
							}
						})
					}
				})
			}
		})
	}
}
