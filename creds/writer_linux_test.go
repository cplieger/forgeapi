//go:build linux

package creds

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3/internal/credfile"
	"github.com/cplieger/go/filesafe"
)

// secondWriterDir names, in a child of the test binary, the directory the
// child opens as a second writer.
const secondWriterDir = "CREDS_TEST_SECOND_WRITER_DIR"

func TestASecondWriterIsRefused(t *testing.T) {
	if dir := os.Getenv(secondWriterDir); dir != "" {
		_, err := OpenFileStore(dir, WithSealer(codecSealer()))
		fmt.Printf("verdict=%t\n", errors.Is(err, ErrWriterHeld) && errors.Is(err, filesafe.ErrLeaseHeld))
		return
	}
	dir := storeDir(t)
	s := openStore(t, dir)
	made := mustCreate(t, s, "k", 0, storeRecord(t, "token"))
	before := fileOf(t, dir)

	t.Run("in_the_same_process", func(t *testing.T) {
		r, err := OpenFileStore(dir, WithSealer(codecSealer()))
		if !errors.Is(err, ErrWriterHeld) || !errors.Is(err, filesafe.ErrLeaseHeld) || r != nil {
			t.Errorf("a second OpenFileStore = %v, %v, want ErrWriterHeld carrying ErrLeaseHeld", r, err)
		}
		if err != nil && err.Error() != ErrWriterHeld.Error() {
			t.Errorf("the error reads %q, want the sentinel's text alone", err)
		}
	})
	t.Run("in_another_process", func(t *testing.T) {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestASecondWriterIsRefused$", "-test.count=1")
		cmd.Env = append(os.Environ(), secondWriterDir+"="+dir)
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("the child = %v", err)
		}
		if !bytes.Contains(out, []byte("verdict=true\n")) {
			t.Errorf("the child's OpenFileStore was not refused as held:\n%s", out)
		}
	})
	assertUnchanged(t, dir, before)
	if e := mustLoad(t, s, "k"); !e.Record.Equal(&made) {
		t.Error("the first writer no longer answers its record")
	}
}

func TestAWriterReopensAfterClose(t *testing.T) {
	dir := storeDir(t)
	s, err := OpenFileStore(dir, WithSealer(codecSealer()))
	if err != nil {
		t.Fatalf("Setup: OpenFileStore = %v", err)
	}
	made := mustCreate(t, s, "k", 0, storeRecord(t, "token"))
	if err := s.Close(); err != nil {
		t.Fatalf("Close = %v", err)
	}
	r := openStore(t, dir)
	if e := mustLoad(t, r, "k"); !e.Record.Equal(&made) {
		t.Error("the reopened writer does not answer the committed record")
	}
}

func TestAReaderOpensBesideTheWriter(t *testing.T) {
	dir := storeDir(t)
	s := openStore(t, dir)
	made := mustCreate(t, s, "k", 0, storeRecord(t, "token"))
	r := openReader(t, dir)
	if e := snapshotOf(t, r).Load("k"); !e.Record.Equal(&made) {
		t.Errorf("the reader answers %+v, want the writer's last commit", e.Record)
	}
	if err := r.Close(); err != nil {
		t.Fatalf("Close = %v", err)
	}
	if w, err := OpenFileStore(dir, WithSealer(codecSealer())); !errors.Is(err, ErrWriterHeld) {
		t.Errorf("a second writer after the reader = %v, %v, want ErrWriterHeld: the reader took or released the lease", w, err)
	}
	next, ok, err := s.Replace("k", made, withSettings(t, made, `{"slot":2}`))
	if err != nil || !ok {
		t.Errorf("the writer's Replace beside the reader = %v, %v", ok, err)
	}
	if e := snapshotOf(t, openReader(t, dir)).Load("k"); !e.Record.Equal(&next) {
		t.Errorf("a new reader answers %+v, want the writer's Replace", e.Record)
	}
}

func TestARecreatedLockFileIsWriterLost(t *testing.T) {
	dir := storeDir(t)
	s := openStore(t, dir)
	made := mustCreate(t, s, "k", 0, storeRecord(t, "token"))
	before := fileOf(t, dir)
	lock := filepath.Join(dir, lockName)
	if err := os.Remove(lock); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	if err := os.WriteFile(lock, nil, 0o600); err != nil {
		t.Fatalf("Setup: %v", err)
	}

	next := made
	next.Settings = codecSettings(t, `{"slot":2}`)
	if _, ok, err := s.Replace("k", made, next); !errors.Is(err, ErrWriterLost) || ok {
		t.Errorf("Replace = %v, %v, want ErrWriterLost", ok, err)
	}
	if _, ok, err := s.Replace("k", made, next); !errors.Is(err, ErrWriterLost) || ok {
		t.Errorf("a later Replace = %v, %v, want ErrWriterLost", ok, err)
	}
	if err := s.Sync(); !errors.Is(err, ErrWriterLost) {
		t.Errorf("Sync = %v, want ErrWriterLost", err)
	}
	assertLost(t, s)
	assertUnchanged(t, dir, before)

	// The new lock file is free, which is why the first writer stops.
	r := openStore(t, dir)
	if e := mustLoad(t, r, "k"); !e.Record.Equal(&made) {
		t.Error("the writer on the new lock file does not answer the record")
	}
}

