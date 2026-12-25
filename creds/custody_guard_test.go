package creds

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/cplieger/forgeapi/v3/internal/credfile"
	"github.com/cplieger/go/filesafe"
)

// loseCustody holds each way a custody is lost, for a directory holding the
// lock file lock: the directory moved aside for an empty one at its path, or
// the lock file replaced at its name. Each answers the directory the root
// still holds.
var loseCustody = map[string]func(t *testing.T, dir, lock string) string{
	"directory_moved": func(t *testing.T, dir, _ string) string {
		t.Helper()
		if err := os.Rename(dir, dir+".old"); err != nil {
			t.Fatalf("Setup: %v", err)
		}
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatalf("Setup: %v", err)
		}
		return dir + ".old"
	},
	"lock_file_replaced": func(t *testing.T, dir, lock string) string {
		t.Helper()
		path := filepath.Join(dir, lock)
		if err := os.Remove(path); err != nil {
			t.Fatalf("Setup: %v", err)
		}
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatalf("Setup: %v", err)
		}
		return dir
	},
}

// afterRead runs then once, right after the nth read of name under a lease
// returned from the real read.
func afterRead(t *testing.T, name string, nth int, then func()) {
	t.Helper()
	real, reads := readFile, 0
	readFile = func(ctx context.Context, lease *credfile.Lease, n string, maxBytes int64) ([]byte, bool, error) {
		data, found, err := real(ctx, lease, n, maxBytes)
		if n == name {
			if reads++; reads == nth {
				then()
			}
		}
		return data, found, err
	}
	t.Cleanup(func() { readFile = real })
}

// beforeRead runs then once, right before the nth read of name under a lease
// reaches the real read.
func beforeRead(t *testing.T, name string, nth int, then func()) {
	t.Helper()
	real, reads := readFile, 0
	readFile = func(ctx context.Context, lease *credfile.Lease, n string, maxBytes int64) ([]byte, bool, error) {
		if n == name {
			if reads++; reads == nth {
				then()
			}
		}
		return real(ctx, lease, n, maxBytes)
	}
	t.Cleanup(func() { readFile = real })
}

// afterPublish runs then once, right after the next publication of name
// returned from the real one.
func afterPublish(t *testing.T, name string, then func()) {
	t.Helper()
	swapPublish(t, func(real publishFunc) publishFunc {
		done := false
		return func(lease *credfile.Lease, n string, data []byte, maxBytes int64) (credfile.Outcome, error) {
			out, err := real(lease, n, data, maxBytes)
			if n == name && !done {
				done = true
				then()
			}
			return out, err
		}
	})
}

// onceFor applies swap to the next publication of name alone.
func onceFor(t *testing.T, name string, swap func(publishFunc) publishFunc) {
	t.Helper()
	swapPublish(t, func(real publishFunc) publishFunc {
		done := false
		return func(lease *credfile.Lease, n string, data []byte, maxBytes int64) (credfile.Outcome, error) {
			if n != name || done {
				return real(lease, n, data, maxBytes)
			}
			done = true
			return swap(real)(lease, n, data, maxBytes)
		}
	})
}

// assertSameFile fails unless name in dir is still the file before was
// statted from: a rewrite of identical bytes is another file.
func assertSameFile(t *testing.T, dir, name string, before os.FileInfo) {
	t.Helper()
	now, err := os.Stat(filepath.Join(dir, name))
	if err != nil || !os.SameFile(before, now) {
		t.Errorf("%s in %s was written again (%v), want it untouched", name, dir, err)
	}
}

func statOf(t *testing.T, dir, name string) os.FileInfo {
	t.Helper()
	info, err := os.Stat(filepath.Join(dir, name))
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	return info
}

