//go:build !windows

package creds

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/credfile"
	"github.com/cplieger/go/sealed/v2"
)

func openReader(t *testing.T, dir string) *ReadOnlyFileStore {
	t.Helper()
	r, err := OpenFileStoreReadOnly(dir, WithSealer(codecSealer()))
	if err != nil {
		t.Fatalf("Setup: OpenFileStoreReadOnly = %v", err)
	}
	t.Cleanup(func() { _ = r.Close() })
	return r
}

func snapshotOf(t *testing.T, r *ReadOnlyFileStore) Snapshot {
	t.Helper()
	snap, err := r.Snapshot(t.Context())
	if err != nil {
		t.Fatalf("Snapshot = %v", err)
	}
	return snap
}

func TestAReaderReadsTheLastCommit(t *testing.T) {
	dir := storeDir(t)
	s := openStore(t, dir)
	_, now := rotated(t, dir, s)
	gone := mustCreate(t, s, "j", 0, storeRecord(t, "j-token"))
	if ok, err := s.Remove("j", gone); err != nil || !ok {
		t.Fatalf("Setup: Remove = %v, %v", ok, err)
	}

	snap := snapshotOf(t, openReader(t, dir))
	if e := snap.Load("k"); !e.Present || !e.Record.Equal(&now) || e.Record.Token.Reveal() != "token" {
		t.Errorf("Load(k) = %+v, want the record committed last", e)
	}
	if e := snap.Load("j"); e.Present || e.AbsentAt != gone.Binding {
		t.Errorf("Load(j) = present %v at %d, want the absence at %d", e.Present, e.AbsentAt, gone.Binding)
	}
	if keys := snap.Keys(); !slices.Equal(keys, []string{"k"}) {
		t.Errorf("Keys = %v, want [k]", keys)
	}
	if snap.Mark() != s.Mark() {
		t.Errorf("Mark = %+v, want the writer's %+v", snap.Mark(), s.Mark())
	}
}

func TestAReaderNeverWrites(t *testing.T) {
	t.Run("a_missing_directory", func(t *testing.T) {
		dir := storeDir(t)
		r := openReader(t, dir)
		snap := snapshotOf(t, r)
		if snap.Keys() != nil || snap.Load("k").Present || snap.Mark() != (Mark{}) {
			t.Error("a missing directory does not read as no record at the zero Mark")
		}
		if _, err := os.Lstat(dir); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("the directory was created: %v", err)
		}
		mustCreate(t, openStore(t, dir), "k", 0, storeRecord(t, "token"))
		if e := snapshotOf(t, r).Load("k"); !e.Present {
			t.Error("a directory created after the open is not read")
		}
	})
	t.Run("a_directory_with_no_file", func(t *testing.T) {
		dir := privateDir(t)
		old := time.Now().Add(-11 * time.Minute)
		temp := filepath.Join(dir, ".atomicfile-123456.tmp")
		if err := os.WriteFile(temp, []byte("a staged copy"), 0o600); err != nil {
			t.Fatalf("Setup: %v", err)
		}
		if err := os.Chtimes(temp, old, old); err != nil {
			t.Fatalf("Setup: %v", err)
		}
		kept := entriesOf(t, dir)
		r := openReader(t, dir)
		if snap := snapshotOf(t, r); snap.Keys() != nil || snap.Mark() != (Mark{}) {
			t.Error("a directory with no file does not read as no record at the zero Mark")
		}
		if err := r.Close(); err != nil {
			t.Fatalf("Close = %v", err)
		}
		if got := entriesOf(t, dir); len(got) != len(kept) {
			t.Errorf("the directory holds %d entries, want the %d it held", len(got), len(kept))
		}
		assertInfosKept(t, dir, kept)
	})
	t.Run("a_directory_with_a_file", func(t *testing.T) {
		dir := storeDir(t)
		s := openStore(t, dir)
		mustCreate(t, s, "k", 0, storeRecord(t, "token"))
		closeStore(t, s)
		kept := entriesOf(t, dir)
		r := openReader(t, dir)
		snapshotOf(t, r)
		if err := r.Close(); err != nil {
			t.Fatalf("Close = %v", err)
		}
		if got := entriesOf(t, dir); len(got) != len(kept) {
			t.Errorf("the directory holds %d entries, want the %d it held", len(got), len(kept))
		}
		assertInfosKept(t, dir, kept)
	})
}

