//go:build unix

package creds

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/cplieger/go/filesafe"
)

// atTheFile puts something other than a regular file at the store's name.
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