func TestEachReadRefusesACustodyLostRightBeforeIt(t *testing.T) {
	step := Step{Over: overOf(&Generations{}), Store: counting(1), Reset: true, NextBinding: 1}
	for how, lose := range loseCustody {
		t.Run("the_stores_open_"+how, func(t *testing.T) {
			dir := storeDir(t)
			s := openStore(t, dir)
			mustCreate(t, s, "k", 0, storeRecord(t, "token"))
			closeStore(t, s)
			before := statOf(t, dir, fileName)
			var held string
			beforeRead(t, fileName, 1, func() { held = lose(t, dir, lockName) })
			if again, err := OpenFileStore(dir, WithSealer(codecSealer())); !errors.Is(err, ErrStorageFailed) || !errors.Is(err, filesafe.ErrRaced) || again != nil {
				t.Errorf("OpenFileStore = %v, want ErrStorageFailed carrying filesafe.ErrRaced and no store", err)
			}
			assertSameFile(t, held, fileName, before)
			assertEntries(t, held, fileName, lockName)
		})
		t.Run("a_load_"+how, func(t *testing.T) {
			dir := storeDir(t)
			s := openStore(t, dir)
			mustCreate(t, s, "k", 0, storeRecord(t, "token"))
			beforeRead(t, fileName, 1, func() { lose(t, dir, lockName) })
			assertLost(t, s)
		})
		// An invalid floor tells the read's own check from a later one: read
		// unchecked, it would be decoded and refused without the race.
		t.Run("the_floors_open_"+how, func(t *testing.T) {
			dir := floorDir(t)
			putFloor(t, dir, "not a floor")
			beforeRead(t, floorFileName, 1, func() { lose(t, dir, floorLockName) })
			if f, err := OpenFileFloor(dir); !errors.Is(err, ErrStorageFailed) || !errors.Is(err, filesafe.ErrRaced) || f != nil {
				t.Errorf("OpenFileFloor = %v, %v, want ErrStorageFailed carrying filesafe.ErrRaced", f, err)
			}
		})
		t.Run("a_floor_move_"+how, func(t *testing.T) {
			dir := floorDir(t)
			f := openFloor(t, dir)
			putFloor(t, dir, "not a floor")
			beforeRead(t, floorFileName, 1, func() { lose(t, dir, floorLockName) })
			if err := f.Reserve(step); !errors.Is(err, ErrFloorFailed) || !errors.Is(err, filesafe.ErrRaced) {
				t.Errorf("Reserve = %v, want ErrFloorFailed carrying filesafe.ErrRaced", err)
			}
		})
	}
}

func TestAWriteRefusesACustodyLostRightAfterItsRead(t *testing.T) {
	for _, floored := range []bool{false, true} {
		for how, lose := range loseCustody {
			t.Run(map[bool]string{false: "unfloored_", true: "floored_"}[floored]+how, func(t *testing.T) {
				dir, fdir := storeDir(t), floorDir(t)
				var s *FileStore
				if floored {
					s = openFloored(t, dir, openFloor(t, fdir))
				} else {
					s = openStore(t, dir)
				}
				made := mustCreate(t, s, "k", 0, storeRecord(t, "token"))
				before := statOf(t, dir, fileName)
				var floorBefore string
				if floored {
					floorBefore = floorBytes(t, fdir)
				}
				var held string
				afterRead(t, fileName, 1, func() { held = lose(t, dir, lockName) })
				if _, ok, err := s.Replace("k", made, withSettings(t, made, `{"slot":2}`)); !errors.Is(err, ErrWriterLost) || ok {
					t.Errorf("Replace = %v, %v, want ErrWriterLost", ok, err)
				}
				assertSameFile(t, held, fileName, before)
				assertEntries(t, held, fileName, lockName)
				if held != dir {
					assertEntries(t, dir)
				}
				if floored && floorBytes(t, fdir) != floorBefore {
					t.Error("the floor moved for a write refused before its reserve")
				}
				assertLost(t, s)
			})
		}
	}
}

