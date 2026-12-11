//go:build !windows

package creds_test

import (
	"bytes"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/forgeapi/v3/gitcred"
	"github.com/cplieger/forgeapi/v3/internal/credtest"
	"github.com/cplieger/go/masked"
	"github.com/cplieger/go/sealed/v2"
)

const storeFile = "credentials.sealed.json"

// hostRecord is a static GitLab token saved for host.
func hostRecord(t *testing.T, host, token string) creds.Record {
	t.Helper()
	conn := forgeapi.Connection{Family: forgeapi.FamilyGitLab, WebBaseURL: "https://" + host}
	rec := credtest.Record(t, forgeapi.FamilyGitLab, conn, forgeapi.CredKindStatic)
	rec.Token = masked.NewSecret(token)
	return rec
}

func readerAt(t *testing.T, dir string, sealer *sealed.Sealer) *creds.ReadOnlyFileStore {
	t.Helper()
	r, err := creds.OpenFileStoreReadOnly(dir, creds.WithSealer(sealer))
	if err != nil {
		t.Fatalf("Setup: OpenFileStoreReadOnly = %v", err)
	}
	t.Cleanup(func() { _ = r.Close() })
	return r
}

// readToken answers the token r's next Snapshot holds at key, "" for none.
func readToken(t *testing.T, r *creds.ReadOnlyFileStore, key string) string {
	t.Helper()
	snap, err := r.Snapshot(t.Context())
	if err != nil {
		t.Fatalf("Snapshot = %v", err)
	}
	return snap.Load(key).Record.Token.Reveal()
}

// gitGet answers what git's credential helper over r hands git for host:
// the password, or the decline it counted.
func gitGet(t *testing.T, r *creds.ReadOnlyFileStore, host string) (password, declined string) {
	t.Helper()
	counters := forgeapi.Counters{HelperDecline: func(reason string) { declined = reason }}
	h := gitcred.New(r, forgeapi.WithCounters(counters), forgeapi.WithLogger(slog.New(slog.DiscardHandler)))
	var out bytes.Buffer
	if err := h.Serve(t.Context(), "get", strings.NewReader("protocol=https\nhost="+host+"\n\n"), &out, &bytes.Buffer{}); err != nil {
		t.Fatalf("Serve = %v", err)
	}
	for line := range strings.Lines(out.String()) {
		if v, ok := strings.CutPrefix(strings.TrimSuffix(line, "\n"), "password="); ok {
			password = v
		}
	}
	return password, declined
}

func fileAt(t *testing.T, dir string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, storeFile))
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	return b
}

// restore puts b in place of dir's file as a backup restore does: a whole
// file renamed over the live one.
func restore(t *testing.T, dir string, b []byte) {
	t.Helper()
	tmp := filepath.Join(dir, "restore.tmp")
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	if err := os.Rename(tmp, filepath.Join(dir, storeFile)); err != nil {
		t.Fatalf("Setup: %v", err)
	}
}

// retarget moves key from its record cur to host, as a reconnect
// elsewhere does, and answers the new record.
func retarget(t *testing.T, s *creds.FileStore, key string, cur creds.Record, host, token string) creds.Record {
	t.Helper()
	next, ok, err := s.Replace(key, cur, hostRecord(t, host, token))
	if err != nil || !ok {
		t.Fatalf("Setup: Replace = %v, %v", ok, err)
	}
	return next
}

