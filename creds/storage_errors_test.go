package creds

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/credfile"
	"github.com/cplieger/forgeapi/v3/internal/transport"
	"github.com/cplieger/go/filesafe"
	"github.com/cplieger/go/filesafe/filesafetest"
)

// paddedRecord is a record whose settings take most of sealed's at-rest
// bound, so a few dozen fill a file.
func paddedRecord(t *testing.T, binding uint64) Record {
	t.Helper()
	r := storeRecord(t, "token")
	r.Settings = codecSettings(t, `{"pad":"`+strings.Repeat("p", 60<<10)+`"}`)
	r.Binding, r.Revision, r.SettingsRevision = binding, 1, 1
	return r
}

// filledStore opens a store on a file of n padded records at keys k0 to
// k(n-1), and answers the file's bytes.
func filledStore(t *testing.T, n int, edit func(*fileState)) (*FileStore, string, []byte) {
	t.Helper()
	st := &fileState{records: map[string]*row{}, absent: map[string]uint64{}, store: [storeIDBytes]byte{9}, seq: 1}
	for i := range n {
		st.records[fmt.Sprintf("k%d", i)] = &row{rec: paddedRecord(t, uint64(i+1))}
	}
	st.nextBinding = uint64(n + 1)
	if edit != nil {
		edit(st)
	}
	dir := storeDir(t)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	data := encoded(t, codecSealer(), st)
	putFile(t, dir, data)
	return openStore(t, dir), dir, data
}

func TestSizeAndExhaustionRefuseBeforePublishing(t *testing.T) {
	one := len(encoded(t, codecSealer(), &fileState{
		records: map[string]*row{"k0": {rec: paddedRecord(t, 1)}}, absent: map[string]uint64{}, store: [storeIDBytes]byte{9}, seq: 1, nextBinding: 2,
	}))
	t.Run("a_create_past_3_mib", func(t *testing.T) {
		n := publicFileBytes / one
		s, dir, before := filledStore(t, n, nil)
		if len(before) > publicFileBytes || len(before)+one-1024 <= publicFileBytes {
			t.Fatalf("Setup: the file is %d bytes, want one more record to pass %d", len(before), publicFileBytes)
		}
		full := paddedRecord(t, 0)
		full.Binding, full.Revision = 0, 0
		if _, ok, err := s.Create("more", 0, full); !errors.Is(err, ErrStoreFull) || ok {
			t.Errorf("Create = %v, %v, want ErrStoreFull", ok, err)
		}
		assertUnchanged(t, dir, before)
		if err := s.Sync(); err != nil {
			t.Errorf("Sync = %v, want nothing outstanding", err)
		}
		prev := mustLoad(t, s, "k0").Record
		if ok, err := s.Remove("k0", prev); err != nil || !ok {
			t.Errorf("Remove on the full store = %v, %v, want it committed", ok, err)
		}
	})
	t.Run("a_file_past_4_mib", func(t *testing.T) {
		s, dir, before := filledStore(t, maxFileBytes/one, nil)
		if len(before) > maxFileBytes || len(before)+one-1024 <= maxFileBytes {
			t.Fatalf("Setup: the file is %d bytes, want one more record to pass %d", len(before), maxFileBytes)
		}
		full := paddedRecord(t, 0)
		full.Binding, full.Revision = 0, 0
		if _, ok, err := s.Create("more", 0, full); !errors.Is(err, ErrStoreFull) || ok {
			t.Errorf("Create past the file's bound = %v, %v, want ErrStoreFull", ok, err)
		}
		assertUnchanged(t, dir, before)
	})
	exhausted := []struct {
		edit  func(*fileState)
		write func(t *testing.T, s *FileStore) error
		name  string
	}{
		{func(st *fileState) { st.seq = transport.MaxSafeInteger }, createOne, "seq"},
		{func(st *fileState) { st.nextBinding = transport.MaxSafeInteger }, createOne, "next_binding"},
		{func(st *fileState) { st.records["k0"].rec.Revision = transport.MaxSafeInteger }, replaceSettings, "revision"},
		{func(st *fileState) { st.records["k0"].rec.SettingsRevision = transport.MaxSafeInteger }, replaceSettings, "settings_revision"},
	}
	for _, c := range exhausted {
		t.Run(c.name, func(t *testing.T) {
			s, dir, before := filledStore(t, 1, c.edit)
			if err := c.write(t, s); !errors.Is(err, ErrStoreExhausted) {
				t.Errorf("the write = %v, want ErrStoreExhausted", err)
			}
			assertUnchanged(t, dir, before)
		})
	}
	t.Run("one_below_the_bound", func(t *testing.T) {
		s, _, _ := filledStore(t, 1, func(st *fileState) { st.seq = transport.MaxSafeInteger - 1 })
		if err := createOne(t, s); err != nil {
			t.Errorf("Create at the last sequence = %v, want it committed", err)
		}
		if m := s.Mark(); m.Seq != transport.MaxSafeInteger {
			t.Errorf("Mark().Seq = %d, want %d", m.Seq, uint64(transport.MaxSafeInteger))
		}
	})
}

