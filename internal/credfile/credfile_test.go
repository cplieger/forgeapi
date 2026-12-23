package credfile

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/cplieger/go/filesafe"
)

func TestReachTextNamesEachClass(t *testing.T) {
	for _, test := range []struct {
		name  string
		reach filesafe.Reach
		want  string
	}{
		{"mode_bits", filesafe.Reach{Kind: filesafe.ReachDir, Principals: filesafe.PrincipalGroupBits | filesafe.PrincipalOtherBits}, "reachable by group bits, other bits"},
		{"list_classes", filesafe.Reach{Kind: filesafe.ReachDir, Principals: filesafe.PrincipalOwningGroup | filesafe.PrincipalEveryone}, "reachable by the owning group, everyone"},
		{"named_entries", filesafe.Reach{Kind: filesafe.ReachDir, Principals: filesafe.PrincipalNamedUser | filesafe.PrincipalNamedGroup}, "reachable by a named user, a named group"},
		{"unproven", filesafe.Reach{Kind: filesafe.ReachUnproven}, "unproven"},
		{"unproven_observed", filesafe.Reach{Kind: filesafe.ReachUnproven, Principals: filesafe.PrincipalGroupBits}, "unproven; observed group bits"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := reachText(&test.reach); got != test.want {
				t.Errorf("reachText(%v) = %q, want %q", test.reach, got, test.want)
			}
		})
	}
}

func TestAHeldOwnerOnlyDirectoryKeepsOnlyTheCreatesUnprovenReach(t *testing.T) {
	unproven := &filesafe.Reach{Kind: filesafe.ReachUnproven}
	for _, test := range []struct {
		name    string
		created *filesafe.Reach
		want    *filesafe.Reach
	}{
		{"nothing_created", nil, nil},
		{"a_grant_gone_by_the_hold", &filesafe.Reach{Kind: filesafe.ReachDir, Principals: filesafe.PrincipalGroupBits}, nil},
		{"a_mode_not_stored", unproven, unproven},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Chmod(dir, 0o700); err != nil {
				t.Fatalf("Setup: %v", err)
			}
			d, reach, err := hold(dir, test.created)
			if err != nil {
				t.Fatalf("hold = %v, want the directory", err)
			}
			t.Cleanup(func() { _ = d.Close() })
			if got := reach.r; (got == nil) != (test.want == nil) || (got != nil && *got != *test.want) {
				t.Errorf("hold's reach = %v, want %v", got, test.want)
			}
		})
	}
}

