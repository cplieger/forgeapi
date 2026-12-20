//go:build linux

package creds

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// reachWarning is the line an open logs for a directory others can reach.
const reachWarning = "forgeapi credential directory reachable by others"

// reachLines keeps each Warn record's attributes, running then, where set,
// as the reach warning is handled.
type reachLines struct {
	warnLines
	then func()
}

func (h *reachLines) Handle(ctx context.Context, r slog.Record) error {
	if h.then != nil && r.Message == reachWarning {
		h.then()
	}
	return h.warnLines.Handle(ctx, r)
}

// defaultTo sends slog.Default()'s records to h until the test ends.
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
		// open opens over dir, which mkdir makes, logging through h.
		open func(t *testing.T, dir string, mkdir func(), h *reachLines)
	}{
		{"writer", func(t *testing.T, dir string, mkdir func(), h *reachLines) {
			mkdir()
			closeStore(t, openStore(t, dir, WithLogger(slog.New(h))))
		}},
		{"reader", func(t *testing.T, dir string, mkdir func(), h *reachLines) {
			mkdir()
			defaultTo(t, h)
			openReader(t, dir)
		}},
		{"reader_at_its_first_snapshot", func(t *testing.T, dir string, mkdir func(), h *reachLines) {
			r := openReader(t, dir)
			mkdir()
			defaultTo(t, h)
			var again error
			h.then = func() { _, again = r.Snapshot(t.Context()) }
			var err error
			if p := within(t, func() { _, err = r.Snapshot(t.Context()) }); p != nil || err != nil {
				t.Fatalf("Snapshot = %v, panicked %v, want the empty state", err, p)
			}
			if again != nil {
				t.Errorf("the handler's Snapshot = %v, want the empty state", again)
			}
		}},
		{"floor", func(t *testing.T, dir string, mkdir func(), h *reachLines) {
			mkdir()
			defaultTo(t, h)
			f, err := OpenFileFloor(dir)
			if err != nil {
				t.Fatalf("OpenFileFloor = %v, want the floor", err)
			}
			if err := f.Close(); err != nil {
				t.Errorf("Close = %v", err)
			}
		}},
		{"reset", func(t *testing.T, dir string, mkdir func(), h *reachLines) {
			mkdir()
			defaultTo(t, h)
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
		// group and other bits read as the owning-group and everyone entries.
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
				h := &reachLines{}
				o.open(t, dir, mkdir, h)
				var warned []string
				for _, line := range h.lines {
					for key, value := range line {
						if strings.Contains(value, marker) {
							t.Errorf("a Warn line's %s = %q names the directory", key, value)
						}
					}
					if line["msg"] == reachWarning {
						warned = append(warned, line["reach"])
					}
				}
				if len(warned) != min(len(m.reaches), 1) || (len(warned) == 1 && !slices.Contains(m.reaches, warned[0])) {
					t.Errorf("the open warned with reach %q, want one warning naming one of %q", warned, m.reaches)
				}
			})
		}
	}
}