func createOne(t *testing.T, s *FileStore) error {
	_, _, err := s.Create("new", 0, storeRecord(t, "token"))
	return err
}

func replaceSettings(t *testing.T, s *FileStore) error {
	prev := mustLoad(t, s, "k0").Record
	next := prev
	next.Settings = codecSettings(t, `{"slot":2}`)
	_, _, err := s.Replace("k0", prev, next)
	return err
}

func TestStaleTempsAreSweptAtOpen(t *testing.T) {
	dir := storeDir(t)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	old := time.Now().Add(-11 * time.Minute)
	put := func(name string, at time.Time) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("a staged copy"), 0o600); err != nil {
			t.Fatalf("Setup: %v", err)
		}
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatalf("Setup: %v", err)
		}
		return path
	}
	abandoned := put(".atomicfile-123456.tmp", old)
	staging := put(".atomicfile-654321.tmp", time.Now())
	theirs := put("notes.tmp", old)

	openStore(t, dir)
	if _, err := os.Lstat(abandoned); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the abandoned temp is still there (%v)", err)
	}
	for _, kept := range []string{staging, theirs} {
		if _, err := os.Lstat(kept); err != nil {
			t.Errorf("%s was removed: %v", filepath.Base(kept), err)
		}
	}
}

func TestAFailedStagingPublishesNothing(t *testing.T) {
	dir := storeDir(t)
	s := openStore(t, dir)
	mustCreate(t, s, "a", 0, storeRecord(t, "token"))
	before, mark := fileOf(t, dir), s.Mark()
	once(t, func(publishFunc) publishFunc {
		return func(_ *credfile.Lease, name string, _ []byte, _ int64) (credfile.Outcome, error) {
			return credfile.Unpublished, filesafetest.WriteError(filesafe.PhaseTempWrite,
				&fs.PathError{Op: "write", Path: filepath.Join(dir, name), Err: syscall.ENOSPC})
		}
	})

	_, ok, err := s.Create("b", 0, storeRecord(t, "token"))
	if !errors.Is(err, ErrStorageFailed) || ok {
		t.Errorf("Create = %v, %v, want ErrStorageFailed", ok, err)
	}
	if err != nil && err.Error() != ErrStorageFailed.Error() {
		t.Errorf("the error reads %q, want the sentinel's text alone", err)
	}
	assertUnchanged(t, dir, before)
	if s.Mark() != mark {
		t.Error("the mark moved")
	}
	if err := s.Sync(); err != nil {
		t.Errorf("Sync = %v, want nothing outstanding", err)
	}
	if e := mustLoad(t, s, "b"); e.Present {
		t.Error("the failed write's record is stored")
	}
}

