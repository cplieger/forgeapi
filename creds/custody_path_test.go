package creds

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/cplieger/forgeapi/v3/internal/credfile"
	"github.com/cplieger/go/filesafe"
)

// otherFloor holds dir as a second floor would, to take floor.lock beside f.
func otherFloor(t *testing.T, dir string) *credfile.Dir {
	t.Helper()
	d, _, err := credfile.Open(dir)
	if err != nil {
		t.Fatalf("Setup: credfile.Open = %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d
}

func TestAFloorRefusesWhileAnotherFloorMovesIt(t *testing.T) {
	dir := floorDir(t)
	f := openFloor(t, dir)
	pending := Step{Over: overOf(&Generations{}), Store: counting(1), Reset: true, NextBinding: 1}
	if err := f.Reserve(pending); err != nil {
		t.Fatalf("Setup: Reserve = %v", err)
	}
	before := floorBytes(t, dir)
	held, err := otherFloor(t, dir).TakeLease(floorLockName)
	if err != nil {
		t.Fatalf("Setup: TakeLease = %v", err)
	}
	var published int
	swapPublish(t, func(real publishFunc) publishFunc {
		return func(lease *credfile.Lease, name string, data []byte, maxBytes int64) (credfile.Outcome, error) {
			published++
			return real(lease, name, data, maxBytes)
		}
	})
	if again, err := OpenFileFloor(dir); !errors.Is(err, ErrWriterHeld) || again != nil {
		t.Errorf("OpenFileFloor = %v, %v, want ErrWriterHeld", again, err)
	}
	if err := f.Reserve(pending); !errors.Is(err, ErrFloorFailed) {
		t.Errorf("Reserve = %v, want ErrFloorFailed", err)
	}
	if err := f.Settle(pending); !errors.Is(err, ErrFloorFailed) {
		t.Errorf("Settle = %v, want ErrFloorFailed", err)
	}
	if err := f.Abandon(pending); !errors.Is(err, ErrFloorFailed) {
		t.Errorf("Abandon = %v, want ErrFloorFailed", err)
	}
	if err := ResetFileStore(storeDir(t), f); !errors.Is(err, ErrWriterHeld) {
		t.Errorf("ResetFileStore over the floor = %v, want ErrWriterHeld", err)
	}
	if got := floorBytes(t, dir); published != 0 || got != before {
		t.Errorf("the refused calls published %d times, leaving %s, want none and %s", published, got, before)
	}
	if got, err := f.Load(); err != nil || got.Pending == nil {
		t.Errorf("Load = %+v, %v, want the pending step: a read takes no lock", got, err)
	}
	if err := held.Close(); err != nil {
		t.Fatalf("Setup: Close = %v", err)
	}
	if err := f.Settle(pending); err != nil {
		t.Errorf("Settle once the lock is free = %v, want it settled", err)
	}
	if again, err := OpenFileFloor(dir); err != nil {
		t.Errorf("OpenFileFloor once the lock is free = %v, want the floor", err)
	} else if err := again.Close(); err != nil {
		t.Errorf("Close = %v", err)
	}
}

func TestEveryOpenThatTakesALeaseRefusesADirectoryMovedWhileItOpens(t *testing.T) {
	withRecord := func(t *testing.T, dir string) {
		t.Helper()
		s := openStore(t, dir)
		mustCreate(t, s, "k", 0, storeRecord(t, "token"))
		closeStore(t, s)
	}
	for _, c := range []struct {
		name, lock string
		setup      func(t *testing.T, dir string)
		open       func(dir string, opts ...Option) (opened bool, err error)
	}{
		{"store", lockName, withRecord, func(dir string, opts ...Option) (bool, error) {
			s, err := OpenFileStore(dir, append(opts, WithSealer(codecSealer()))...)
			if s != nil {
				_ = s.Close()
			}
			return s != nil, err
		}},
		{"reset", lockName, withRecord, func(dir string, opts ...Option) (bool, error) {
			return false, ResetFileStore(dir, nil, opts...)
		}},
		{"floor", floorLockName, func(t *testing.T, dir string) { putFloor(t, dir, floorEmpty) }, func(dir string, opts ...Option) (bool, error) {
			f, err := OpenFileFloor(dir, opts...)
			if f != nil {
				_ = f.Close()
			}
			return f != nil, err
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "held")
			c.setup(t, dir)
			if err := os.Chmod(dir, 0o755); err != nil {
				t.Fatalf("Setup: %v", err)
			}
			// Each open warns of the reach after its hold and before its lease.
			h := &records{then: func() {
				if err := os.Rename(dir, dir+".old"); err != nil {
					t.Errorf("Setup: %v", err)
				}
				if err := os.Mkdir(dir, 0o700); err != nil {
					t.Errorf("Setup: %v", err)
				}
			}}
			var published, read int
			swapPublish(t, func(real publishFunc) publishFunc {
				return func(lease *credfile.Lease, name string, data []byte, maxBytes int64) (credfile.Outcome, error) {
					published++
					return real(lease, name, data, maxBytes)
				}
			})
			realRead := readFile
			readFile = func(ctx context.Context, lease *credfile.Lease, name string, maxBytes int64) ([]byte, bool, error) {
				read++
				return realRead(ctx, lease, name, maxBytes)
			}
			t.Cleanup(func() { readFile = realRead })
			opened, err := c.open(dir, WithLogger(slog.New(h)))
			if !errors.Is(err, ErrStorageFailed) || !errors.Is(err, filesafe.ErrRaced) || opened {
				t.Errorf("the open = %v, opened %v, want ErrStorageFailed carrying filesafe.ErrRaced and nothing opened", err, opened)
			}
			if published != 0 || read != 0 {
				t.Errorf("the refused open published %d times and read %d times, want neither", published, read)
			}
			if l, err := otherFloor(t, dir+".old").TakeLease(c.lock); err != nil {
				t.Errorf("TakeLease of %s after the refused open = %v, want it released", c.lock, err)
			} else {
				_ = l.Close()
			}
		})
	}
}

func TestAResetRefusesADirectoryMovedBeforeItWrites(t *testing.T) {
	f := newFaultFloor(t, floorDir(t))
	dir := storeDir(t)
	s := openFloored(t, dir, f)
	mustCreate(t, s, "k", 0, storeRecord(t, "token"))
	closeStore(t, s)
	before := fileOf(t, dir)
	f.beforeReserve = func() {
		if err := os.Rename(dir, dir+".old"); err != nil {
			t.Errorf("Setup: %v", err)
		}
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Errorf("Setup: %v", err)
		}
	}
	var published int
	swapPublish(t, func(real publishFunc) publishFunc {
		return func(lease *credfile.Lease, name string, data []byte, maxBytes int64) (credfile.Outcome, error) {
			out, err := real(lease, name, data, maxBytes)
			if name == fileName && out != credfile.Unpublished {
				published++
			}
			return out, err
		}
	})
	if err := ResetFileStore(dir, f); !errors.Is(err, ErrStorageFailed) || !errors.Is(err, filesafe.ErrRaced) {
		t.Errorf("ResetFileStore = %v, want ErrStorageFailed carrying filesafe.ErrRaced", err)
	}
	if published != 0 {
		t.Errorf("the refused reset published the credential file %d times, want none", published)
	}
	assertUnchanged(t, dir+".old", before)
	assertEntries(t, dir+".old", fileName, lockName)
	assertEntries(t, dir)
}