func TestAFlooredOpenRefusesACustodyLostBeforeItMovesTheFloor(t *testing.T) {
	for how, lose := range loseCustody {
		t.Run("over_a_pending_step_that_landed_"+how, func(t *testing.T) {
			dir, f := storeDir(t), newFaultFloor(t, floorDir(t))
			s := openFloored(t, dir, f)
			made := mustCreate(t, s, "k", 0, storeRecord(t, "token"))
			f.settle = errors.New("floor unreachable")
			if _, _, err := s.Replace("k", made, withSettings(t, made, `{"slot":2}`)); !errors.Is(err, ErrNotAcknowledged) {
				t.Fatalf("Setup: Replace = %v, want ErrNotAcknowledged", err)
			}
			closeStore(t, s)
			pending := settledOf(t, f).Pending
			afterPublish(t, fileName, func() { lose(t, dir, lockName) })
			if err := tryFloored(dir, f); !errors.Is(err, ErrStorageFailed) || !errors.Is(err, filesafe.ErrRaced) {
				t.Errorf("the open = %v, want ErrStorageFailed carrying filesafe.ErrRaced", err)
			}
			if got := settledOf(t, f).Pending; pending == nil || got == nil || *got != *pending {
				t.Errorf("the floor's pending step = %+v, want %+v still pending", got, pending)
			}
		})
		t.Run("over_a_pending_step_that_never_landed_"+how, func(t *testing.T) {
			dir, f := storeDir(t), newFaultFloor(t, floorDir(t))
			s := openFloored(t, dir, f)
			made := mustCreate(t, s, "k", 0, storeRecord(t, "token"))
			failStaging(t)
			if _, _, err := s.Replace("k", made, withSettings(t, made, `{"slot":2}`)); !errors.Is(err, ErrStorageFailed) {
				t.Fatalf("Setup: Replace = %v, want ErrStorageFailed", err)
			}
			closeStore(t, s)
			pending := settledOf(t, f).Pending
			afterRead(t, fileName, 1, func() { lose(t, dir, lockName) })
			if err := tryFloored(dir, f); !errors.Is(err, ErrStorageFailed) || !errors.Is(err, filesafe.ErrRaced) {
				t.Errorf("the open = %v, want ErrStorageFailed carrying filesafe.ErrRaced", err)
			}
			if got := settledOf(t, f).Pending; pending == nil || got == nil || *got != *pending {
				t.Errorf("the floor's pending step = %+v, want %+v still pending", got, pending)
			}
		})
	}
}

func TestAResetRefusesACustodyLostBeforeItMovesTheFloor(t *testing.T) {
	for how, lose := range loseCustody {
		t.Run("before_its_reserve_"+how, func(t *testing.T) {
			dir, fdir := storeDir(t), floorDir(t)
			f := newFaultFloor(t, fdir)
			s := openFloored(t, dir, f)
			mustCreate(t, s, "k", 0, storeRecord(t, "token"))
			closeStore(t, s)
			before, floorBefore := statOf(t, dir, fileName), floorBytes(t, fdir)
			var held string
			f.beforeLoad = func() { held = lose(t, dir, lockName) }
			if err := ResetFileStore(dir, f); !errors.Is(err, ErrStorageFailed) || !errors.Is(err, filesafe.ErrRaced) {
				t.Errorf("ResetFileStore = %v, want ErrStorageFailed carrying filesafe.ErrRaced", err)
			}
			assertSameFile(t, held, fileName, before)
			if floorBytes(t, fdir) != floorBefore {
				t.Error("the floor moved for a reset refused before its reserve")
			}
		})
		t.Run("after_its_publication_"+how, func(t *testing.T) {
			dir, f := storeDir(t), newFaultFloor(t, floorDir(t))
			s := openFloored(t, dir, f)
			mustCreate(t, s, "k", 0, storeRecord(t, "token"))
			closeStore(t, s)
			afterPublish(t, fileName, func() { lose(t, dir, lockName) })
			err := ResetFileStore(dir, f)
			if !errors.Is(err, ErrNotAcknowledged) || !errors.Is(err, ErrStorageFailed) || !errors.Is(err, filesafe.ErrRaced) {
				t.Errorf("ResetFileStore = %v, want ErrNotAcknowledged carrying ErrStorageFailed and filesafe.ErrRaced", err)
			}
			if got := settledOf(t, f).Pending; got == nil || !got.Reset {
				t.Errorf("the floor's pending step = %+v, want the reset's step still pending", got)
			}
		})
	}
}