func TestAnUnreadableFileIsStorageFailed(t *testing.T) {
	refuse := func(t *testing.T) {
		real := readFile
		readFile = func(context.Context, *credfile.Lease, string, int64) ([]byte, bool, error) {
			return nil, false, &fs.PathError{Op: "open", Path: "x", Err: fs.ErrPermission}
		}
		t.Cleanup(func() { readFile = real })
	}
	t.Run("at_open", func(t *testing.T) {
		dir := storeDir(t)
		refuse(t)
		s, err := OpenFileStore(dir, WithSealer(codecSealer()))
		if !errors.Is(err, ErrStorageFailed) || !errors.Is(err, fs.ErrPermission) || s != nil {
			t.Errorf("OpenFileStore = %v, want ErrStorageFailed carrying fs.ErrPermission", err)
		}
	})
	t.Run("on_a_read", func(t *testing.T) {
		s := openStore(t, storeDir(t))
		mustCreate(t, s, "k", 0, storeRecord(t, "token"))
		real := readFile
		refuse(t)
		if _, err := s.Load("k"); !errors.Is(err, ErrStorageFailed) || !errors.Is(err, fs.ErrPermission) {
			t.Errorf("Load = %v, want ErrStorageFailed carrying fs.ErrPermission", err)
		}
		readFile = real
		if e, err := s.Load("k"); err != nil || !e.Present {
			t.Errorf("the next Load = %v, %v, want the record: a refused read latches nothing", e.Present, err)
		}
	})
}

func TestAReadRefusedForTheFilesOwnerIsNotPrivate(t *testing.T) {
	refuse := func(t *testing.T) {
		real, realSnapshot := readFile, readSnapshot
		readFile = func(context.Context, *credfile.Lease, string, int64) ([]byte, bool, error) {
			return nil, false, fmt.Errorf("check the data file x: %w", filesafe.ErrNotOwned)
		}
		readSnapshot = func(context.Context, *credfile.Dir, string, int64) ([]byte, bool, error) {
			return nil, false, fmt.Errorf("check the data file x: %w", filesafe.ErrNotOwned)
		}
		t.Cleanup(func() { readFile, readSnapshot = real, realSnapshot })
	}
	notPrivate := func(t *testing.T, call string, err error) {
		t.Helper()
		if !errors.Is(err, ErrDirNotPrivate) || !errors.Is(err, filesafe.ErrNotOwned) || err.Error() != ErrDirNotPrivate.Error() {
			t.Errorf("%s = %v, want ErrDirNotPrivate carrying ErrNotOwned, reading as the sentinel alone", call, err)
		}
	}
	t.Run("at_the_writers_open", func(t *testing.T) {
		dir := storeDir(t)
		refuse(t)
		s, err := OpenFileStore(dir, WithSealer(codecSealer()))
		notPrivate(t, "OpenFileStore", err)
		if s != nil {
			t.Error("OpenFileStore answered a store")
		}
	})
	t.Run("under_a_writer", func(t *testing.T) {
		s := openStore(t, storeDir(t))
		mustCreate(t, s, "k", 0, storeRecord(t, "token"))
		refuse(t)
		_, err := s.Load("k")
		notPrivate(t, "Load", err)
	})
	t.Run("at_the_reader", func(t *testing.T) {
		dir := storeDir(t)
		mustCreate(t, openStore(t, dir), "k", 0, storeRecord(t, "token"))
		r := openReader(t, dir)
		refuse(t)
		_, err := r.Snapshot(t.Context())
		notPrivate(t, "Snapshot", err)
	})
	t.Run("at_the_floors_open", func(t *testing.T) {
		refuse(t)
		f, err := OpenFileFloor(floorDir(t))
		notPrivate(t, "OpenFileFloor", err)
		if f != nil {
			t.Error("OpenFileFloor answered a floor")
		}
	})
}

