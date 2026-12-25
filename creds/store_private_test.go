package creds

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/cplieger/go/filesafe"
)

func TestADirectoryOfAnotherOwnerIsNotPrivate(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("giving a directory to another owner needs root")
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
	t.Run("under_a_floor", func(t *testing.T) {
		dir := floorDir(t)
		f := openFloor(t, dir)
		if err := os.Chown(dir, 65534, 65534); err != nil {
			t.Fatalf("Setup: %v", err)
		}
		if _, err := os.ReadFile(filepath.Join(dir, floorFileName)); err != nil {
			t.Fatalf("Setup: the floor's file is unreadable after the chown (%v), so the row cannot isolate the directory check", err)
		}
		if _, err := f.Load(); !errors.Is(err, ErrFloorFailed) {
			t.Errorf("Load = %v, want ErrFloorFailed", err)
		}
	})
}

func TestAFileOfAnotherOwnerIsNotPrivate(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("giving a file to another owner needs root")
	}
	give := func(t *testing.T, path string) {
		t.Helper()
		if err := os.Chown(path, 65534, 65534); err != nil {
			t.Fatalf("Setup: %v", err)
		}
	}
	notPrivate := func(t *testing.T, call string, err error) {
		t.Helper()
		if !errors.Is(err, ErrDirNotPrivate) || !errors.Is(err, filesafe.ErrNotOwned) {
			t.Errorf("%s = %v, want ErrDirNotPrivate carrying ErrNotOwned", call, err)
		}
	}
	t.Run("at_the_writers_open", func(t *testing.T) {
		dir := storeDir(t)
		s := openStore(t, dir)
		mustCreate(t, s, "k", 0, storeRecord(t, "token"))
		if err := s.Close(); err != nil {
			t.Fatalf("Setup: Close = %v", err)
		}
		give(t, filepath.Join(dir, fileName))
		again, err := OpenFileStore(dir, WithSealer(codecSealer()))
		notPrivate(t, "OpenFileStore", err)
		if again != nil {
			t.Error("OpenFileStore answered a store")
		}
	})
	t.Run("under_a_writer", func(t *testing.T) {
		dir := storeDir(t)
		s := openStore(t, dir)
		made := mustCreate(t, s, "k", 0, storeRecord(t, "token"))
		before := fileOf(t, dir)
		give(t, filepath.Join(dir, fileName))
		_, err := s.Load("k")
		notPrivate(t, "Load", err)
		if _, ok, err := s.Replace("k", made, made); !errors.Is(err, ErrDirNotPrivate) || ok {
			t.Errorf("Replace = %v, %v, want ErrDirNotPrivate", ok, err)
		}
		assertUnchanged(t, dir, before)
	})
	t.Run("at_the_reader", func(t *testing.T) {
		dir := storeDir(t)
		mustCreate(t, openStore(t, dir), "k", 0, storeRecord(t, "token"))
		give(t, filepath.Join(dir, fileName))
		_, err := openReader(t, dir).Snapshot(t.Context())
		notPrivate(t, "Snapshot", err)
	})
	t.Run("at_the_floors_open", func(t *testing.T) {
		dir := floorDir(t)
		if err := openFloor(t, dir).Close(); err != nil {
			t.Fatalf("Setup: Close = %v", err)
		}
		give(t, filepath.Join(dir, floorFileName))
		f, err := OpenFileFloor(dir)
		notPrivate(t, "OpenFileFloor", err)
		if f != nil {
			t.Error("OpenFileFloor answered a floor")
		}
	})
	t.Run("at_the_floors_lock_file", func(t *testing.T) {
		dir := floorDir(t)
		if err := openFloor(t, dir).Close(); err != nil {
			t.Fatalf("Setup: Close = %v", err)
		}
		give(t, filepath.Join(dir, floorLockName))
		f, err := OpenFileFloor(dir)
		notPrivate(t, "OpenFileFloor", err)
		if f != nil {
			t.Error("OpenFileFloor answered a floor")
		}
	})
	t.Run("under_a_floor", func(t *testing.T) {
		dir := floorDir(t)
		f := openFloor(t, dir)
		give(t, filepath.Join(dir, floorFileName))
		if _, err := os.ReadFile(filepath.Join(dir, floorFileName)); err != nil {
			t.Fatalf("Setup: the floor's file is unreadable after the chown (%v), so the row cannot isolate the owner check", err)
		}
		if _, err := f.Load(); !errors.Is(err, ErrFloorFailed) {
			t.Errorf("Load = %v, want ErrFloorFailed", err)
		}
	})
}