func TestASettleRefusesACustodyLostBeforeItMovesTheFloor(t *testing.T) {
	for how, lose := range loseCustody {
		t.Run("of_a_durable_write_"+how, func(t *testing.T) {
			dir, f := storeDir(t), newFaultFloor(t, floorDir(t))
			s := openFloored(t, dir, f)
			made := mustCreate(t, s, "k", 0, storeRecord(t, "token"))
			f.settle = errors.New("floor unreachable")
			if _, _, err := s.Replace("k", made, withSettings(t, made, `{"slot":2}`)); !errors.Is(err, ErrNotAcknowledged) {
				t.Fatalf("Setup: Replace = %v, want ErrNotAcknowledged", err)
			}
			before := statOf(t, dir, fileName)
			settled := false
			f.beforeSettle = func() { settled = true }
			var held string
			afterRead(t, fileName, 1, func() { held = lose(t, dir, lockName) })
			if _, err := s.Load("k"); !errors.Is(err, ErrWriterLost) {
				t.Errorf("Load = %v, want ErrWriterLost", err)
			}
			if settled {
				t.Error("the floor was settled after the custody was lost")
			}
			assertSameFile(t, held, fileName, before)
		})
		t.Run("after_its_rewrite_"+how, func(t *testing.T) {
			dir, f := storeDir(t), newFaultFloor(t, floorDir(t))
			s := openFloored(t, dir, f)
			made := mustCreate(t, s, "k", 0, storeRecord(t, "token"))
			onceFor(t, fileName, notDurable)
			if _, _, err := s.Replace("k", made, withSettings(t, made, `{"slot":2}`)); !errors.Is(err, ErrNotAcknowledged) {
				t.Fatalf("Setup: Replace = %v, want ErrNotAcknowledged", err)
			}
			pending := settledOf(t, f).Pending
			afterPublish(t, fileName, func() { lose(t, dir, lockName) })
			if _, err := s.Load("k"); !errors.Is(err, ErrWriterLost) {
				t.Errorf("Load = %v, want ErrWriterLost", err)
			}
			if got := settledOf(t, f).Pending; pending == nil || got == nil || *got != *pending {
				t.Errorf("the floor's pending step = %+v, want %+v still pending", got, pending)
			}
			assertLost(t, s)
		})
		t.Run("of_a_write_not_durable_"+how, func(t *testing.T) {
			dir, f := storeDir(t), newFaultFloor(t, floorDir(t))
			s := openFloored(t, dir, f)
			made := mustCreate(t, s, "k", 0, storeRecord(t, "token"))
			onceFor(t, fileName, notDurable)
			if _, _, err := s.Replace("k", made, withSettings(t, made, `{"slot":2}`)); !errors.Is(err, ErrNotAcknowledged) {
				t.Fatalf("Setup: Replace = %v, want ErrNotAcknowledged", err)
			}
			before := statOf(t, dir, fileName)
			pending := settledOf(t, f).Pending
			var held string
			afterRead(t, fileName, 1, func() { held = lose(t, dir, lockName) })
			if _, err := s.Load("k"); !errors.Is(err, ErrWriterLost) {
				t.Errorf("Load = %v, want ErrWriterLost", err)
			}
			assertSameFile(t, held, fileName, before)
			assertEntries(t, held, fileName, lockName)
			if got := settledOf(t, f).Pending; pending == nil || got == nil || *got != *pending {
				t.Errorf("the floor's pending step = %+v, want %+v still pending", got, pending)
			}
		})
	}
}

