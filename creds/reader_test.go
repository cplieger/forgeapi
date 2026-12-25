package creds

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/credfile"
	"github.com/cplieger/go/sealed/v2"
)

func openReader(t *testing.T, dir string) *ReadOnlyFileStore {
	t.Helper()
	r, err := openReadOnly(dir, codecSealer())
	if err != nil {
		t.Fatalf("Setup: openReadOnly = %v", err)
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

// TestAReaderReadsBesideACommittingWriter runs the reader beside a writer
// that keeps replacing the file. The seam holds the first measured read,
// past its directory check, until the first commit has landed, so the two
// overlap on any schedule.
func TestAReaderReadsBesideACommittingWriter(t *testing.T) {
	const each = 100
	dir := storeDir(t)
	s := openStore(t, dir)
	tokens, recs := make([]string, each+1), make([]Record, each+1)
	for n := range recs {
		tokens[n] = "token-" + strconv.Itoa(n)
		recs[n] = storeRecord(t, tokens[n])
	}
	cur := mustCreate(t, s, "k", 0, recs[0])
	r := openReader(t, dir)
	if snapshotOf(t, r); r.dir == nil {
		t.Fatal("Setup: the reader pinned no directory")
	}
	pinned, holding, landed := r.dir, make(chan struct{}), make(chan struct{})
	var hold, land sync.Once
	var seamReads atomic.Int64
	real := readSnapshot
	readSnapshot = func(ctx context.Context, d *credfile.Dir, name string, maxBytes int64) ([]byte, bool, error) {
		if d == pinned {
			seamReads.Add(1)
			hold.Do(func() { close(holding); <-landed })
		}
		return real(ctx, d, name, maxBytes)
	}
	t.Cleanup(func() { readSnapshot = real })
	var commits atomic.Int64
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		defer land.Do(func() { close(landed) })
		select {
		case <-holding:
		case <-stop:
			return
		}
		for n := 1; n <= each; n++ {
			rec, ok, err := s.Replace("k", cur, recs[n])
			if err != nil || !ok {
				t.Errorf("Replace = %v, %v", ok, err)
				return
			}
			cur = rec
			commits.Store(int64(n))
			land.Do(func() { close(landed) })
		}
	}()
	defer func() { close(stop); <-done }()
	// read holds Snapshot i to the commits counted around it, one past the
	// count after, since a commit is visible before its count moves.
	read := func(i int, before int64, exact bool) {
		seen := seamReads.Load()
		snap, err := r.Snapshot(t.Context())
		last := min(commits.Load()+1, each)
		if exact {
			last = before
		}
		if err != nil {
			t.Fatalf("Snapshot %d beside a committing writer = %v, want one published state", i, err)
		}
		if seamReads.Load() == seen {
			t.Fatalf("Snapshot %d did not read the store's file through readSnapshot", i)
		}
		if tok := snap.Load("k").Record.Token.Reveal(); !slices.Contains(tokens[before:last+1], tok) {
			t.Fatalf("Snapshot %d answers token %q, want token-N for N from %d to %d", i, tok, before, last)
		}
	}
	read(0, 1, false)
	for reads := 1; ; reads++ {
		select {
		case <-done:
			if reads >= each {
				read(reads, commits.Load(), true)
				return
			}
		default:
		}
		read(reads, commits.Load(), false)
	}
}

// TestACommitLeavesAnOpenFileAsItWas holds the store's file open across a
// commit: a writer that publishes by rename leaves it whole, where one that
// rewrote the file in place would tear a reader in the middle of its read.
func TestACommitLeavesAnOpenFileAsItWas(t *testing.T) {
	dir := storeDir(t)
	s := openStore(t, dir)
	made := mustCreate(t, s, "k", 0, storeRecord(t, "token-0"))
	before := fileOf(t, dir)
	f, err := os.Open(filepath.Join(dir, fileName))
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	t.Cleanup(func() { _ = f.Close() })
	if _, ok, err := s.Replace("k", made, storeRecord(t, "token-1")); err != nil || !ok {
		t.Fatalf("Replace = %v, %v", ok, err)
	}
	held, err := io.ReadAll(f)
	if err != nil {
		t.Fatalf("reading the file open across the commit = %v", err)
	}
	if !bytes.Equal(held, before) {
		t.Error("the file open across the commit no longer reads the bytes it held")
	}
	if tok := snapshotOf(t, openReader(t, dir)).Load("k").Record.Token.Reveal(); tok != "token-1" {
		t.Errorf("a Snapshot after the commit answers %q, want token-1", tok)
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
		real := readSnapshot
		readSnapshot = func(context.Context, *credfile.Dir, string, int64) ([]byte, bool, error) {
			return nil, false, &fs.PathError{Op: "open", Path: dir, Err: fs.ErrPermission}
		}
		t.Cleanup(func() { readSnapshot = real })
		_, err := r.Snapshot(t.Context())
		if !errors.Is(err, ErrStorageFailed) || !errors.Is(err, fs.ErrPermission) || err.Error() != ErrStorageFailed.Error() {
			t.Errorf("Snapshot = %v, want ErrStorageFailed carrying fs.ErrPermission, its text alone", err)
		}
		readSnapshot = real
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
}

func TestOpenReadOnlyWithoutAKeyIsRefused(t *testing.T) {
	stored := func(t *testing.T) string {
		dir := storeDir(t)
		mustCreate(t, openStore(t, dir), "k", 0, storeRecord(t, "token"))
		return dir
	}
	for _, k := range []struct {
		key  *sealed.Opener
		name string
	}{{nil, "a_nil_opener"}, {new(sealed.Opener), "an_opener_holding_no_key"}} {
		t.Run(k.name, func(t *testing.T) {
			for _, d := range []struct {
				dir  func(t *testing.T) string
				name string
			}{{privateDir, "an_empty_directory"}, {stored, "a_stored_record"}} {
				t.Run(d.name, func(t *testing.T) {
					if r, err := OpenFileStoreReadOnly(d.dir(t), k.key); !errors.Is(err, ErrNoSealer) || r != nil {
						t.Errorf("OpenFileStoreReadOnly = %v, %v, want ErrNoSealer", r, err)
					}
				})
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

func TestAReaderStaysOnTheDirectoryItOpened(t *testing.T) {
	path := storeDir(t)
	s := openStore(t, path)
	made := mustCreate(t, s, "k", 0, storeRecord(t, "token"))
	earlier := fileOf(t, path)
	now, ok, err := s.Replace("k", made, withSettings(t, made, `{"slot":2}`))
	if err != nil || !ok {
		t.Fatalf("Setup: Replace = %v, %v", ok, err)
	}
	before := openReader(t, path)
	snapshotOf(t, before)

	swapDirectory(t, path, earlier)
	aside := fileOf(t, path+".aside")
	after := openReader(t, path)
	if e := snapshotOf(t, before).Load("k"); !e.Record.Equal(&now) {
		t.Errorf("the reader opened before the swap answers %+v, want the moved directory's record", e.Record)
	}
	if e := snapshotOf(t, after).Load("k"); !e.Record.Equal(&made) {
		t.Errorf("the reader opened after the swap answers %+v, want the record at the path", e.Record)
	}
	if _, ok, err := s.Replace("k", now, withSettings(t, now, `{"slot":3}`)); !errors.Is(err, ErrWriterLost) || ok {
		t.Errorf("the writer's Replace = %v, %v, want ErrWriterLost", ok, err)
	}
	assertUnchanged(t, path, earlier)
	assertUnchanged(t, path+".aside", aside)
	closeStore(t, s)

	w := openStore(t, path)
	saved, ok, err := w.Replace("k", made, withSettings(t, made, `{"slot":4}`))
	if err != nil || !ok {
		t.Fatalf("the reopened writer's Replace = %v, %v", ok, err)
	}
	if e := snapshotOf(t, after).Load("k"); !e.Record.Equal(&saved) {
		t.Errorf("the reader at the path answers %+v, want the reopened writer's save", e.Record)
	}
	if e := snapshotOf(t, before).Load("k"); !e.Record.Equal(&now) {
		t.Errorf("the reader opened before the swap answers %+v, want the moved directory's record unchanged", e.Record)
	}
}

func TestAReaderNeverRefusesADirectoryOthersCanReach(t *testing.T) {
	t.Run("at_open", func(t *testing.T) {
		dir := storeDir(t)
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatalf("Setup: %v", err)
		}
		if err := os.Chmod(dir, 0o750); err != nil {
			t.Fatalf("Setup: %v", err)
		}
		r := openReader(t, dir)
		if e := snapshotOf(t, r).Load("k"); e.Present {
			t.Error("the empty directory answers a record")
		}
	})
	t.Run("at_each_snapshot", func(t *testing.T) {
		dir := storeDir(t)
		mustCreate(t, openStore(t, dir), "k", 0, storeRecord(t, "token"))
		r := openReader(t, dir)
		if err := os.Chmod(dir, 0o705); err != nil {
			t.Fatalf("Setup: %v", err)
		}
		if e := snapshotOf(t, r).Load("k"); !e.Present {
			t.Error("the Snapshot of a directory others can reach does not answer the record")
		}
	})
	t.Run("created_after_the_open", func(t *testing.T) {
		dir := storeDir(t)
		r := openReader(t, dir)
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatalf("Setup: %v", err)
		}
		if err := os.Chmod(dir, 0o755); err != nil {
			t.Fatalf("Setup: %v", err)
		}
		if _, err := r.Snapshot(t.Context()); err != nil {
			t.Errorf("Snapshot = %v, want no error", err)
		}
	})
}

func TestAReaderRefusesASymlinkOrFIFOAtTheFile(t *testing.T) {
	for _, c := range atTheFile {
		t.Run(c.name, func(t *testing.T) {
			dir := storeDir(t)
			mustCreate(t, openStore(t, dir), "k", 0, storeRecord(t, "token"))
			r := openReader(t, dir)
			c.put(t, dir)
			_, err := r.Snapshot(t.Context())
			if !errors.Is(err, ErrStorageFailed) || !errors.Is(err, c.cause) || err.Error() != ErrStorageFailed.Error() {
				t.Errorf("Snapshot = %v, want ErrStorageFailed carrying %v, its text alone", err, c.cause)
			}
		})
	}
}
