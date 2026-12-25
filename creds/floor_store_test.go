package creds

import (
	"bytes"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/cplieger/forgeapi/v3/internal/credfile"
	"github.com/cplieger/go/filesafe"
	"github.com/cplieger/go/filesafe/filesafetest"
)

// failStaging makes the store file's next publication fail before its
// rename, publishing nothing; the floor's go through.
func failStaging(t *testing.T) {
	t.Helper()
	failed := false
	swapPublish(t, func(real publishFunc) publishFunc {
		return func(lease *credfile.Lease, name string, data []byte, maxBytes int64) (credfile.Outcome, error) {
			if name != fileName || failed {
				return real(lease, name, data, maxBytes)
			}
			failed = true
			return credfile.Unpublished, filesafetest.WriteError(filesafe.PhaseTempWrite, syscall.ENOSPC)
		}
	})
}

func removeFile(t *testing.T, dir string) {
	t.Helper()
	if err := os.Remove(filepath.Join(dir, fileName)); err != nil {
		t.Fatalf("Setup: %v", err)
	}
}

// faultFloor is a FileFloor whose next call of a method fails with the error
// a test sets, or runs a hook first.
type faultFloor struct {
	*FileFloor
	reserve, settle, abandon                error
	beforeLoad, beforeReserve, beforeSettle func()
}

var _ Floor = (*faultFloor)(nil)

func takeErr(err *error) error {
	e := *err
	*err = nil
	return e
}

func takeHook(h *func()) {
	if f := *h; f != nil {
		*h = nil
		f()
	}
}

func (f *faultFloor) Load() (FloorState, error) {
	takeHook(&f.beforeLoad)
	return f.FileFloor.Load()
}

func (f *faultFloor) Reserve(step Step) error {
	takeHook(&f.beforeReserve)
	if err := takeErr(&f.reserve); err != nil {
		return err
	}
	return f.FileFloor.Reserve(step)
}

func (f *faultFloor) Settle(step Step) error {
	takeHook(&f.beforeSettle)
	if err := takeErr(&f.settle); err != nil {
		return err
	}
	return f.FileFloor.Settle(step)
}

func (f *faultFloor) Abandon(step Step) error {
	if err := takeErr(&f.abandon); err != nil {
		return err
	}
	return f.FileFloor.Abandon(step)
}

func newFaultFloor(t *testing.T, dir string) *faultFloor {
	t.Helper()
	return &faultFloor{FileFloor: openFloor(t, dir)}
}