func TestASymlinkRefusedAtTheReplaceIsWriterLost(t *testing.T) {
	dir := storeDir(t)
	s := openStore(t, dir)
	mustCreate(t, s, "k", 0, storeRecord(t, "token"))
	before := fileOf(t, dir)
	once(t, func(publishFunc) publishFunc {
		return func(_ *credfile.Lease, name string, _ []byte, _ int64) (credfile.Outcome, error) {
			return credfile.Unpublished, fmt.Errorf("%w: %s", filesafe.ErrSymlinkTarget, name)
		}
	})
	if _, ok, err := s.Create("j", 0, storeRecord(t, "token")); !errors.Is(err, ErrWriterLost) || ok {
		t.Errorf("Create = %v, %v, want ErrWriterLost", ok, err)
	}
	assertLost(t, s)
	assertUnchanged(t, dir, before)
}

func TestAFileOverItsBoundIsInvalid(t *testing.T) {
	over := append(fileOfNewStore(t), make([]byte, maxFileBytes)...)
	t.Run("under_a_writer", func(t *testing.T) {
		dir := storeDir(t)
		s := openStore(t, dir)
		mustCreate(t, s, "k", 0, storeRecord(t, "token"))
		putFile(t, dir, over)
		if _, err := s.Load("k"); !errors.Is(err, ErrFileInvalid) {
			t.Errorf("Load = %v, want ErrFileInvalid", err)
		}
	})
	t.Run("at_open", func(t *testing.T) {
		dir := storeDir(t)
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatalf("Setup: %v", err)
		}
		putFile(t, dir, over)
		if s, err := OpenFileStore(dir, WithSealer(codecSealer())); !errors.Is(err, ErrFileInvalid) || s != nil {
			t.Errorf("OpenFileStore = %v, want ErrFileInvalid", err)
		}
	})
}

func fileOfNewStore(t *testing.T) []byte {
	t.Helper()
	dir := storeDir(t)
	mustCreate(t, openStore(t, dir), "k", 0, storeRecord(t, "token"))
	return fileOf(t, dir)
}

var atTheFile = []struct {
	put   func(t *testing.T, dir string)
	cause error
	name  string
}{
	{func(t *testing.T, dir string) {
		aside := filepath.Join(dir, "aside.json")
		if err := os.Rename(filepath.Join(dir, fileName), aside); err != nil {
			t.Fatalf("Setup: %v", err)
		}
		if err := os.Symlink(aside, filepath.Join(dir, fileName)); err != nil {
			t.Fatalf("Setup: %v", err)
		}
	}, filesafe.ErrSymlinkTarget, "a_symlink"},
	{func(t *testing.T, dir string) {
		if err := os.Remove(filepath.Join(dir, fileName)); err != nil {
			t.Fatalf("Setup: %v", err)
		}
		if err := syscall.Mkfifo(filepath.Join(dir, fileName), 0o600); err != nil {
			t.Fatalf("Setup: %v", err)
		}
	}, filesafe.ErrNotRegular, "a_fifo"},
}

func TestASymlinkOrFIFOAtTheFile(t *testing.T) {
	for _, c := range atTheFile {
		t.Run(c.name+"_under_a_writer", func(t *testing.T) {
			dir := storeDir(t)
			s := openStore(t, dir)
			mustCreate(t, s, "k", 0, storeRecord(t, "token"))
			c.put(t, dir)
			assertLost(t, s)
		})
		t.Run(c.name+"_before_an_open", func(t *testing.T) {
			dir := storeDir(t)
			s := openStore(t, dir)
			mustCreate(t, s, "k", 0, storeRecord(t, "token"))
			if err := s.Close(); err != nil {
				t.Fatalf("Setup: Close = %v", err)
			}
			c.put(t, dir)
			r, err := OpenFileStore(dir, WithSealer(codecSealer()))
			if !errors.Is(err, ErrStorageFailed) || !errors.Is(err, c.cause) || r != nil {
				t.Errorf("OpenFileStore = %v, want ErrStorageFailed carrying %v", err, c.cause)
			}
		})
	}
}