// assertEntries fails unless dir holds exactly the entries named, sorted: a
// staged temp left behind is one more.
func assertEntries(t *testing.T, dir string, want ...string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	got := make([]string, 0, len(entries))
	for _, e := range entries {
		got = append(got, e.Name())
	}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("%s holds %q, want %q", dir, got, want)
	}
}

func TestEachFloorMoveReadsAndPublishesUnderTheLock(t *testing.T) {
	dir := floorDir(t)
	other := otherFloor(t, dir)
	var unheld []string
	held := func(what string) {
		l, err := other.TakeLease(floorLockName)
		if err == nil {
			_ = l.Close()
		}
		if !errors.Is(err, filesafe.ErrLeaseHeld) {
			unheld = append(unheld, fmt.Sprintf("%s: %v", what, err))
		}
	}
	swapPublish(t, func(real publishFunc) publishFunc {
		return func(lease *credfile.Lease, name string, data []byte, maxBytes int64) (credfile.Outcome, error) {
			held("publish " + name)
			return real(lease, name, data, maxBytes)
		}
	})
	realRead := readFile
	readFile = func(ctx context.Context, lease *credfile.Lease, name string, maxBytes int64) ([]byte, bool, error) {
		held("read " + name)
		return realRead(ctx, lease, name, maxBytes)
	}
	t.Cleanup(func() { readFile = realRead })
	f := openFloor(t, dir)
	step := Step{Over: overOf(&Generations{}), Store: counting(1), Reset: true, NextBinding: 1}
	once(t, renameUnknown(true))
	if err := f.Reserve(step); err != nil {
		t.Fatalf("Reserve after a rename of unknown outcome that landed = %v", err)
	}
	if err := f.Abandon(step); err != nil {
		t.Fatalf("Abandon = %v", err)
	}
	if err := f.Reserve(step); err != nil {
		t.Fatalf("Reserve = %v", err)
	}
	if err := f.Settle(step); err != nil {
		t.Fatalf("Settle = %v", err)
	}
	if len(unheld) != 0 {
		t.Errorf("floor.lock was not held at %q", unheld)
	}
}