func openFloored(t *testing.T, dir string, f Floor) *FileStore {
	t.Helper()
	s, err := OpenFileStore(dir, WithSealer(codecSealer()), WithFloor(f))
	if err != nil {
		t.Fatalf("Setup: OpenFileStore with a floor = %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func tryFloored(dir string, f Floor) error {
	s, err := OpenFileStore(dir, WithSealer(codecSealer()), WithFloor(f))
	if err == nil {
		_ = s.Close()
	}
	return err
}

func closeStore(t *testing.T, s *FileStore) {
	t.Helper()
	if err := s.Close(); err != nil {
		t.Fatalf("Setup: Close = %v", err)
	}
}

func settledOf(t *testing.T, f Floor) FloorState {
	t.Helper()
	fs, err := f.Load()
	if err != nil {
		t.Fatalf("Setup: floor Load = %v", err)
	}
	return fs
}

func withSettings(t *testing.T, rec Record, settings string) Record {
	t.Helper()
	rec.Settings = codecSettings(t, settings)
	return rec
}

// medium models the store file's volume: a publication is held volatile
// until one is flushed, and a power loss puts back the last flushed bytes.
type medium struct {
	flushed []byte
	flushes bool
}

func (m *medium) install(t *testing.T) {
	t.Helper()
	swapPublish(t, func(real publishFunc) publishFunc {
		return func(lease *credfile.Lease, name string, data []byte, maxBytes int64) (credfile.Outcome, error) {
			if out, err := real(lease, name, data, maxBytes); err != nil || name != fileName {
				return out, err
			}
			if !m.flushes {
				return credfile.Published, nil
			}
			m.flushed = bytes.Clone(data)
			return credfile.Durable, nil
		}
	})
}

func (m *medium) powerLoss(t *testing.T, dir string) {
	t.Helper()
	putFile(t, dir, m.flushed)
}

func TestAFlooredStoreSettlesEveryCommit(t *testing.T) {
	dir, fdir := storeDir(t), floorDir(t)
	f := openFloor(t, fdir)
	s := openFloored(t, dir, f)
	if fs := settledOf(t, f); fs.Pending != nil || fs.Settled.Store != s.ID() || fs.Settled.NextBinding != 1 || len(fs.Settled.Keys) != 0 {
		t.Fatalf("after the first open, floor = %+v, want the empty state of the store's identity", fs)
	}
	if s.Scope() != s.ID() {
		t.Errorf("Scope = %x, want the store's ID with a floor", s.Scope())
	}
	if m := s.Mark(); m.Seq != 1 {
		t.Errorf("the first open committed seq %d, want 1", m.Seq)
	}

	made := mustCreate(t, s, "k", 0, storeRecord(t, "token"))
	fs := settledOf(t, f)
	if gen := fs.Settled.Keys["k"]; fs.Pending != nil || gen.Binding != 1 || gen.Revision != 1 || gen.Absent || fs.Settled.NextBinding != 2 {
		t.Errorf("after Create, floor = %+v", fs)
	}
	next, ok, err := s.Replace("k", made, withSettings(t, made, `{"slot":2}`))
	if err != nil || !ok {
		t.Fatalf("Replace = %v, %v", ok, err)
	}
	fs = settledOf(t, f)
	created := fs.Settled.Keys["k"]
	if fs.Pending != nil || created.Binding != 1 || created.Revision != 2 {
		t.Errorf("after Replace, floor = %+v", fs)
	}
	if ok, err := s.Remove("k", next); err != nil || !ok {
		t.Fatalf("Remove = %v, %v", ok, err)
	}
	fs = settledOf(t, f)
	if gen := fs.Settled.Keys["k"]; fs.Pending != nil || gen.Binding != 1 || gen.Revision != 0 || !gen.Absent || gen.Digest == created.Digest {
		t.Errorf("after Remove, floor = %+v", fs)
	}
	closeStore(t, s)
	again := openFloored(t, dir, f)
	if e := mustLoad(t, again, "k"); e.Present || e.AbsentAt != 1 {
		t.Errorf("reopened Load = %+v, want the absence at binding 1", e)
	}
}

func TestARestoredBackupIsRolledBack(t *testing.T) {
	dir, fdir := storeDir(t), floorDir(t)
	f := newFaultFloor(t, fdir)
	s := openFloored(t, dir, f)
	e := mustCreate(t, s, "k", 0, storeRecord(t, "token"))
	atE := fileOf(t, dir)

	f.settle = errors.New("floor unreachable")
	if _, ok, err := s.Replace("k", e, withSettings(t, e, `{"slot":2}`)); !errors.Is(err, ErrNotAcknowledged) || !ok {
		t.Fatalf("Replace with Settle failing = %v, %v, want true and ErrNotAcknowledged", ok, err)
	}
	backup := fileOf(t, dir)
	closeStore(t, s)
	putFile(t, dir, atE)

	s = openFloored(t, dir, f)
	if fs := settledOf(t, f); fs.Pending != nil {
		t.Fatalf("the reopen over E left %+v pending, want it abandoned", fs.Pending)
	}
	if _, ok, err := s.Replace("k", e, withSettings(t, e, `{"slot":3}`)); err != nil || !ok {
		t.Fatalf("a different Replace = %v, %v", ok, err)
	}
	afterIt := fileOf(t, dir)
	closeStore(t, s)

	for _, c := range []struct {
		name string
		file []byte
	}{{"the_backup_of_the_first_successor", backup}, {"a_file_below_the_settled_state", atE}} {
		t.Run(c.name, func(t *testing.T) {
			putFile(t, dir, c.file)
			if err := tryFloored(dir, f); !errors.Is(err, ErrRolledBack) {
				t.Errorf("OpenFileStore = %v, want ErrRolledBack", err)
			}
			assertUnchanged(t, dir, c.file)
		})
	}
	t.Run("the_file_removed", func(t *testing.T) {
		removeFile(t, dir)
		if err := tryFloored(dir, f); !errors.Is(err, ErrRolledBack) {
			t.Errorf("OpenFileStore = %v, want ErrRolledBack", err)
		}
	})
	t.Run("the_present_opens", func(t *testing.T) {
		putFile(t, dir, afterIt)
		if err := tryFloored(dir, f); err != nil {
			t.Errorf("OpenFileStore over the settled file = %v", err)
		}
	})
}

func TestACrashBetweenEachStepReopens(t *testing.T) {
	setup := func(t *testing.T) (dir string, f *faultFloor, s *FileStore, made Record) {
		dir = storeDir(t)
		f = newFaultFloor(t, floorDir(t))
		s = openFloored(t, dir, f)
		return dir, f, s, mustCreate(t, s, "k", 0, storeRecord(t, "token"))
	}
	t.Run("a_reserve_that_fails", func(t *testing.T) {
		dir, f, s, made := setup(t)
		before, mark := fileOf(t, dir), s.Mark()
		f.reserve = errors.New("floor unreachable")
		if _, ok, err := s.Replace("k", made, withSettings(t, made, `{"slot":2}`)); !errors.Is(err, ErrFloorFailed) || ok {
			t.Errorf("Replace = %v, %v, want ErrFloorFailed", ok, err)
		}
		assertUnchanged(t, dir, before)
		if s.Mark() != mark || settledOf(t, f).Pending != nil {
			t.Errorf("a refused Reserve moved the store or the floor")
		}
		if _, ok, err := s.Replace("k", made, withSettings(t, made, `{"slot":2}`)); err != nil || !ok {
			t.Errorf("the next Replace = %v, %v", ok, err)
		}
	})
	t.Run("a_floor_full_before_publishing", func(t *testing.T) {
		dir, f, s, _ := setup(t)
		before := fileOf(t, dir)
		f.reserve = ErrStoreFull
		if _, ok, err := s.Create("j", 0, storeRecord(t, "token")); !errors.Is(err, ErrStoreFull) || ok {
			t.Errorf("Create = %v, %v, want ErrStoreFull", ok, err)
		}
		assertUnchanged(t, dir, before)
	})
	t.Run("a_publication_that_fails", func(t *testing.T) {
		dir, f, s, made := setup(t)
		before := fileOf(t, dir)
		failStaging(t)
		if _, ok, err := s.Replace("k", made, withSettings(t, made, `{"slot":2}`)); !errors.Is(err, ErrStorageFailed) || ok {
			t.Errorf("Replace = %v, %v, want ErrStorageFailed", ok, err)
		}
		if settledOf(t, f).Pending == nil {
			t.Fatalf("Setup: no step pending after the failed publication")
		}
		closeStore(t, s)
		s = openFloored(t, dir, f)
		if fs := settledOf(t, f); fs.Pending != nil {
			t.Errorf("the reopen left %+v pending, want it abandoned", fs.Pending)
		}
		assertUnchanged(t, dir, before)
		if e := mustLoad(t, s, "k"); !e.Record.Equal(&made) {
			t.Errorf("Load = %+v, want the record before the failed Replace", e.Record)
		}
	})
	t.Run("a_settle_that_fails", func(t *testing.T) {
		dir, f, s, made := setup(t)
		f.settle = errors.New("floor unreachable")
		next, ok, err := s.Replace("k", made, withSettings(t, made, `{"slot":2}`))
		if !errors.Is(err, ErrNotAcknowledged) || !errors.Is(err, ErrFloorFailed) || !ok {
			t.Fatalf("Replace = %v, %v, want true and ErrNotAcknowledged carrying ErrFloorFailed", ok, err)
		}
		closeStore(t, s)
		s = openFloored(t, dir, f)
		if fs := settledOf(t, f); fs.Pending != nil || fs.Settled.Keys["k"].Revision != 2 {
			t.Errorf("the reopen left the floor at %+v, want the Replace settled", fs)
		}
		if e := mustLoad(t, s, "k"); !e.Record.Equal(&next) {
			t.Errorf("Load = %+v, want the Replace's record", e.Record)
		}
	})
	t.Run("an_abandon_that_fails_at_open", func(t *testing.T) {
		dir, f, s, made := setup(t)
		failStaging(t)
		_, _, _ = s.Replace("k", made, withSettings(t, made, `{"slot":2}`))
		closeStore(t, s)
		f.abandon = errors.New("floor unreachable")
		if err := tryFloored(dir, f); !errors.Is(err, ErrFloorFailed) {
			t.Errorf("OpenFileStore = %v, want ErrFloorFailed", err)
		}
		f.abandon = ErrFloorSuperseded
		if err := tryFloored(dir, f); !errors.Is(err, ErrWriterHeld) || !errors.Is(err, ErrFloorSuperseded) {
			t.Errorf("OpenFileStore = %v, want ErrWriterHeld carrying ErrFloorSuperseded", err)
		}
		if err := tryFloored(dir, f); err != nil {
			t.Errorf("OpenFileStore once the floor answers = %v", err)
		}
	})
}

func TestAPowerLossAfterTheReopenKeepsTheSettledState(t *testing.T) {
	dir, fdir := storeDir(t), floorDir(t)
	f := openFloor(t, fdir)
	m := &medium{flushes: true}
	m.install(t)
	s := openFloored(t, dir, f)
	made := mustCreate(t, s, "k", 0, storeRecord(t, "token"))

	m.flushes = false
	next, ok, err := s.Replace("k", made, withSettings(t, made, `{"slot":2}`))
	if !errors.Is(err, ErrNotAcknowledged) || !errors.Is(err, ErrNotDurable) || !ok {
		t.Fatalf("Replace on a medium that holds it volatile = %v, %v, want true and ErrNotAcknowledged carrying ErrNotDurable", ok, err)
	}
	closeStore(t, s)
	pending := settledOf(t, f)

	if err := tryFloored(dir, f); !errors.Is(err, ErrNotDurable) {
		t.Errorf("a reopen on a medium that still does not flush = %v, want ErrNotDurable", err)
	}
	if fs := settledOf(t, f); fs.Pending == nil || *fs.Pending != *pending.Pending || !fs.Settled.equal(&pending.Settled) {
		t.Errorf("the refused reopen moved the floor to %+v", fs)
	}

	m.flushes = true
	s = openFloored(t, dir, f)
	if fs := settledOf(t, f); fs.Pending != nil || fs.Settled.Keys["k"].Revision != 2 {
		t.Errorf("the reopen on a flushing medium left the floor at %+v, want the Replace settled", fs)
	}
	closeStore(t, s)
	m.powerLoss(t, dir)
	s = openFloored(t, dir, f)
	if e := mustLoad(t, s, "k"); !e.Record.Equal(&next) {
		t.Errorf("after the power loss, Load = %+v, want the settled Replace", e.Record)
	}
}

func TestAMediumThatNeverFlushesIsRefusedAtOpen(t *testing.T) {
	t.Run("a_floored_store_with_commits", func(t *testing.T) {
		dir := storeDir(t)
		f := openFloor(t, floorDir(t))
		s := openFloored(t, dir, f)
		mustCreate(t, s, "k", 0, storeRecord(t, "token"))
		closeStore(t, s)
		before := settledOf(t, f)
		(&medium{}).install(t)
		if err := tryFloored(dir, f); !errors.Is(err, ErrNotDurable) {
			t.Errorf("OpenFileStore = %v, want ErrNotDurable", err)
		}
		if fs := settledOf(t, f); fs.Pending != nil || !fs.Settled.equal(&before.Settled) {
			t.Errorf("the floor moved to %+v", fs)
		}
	})
	t.Run("a_floored_store_with_no_file", func(t *testing.T) {
		dir := storeDir(t)
		f := openFloor(t, floorDir(t))
		(&medium{}).install(t)
		if err := tryFloored(dir, f); !errors.Is(err, ErrNotDurable) || !errors.Is(err, ErrNotAcknowledged) {
			t.Errorf("OpenFileStore = %v, want ErrNotDurable inside ErrNotAcknowledged: its empty file was written", err)
		}
		if fs := settledOf(t, f); !fs.Settled.empty() {
			t.Errorf("the floor settled %+v, want it empty", fs.Settled)
		}
	})
	t.Run("a_floor", func(t *testing.T) {
		swapPublish(t, notDurable)
		if f, err := OpenFileFloor(floorDir(t)); !errors.Is(err, ErrNotDurable) || f != nil {
			t.Errorf("OpenFileFloor = %v, %v, want ErrNotDurable", f, err)
		}
	})
	t.Run("a_reset", func(t *testing.T) {
		dir := storeDir(t)
		f := openFloor(t, floorDir(t))
		s := openFloored(t, dir, f)
		mustCreate(t, s, "k", 0, storeRecord(t, "token"))
		closeStore(t, s)
		(&medium{}).install(t)
		if err := ResetFileStore(dir, f); !errors.Is(err, ErrNotDurable) || !errors.Is(err, ErrNotAcknowledged) {
			t.Errorf("ResetFileStore = %v, want ErrNotDurable inside ErrNotAcknowledged", err)
		}
		if fs := settledOf(t, f); fs.Pending == nil || !fs.Pending.Reset {
			t.Errorf("the floor holds %+v, want the reset pending", fs.Pending)
		}
	})
	t.Run("a_store_with_no_floor", func(t *testing.T) {
		swapPublish(t, notDurable)
		s := openStore(t, storeDir(t), WithLogger(slog.New(slog.DiscardHandler)))
		if _, ok, err := s.Create("k", 0, storeRecord(t, "token")); err != nil || !ok {
			t.Errorf("Create = %v, %v, want it acknowledged", ok, err)
		}
	})
}

func TestAFailedSettleRefusesTheNextWrite(t *testing.T) {
	dir := storeDir(t)
	f := newFaultFloor(t, floorDir(t))
	s := openFloored(t, dir, f)
	j := mustCreate(t, s, "j", 0, storeRecord(t, "token-j"))
	k := mustCreate(t, s, "k", 0, storeRecord(t, "token-k"))

	f.settle = errors.New("floor unreachable")
	if ok, err := s.Remove("k", k); !errors.Is(err, ErrNotAcknowledged) || !errors.Is(err, ErrFloorFailed) || !ok {
		t.Fatalf("Remove = %v, %v, want true and ErrNotAcknowledged carrying ErrFloorFailed", ok, err)
	}
	intermediate, mark := fileOf(t, dir), s.Mark()

	f.settle = errors.New("floor unreachable")
	if _, ok, err := s.Create("other", 0, storeRecord(t, "token")); !errors.Is(err, ErrFloorFailed) || ok {
		t.Errorf("a second write = %v, %v, want false and ErrFloorFailed", ok, err)
	}
	assertUnchanged(t, dir, intermediate)
	if s.Mark() != mark {
		t.Errorf("the refused write moved the mark to %+v", s.Mark())
	}
	for _, read := range []struct {
		load func(string) (Entry, error)
		name string
	}{{s.Load, "Load"}, {s.LoadSettled, "LoadSettled"}} {
		f.settle = errors.New("floor unreachable")
		if e, err := read.load("k"); !errors.Is(err, ErrNotAcknowledged) || !errors.Is(err, ErrFloorFailed) || e.Present || e.AbsentAt != 0 || !e.Record.Equal(&Record{}) {
			t.Errorf("%s of the unsettled key = %+v, %v, want the zero Entry and ErrNotAcknowledged carrying ErrFloorFailed", read.name, e, err)
		}
	}
	if e, err := s.Load("j"); err != nil || !e.Record.Equal(&j) {
		t.Errorf("Load of another key = %+v, %v, want its record", e.Record, err)
	}

	if _, ok, err := s.Create("other", 0, storeRecord(t, "token")); err != nil || !ok {
		t.Fatalf("the second write once Settle works = %v, %v", ok, err)
	}
	if got := s.Mark().Seq; got != mark.Seq+2 {
		t.Errorf("the second write committed at seq %d, want %d, after the Remove's", got, mark.Seq+2)
	}
	if e := mustLoad(t, s, "k"); e.Present || e.AbsentAt != k.Binding {
		t.Errorf("Load of k = %+v, want its absence", e)
	}
	if fs := settledOf(t, f); fs.Pending != nil || !fs.Settled.Keys["k"].Absent || fs.Settled.Keys["other"].Binding == 0 {
		t.Errorf("the floor holds %+v, want both writes settled", fs)
	}
	closeStore(t, s)
	putFile(t, dir, intermediate)
	if err := tryFloored(dir, f); !errors.Is(err, ErrRolledBack) {
		t.Errorf("an open over the intermediate file = %v, want ErrRolledBack", err)
	}
}

func TestResetFileStoreStartsAFreshIdentity(t *testing.T) {
	t.Run("with_a_floor", func(t *testing.T) {
		dir := storeDir(t)
		f := openFloor(t, floorDir(t))
		s := openFloored(t, dir, f)
		old := s.ID()
		made := mustCreate(t, s, "k", 0, storeRecord(t, "token"))
		before := fileOf(t, dir)
		mustCreate(t, s, "j", 0, storeRecord(t, "token"))
		if ok, err := s.Remove("k", made); err != nil || !ok {
			t.Fatalf("Setup: Remove = %v, %v", ok, err)
		}
		closeStore(t, s)
		putFile(t, dir, before)
		if err := tryFloored(dir, f); !errors.Is(err, ErrRolledBack) {
			t.Fatalf("Setup: OpenFileStore = %v, want ErrRolledBack", err)
		}

		if err := ResetFileStore(dir, f); err != nil {
			t.Fatalf("ResetFileStore = %v", err)
		}
		s = openFloored(t, dir, f)
		if s.ID() == old || s.ID() == ([16]byte{}) {
			t.Errorf("ID after the reset = %x, want a fresh identity", s.ID())
		}
		if keys, err := s.Keys(); err != nil || len(keys) != 0 {
			t.Errorf("Keys = %v, %v, want none", keys, err)
		}
		if e := mustLoad(t, s, "k"); e.Present || e.AbsentAt != 0 {
			t.Errorf("Load(k) = %+v, want a key that never held a record", e)
		}
		if got := mustCreate(t, s, "k", 0, storeRecord(t, "token")); got.Binding != 1 {
			t.Errorf("the first Create drew binding %d, want 1", got.Binding)
		}
	})
	t.Run("with_no_floor", func(t *testing.T) {
		dir := storeDir(t)
		s := openStore(t, dir)
		old := s.ID()
		mustCreate(t, s, "k", 0, storeRecord(t, "token"))
		closeStore(t, s)
		if err := ResetFileStore(dir, nil); err != nil {
			t.Fatalf("ResetFileStore = %v", err)
		}
		s = openStore(t, dir)
		if s.ID() == old {
			t.Errorf("ID after the reset is the old one")
		}
		if got := mustCreate(t, s, "j", 0, storeRecord(t, "token")); got.Binding != 1 {
			t.Errorf("the first Create drew binding %d, want 1", got.Binding)
		}
	})
	t.Run("an_invalid_file", func(t *testing.T) {
		dir := privateDir(t)
		putFile(t, dir, []byte(`{"format":4}`))
		if err := ResetFileStore(dir, nil); err != nil {
			t.Fatalf("ResetFileStore = %v", err)
		}
		openStore(t, dir)
	})
	t.Run("a_store_with_commits_adopting_a_floor", func(t *testing.T) {
		dir := storeDir(t)
		s := openStore(t, dir)
		mustCreate(t, s, "k", 0, storeRecord(t, "token"))
		closeStore(t, s)
		f := openFloor(t, floorDir(t))
		if err := tryFloored(dir, f); !errors.Is(err, ErrRolledBack) {
			t.Errorf("OpenFileStore = %v, want ErrRolledBack", err)
		}
		if err := ResetFileStore(dir, f); err != nil {
			t.Fatalf("ResetFileStore = %v", err)
		}
		openFloored(t, dir, f)
	})
}

func TestAResetThatMayHaveWrittenItsFileAnswersNotAcknowledged(t *testing.T) {
	open := func(t *testing.T, dir string, f Floor) *FileStore {
		t.Helper()
		if f == nil {
			return openStore(t, dir)
		}
		return openFloored(t, dir, f)
	}
	withRecord := func(t *testing.T, f Floor) string {
		t.Helper()
		dir := storeDir(t)
		s := open(t, dir, f)
		mustCreate(t, s, "k", 0, storeRecord(t, "token"))
		closeStore(t, s)
		return dir
	}
	finished := func(t *testing.T, dir string, f Floor) {
		t.Helper()
		if err := ResetFileStore(dir, f); err != nil {
			t.Fatalf("ResetFileStore again = %v, want the reset finished", err)
		}
		if keys, err := open(t, dir, f).Keys(); err != nil || len(keys) != 0 {
			t.Errorf("Keys after the reset = %v, %v, want none", keys, err)
		}
	}
	for _, c := range []struct {
		name  string
		lands bool
	}{{"a_rename_of_unknown_outcome_that_landed", true}, {"a_rename_of_unknown_outcome_that_did_not_land", false}} {
		t.Run(c.name, func(t *testing.T) {
			dir := withRecord(t, nil)
			once(t, renameUnknown(c.lands))
			if err := ResetFileStore(dir, nil); !errors.Is(err, ErrNotAcknowledged) || errors.Is(err, ErrStorageFailed) {
				t.Errorf("ResetFileStore = %v, want ErrNotAcknowledged, not ErrStorageFailed", err)
			}
			s := openStore(t, dir)
			if e := mustLoad(t, s, "k"); e.Present == c.lands {
				t.Errorf("Load(k) after the reset = %+v, want the record present only where the rename did not land", e)
			}
			closeStore(t, s)
			finished(t, dir, nil)
		})
	}
	t.Run("a_first_open_whose_settle_is_refused", func(t *testing.T) {
		f := newFaultFloor(t, floorDir(t))
		dir := storeDir(t)
		f.settle = ErrFloorFailed
		if err := tryFloored(dir, f); !errors.Is(err, ErrNotAcknowledged) || !errors.Is(err, ErrFloorFailed) {
			t.Errorf("OpenFileStore = %v, want ErrNotAcknowledged carrying ErrFloorFailed", err)
		}
		if keys, err := openFloored(t, dir, f).Keys(); err != nil || len(keys) != 0 {
			t.Errorf("Keys after the open again = %v, %v, want none", keys, err)
		}
		if fs := settledOf(t, f); fs.Pending != nil {
			t.Errorf("the floor holds %+v pending, want the open again to settle it", fs.Pending)
		}
	})
	t.Run("a_write_that_failed_before_its_rename", func(t *testing.T) {
		dir := withRecord(t, nil)
		failStaging(t)
		if err := ResetFileStore(dir, nil); !errors.Is(err, ErrStorageFailed) || errors.Is(err, ErrNotAcknowledged) {
			t.Errorf("ResetFileStore = %v, want ErrStorageFailed, not ErrNotAcknowledged", err)
		}
		if e := mustLoad(t, openStore(t, dir), "k"); !e.Present {
			t.Errorf("Load(k) = %+v, want the record the refused reset kept", e)
		}
	})
	t.Run("a_settle_while_another_floor_holds_the_lock", func(t *testing.T) {
		fd := floorDir(t)
		f := newFaultFloor(t, fd)
		dir := withRecord(t, f)
		var lock *credfile.Lease
		f.beforeSettle = func() {
			l, err := otherFloor(t, fd).TakeLease(floorLockName)
			if err != nil {
				t.Fatalf("Setup: TakeLease = %v", err)
			}
			lock = l
		}
		err := ResetFileStore(dir, f)
		if !errors.Is(err, ErrNotAcknowledged) || !errors.Is(err, ErrFloorFailed) || errors.Is(err, ErrWriterHeld) {
			t.Errorf("ResetFileStore = %v, want ErrNotAcknowledged carrying ErrFloorFailed, not ErrWriterHeld", err)
		}
		if fs := settledOf(t, f); fs.Pending == nil || !fs.Pending.Reset {
			t.Errorf("the floor holds %+v, want the reset pending", fs.Pending)
		}
		if lock == nil {
			t.Fatal("Setup: the reset never reached Settle")
		}
		if err := lock.Close(); err != nil {
			t.Fatalf("Setup: Close = %v", err)
		}
		finished(t, dir, f)
	})
	t.Run("a_superseded_settle", func(t *testing.T) {
		f := newFaultFloor(t, floorDir(t))
		dir := withRecord(t, f)
		f.settle = ErrFloorSuperseded
		if err := ResetFileStore(dir, f); !errors.Is(err, ErrNotAcknowledged) || !errors.Is(err, ErrFloorSuperseded) || errors.Is(err, ErrWriterHeld) {
			t.Errorf("ResetFileStore = %v, want ErrNotAcknowledged carrying ErrFloorSuperseded", err)
		}
		finished(t, dir, f)
	})
}

func TestAWriteNotProvedDurableIsFinishedByTheNextCall(t *testing.T) {
	dir := storeDir(t)
	f := openFloor(t, floorDir(t))
	m := &medium{flushes: true}
	m.install(t)
	s := openFloored(t, dir, f)
	made := mustCreate(t, s, "k", 0, storeRecord(t, "token"))
	m.flushes = false
	next, ok, err := s.Replace("k", made, withSettings(t, made, `{"slot":2}`))
	if !errors.Is(err, ErrNotDurable) || !ok {
		t.Fatalf("Setup: Replace = %v, %v, want ErrNotDurable", ok, err)
	}

	if _, err := s.LoadSettled("k"); !errors.Is(err, ErrNotAcknowledged) || !errors.Is(err, ErrNotDurable) {
		t.Errorf("LoadSettled on a medium that still does not flush = %v, want ErrNotAcknowledged carrying ErrNotDurable", err)
	}
	if fs := settledOf(t, f); fs.Pending == nil {
		t.Errorf("the floor settled a write the medium did not prove durable")
	}
	m.flushes = true
	if e, err := s.LoadSettled("k"); err != nil || !e.Record.Equal(&next) {
		t.Fatalf("LoadSettled once the medium flushes = %+v, %v, want the Replace's record", e.Record, err)
	}
	closeStore(t, s)
	m.powerLoss(t, dir)
	s = openFloored(t, dir, f)
	if e := mustLoad(t, s, "k"); !e.Record.Equal(&next) {
		t.Errorf("after a power loss, Load = %+v, want the settled Replace", e.Record)
	}
}