func TestAFloorMoveRefusesACustodyLostBeforeItPublishes(t *testing.T) {
	step := Step{Over: overOf(&Generations{}), Store: counting(1), Reset: true, NextBinding: 1}
	moves := []struct {
		name  string
		setup func(f *FileFloor) error
		move  func(f *FileFloor) error
	}{
		{"reserve", func(*FileFloor) error { return nil }, func(f *FileFloor) error { return f.Reserve(step) }},
		{"settle", func(f *FileFloor) error { return f.Reserve(step) }, func(f *FileFloor) error { return f.Settle(step) }},
		{"settle_again", func(f *FileFloor) error { return errors.Join(f.Reserve(step), f.Settle(step)) }, func(f *FileFloor) error { return f.Settle(step) }},
		{"abandon", func(f *FileFloor) error { return f.Reserve(step) }, func(f *FileFloor) error { return f.Abandon(step) }},
		{"abandon_again", func(*FileFloor) error { return nil }, func(f *FileFloor) error { return f.Abandon(step) }},
	}
	for _, m := range moves {
		for how, lose := range loseCustody {
			t.Run(m.name+"_"+how, func(t *testing.T) {
				dir := floorDir(t)
				f := openFloor(t, dir)
				if err := m.setup(f); err != nil {
					t.Fatalf("Setup: %v", err)
				}
				before := statOf(t, dir, floorFileName)
				var held string
				afterRead(t, floorFileName, 1, func() { held = lose(t, dir, floorLockName) })
				if err := m.move(f); !errors.Is(err, ErrFloorFailed) || !errors.Is(err, filesafe.ErrRaced) {
					t.Errorf("the move = %v, want ErrFloorFailed carrying filesafe.ErrRaced", err)
				}
				assertSameFile(t, held, floorFileName, before)
				assertEntries(t, held, floorFileName, floorLockName)
			})
		}
	}
	for how, lose := range loseCustody {
		// The rename did not land, so the floor's old bytes differ from the
		// new: read unchecked, they would be refused without the race.
		t.Run("the_read_back_"+how, func(t *testing.T) {
			dir := floorDir(t)
			f := openFloor(t, dir)
			once(t, func(real publishFunc) publishFunc {
				return func(lease *credfile.Lease, name string, data []byte, maxBytes int64) (credfile.Outcome, error) {
					out, err := renameUnknown(false)(real)(lease, name, data, maxBytes)
					lose(t, dir, floorLockName)
					return out, err
				}
			})
			if err := f.Reserve(step); !errors.Is(err, ErrFloorFailed) || !errors.Is(err, filesafe.ErrRaced) {
				t.Errorf("Reserve = %v, want ErrFloorFailed carrying filesafe.ErrRaced", err)
			}
		})
		t.Run("the_second_publication_"+how, func(t *testing.T) {
			dir := floorDir(t)
			f := openFloor(t, dir)
			published := 0
			swapPublish(t, func(real publishFunc) publishFunc {
				return func(lease *credfile.Lease, name string, data []byte, maxBytes int64) (credfile.Outcome, error) {
					out, err := real(lease, name, data, maxBytes)
					if out != credfile.Unpublished {
						published++
					}
					return out, err
				}
			})
			once(t, renameUnknown(true))
			var held string
			afterRead(t, floorFileName, 2, func() { held = lose(t, dir, floorLockName) })
			if err := f.Reserve(step); !errors.Is(err, ErrFloorFailed) || !errors.Is(err, filesafe.ErrRaced) {
				t.Errorf("Reserve = %v, want ErrFloorFailed carrying filesafe.ErrRaced", err)
			}
			if published != 1 {
				t.Errorf("Reserve published %d times, want only the write the read-back proved", published)
			}
			assertEntries(t, held, floorFileName, floorLockName)
		})
	}
}

