package credfile

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"

	"github.com/cplieger/go/filesafe"
	"github.com/cplieger/go/filesafe/filesafetest"
)

const lockName = "f.lock"

// heldLease is a lease on lockName in an owner-only directory held as Open
// holds it.
func heldLease(t *testing.T) (*Dir, *Lease) {
	t.Helper()
	d := ownDir(t)
	l, err := d.TakeLease(lockName)
	if err != nil {
		t.Fatalf("Setup: TakeLease = %v", err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return d, l
}

// loseBy each way a custody is lost: the directory moved aside for an empty
// one at its path, or the lock file replaced at its name. Each answers the
// directory the root still holds.
var loseBy = map[string]func(t *testing.T, d *Dir) string{
	"directory_moved": func(t *testing.T, d *Dir) string {
		t.Helper()
		if err := os.Rename(d.path, d.path+".old"); err != nil {
			t.Fatalf("Setup: %v", err)
		}
		if err := os.Mkdir(d.path, 0o700); err != nil {
			t.Fatalf("Setup: %v", err)
		}
		return d.path + ".old"
	},
	"lock_file_replaced": func(t *testing.T, d *Dir) string {
		t.Helper()
		lock := filepath.Join(d.path, lockName)
		if err := os.Remove(lock); err != nil {
			t.Fatalf("Setup: %v", err)
		}
		if err := os.WriteFile(lock, nil, 0o600); err != nil {
			t.Fatalf("Setup: %v", err)
		}
		return d.path
	},
}

// entries answers the names dir holds, sorted.
func entries(t *testing.T, dir string) []string {
	t.Helper()
	list, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	names := make([]string, 0, len(list))
	for _, e := range list {
		names = append(names, e.Name())
	}
	return names
}

func TestCheckTellsALostCustodyFromAStatItCannotMake(t *testing.T) {
	t.Run("held", func(t *testing.T) {
		_, l := heldLease(t)
		if err := l.Check(); err != nil {
			t.Errorf("Check = %v, want nil", err)
		}
	})
	for name, lose := range loseBy {
		t.Run(name, func(t *testing.T) {
			d, l := heldLease(t)
			lose(t, d)
			if err := l.Check(); !Lost(err) || !errors.Is(err, filesafe.ErrRaced) {
				t.Errorf("Check = %v, want a Lost error matching filesafe.ErrRaced", err)
			}
		})
	}
	t.Run("lock_file_removed", func(t *testing.T) {
		d, l := heldLease(t)
		if err := os.Remove(filepath.Join(d.path, lockName)); err != nil {
			t.Fatalf("Setup: %v", err)
		}
		if err := l.Check(); !Lost(err) {
			t.Errorf("Check = %v, want a Lost error", err)
		}
	})
	t.Run("a_stat_it_cannot_make", func(t *testing.T) {
		_, l := heldLease(t)
		refuseLstat(t)
		if err := l.Check(); err == nil || Lost(err) || !errors.Is(err, fs.ErrPermission) {
			t.Errorf("Check = %v, want the stat's fs.ErrPermission, not Lost", err)
		}
	})
}

// refuseLstat makes the custody check's stat of the path fail with
// fs.ErrPermission for the rest of the test, as a parent that cannot be
// searched does for a user other than root.
func refuseLstat(t *testing.T) {
	t.Helper()
	real := lstat
	lstat = func(path string) (os.FileInfo, error) {
		return nil, &fs.PathError{Op: "lstat", Path: path, Err: fs.ErrPermission}
	}
	t.Cleanup(func() { lstat = real })
}

func TestCauseTellsARaceBeforeTheTargetItReplaced(t *testing.T) {
	if got := Cause(fmt.Errorf("%w: %w", filesafe.ErrSymlinkTarget, filesafe.ErrRaced)); got != filesafe.ErrRaced {
		t.Errorf("Cause of a lock file replaced by a symlink = %v, want filesafe.ErrRaced", got)
	}
	if got := Cause(fmt.Errorf("lock: %w", filesafe.ErrSymlinkTarget)); got != filesafe.ErrSymlinkTarget {
		t.Errorf("Cause of a symlink already at the name = %v, want filesafe.ErrSymlinkTarget", got)
	}
}

func TestTakeLeaseRefusesACustodyAlreadyGone(t *testing.T) {
	d := ownDir(t)
	if err := os.Rename(d.path, d.path+".old"); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	if l, err := d.TakeLease(lockName); !Lost(err) || l != nil {
		t.Fatalf("TakeLease = %v, %v, want a Lost error and no lease", l, err)
	}
	l, err := filesafe.TryLease(filepath.Join(d.path+".old", lockName))
	if err != nil {
		t.Fatalf("the lock file after the refused TakeLease = %v, want it released", err)
	}
	_ = l.Close()
}

// countOpens counts the opens of the reads for the rest of the test; each
// runs then first where it is set.
func countOpens(t *testing.T, then func(n int) error) *int {
	t.Helper()
	n := new(int)
	real := openRegular
	openRegular = func(root *os.Root, name string) (*os.File, os.FileInfo, error) {
		*n++
		if then != nil {
			if err := then(*n); err != nil {
				return nil, nil, err
			}
		}
		return real(root, name)
	}
	t.Cleanup(func() { openRegular = real })
	return n
}

func TestALeaseReadChecksTheCustodyBeforeEachOpen(t *testing.T) {
	for name, lose := range loseBy {
		t.Run(name+"_before_the_read", func(t *testing.T) {
			d, l := heldLease(t)
			putFile(t, d, "f", "x")
			opens := countOpens(t, nil)
			lose(t, d)
			if data, found, err := l.Read(t.Context(), "f", 64); !Lost(err) || found || data != nil || *opens != 0 {
				t.Errorf("Read = %q, %v, %v after %d opens, want a Lost error before any open", data, found, err, *opens)
			}
		})
		t.Run(name+"_before_a_retry", func(t *testing.T) {
			d, l := heldLease(t)
			putFile(t, d, "f", "x")
			opens := countOpens(t, func(n int) error {
				if n == 1 {
					lose(t, d)
					return fmt.Errorf("%w: renamed under the open", filesafe.ErrRaced)
				}
				return nil
			})
			if data, found, err := l.Read(t.Context(), "f", 64); !Lost(err) || found || data != nil || *opens != 1 {
				t.Errorf("Read = %q, %v, %v after %d opens, want a Lost error before the retry", data, found, err, *opens)
			}
		})
	}
	t.Run("held", func(t *testing.T) {
		d, l := heldLease(t)
		putFile(t, d, "f", "x")
		if data, found, err := l.Read(t.Context(), "f", 64); err != nil || !found || string(data) != "x" {
			t.Errorf("Read = %q, %v, %v, want the file's bytes", data, found, err)
		}
	})
}

func TestReadHeldChecksTheDirectoryAndReadChecksNothing(t *testing.T) {
	d := ownDir(t)
	putFile(t, d, "f", "x")
	if data, found, err := d.ReadHeld(t.Context(), "f", 64); err != nil || !found || string(data) != "x" {
		t.Errorf("ReadHeld of the held directory = %q, %v, %v, want the file's bytes", data, found, err)
	}
	if err := os.Rename(d.path, d.path+".old"); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	opens := countOpens(t, nil)
	if data, found, err := d.ReadHeld(t.Context(), "f", 64); !Lost(err) || found || data != nil || *opens != 0 {
		t.Errorf("ReadHeld of a directory moved aside = %q, %v, %v after %d opens, want a Lost error before any open", data, found, err, *opens)
	}
	if data, found, err := d.Read(t.Context(), "f", 64); err != nil || !found || string(data) != "x" {
		t.Errorf("Read of the directory it keeps = %q, %v, %v, want the file's bytes", data, found, err)
	}
}

// swapCommit answers then in place of the commit for the rest of the test;
// then is handed the real one.
func swapCommit(t *testing.T, then func(real func(*filesafe.PendingFile) (filesafe.Result, error), p *filesafe.PendingFile) (filesafe.Result, error)) *int {
	t.Helper()
	n := new(int)
	real := commit
	commit = func(p *filesafe.PendingFile) (filesafe.Result, error) {
		*n++
		return then(real, p)
	}
	t.Cleanup(func() { commit = real })
	return n
}

func TestPublishAnswersWhatItLeftAtTheName(t *testing.T) {
	failed := func(phase filesafe.WritePhase) func(func(*filesafe.PendingFile) (filesafe.Result, error), *filesafe.PendingFile) (filesafe.Result, error) {
		return func(_ func(*filesafe.PendingFile) (filesafe.Result, error), p *filesafe.PendingFile) (filesafe.Result, error) {
			if err := p.Cleanup(); err != nil {
				t.Errorf("Setup: Cleanup = %v", err)
			}
			return filesafe.Result{}, filesafetest.WriteError(phase, syscall.EIO)
		}
	}
	for _, c := range []struct {
		name   string
		commit func(func(*filesafe.PendingFile) (filesafe.Result, error), *filesafe.PendingFile) (filesafe.Result, error)
		want   Outcome
		bytes  string
	}{
		{"durable", nil, Durable, "new"},
		{"published_not_durable", func(real func(*filesafe.PendingFile) (filesafe.Result, error), p *filesafe.PendingFile) (filesafe.Result, error) {
			res, err := real(p)
			res.Durable = false
			return res, err
		}, Published, "new"},
		{"a_rename_of_unknown_outcome", failed(filesafe.PhaseRename), Unknown, "old"},
		{"a_failure_before_the_rename", failed(filesafe.PhaseTempWrite), Unpublished, "old"},
	} {
		t.Run(c.name, func(t *testing.T) {
			d, l := heldLease(t)
			putFile(t, d, "f", "old")
			if c.commit != nil {
				swapCommit(t, c.commit)
			}
			out, err := l.Publish("f", []byte("new"), 64)
			if out != c.want || (err == nil) != (c.want == Published || c.want == Durable) {
				t.Errorf("Publish = %v, %v, want %v, with an error only where nothing is known published", out, err, c.want)
			}
			got, readErr := os.ReadFile(filepath.Join(d.path, "f"))
			if readErr != nil || string(got) != c.bytes {
				t.Errorf("the file holds %q (%v), want %q", got, readErr, c.bytes)
			}
			if info, statErr := os.Stat(filepath.Join(d.path, "f")); statErr != nil {
				t.Errorf("Stat = %v", statErr)
			} else if c.bytes == "new" && info.Mode().Perm() != 0o600 {
				t.Errorf("the file's mode = %v, want 0600 once published", info.Mode().Perm())
			}
			if names := entries(t, d.path); !slices.Equal(names, []string{"f", lockName}) {
				t.Errorf("the directory holds %q, want the file and the lock file alone", names)
			}
		})
	}
	t.Run("a_symlink_at_the_name", func(t *testing.T) {
		d, l := heldLease(t)
		putFile(t, d, "target", "old")
		if err := os.Symlink("target", filepath.Join(d.path, "f")); err != nil {
			t.Fatalf("Setup: %v", err)
		}
		commits := swapCommit(t, func(real func(*filesafe.PendingFile) (filesafe.Result, error), p *filesafe.PendingFile) (filesafe.Result, error) {
			return real(p)
		})
		if out, err := l.Publish("f", []byte("new"), 64); out != Unpublished || !Replaced(err) || *commits != 0 {
			t.Errorf("Publish = %v, %v after %d commits, want Unpublished, Replaced, nothing committed", out, err, *commits)
		}
		if names := entries(t, d.path); !slices.Equal(names, []string{"f", lockName, "target"}) {
			t.Errorf("the directory holds %q, want nothing staged", names)
		}
	})
	t.Run("over_its_bound", func(t *testing.T) {
		d, l := heldLease(t)
		if out, err := l.Publish("f", []byte("new"), 2); out != Unpublished || !TooLarge(err) {
			t.Errorf("Publish = %v, %v, want Unpublished and TooLarge", out, err)
		}
		if names := entries(t, d.path); !slices.Equal(names, []string{lockName}) {
			t.Errorf("the directory holds %q, want nothing staged", names)
		}
	})
}

func TestPublishChecksTheCustodyBetweenStagingAndTheRename(t *testing.T) {
	for name, lose := range loseBy {
		t.Run(name, func(t *testing.T) {
			d, l := heldLease(t)
			putFile(t, d, "f", "old")
			var held string
			real := stage
			stage = func(root *os.Root, name string, data []byte, maxBytes int64) (*filesafe.PendingFile, error) {
				p, err := real(root, name, data, maxBytes)
				held = lose(t, d)
				return p, err
			}
			t.Cleanup(func() { stage = real })
			commits := swapCommit(t, func(real func(*filesafe.PendingFile) (filesafe.Result, error), p *filesafe.PendingFile) (filesafe.Result, error) {
				return real(p)
			})
			out, err := l.Publish("f", []byte("new"), 64)
			if out != Unpublished || !Lost(err) || *commits != 0 {
				t.Errorf("Publish = %v, %v after %d commits, want Unpublished with a Lost error and nothing committed", out, err, *commits)
			}
			if got, readErr := os.ReadFile(filepath.Join(held, "f")); readErr != nil || string(got) != "old" {
				t.Errorf("the held directory's file holds %q (%v), want it unchanged", got, readErr)
			}
			if names := entries(t, held); !slices.Equal(names, []string{"f", lockName}) {
				t.Errorf("the held directory holds %q, want the staged file removed", names)
			}
		})
	}
}
