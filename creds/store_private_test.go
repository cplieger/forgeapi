//go:build unix

package creds

import (
	"errors"
	"os"
	"testing"

	"github.com/cplieger/go/filesafe"
)

func TestADirectoryOfAnotherOwnerIsNotPrivate(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("giving a directory to another owner needs root; TestAWidenedDirectoryIsNotPrivate holds the same mapping unprivileged")
	}
	t.Run("at_open", func(t *testing.T) {
		dir := privateDir(t)
		if err := os.Chown(dir, 65534, 65534); err != nil {
			t.Fatalf("Setup: %v", err)
		}
		s, err := OpenFileStore(dir, WithSealer(codecSealer()))
		if !errors.Is(err, ErrDirNotPrivate) || !errors.Is(err, filesafe.ErrNotOwned) || s != nil {
			t.Errorf("OpenFileStore = %v, %v, want ErrDirNotPrivate carrying ErrNotOwned", s, err)
		}
	})
	t.Run("after_open", func(t *testing.T) {
		dir := storeDir(t)
		s := openStore(t, dir)
		made := mustCreate(t, s, "k", 0, storeRecord(t, "token"))
		before := fileOf(t, dir)
		if err := os.Chown(dir, 65534, 65534); err != nil {
			t.Fatalf("Setup: %v", err)
		}
		if _, err := s.Load("k"); !errors.Is(err, ErrDirNotPrivate) || !errors.Is(err, filesafe.ErrNotOwned) {
			t.Errorf("Load = %v, want ErrDirNotPrivate carrying ErrNotOwned", err)
		}
		if _, ok, err := s.Replace("k", made, made); !errors.Is(err, ErrDirNotPrivate) || ok {
			t.Errorf("Replace = %v, %v, want ErrDirNotPrivate", ok, err)
		}
		assertUnchanged(t, dir, before)
	})
}
