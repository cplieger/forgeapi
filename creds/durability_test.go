package creds

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/credfile"
	"github.com/cplieger/go/filesafe"
	"github.com/cplieger/go/filesafe/filesafetest"
)

type publishFunc = func(lease *credfile.Lease, name string, data []byte, maxBytes int64) (credfile.Outcome, error)

// swapPublish replaces the store's publication for the rest of the test;
// next is handed the real one.
func swapPublish(t *testing.T, next func(real publishFunc) publishFunc) {
	t.Helper()
	real := publish
	publish = next(real)
	t.Cleanup(func() { publish = real })
}

// renameUnknown is a replace that failed in its rename, after landing where
// lands is true.
func renameUnknown(lands bool) func(publishFunc) publishFunc {
	return func(real publishFunc) publishFunc {
		return func(lease *credfile.Lease, name string, data []byte, maxBytes int64) (credfile.Outcome, error) {
			if lands {
				if out, err := real(lease, name, data, maxBytes); err != nil {
					return out, err
				}
			}
			return credfile.Unknown, filesafetest.WriteError(filesafe.PhaseRename, syscall.EIO)
		}
	}
}

func notDurable(real publishFunc) publishFunc {
	return func(lease *credfile.Lease, name string, data []byte, maxBytes int64) (credfile.Outcome, error) {
		out, err := real(lease, name, data, maxBytes)
		if out == credfile.Durable {
			out = credfile.Published
		}
		return out, err
	}
}

// once applies swap to the next publication alone.
func once(t *testing.T, swap func(publishFunc) publishFunc) {
	t.Helper()
	real := publish
	publish = func(lease *credfile.Lease, name string, data []byte, maxBytes int64) (credfile.Outcome, error) {
		publish = real
		return swap(real)(lease, name, data, maxBytes)
	}
	t.Cleanup(func() { publish = real })
}

func TestANonDurableWriteIsAcknowledgedWithOneWarnLine(t *testing.T) {
	dir := storeDir(t)
	var logged bytes.Buffer
	var counted []forgeapi.Family
	var s *FileStore
	var keysErr error
	counters := forgeapi.Counters{NonDurableCredentialWrite: func(f forgeapi.Family) {
		counted = append(counted, f)
		// The counter runs with the store's lock released, so it may read it.
		_, keysErr = s.Keys()
	}}
	s = openStore(t, dir, WithLogger(slog.New(slog.NewTextHandler(&logged, nil))), WithCounters(counters))
	swapPublish(t, notDurable)

	made, ok, err := s.Create("secret-key-name", 0, storeRecord(t, "token"))
	if err != nil || !ok {
		t.Fatalf("Create = %v, %v, want an acknowledged write", ok, err)
	}
	next := made
	next.Settings = codecSettings(t, `{"slot":2}`)
	if _, ok, err := s.Replace("secret-key-name", made, next); err != nil || !ok {
		t.Errorf("Replace = %v, %v, want an acknowledged write", ok, err)
	}
	if e := mustLoad(t, s, "secret-key-name"); !e.Present || e.Record.Revision != 2 {
		t.Errorf("Load = present %v at revision %d, want the second write", e.Present, e.Record.Revision)
	}
	if len(counted) != 2 || counted[0] != forgeapi.FamilyGitHub || counted[1] != forgeapi.FamilyGitHub {
		t.Errorf("NonDurableCredentialWrite ran with %v, want github twice", counted)
	}
	if keysErr != nil {
		t.Errorf("the counter's Keys = %v, want the store's keys", keysErr)
	}
	line := logged.String()
	if n := strings.Count(line, `level=WARN msg="forgeapi credential write not proved durable"`); n != 1 {
		t.Errorf("logged %d Warn lines, want one for the store:\n%s", n, line)
	}
	if !strings.Contains(line, "family=github") || strings.Contains(line, "secret-key-name") || strings.Contains(line, dir) {
		t.Errorf("the Warn line is %q, want the family and neither the key nor the directory", line)
	}
}

func TestANonDurableCounterIsOptional(t *testing.T) {
	s := openStore(t, storeDir(t), WithLogger(slog.New(slog.DiscardHandler)))
	swapPublish(t, notDurable)
	if _, ok, err := s.Create("k", 0, storeRecord(t, "token")); err != nil || !ok {
		t.Errorf("Create with no counter = %v, %v, want an acknowledged write", ok, err)
	}
}

