package creds

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/cplieger/go/filesafe"
)

// TestAStoreDoesNotOpenOnWindows pins that no store opens where the private
// directory cannot be proved: Windows grants access by ACL, which the mode
// bits the store checks do not show.
func TestAStoreDoesNotOpenOnWindows(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "credentials")
	s, err := OpenFileStore(dir, WithSealer(codecSealer()))
	if !errors.Is(err, ErrStorageFailed) || !errors.Is(err, filesafe.ErrModeUnsupported) || s != nil {
		t.Errorf("OpenFileStore = %v, %v, want ErrStorageFailed carrying ErrModeUnsupported", s, err)
	}
	if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the directory was created: %v", err)
	}
}

func TestAFloorAndAResetDoNotOpenOnWindows(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "floor")
	if f, err := OpenFileFloor(dir); !errors.Is(err, ErrStorageFailed) || !errors.Is(err, filesafe.ErrModeUnsupported) || f != nil {
		t.Errorf("OpenFileFloor = %v, %v, want ErrStorageFailed carrying ErrModeUnsupported", f, err)
	}
	if err := ResetFileStore(filepath.Join(t.TempDir(), "credentials"), nil); !errors.Is(err, ErrStorageFailed) || !errors.Is(err, filesafe.ErrModeUnsupported) {
		t.Errorf("ResetFileStore = %v, want ErrStorageFailed carrying ErrModeUnsupported", err)
	}
}

func TestAReaderDoesNotOpenOnWindows(t *testing.T) {
	r, err := OpenFileStoreReadOnly(t.TempDir(), WithSealer(codecSealer()))
	if !errors.Is(err, ErrStorageFailed) || !errors.Is(err, filesafe.ErrModeUnsupported) || r != nil {
		t.Errorf("OpenFileStoreReadOnly = %v, %v, want ErrStorageFailed carrying ErrModeUnsupported", r, err)
	}
}
