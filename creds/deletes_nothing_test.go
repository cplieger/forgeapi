//go:build !windows

package creds

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTheStoreStartsEmptyAndDeletesNothing(t *testing.T) {
	dir := privateDir(t)
	oldLineDir(t, dir)
	if err := os.WriteFile(filepath.Join(dir, "sub", "inside.txt"), []byte("kept"), 0o600); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	keptSub := entriesOf(t, filepath.Join(dir, "sub"))
	kept := entriesOf(t, dir)

	s := openStore(t, dir, WithOldRecordDir(dir))
	if _, present := s.OldRecordFile(); !present {
		t.Error("the earlier release's file is not reported")
	}
	if keys, err := s.Keys(); err != nil || len(keys) != 0 {
		t.Errorf("Keys = %v, %v, want none", keys, err)
	}
	snap := snapshotOf(t, openReader(t, dir))
	for _, key := range []string{"github", "gitlab"} {
		if e := mustLoad(t, s, key); e.Present || e.AbsentAt != 0 {
			t.Errorf("Load(%q) = present %v at %d, want never held", key, e.Present, e.AbsentAt)
		}
		if e := snap.Load(key); e.Present || e.AbsentAt != 0 {
			t.Errorf("the reader's Load(%q) = present %v at %d, want never held", key, e.Present, e.AbsentAt)
		}
	}

	made := mustCreate(t, s, "github", 0, storeRecord(t, "new-token"))
	now, ok, err := s.Replace("github", made, withSettings(t, made, `{"slot":2}`))
	if err != nil || !ok {
		t.Fatalf("Replace = %v, %v", ok, err)
	}
	if ok, err := s.Remove("github", now); err != nil || !ok {
		t.Fatalf("Remove = %v, %v", ok, err)
	}
	if err := s.Sync(); err != nil {
		t.Fatalf("Sync = %v", err)
	}
	closeStore(t, s)
	if err := ResetFileStore(dir, nil); err != nil {
		t.Fatalf("ResetFileStore = %v", err)
	}
	r := openReader(t, dir)
	if snap := snapshotOf(t, r); snap.Keys() != nil {
		t.Errorf("the reader answers %v after the reset, want none", snap.Keys())
	}
	if err := r.Close(); err != nil {
		t.Fatalf("Close = %v", err)
	}

	assertEntriesKept(t, dir, kept)
	assertInfosKept(t, filepath.Join(dir, "sub"), keptSub)
	created := map[string]bool{fileName: true, "credentials.sealed.lock": true}
	for name := range entriesOf(t, dir) {
		if _, was := kept[name]; !was && !created[name] {
			t.Errorf("the directory holds %s, which the store does not create", name)
		}
	}
}