func TestAReaderServesARestoredRecordOnlyWhereItWasSaved(t *testing.T) {
	t.Run("with a floor", func(t *testing.T) {
		dir, sealer := filepath.Join(t.TempDir(), "credentials"), credtest.Sealer()
		floor, err := creds.OpenFileFloor(filepath.Join(t.TempDir(), "floor"))
		if err != nil {
			t.Fatalf("Setup: OpenFileFloor = %v", err)
		}
		w := storeAt(t, dir, sealer, creds.WithFloor(floor))
		before := readerAt(t, dir, sealer)
		cur := credtest.Seed(t, w, "k", hostRecord(t, "a.example", "a-token"))
		earlier := fileAt(t, dir)
		cur = retarget(t, w, "k", cur, "b.example", "b-token")
		restore(t, dir, earlier)

		after := readerAt(t, dir, sealer)
		for name, r := range map[string]*creds.ReadOnlyFileStore{"opened before": before, "opened after": after} {
			if got := readToken(t, r, "k"); got != "a-token" {
				t.Errorf("the reader %s the restore answers %q, want the restored a-token", name, got)
			}
		}
		if pw, _ := gitGet(t, after, "a.example"); pw != "a-token" {
			t.Errorf("git for a.example gets %q, want the restored a-token", pw)
		}
		if pw, declined := gitGet(t, after, "b.example"); pw != "" || declined != "unowned_origin" {
			t.Errorf("git for b.example gets %q, %q, want unowned_origin", pw, declined)
		}
		if _, ok, err := w.Replace("k", cur, hostRecord(t, "b.example", "b-token-2")); !errors.Is(err, creds.ErrWriterLost) || ok {
			t.Errorf("the writer's next Replace = %v, %v, want ErrWriterLost", ok, err)
		}
		if !bytes.Equal(fileAt(t, dir), earlier) {
			t.Error("the lost writer wrote over the restored file")
		}
		closed(t, w)
		if _, err := creds.OpenFileStore(dir, creds.WithSealer(sealer), creds.WithFloor(floor)); !errors.Is(err, creds.ErrRolledBack) {
			t.Fatalf("OpenFileStore with the floor = %v, want ErrRolledBack", err)
		}
		if got := readToken(t, after, "k"); got != "a-token" {
			t.Errorf("after the refused reopen the reader answers %q, want a-token", got)
		}
		if err := creds.ResetFileStore(dir, floor); err != nil {
			t.Fatalf("ResetFileStore = %v", err)
		}
		if got := readToken(t, after, "k"); got != "" {
			t.Errorf("after ResetFileStore the reader answers %q, want no record", got)
		}
	})
	t.Run("with no floor", func(t *testing.T) {
		dir, sealer := filepath.Join(t.TempDir(), "credentials"), credtest.Sealer()
		w := storeAt(t, dir, sealer)
		k := credtest.Seed(t, w, "k", hostRecord(t, "a.example", "a-token"))
		l := credtest.Seed(t, w, "l", hostRecord(t, "c.example", "c-token"))
		earlier := fileAt(t, dir)
		k = retarget(t, w, "k", k, "b.example", "b-token")
		retarget(t, w, "l", l, "c.example", "c-token-2")
		restore(t, dir, earlier)
		if _, ok, err := w.Replace("k", k, hostRecord(t, "b.example", "b-token-2")); !errors.Is(err, creds.ErrWriterLost) || ok {
			t.Errorf("the writer's next Replace = %v, %v, want ErrWriterLost", ok, err)
		}
		closed(t, w)

		again := storeAt(t, dir, sealer)
		r := readerAt(t, dir, sealer)
		if got := readToken(t, r, "k"); got != "a-token" {
			t.Errorf("after the reopen the reader answers %q, want the restored a-token", got)
		}
		restored, err := again.Load("k")
		if err != nil || !restored.Present {
			t.Fatalf("Load(k) = %+v, %v", restored, err)
		}
		retarget(t, again, "k", restored.Record, "b.example", "b-token-3")
		if pw, _ := gitGet(t, r, "b.example"); pw != "b-token-3" {
			t.Errorf("git for b.example gets %q, want the saved b-token-3", pw)
		}
		if pw, _ := gitGet(t, r, "c.example"); pw != "c-token" {
			t.Errorf("git for c.example gets %q, want l's restored c-token", pw)
		}
	})
}

func TestAReaderKeepsTheDirectoryItOpened(t *testing.T) {
	parent := t.TempDir()
	dir, sealer := filepath.Join(parent, "credentials"), credtest.Sealer()
	w := storeAt(t, dir, sealer)
	cur := credtest.Seed(t, w, "k", hostRecord(t, "a.example", "a-token"))
	copied := filepath.Join(parent, "copy")
	if err := os.Mkdir(copied, 0o700); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	restore(t, copied, fileAt(t, dir))
	cur = retarget(t, w, "k", cur, "b.example", "b-token")
	r1 := readerAt(t, dir, sealer)
	moved := filepath.Join(parent, "moved")
	if err := os.Rename(dir, moved); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	if err := os.Rename(copied, dir); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	movedBytes, pathBytes := fileAt(t, moved), fileAt(t, dir)

	r2 := readerAt(t, dir, sealer)
	if pw, _ := gitGet(t, r2, "a.example"); pw != "a-token" {
		t.Errorf("a reader opened after the replacement gives git %q for a.example, want the copy's a-token", pw)
	}
	if pw, _ := gitGet(t, r1, "b.example"); pw != "b-token" {
		t.Errorf("a reader opened before the replacement gives git %q for b.example, want the moved directory's b-token", pw)
	}
	if _, ok, err := w.Replace("k", cur, hostRecord(t, "b.example", "b-token-2")); !errors.Is(err, creds.ErrWriterLost) || ok {
		t.Errorf("the writer's next Replace = %v, %v, want ErrWriterLost", ok, err)
	}
	if !bytes.Equal(fileAt(t, moved), movedBytes) || !bytes.Equal(fileAt(t, dir), pathBytes) {
		t.Error("the lost writer wrote into a directory")
	}
	closed(t, w)

	again := storeAt(t, dir, sealer)
	restored, err := again.Load("k")
	if err != nil || !restored.Present {
		t.Fatalf("Load(k) = %+v, %v", restored, err)
	}
	retarget(t, again, "k", restored.Record, "b.example", "b-token-3")
	r3 := readerAt(t, dir, sealer)
	for name, r := range map[string]*creds.ReadOnlyFileStore{"r2": r2, "r3": r3} {
		if pw, _ := gitGet(t, r, "b.example"); pw != "b-token-3" {
			t.Errorf("%s gives git %q for b.example, want the reopened writer's b-token-3", name, pw)
		}
	}
	if pw, _ := gitGet(t, r1, "b.example"); pw != "b-token" {
		t.Errorf("r1 gives git %q for b.example, want the moved directory's b-token unchanged", pw)
	}
}