func TestALockFileOpenToOthersIsLeased(t *testing.T) {
	dir := privateDir(t)
	if err := os.WriteFile(filepath.Join(dir, lockName), nil, 0o600); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	if err := os.Chmod(filepath.Join(dir, lockName), 0o644); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	s, err := OpenFileStore(dir, WithSealer(codecSealer()))
	if err != nil || s == nil {
		t.Fatalf("OpenFileStore = %v, %v, want the store", s, err)
	}
	if second, err := OpenFileStore(dir, WithSealer(codecSealer())); !errors.Is(err, ErrWriterHeld) || second != nil {
		t.Errorf("a second OpenFileStore = %v, %v, want ErrWriterHeld", second, err)
	}
	closeStore(t, s)
}

func TestADirectoryOthersCanReachOpensWithOneWarning(t *testing.T) {
	const marker = "place-only-the-caller-knows"
	const warning = "forgeapi credential directory reachable by others"
	for _, test := range []struct {
		name    string
		mode    os.FileMode
		reaches []string
	}{
		// A filesystem that decodes a list names the owning group, one that
		// does not the group bits.
		{"group", 0o750, []string{`reach="reachable by group bits"`, `reach="reachable by the owning group"`}},
		{"owner_only", 0o700, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), marker)
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatalf("Setup: %v", err)
			}
			if err := os.Chmod(dir, test.mode); err != nil {
				t.Fatalf("Setup: %v", err)
			}
			var logged bytes.Buffer
			closeStore(t, openStore(t, dir, WithLogger(slog.New(slog.NewTextHandler(&logged, nil)))))
			out := logged.String()
			if strings.Contains(out, marker) {
				t.Errorf("the open logged %q, which names the directory", out)
			}
			named := len(test.reaches) == 0 || slices.ContainsFunc(test.reaches, func(r string) bool { return strings.Contains(out, r) })
			if want := min(len(test.reaches), 1); strings.Count(out, warning) != want || !named {
				t.Errorf("the open logged %q, want %d warning naming one of %q", out, want, test.reaches)
			}
		})
	}
}

func TestASymlinkLockFileIsRefused(t *testing.T) {
	dir := privateDir(t)
	target := filepath.Join(t.TempDir(), "elsewhere.lock")
	if err := os.WriteFile(target, []byte("kept"), 0o600); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	if err := os.Symlink(target, filepath.Join(dir, lockName)); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	s, err := OpenFileStore(dir, WithSealer(codecSealer()))
	if !errors.Is(err, ErrStorageFailed) || !errors.Is(err, filesafe.ErrSymlinkTarget) || s != nil {
		t.Errorf("OpenFileStore = %v, %v, want ErrStorageFailed carrying ErrSymlinkTarget", s, err)
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != "kept" {
		t.Errorf("the symlink's target reads %q, %v, want it untouched", got, err)
	}
}

func TestALockFileOfAnotherOwnerIsRefused(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("giving a file to another owner needs root")
	}
	dir := privateDir(t)
	lock := filepath.Join(dir, lockName)
	if err := os.WriteFile(lock, nil, 0o600); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	if err := os.Lchown(lock, 65534, 65534); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	s, err := OpenFileStore(dir, WithSealer(codecSealer()))
	if !errors.Is(err, ErrDirNotPrivate) || !errors.Is(err, filesafe.ErrNotOwned) || s != nil {
		t.Errorf("OpenFileStore = %v, %v, want ErrDirNotPrivate carrying ErrNotOwned", s, err)
	}
}

func TestTheLeaseDoesNotSeeAReplacedDirectory(t *testing.T) {
	path := storeDir(t)
	aside := path + ".aside"
	s := openStore(t, path)
	made := mustCreate(t, s, "k", 0, storeRecord(t, "token"))
	if err := os.Rename(path, aside); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	copyDir(t, aside, path)
	if err := os.WriteFile(filepath.Join(path, lockName), nil, 0o600); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	asideBefore, pathBefore := fileOf(t, aside), fileOf(t, path)

	r, err := OpenFileStore(path, WithSealer(codecSealer()))
	if err != nil {
		t.Fatalf("a second OpenFileStore on the replaced path = %v, want it opened", err)
	}
	t.Cleanup(func() { _ = r.Close() })
	next := made
	next.Settings = codecSettings(t, `{"slot":2}`)
	if _, ok, err := s.Replace("k", made, next); !errors.Is(err, ErrWriterLost) || ok {
		t.Errorf("the first writer's Replace = %v, %v, want ErrWriterLost", ok, err)
	}
	assertUnchanged(t, aside, asideBefore)
	assertUnchanged(t, path, pathBefore)
}

func TestTheLeaseIsTakenBeforeTheFirstRead(t *testing.T) {
	dir := storeDir(t)
	free := false
	real := readFile
	readFile = func(ctx context.Context, d *credfile.Dir, name string, maxBytes int64) ([]byte, bool, error) {
		readFile = real
		if l, err := filesafe.TryLease(filepath.Join(dir, lockName)); err == nil {
			free = true
			_ = l.Close()
		}
		return real(ctx, d, name, maxBytes)
	}
	t.Cleanup(func() { readFile = real })
	openStore(t, dir)
	if free {
		t.Error("the lock file was free at the store's first read")
	}
}
