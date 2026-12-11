//go:build unix

package creds

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cplieger/go/filesafe"
)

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

func TestAReaderChecksTheDirectoryIsPrivate(t *testing.T) {
	const marker = "place-only-the-caller-knows"
	t.Run("at_open", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), marker)
		if err := os.Mkdir(dir, 0o750); err != nil {
			t.Fatalf("Setup: %v", err)
		}
		r, err := OpenFileStoreReadOnly(dir, WithSealer(codecSealer()))
		if !errors.Is(err, ErrDirNotPrivate) || !errors.Is(err, filesafe.ErrModeTooOpen) || r != nil {
			t.Errorf("OpenFileStoreReadOnly = %v, %v, want ErrDirNotPrivate carrying ErrModeTooOpen", r, err)
		}
		if err != nil && (err.Error() != ErrDirNotPrivate.Error() || strings.Contains(err.Error(), marker)) {
			t.Errorf("the error reads %q, want the sentinel's text alone", err)
		}
	})
	t.Run("at_each_snapshot", func(t *testing.T) {
		dir := storeDir(t)
		mustCreate(t, openStore(t, dir), "k", 0, storeRecord(t, "token"))
		r := openReader(t, dir)
		if err := os.Chmod(dir, 0o705); err != nil {
			t.Fatalf("Setup: %v", err)
		}
		if _, err := r.Snapshot(t.Context()); !errors.Is(err, ErrDirNotPrivate) {
			t.Errorf("Snapshot = %v, want ErrDirNotPrivate", err)
		}
		if err := os.Chmod(dir, 0o700); err != nil {
			t.Fatalf("Setup: %v", err)
		}
		if e := snapshotOf(t, r).Load("k"); !e.Present {
			t.Error("the Snapshot after the mode was narrowed does not answer the record")
		}
	})
	t.Run("created_after_the_open", func(t *testing.T) {
		dir := storeDir(t)
		r := openReader(t, dir)
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatalf("Setup: %v", err)
		}
		if _, err := r.Snapshot(t.Context()); !errors.Is(err, ErrDirNotPrivate) {
			t.Errorf("Snapshot = %v, want ErrDirNotPrivate", err)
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