func TestReadRefusesAFileAnotherUserOwns(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("giving a file to another owner needs root")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	d, _, err := Open(dir)
	if err != nil {
		t.Fatalf("Setup: Open = %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	if _, err := d.Write("f", []byte("x"), 64); err != nil {
		t.Fatalf("Setup: Write = %v", err)
	}
	if data, found, err := d.Read(t.Context(), "f", 64); err != nil || !found || string(data) != "x" {
		t.Fatalf("Read of the own file = %q, %v, %v, want its bytes", data, found, err)
	}
	if err := os.Chown(filepath.Join(dir, "f"), 65534, 65534); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	if data, found, err := d.Read(t.Context(), "f", 64); !NotPrivate(err) || found || data != nil {
		t.Errorf("Read = %q, %v, %v, want a refusal NotPrivate reports", data, found, err)
	}
}

func TestAHoldRefusesAPathThatNamesAnotherDirectory(t *testing.T) {
	real := filepath.Join(t.TempDir(), "real")
	if err := os.Mkdir(real, 0o700); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	if d, _, err := hold(link, nil); !errors.Is(err, filesafe.ErrRaced) || d != nil {
		t.Errorf("hold of a symlink to an owned directory = %v, %v, want filesafe.ErrRaced", d, err)
	}
}

// ownDir is an owner-only directory held as Open holds it.
func ownDir(t *testing.T) *Dir {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	d, _, err := Open(dir)
	if err != nil {
		t.Fatalf("Setup: Open = %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d
}

func TestReadAnswersNoBytesOfAFileTheOwnerCheckRefuses(t *testing.T) {
	d := ownDir(t)
	if _, err := d.Write("f", []byte("x"), 64); err != nil {
		t.Fatalf("Setup: Write = %v", err)
	}
	realOpen, realCheck := openRegular, checkFile
	t.Cleanup(func() { openRegular, checkFile = realOpen, realCheck })
	var opened, checked *os.File
	offset := int64(-1)
	var seekErr error
	openRegular = func(root *os.Root, name string) (*os.File, os.FileInfo, error) {
		f, info, err := realOpen(root, name)
		opened = f
		return f, info, err
	}
	checkFile = func(f *os.File) (*filesafe.Reach, error) {
		checked = f
		offset, seekErr = f.Seek(0, io.SeekCurrent)
		return nil, fmt.Errorf("check: %w", filesafe.ErrNotOwned)
	}
	if data, found, err := d.Read(t.Context(), "f", 64); !NotPrivate(err) || found || data != nil {
		t.Errorf("Read = %q, %v, %v, want a refusal NotPrivate reports and no bytes", data, found, err)
	}
	if checked == nil || checked != opened || seekErr != nil || offset != 0 {
		t.Errorf("the owner check got %p at offset %d (%v), want the read's open descriptor %p before any read", checked, offset, seekErr, opened)
	}
}

func TestSameTellsAMoveFromAStatItCannotMake(t *testing.T) {
	held := func(t *testing.T) (*Dir, string) {
		t.Helper()
		path := filepath.Join(t.TempDir(), "d")
		d, _, err := Open(path)
		if err != nil {
			t.Fatalf("Setup: Open = %v", err)
		}
		t.Cleanup(func() { _ = d.Close() })
		return d, path
	}
	t.Run("the_held_directory", func(t *testing.T) {
		d, _ := held(t)
		if same, err := d.Same(); !same || err != nil {
			t.Errorf("Same = %v, %v, want true", same, err)
		}
	})
	t.Run("moved_aside", func(t *testing.T) {
		d, path := held(t)
		if err := os.Rename(path, path+".old"); err != nil {
			t.Fatalf("Setup: %v", err)
		}
		if same, err := d.Same(); same || err != nil {
			t.Errorf("Same with nothing at the path = %v, %v, want false with no error", same, err)
		}
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatalf("Setup: %v", err)
		}
		if same, err := d.Same(); same || err != nil {
			t.Errorf("Same with another directory at the path = %v, %v, want false with no error", same, err)
		}
	})
	t.Run("a_file_in_place_of_its_parent", func(t *testing.T) {
		d, path := held(t)
		parent := filepath.Dir(path)
		if err := os.Rename(parent, parent+".old"); err != nil {
			t.Fatalf("Setup: %v", err)
		}
		t.Cleanup(func() { _ = os.Remove(parent); _ = os.Rename(parent+".old", parent) })
		if err := os.WriteFile(parent, nil, 0o600); err != nil {
			t.Fatalf("Setup: %v", err)
		}
		if same, err := d.Same(); same || err != nil {
			t.Errorf("Same = %v, %v, want false with no error", same, err)
		}
	})
	t.Run("a_stat_it_cannot_make", func(t *testing.T) {
		d, path := held(t)
		parent := filepath.Dir(path)
		if err := os.Chmod(parent, 0); err != nil {
			t.Fatalf("Setup: %v", err)
		}
		t.Cleanup(func() { _ = os.Chmod(parent, 0o700) })
		if _, err := os.Lstat(path); err == nil {
			t.Skip("this user reads a directory its mode refuses (root): no stat of the path fails")
		}
		if same, err := d.Same(); same || !errors.Is(err, fs.ErrPermission) {
			t.Errorf("Same = %v, %v, want false with the stat's fs.ErrPermission", same, err)
		}
	})
}

func TestARaceTheRetriesDoNotOutlastIsNoProofOfAbsence(t *testing.T) {
	d := ownDir(t)
	var opens int
	real := openRegular
	openRegular = func(*os.Root, string) (*os.File, os.FileInfo, error) {
		opens++
		return nil, nil, fmt.Errorf("%w: %w", filesafe.ErrRaced, fs.ErrNotExist)
	}
	t.Cleanup(func() { openRegular = real })
	data, found, err := d.Read(t.Context(), "f", 64)
	if !errors.Is(err, filesafe.ErrRaced) || found || data != nil {
		t.Errorf("Read = %q, %v, %v, want filesafe.ErrRaced", data, found, err)
	}
	if opens != readRetries+1 {
		t.Errorf("Read opened %d times, want %d", opens, readRetries+1)
	}
}

func TestAReadOpensAgainAfterARacedOpen(t *testing.T) {
	d := ownDir(t)
	if _, err := d.Write("f", []byte("x"), 64); err != nil {
		t.Fatalf("Setup: Write = %v", err)
	}
	var opens int
	real := openRegular
	openRegular = func(root *os.Root, name string) (*os.File, os.FileInfo, error) {
		if opens++; opens == 1 {
			return nil, nil, fmt.Errorf("%w: renamed under the open", filesafe.ErrRaced)
		}
		return real(root, name)
	}
	t.Cleanup(func() { openRegular = real })
	if data, found, err := d.Read(t.Context(), "f", 64); err != nil || !found || string(data) != "x" || opens != 2 {
		t.Errorf("Read = %q, %v, %v after %d opens, want the file's bytes after 2", data, found, err, opens)
	}
}
