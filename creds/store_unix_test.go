//go:build unix

package creds

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cplieger/go/filesafe"
)

// copyDir puts a private copy of from's store file at to.
func copyDir(t *testing.T, from, to string) {
	t.Helper()
	if err := os.Mkdir(to, 0o700); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	putFile(t, to, fileOf(t, from))
}

func TestAReplacedDirectoryIsWriterLost(t *testing.T) {
	replacements := []struct {
		put  func(t *testing.T, aside, path string)
		name string
		// reopens is whether a second writer then opens on the path.
		reopens bool
	}{
		{copyDir, "a_copy_restored_at_the_path", true},
		{func(*testing.T, string, string) {}, "nothing_put_back", true},
		{func(t *testing.T, aside, path string) {
			if err := os.Symlink(aside, path); err != nil {
				t.Fatalf("Setup: %v", err)
			}
		}, "a_symlink_to_the_moved_directory", false},
	}
	for _, c := range replacements {
		t.Run(c.name, func(t *testing.T) {
			path := storeDir(t)
			aside := path + ".aside"
			s := openStore(t, path)
			_, now := rotated(t, path, s)
			if err := os.Rename(path, aside); err != nil {
				t.Fatalf("Setup: %v", err)
			}
			c.put(t, aside, path)
			before := fileOf(t, aside)

			next := now
			next.Settings = codecSettings(t, `{"slot":3}`)
			if _, ok, err := s.Replace("k", now, next); !errors.Is(err, ErrWriterLost) || ok {
				t.Errorf("Replace = %v, %v, want ErrWriterLost", ok, err)
			}
			assertUnchanged(t, aside, before)
			assertLost(t, s)

			r, err := OpenFileStore(path, WithSealer(codecSealer()))
			switch {
			case c.reopens && err != nil:
				t.Fatalf("a second OpenFileStore on the path = %v", err)
			case !c.reopens && err == nil:
				_ = r.Close()
				t.Fatal("a second OpenFileStore through a symlink at the path opened")
			case c.reopens:
				t.Cleanup(func() { _ = r.Close() })
				if _, err := r.Keys(); err != nil {
					t.Errorf("the reopened store's Keys = %v", err)
				}
			}
		})
	}
}

func TestAWidenedDirectoryIsNotPrivate(t *testing.T) {
	dir := storeDir(t)
	s := openStore(t, dir)
	made := mustCreate(t, s, "k", 0, storeRecord(t, "token"))
	before := fileOf(t, dir)
	if err := os.Chmod(dir, 0o750); err != nil {
		t.Fatalf("Setup: %v", err)
	}

	if _, err := s.Load("k"); !errors.Is(err, ErrDirNotPrivate) || !errors.Is(err, filesafe.ErrModeTooOpen) {
		t.Errorf("Load = %v, want ErrDirNotPrivate carrying ErrModeTooOpen", err)
	}
	if _, ok, err := s.Replace("k", made, made); !errors.Is(err, ErrDirNotPrivate) || ok {
		t.Errorf("Replace = %v, %v, want ErrDirNotPrivate", ok, err)
	}
	assertUnchanged(t, dir, before)
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	if e, err := s.Load("k"); err != nil || !e.Present {
		t.Errorf("Load after the mode was narrowed = %v, %v, want the record", e.Present, err)
	}
}

func TestNoStoreErrorNamesItsDirectory(t *testing.T) {
	const marker = "place-only-the-caller-knows"
	refusals := []struct {
		answer   func(t *testing.T, dir string) error
		sentinel error
		name     string
	}{
		{func(t *testing.T, dir string) error {
			_, err := OpenFileStore(filepath.Join(dir, "missing-parent", "credentials"), WithSealer(codecSealer()))
			return err
		}, ErrStorageFailed, "a_missing_parent"},
		{func(t *testing.T, dir string) error {
			if err := os.Mkdir(dir, 0o755); err != nil {
				t.Fatalf("Setup: %v", err)
			}
			_, err := OpenFileStore(dir, WithSealer(codecSealer()))
			return err
		}, ErrDirNotPrivate, "a_directory_open_to_others"},
		{func(t *testing.T, dir string) error {
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatalf("Setup: %v", err)
			}
			putFile(t, dir, []byte(`{"format":4}`))
			_, err := OpenFileStore(dir, WithSealer(codecSealer()))
			return err
		}, ErrFileInvalid, "a_file_that_does_not_decode"},
		{func(t *testing.T, dir string) error {
			s := openStore(t, dir)
			earlier, _ := rotated(t, dir, s)
			putFile(t, dir, earlier)
			_, err := s.Load("k")
			return err
		}, ErrWriterLost, "a_restored_file"},
		{func(t *testing.T, dir string) error {
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatalf("Setup: %v", err)
			}
			if err := os.Mkdir(filepath.Join(dir, fileName), 0o700); err != nil {
				t.Fatalf("Setup: %v", err)
			}
			_, err := OpenFileStore(dir, WithSealer(codecSealer()))
			return err
		}, ErrStorageFailed, "a_directory_at_the_file"},
	}
	for _, c := range refusals {
		t.Run(c.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), marker)
			err := c.answer(t, dir)
			if !errors.Is(err, c.sentinel) {
				t.Fatalf("got %v, want %v", err, c.sentinel)
			}
			if err.Error() != c.sentinel.Error() || strings.Contains(err.Error(), marker) {
				t.Errorf("the error reads %q, want the sentinel's text alone", err)
			}
			if _, ok := errors.AsType[*fs.PathError](err); ok {
				t.Error("the error carries a *fs.PathError, whose text names the path")
			}
		})
	}
}