func TestARefusedLeaseIsAnsweredByItsCause(t *testing.T) {
	for _, c := range []struct {
		name  string
		cause error
		want  error
	}{
		{"held", filesafe.ErrLeaseHeld, ErrWriterHeld},
		{"not_owned", filesafe.ErrNotOwned, ErrDirNotPrivate},
		{"other", filesafe.ErrSymlinkTarget, ErrStorageFailed},
	} {
		t.Run(c.name, func(t *testing.T) {
			if err := leaseRefused(fmt.Errorf("lease: %w", c.cause)); !errors.Is(err, c.want) || !errors.Is(err, c.cause) {
				t.Errorf("leaseRefused = %v, want %v carrying %v", err, c.want, c.cause)
			}
		})
	}
}

func copyFloor(t *testing.T, from, to string) {
	t.Helper()
	if err := os.Mkdir(to, 0o700); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(from, floorFileName))
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	if err := os.WriteFile(filepath.Join(to, floorFileName), data, 0o600); err != nil {
		t.Fatalf("Setup: %v", err)
	}
}

func TestAFloorRefusesADirectoryMovedAsideForACopy(t *testing.T) {
	step := Step{Over: overOf(&Generations{}), Store: counting(1), Reset: true, NextBinding: 1}
	dir := floorDir(t)
	f := openFloor(t, dir)
	aside := dir + ".old"
	if err := os.Rename(dir, aside); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	copyFloor(t, aside, dir)
	if _, err := f.Load(); !errors.Is(err, ErrFloorFailed) {
		t.Errorf("Load = %v, want ErrFloorFailed", err)
	}
	if err := f.Reserve(step); !errors.Is(err, ErrFloorFailed) {
		t.Errorf("Reserve = %v, want ErrFloorFailed", err)
	}
	if held, copied := floorBytes(t, aside), floorBytes(t, dir); held != floorEmpty || copied != floorEmpty {
		t.Errorf("a refused Reserve wrote: the held directory has %s, the copy %s", held, copied)
	}
	if err := os.RemoveAll(dir); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	if err := os.Rename(aside, dir); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	if err := f.Reserve(step); err != nil {
		t.Errorf("Reserve once the path names the held directory again = %v, want it reserved", err)
	}
}

func TestAStatTheWriterCannotMakeLatchesNothing(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "credentials")
	s := openStore(t, dir)
	mustCreate(t, s, "k", 0, storeRecord(t, "token"))
	if err := os.Chmod(parent, 0); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(parent, 0o700) })
	if _, err := os.Lstat(dir); err == nil {
		t.Skip("this user reads a directory its mode refuses (root): no stat of the path fails")
	}
	if _, err := s.Load("k"); !errors.Is(err, ErrStorageFailed) || errors.Is(err, ErrWriterLost) {
		t.Errorf("Load = %v, want ErrStorageFailed, not ErrWriterLost", err)
	}
	if err := os.Chmod(parent, 0o700); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	if e, err := s.Load("k"); err != nil || !e.Present {
		t.Errorf("Load once the stat works = %+v, %v, want the record", e, err)
	}
}
