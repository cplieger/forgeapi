package creds

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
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
		return func(d *credfile.Dir, name string, data []byte, maxBytes int64) (bool, error) {
			published++
			return real(d, name, data, maxBytes)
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

func TestAFloorOpenRefusesADirectoryMovedWhileItOpens(t *testing.T) {
	dir := floorDir(t)
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, floorFileName), []byte(floorEmpty), 0o600); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	aside := dir + ".old"
	// The open warns of the reach after its hold and before its rewrite.
	h := &records{then: func() {
		if err := os.Rename(dir, aside); err != nil {
			t.Errorf("Setup: %v", err)
		}
		copyFloor(t, aside, dir)
	}}
	var published int
	swapPublish(t, func(real publishFunc) publishFunc {
		return func(d *credfile.Dir, name string, data []byte, maxBytes int64) (bool, error) {
			published++
			return real(d, name, data, maxBytes)
		}
	})
	f, err := OpenFileFloor(dir, WithLogger(slog.New(h)))
	if !errors.Is(err, ErrStorageFailed) || !errors.Is(err, filesafe.ErrRaced) || f != nil {
		t.Errorf("OpenFileFloor = %v, %v, want ErrStorageFailed carrying filesafe.ErrRaced", f, err)
	}
	if published != 0 {
		t.Errorf("the refused open published %d times, want none", published)
	}
}

func TestEveryFloorPublicationHoldsTheLock(t *testing.T) {
	dir := floorDir(t)
	other := otherFloor(t, dir)
	var unheld []string
	probe := func(real publishFunc) publishFunc {
		return func(d *credfile.Dir, name string, data []byte, maxBytes int64) (bool, error) {
			if l, err := other.TakeLease(floorLockName); err == nil {
				_ = l.Close()
				unheld = append(unheld, name)
			}
			return real(d, name, data, maxBytes)
		}
	}
	swapPublish(t, probe)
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
		t.Errorf("publications of %q ran without floor.lock held", unheld)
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
