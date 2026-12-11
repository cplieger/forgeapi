//go:build unix

package creds

import (
	"errors"
	"os"
	"testing"
)

// swapDirectory moves the store at path aside and puts a copy of the file
// it held at snapshot time at the path, as an operator restoring a
// directory under a running writer would.
func swapDirectory(t *testing.T, path string, snapshot []byte) {
	t.Helper()
	if err := os.Rename(path, path+".aside"); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	putFile(t, path, snapshot)
}

func TestTheFloorFencesASupersededWriter(t *testing.T) {
	t.Run("the_successor_abandons_the_old_writers_step", func(t *testing.T) {
		path, fdir := storeDir(t), floorDir(t)
		old := newFaultFloor(t, fdir)
		w := openFloored(t, path, old)
		made := mustCreate(t, w, "k", 0, storeRecord(t, "token"))
		var snapshot []byte
		var successor *FileStore
		old.beforeReserve = func() { snapshot = fileOf(t, path) }
		old.beforeSettle = func() {
			swapDirectory(t, path, snapshot)
			successor = openFloored(t, path, openFloor(t, fdir))
		}

		_, ok, err := w.Replace("k", made, withSettings(t, made, `{"slot":2}`))
		if !errors.Is(err, ErrNotAcknowledged) || !errors.Is(err, ErrWriterLost) || !errors.Is(err, ErrFloorSuperseded) || !ok {
			t.Errorf("the old writer's Replace = %v, %v, want ErrNotAcknowledged carrying ErrWriterLost and ErrFloorSuperseded", ok, err)
		}
		if _, err := w.Load("k"); !errors.Is(err, ErrWriterLost) {
			t.Errorf("the old writer's next Load = %v, want ErrWriterLost", err)
		}
		fs := settledOf(t, old)
		if fs.Pending != nil || fs.Settled.Keys["k"].Revision != 1 {
			t.Errorf("the floor holds %+v, want the successor's state", fs)
		}
		if e := mustLoad(t, successor, "k"); !e.Record.Equal(&made) {
			t.Errorf("the successor's Load = %+v, want the record before the old writer's Replace", e.Record)
		}
	})
	t.Run("the_successor_commits_first", func(t *testing.T) {
		path, fdir := storeDir(t), floorDir(t)
		old := newFaultFloor(t, fdir)
		w := openFloored(t, path, old)
		made := mustCreate(t, w, "k", 0, storeRecord(t, "token"))
		var successor *FileStore
		var asideBefore []byte
		old.beforeReserve = func() {
			swapDirectory(t, path, fileOf(t, path))
			asideBefore = fileOf(t, path+".aside")
			successor = openFloored(t, path, openFloor(t, fdir))
			mustCreate(t, successor, "j", 0, storeRecord(t, "token"))
		}

		if _, ok, err := w.Replace("k", made, withSettings(t, made, `{"slot":2}`)); !errors.Is(err, ErrWriterLost) || !errors.Is(err, ErrFloorSuperseded) || ok {
			t.Errorf("the old writer's Replace = %v, %v, want ErrWriterLost carrying ErrFloorSuperseded", ok, err)
		}
		assertUnchanged(t, path+".aside", asideBefore)
		fs := settledOf(t, old)
		if fs.Pending != nil || fs.Settled.Keys["j"].Binding == 0 || fs.Settled.Keys["k"].Revision != 1 {
			t.Errorf("the floor holds %+v, want the successor's commit", fs)
		}
		if e := mustLoad(t, successor, "k"); !e.Record.Equal(&made) {
			t.Errorf("the successor's Load = %+v", e.Record)
		}
	})
}