func TestASnapshotAnswersOneState(t *testing.T) {
	dir := storeDir(t)
	s := openStore(t, dir)
	in := storeRecord(t, "token")
	in.Scopes = []string{"repo", "read"}
	made := mustCreate(t, s, "k", 0, in)
	snap := snapshotOf(t, openReader(t, dir))
	mark := snap.Mark()

	if _, ok, err := s.Replace("k", made, withSettings(t, made, `{"slot":2}`)); err != nil || !ok {
		t.Fatalf("Setup: Replace = %v, %v", ok, err)
	}
	mustCreate(t, s, "j", 0, storeRecord(t, "token"))
	if e := snap.Load("k"); !e.Record.Equal(&made) || snap.Mark() != mark || !slices.Equal(snap.Keys(), []string{"k"}) {
		t.Error("a Snapshot answers a commit made after it was read")
	}
	got := snap.Load("k")
	got.Record.Scopes[0] = "changed"
	if again := snap.Load("k"); !slices.Equal(again.Record.Scopes, []string{"repo", "read"}) {
		t.Errorf("after changing Load's answer, Load answers %v", again.Record.Scopes)
	}
	keys := snap.Keys()
	keys[0] = "changed"
	if again := snap.Keys(); !slices.Equal(again, []string{"k"}) {
		t.Errorf("after changing Keys' answer, Keys answers %v", again)
	}
}

// TestAReaderReadsBesideACommittingWriter reads while the writer replaces
// the file as fast as it can: every Snapshot answers one published record,
// never a refusal because the rename landed inside the reader's open.
func TestAReaderReadsBesideACommittingWriter(t *testing.T) {
	dir := storeDir(t)
	s := openStore(t, dir)
	cur := mustCreate(t, s, "k", 0, storeRecord(t, "token-0"))
	r := openReader(t, dir)
	ctx, stop := context.WithTimeout(t.Context(), time.Second)
	defer stop()
	done := make(chan int, 1)
	go func() {
		n := 0
		for ; ctx.Err() == nil; n++ {
			next := storeRecord(t, "token-"+strconv.Itoa(n+1))
			rec, ok, err := s.Replace("k", cur, next)
			if err != nil || !ok {
				t.Errorf("Replace = %v, %v", ok, err)
				break
			}
			cur = rec
		}
		done <- n
	}()
	reads := 0
	for ; ctx.Err() == nil; reads++ {
		snap, err := r.Snapshot(t.Context())
		if err != nil {
			t.Fatalf("Snapshot beside a committing writer = %v, want one published state", err)
		}
		if tok := snap.Load("k").Record.Token.Reveal(); !strings.HasPrefix(tok, "token-") {
			t.Fatalf("Snapshot answers token %q, want one the writer committed", tok)
		}
	}
	if n := <-done; n < 10 || reads < 10 {
		t.Errorf("the writer committed %d times and the reader read %d times, want both to have raced", n, reads)
	}
}

func TestTheZeroSnapshotIsAStoreWithNoFile(t *testing.T) {
	var snap Snapshot
	if snap.Keys() != nil || snap.Load("k").Present || snap.Load("k").AbsentAt != 0 || snap.Mark() != (Mark{}) {
		t.Error("the zero Snapshot answers a record, an absence or a mark")
	}
}

func TestAReaderServesARestoredFile(t *testing.T) {
	t.Run("with_no_floor", func(t *testing.T) {
		dir := storeDir(t)
		s := openStore(t, dir)
		made := mustCreate(t, s, "k", 0, storeRecord(t, "token"))
		earlier := fileOf(t, dir)
		now, ok, err := s.Replace("k", made, withSettings(t, made, `{"slot":2}`))
		if err != nil || !ok {
			t.Fatalf("Setup: Replace = %v, %v", ok, err)
		}
		putFile(t, dir, earlier)
		if e := snapshotOf(t, openReader(t, dir)).Load("k"); !e.Record.Equal(&made) {
			t.Errorf("the reader answers %+v, want the restored record", e.Record)
		}
		if _, ok, err := s.Replace("k", now, withSettings(t, now, `{"slot":3}`)); !errors.Is(err, ErrWriterLost) || ok {
			t.Errorf("the writer's next Replace = %v, %v, want ErrWriterLost", ok, err)
		}
		assertUnchanged(t, dir, earlier)
	})
	t.Run("with_a_floor", func(t *testing.T) {
		dir := storeDir(t)
		f := openFloor(t, floorDir(t))
		s := openFloored(t, dir, f)
		made := mustCreate(t, s, "k", 0, storeRecord(t, "token"))
		earlier := fileOf(t, dir)
		if _, ok, err := s.Replace("k", made, withSettings(t, made, `{"slot":2}`)); err != nil || !ok {
			t.Fatalf("Setup: Replace = %v, %v", ok, err)
		}
		closeStore(t, s)
		putFile(t, dir, earlier)
		if err := tryFloored(dir, f); !errors.Is(err, ErrRolledBack) {
			t.Fatalf("OpenFileStore = %v, want ErrRolledBack", err)
		}
		r := openReader(t, dir)
		if e := snapshotOf(t, r).Load("k"); !e.Record.Equal(&made) {
			t.Errorf("the reader answers %+v, want the restored record", e.Record)
		}
		if err := ResetFileStore(dir, f); err != nil {
			t.Fatalf("ResetFileStore = %v", err)
		}
		if snap := snapshotOf(t, r); snap.Load("k").Present || snap.Keys() != nil {
			t.Error("after ResetFileStore the reader still answers a record")
		}
	})
}