func TestAnUnknownRenameIsReadBack(t *testing.T) {
	t.Run("published", func(t *testing.T) {
		s := openStore(t, storeDir(t))
		once(t, renameUnknown(true))
		made, ok, err := s.Create("k", 0, storeRecord(t, "token"))
		if !errors.Is(err, ErrNotAcknowledged) || !ok {
			t.Fatalf("Create = %v, %v, want true and ErrNotAcknowledged", ok, err)
		}
		e := mustLoad(t, s, "k")
		if !e.Present || !e.Record.Equal(&made) {
			t.Errorf("Load = present %v, want the published record", e.Present)
		}
		if m := s.Mark(); m.Seq != 1 {
			t.Errorf("Mark().Seq = %d after the read-back, want 1", m.Seq)
		}
	})
	t.Run("not_published", func(t *testing.T) {
		dir := storeDir(t)
		s := openStore(t, dir)
		once(t, renameUnknown(false))
		if _, ok, err := s.Create("k", 0, storeRecord(t, "token")); !errors.Is(err, ErrNotAcknowledged) || !ok {
			t.Fatalf("Create = %v, %v, want true and ErrNotAcknowledged", ok, err)
		}
		if e := mustLoad(t, s, "k"); e.Present || e.AbsentAt != 0 {
			t.Errorf("Load = present %v at %d, want the key never held", e.Present, e.AbsentAt)
		}
		if _, ok, err := s.Create("k", 0, storeRecord(t, "token")); err != nil || !ok {
			t.Errorf("the next Create = %v, %v, want a normal commit", ok, err)
		}
		if m := s.Mark(); m.Seq != 1 {
			t.Errorf("Mark().Seq = %d, want 1: the lost write took no sequence", m.Seq)
		}
	})
	t.Run("another_file", func(t *testing.T) {
		dir := storeDir(t)
		s := openStore(t, dir)
		mustCreate(t, s, "a", 0, storeRecord(t, "token"))
		earlier := fileOf(t, dir)
		mustCreate(t, s, "b", 0, storeRecord(t, "token"))
		once(t, renameUnknown(true))
		if _, ok, err := s.Create("c", 0, storeRecord(t, "token")); !errors.Is(err, ErrNotAcknowledged) || !ok {
			t.Fatalf("Create = %v, %v, want true and ErrNotAcknowledged", ok, err)
		}
		putFile(t, dir, earlier)
		assertLost(t, s)
		assertUnchanged(t, dir, earlier)
	})
}

func TestANotAcknowledgedWriteAnswersThePublishedRecord(t *testing.T) {
	dir := storeDir(t)
	s := openStore(t, dir)
	made := mustCreate(t, s, "k", 0, storeRecord(t, "token"))
	next := made
	next.Settings = codecSettings(t, `{"slot":2}`)

	once(t, renameUnknown(true))
	got, ok, err := s.Replace("k", made, next)
	if !errors.Is(err, ErrNotAcknowledged) || !ok {
		t.Fatalf("Replace = %v, %v, want true and ErrNotAcknowledged", ok, err)
	}
	if got.Binding != made.Binding || got.Revision != made.Revision+1 || got.SettingsRevision != made.SettingsRevision+1 {
		t.Errorf("Replace answered binding %d revisions %d, %d, want the published %d, %d, %d",
			got.Binding, got.Revision, got.SettingsRevision, made.Binding, made.Revision+1, made.SettingsRevision+1)
	}
	if e := mustLoad(t, s, "k"); !e.Record.Equal(&got) {
		t.Error("the stored record is not the one Replace answered")
	}

	once(t, renameUnknown(true))
	if ok, err := s.Remove("k", got); !errors.Is(err, ErrNotAcknowledged) || !ok {
		t.Errorf("Remove = %v, %v, want true and ErrNotAcknowledged", ok, err)
	}
	if e := mustLoad(t, s, "k"); e.Present || e.AbsentAt != got.Binding {
		t.Errorf("Load = present %v at %d, want absent at %d", e.Present, e.AbsentAt, got.Binding)
	}
}

func TestAnOutstandingCommitHoldsBackTheNextWrite(t *testing.T) {
	t.Run("landed", func(t *testing.T) {
		dir := storeDir(t)
		s := openStore(t, dir)
		once(t, renameUnknown(true))
		if _, _, err := s.Create("a", 0, storeRecord(t, "token")); !errors.Is(err, ErrNotAcknowledged) {
			t.Fatalf("Setup: Create = %v, want ErrNotAcknowledged", err)
		}
		mustCreate(t, s, "b", 0, storeRecord(t, "token"))
		st := decoded(t, codecSealer(), fileOf(t, dir))
		if st.seq != 2 || len(st.records) != 2 {
			t.Errorf("the file is at seq %d with %d records, want 2 and both writes", st.seq, len(st.records))
		}
	})
	t.Run("replaced_meanwhile", func(t *testing.T) {
		dir := storeDir(t)
		s := openStore(t, dir)
		mustCreate(t, s, "a", 0, storeRecord(t, "token"))
		earlier := fileOf(t, dir)
		mustCreate(t, s, "b", 0, storeRecord(t, "token"))
		once(t, renameUnknown(true))
		if _, _, err := s.Create("b2", 0, storeRecord(t, "token")); !errors.Is(err, ErrNotAcknowledged) {
			t.Fatalf("Setup: Create = %v, want ErrNotAcknowledged", err)
		}
		putFile(t, dir, earlier)
		if _, ok, err := s.Create("c", 0, storeRecord(t, "token")); !errors.Is(err, ErrWriterLost) || ok {
			t.Errorf("Create = %v, %v, want ErrWriterLost", ok, err)
		}
		assertUnchanged(t, dir, earlier)
	})
}