func TestAFloorsLoadRefusesADirectoryMovedAside(t *testing.T) {
	dir := floorDir(t)
	f := openFloor(t, dir)
	loseCustody["directory_moved"](t, dir, floorLockName)
	if _, err := f.Load(); !errors.Is(err, ErrFloorFailed) || !errors.Is(err, filesafe.ErrRaced) {
		t.Errorf("Load = %v, want ErrFloorFailed carrying filesafe.ErrRaced", err)
	}
}

func TestAFirstFloorOfUnknownOutcomeIsFinishedByTheNextOpen(t *testing.T) {
	for _, lands := range []bool{true, false} {
		t.Run(map[bool]string{true: "landed", false: "not_landed"}[lands], func(t *testing.T) {
			dir := floorDir(t)
			once(t, renameUnknown(lands))
			if f, err := OpenFileFloor(dir); !errors.Is(err, ErrNotAcknowledged) || f != nil {
				t.Fatalf("OpenFileFloor = %v, %v, want ErrNotAcknowledged and no floor", f, err)
			}
			if lands {
				if got := floorBytes(t, dir); got != floorEmpty {
					t.Errorf("the floor holds %s, want the empty floor", got)
				}
			}
			if got := settledOf(t, openFloor(t, dir)); !got.Settled.empty() || got.Pending != nil {
				t.Errorf("the next open's floor = %+v, want it empty", got)
			}
		})
	}
	t.Run("an_existing_floor", func(t *testing.T) {
		dir := floorDir(t)
		putFloor(t, dir, floorEmpty)
		once(t, renameUnknown(true))
		if f, err := OpenFileFloor(dir); !errors.Is(err, ErrNotDurable) || f != nil {
			t.Errorf("OpenFileFloor = %v, %v, want ErrNotDurable: the bytes were its own", f, err)
		}
	})
}

func TestAnAbandonRetryProvesTheClearedFloorDurable(t *testing.T) {
	step := Step{Over: overOf(&Generations{}), Store: counting(1), Reset: true, NextBinding: 1}
	dir := floorDir(t)
	f := openFloor(t, dir)
	if err := f.Reserve(step); err != nil {
		t.Fatalf("Setup: Reserve = %v", err)
	}
	once(t, notDurable)
	if err := f.Abandon(step); !errors.Is(err, ErrFloorFailed) || !errors.Is(err, ErrNotDurable) {
		t.Fatalf("Abandon with the directory's sync failing = %v, want ErrFloorFailed carrying ErrNotDurable", err)
	}
	if got := settledOf(t, f); got.Pending != nil {
		t.Fatalf("Setup: the floor = %+v, want the step cleared", got)
	}
	once(t, notDurable)
	if err := f.Abandon(step); !errors.Is(err, ErrFloorFailed) || !errors.Is(err, ErrNotDurable) {
		t.Errorf("the retry on a medium that proves nothing = %v, want ErrFloorFailed carrying ErrNotDurable", err)
	}
	before := statOf(t, dir, floorFileName)
	if err := f.Abandon(step); err != nil {
		t.Errorf("the retry = %v, want nil", err)
	}
	if now := statOf(t, dir, floorFileName); os.SameFile(before, now) {
		t.Error("the retry did not write the cleared floor again")
	}
}

func TestAFlooredOpenWhoseProofMayNotHaveLandedIsNotDurable(t *testing.T) {
	dir, f := storeDir(t), openFloor(t, floorDir(t))
	s := openFloored(t, dir, f)
	mustCreate(t, s, "k", 0, storeRecord(t, "token"))
	closeStore(t, s)
	once(t, renameUnknown(true))
	if err := tryFloored(dir, f); !errors.Is(err, ErrNotDurable) || errors.Is(err, ErrStorageFailed) {
		t.Errorf("the open = %v, want ErrNotDurable: the bytes were the file's own", err)
	}
}