func TestAReaderRefuses(t *testing.T) {
	t.Run("a_file_that_does_not_decode", func(t *testing.T) {
		dir := privateDir(t)
		r := openReader(t, dir)
		putFile(t, dir, []byte(`{"format":4}`))
		if _, err := r.Snapshot(t.Context()); !errors.Is(err, ErrFileInvalid) {
			t.Errorf("Snapshot = %v, want ErrFileInvalid", err)
		}
	})
	t.Run("a_file_over_its_bound", func(t *testing.T) {
		dir := privateDir(t)
		putFile(t, dir, append(fileOfNewStore(t), make([]byte, maxFileBytes)...))
		if _, err := openReader(t, dir).Snapshot(t.Context()); !errors.Is(err, ErrFileInvalid) {
			t.Errorf("Snapshot = %v, want ErrFileInvalid", err)
		}
	})
	t.Run("a_read_refused", func(t *testing.T) {
		dir := storeDir(t)
		mustCreate(t, openStore(t, dir), "k", 0, storeRecord(t, "token"))
		r := openReader(t, dir)
		real := readFile
		readFile = func(context.Context, *credfile.Dir, string, int64) ([]byte, bool, error) {
			return nil, false, &fs.PathError{Op: "open", Path: dir, Err: fs.ErrPermission}
		}
		t.Cleanup(func() { readFile = real })
		_, err := r.Snapshot(t.Context())
		if !errors.Is(err, ErrStorageFailed) || !errors.Is(err, fs.ErrPermission) || err.Error() != ErrStorageFailed.Error() {
			t.Errorf("Snapshot = %v, want ErrStorageFailed carrying fs.ErrPermission, its text alone", err)
		}
		readFile = real
		if e := snapshotOf(t, r).Load("k"); !e.Present {
			t.Error("the next Snapshot does not answer the record")
		}
	})
	t.Run("a_cancelled_context", func(t *testing.T) {
		dir := storeDir(t)
		mustCreate(t, openStore(t, dir), "k", 0, storeRecord(t, "token"))
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := openReader(t, dir).Snapshot(ctx); !errors.Is(err, context.Canceled) {
			t.Errorf("Snapshot = %v, want context.Canceled", err)
		}
	})
	t.Run("a_sealer_whose_key_is_gone", func(t *testing.T) {
		dir := storeDir(t)
		mustCreate(t, openStore(t, dir), "k", 0, storeRecord(t, "token"))
		r := openReader(t, dir)
		r.sealer = &sealed.Sealer{}
		if _, err := r.Snapshot(t.Context()); !errors.Is(err, ErrNoSealer) {
			t.Errorf("Snapshot = %v, want ErrNoSealer", err)
		}
	})
}

func TestOpenReadOnlyWithoutASealerIsRefused(t *testing.T) {
	for _, c := range []struct {
		opts []Option
		name string
	}{
		{nil, "no_option"},
		{[]Option{WithSealer(nil)}, "a_nil_sealer"},
		{[]Option{WithSealer(sealed.New([32]byte{}))}, "a_sealer_with_no_key"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if r, err := OpenFileStoreReadOnly(privateDir(t), c.opts...); !errors.Is(err, ErrNoSealer) || r != nil {
				t.Errorf("OpenFileStoreReadOnly = %v, %v, want ErrNoSealer", r, err)
			}
		})
	}
}

func TestACloseEndsTheReader(t *testing.T) {
	for _, c := range []struct {
		dir  func(t *testing.T) string
		name string
	}{{storeDir, "a_missing_directory"}, {privateDir, "a_directory"}} {
		t.Run(c.name, func(t *testing.T) {
			r := openReader(t, c.dir(t))
			if err := r.Close(); err != nil {
				t.Fatalf("Close = %v", err)
			}
			if err := r.Close(); !errors.Is(err, ErrClosed) {
				t.Errorf("a second Close = %v, want ErrClosed", err)
			}
			if _, err := r.Snapshot(t.Context()); !errors.Is(err, ErrClosed) {
				t.Errorf("Snapshot = %v, want ErrClosed", err)
			}
		})
	}
}