func TestSyncFinishesAndWritesNothingNew(t *testing.T) {
	t.Run("landed", func(t *testing.T) {
		dir := storeDir(t)
		s := openStore(t, dir)
		once(t, renameUnknown(true))
		if _, _, err := s.Create("k", 0, storeRecord(t, "token")); !errors.Is(err, ErrNotAcknowledged) {
			t.Fatalf("Setup: Create = %v, want ErrNotAcknowledged", err)
		}
		before := fileOf(t, dir)
		if err := s.Sync(); err != nil {
			t.Errorf("Sync = %v, want nil", err)
		}
		assertUnchanged(t, dir, before)
		if m := s.Mark(); m.Seq != 1 {
			t.Errorf("Mark().Seq = %d after Sync, want the landed write's 1", m.Seq)
		}
	})
	t.Run("not_landed", func(t *testing.T) {
		dir := storeDir(t)
		s := openStore(t, dir)
		once(t, renameUnknown(false))
		if _, _, err := s.Create("k", 0, storeRecord(t, "token")); !errors.Is(err, ErrNotAcknowledged) {
			t.Fatalf("Setup: Create = %v, want ErrNotAcknowledged", err)
		}
		if err := s.Sync(); err != nil {
			t.Errorf("Sync = %v, want nil", err)
		}
		if _, err := os.Stat(filepath.Join(dir, fileName)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("Sync left a file (%v), want none", err)
		}
		if m := s.Mark(); m != (Mark{}) {
			t.Errorf("Mark() = %+v, want the zero Mark", m)
		}
	})
	t.Run("lost", func(t *testing.T) {
		dir := storeDir(t)
		s := openStore(t, dir)
		mustCreate(t, s, "a", 0, storeRecord(t, "token"))
		earlier := fileOf(t, dir)
		mustCreate(t, s, "b", 0, storeRecord(t, "token"))
		putFile(t, dir, earlier)
		if err := s.Sync(); !errors.Is(err, ErrWriterLost) {
			t.Errorf("Sync = %v, want ErrWriterLost", err)
		}
		assertLost(t, s)
	})
}

func TestLoadSettledFinishesAndReadsInOneHold(t *testing.T) {
	s := openStore(t, storeDir(t), WithLogger(slog.New(slog.DiscardHandler)))
	once(t, renameUnknown(true))
	made, _, err := s.Create("k", 0, storeRecord(t, "token"))
	if !errors.Is(err, ErrNotAcknowledged) {
		t.Fatalf("Setup: Create = %v, want ErrNotAcknowledged", err)
	}
	e, err := s.LoadSettled("j")
	if err != nil || e.Present {
		t.Errorf("LoadSettled of another key = present %v, %v, want its absence", e.Present, err)
	}
	if m := s.Mark(); m.Seq != 1 {
		t.Errorf("Mark().Seq = %d after LoadSettled of another key, want the finished write's 1", m.Seq)
	}
	if e, err := s.LoadSettled("k"); err != nil || !e.Record.Equal(&made) {
		t.Errorf("LoadSettled = present %v, %v, want the landed record", e.Present, err)
	}
	if _, err := s.LoadSettled(""); !errors.Is(err, ErrRecordInvalid) {
		t.Errorf("LoadSettled of an empty key = %v, want ErrRecordInvalid", err)
	}

	swapPublish(t, notDurable)
	if ok, err := s.Remove("k", made); err != nil || !ok {
		t.Fatalf("Setup: a non-durable Remove = %v, %v", ok, err)
	}
	if e, err := s.LoadSettled("k"); err != nil || e.Present || e.AbsentAt != made.Binding {
		t.Errorf("LoadSettled after a non-durable Remove = present %v at %d, %v, want the acknowledged absence", e.Present, e.AbsentAt, err)
	}
}

func TestTheAttemptHighWaterMarkSkipsAnAbandonedBinding(t *testing.T) {
	dir := storeDir(t)
	s := openStore(t, dir)
	for i := range 7 {
		mustCreate(t, s, fmt.Sprintf("k%d", i), 0, storeRecord(t, "token"))
	}
	once(t, renameUnknown(false))
	lost, _, err := s.Create("lost", 0, storeRecord(t, "token"))
	if !errors.Is(err, ErrNotAcknowledged) || lost.Binding != 8 {
		t.Fatalf("Setup: Create = binding %d, %v, want 8 and ErrNotAcknowledged", lost.Binding, err)
	}
	if got := mustCreate(t, s, "next", 0, storeRecord(t, "token")); got.Binding != 9 {
		t.Errorf("the next Create drew %d, want 9: 8 names the lost attempt", got.Binding)
	}
	if st := decoded(t, codecSealer(), fileOf(t, dir)); st.nextBinding != 10 || st.records["lost"] != nil {
		t.Errorf("the file's next_binding is %d, want 10 and no record of the lost attempt", st.nextBinding)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Setup: Close = %v", err)
	}
	r := openStore(t, dir)
	if got := mustCreate(t, r, "after", 0, storeRecord(t, "token")); got.Binding != 10 {
		t.Errorf("a reopened store drew %d, want 10", got.Binding)
	}
}
