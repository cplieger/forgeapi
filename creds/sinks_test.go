//go:build !windows

package creds_test

import (
	"bytes"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/forgeapi/v3/gitcred"
	"github.com/cplieger/forgeapi/v3/internal/credtest"
	"github.com/cplieger/go/masked"
	"github.com/cplieger/go/masked/maskedtest"
	"github.com/cplieger/go/sealed/v2"
)

// The planted values a sink must never carry: a marker in the credential
// directory's path and bytes only the credential file holds.
const (
	plantedDir  = "place-only-the-caller-knows"
	plantedFile = "planted-value-only-the-file-holds"
)

// captured is a logger's lines, safe for the store's own goroutines.
type captured struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (c *captured) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.Write(p)
}

func (c *captured) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.String()
}

func (c *captured) logger() *slog.Logger { return slog.New(slog.NewTextHandler(c, nil)) }

// served is what one git get over r handed git, a person and the log.
type served struct {
	out, diag, log string
	declined       []string
}

func gitServe(t *testing.T, r *creds.ReadOnlyFileStore, host string) served {
	t.Helper()
	var got served
	logs := &captured{}
	counters := forgeapi.Counters{HelperDecline: func(reason string) { got.declined = append(got.declined, reason) }}
	h := gitcred.New(r, forgeapi.WithCounters(counters), forgeapi.WithLogger(logs.logger()))
	var out, diag bytes.Buffer
	if err := h.Serve(t.Context(), "get", strings.NewReader("protocol=https\nhost="+host+"\npath=group/repo.git\n\n"), &out, &diag); err != nil {
		t.Fatalf("Serve = %v", err)
	}
	got.out, got.diag, got.log = out.String(), diag.String(), logs.String()
	return got
}

// TestAPlantedSettingsKeyReachesNoSurface saves a record whose Settings hold
// a TLS client key and reads it back through every answer the writer, a
// reader, the record's sources and git's helper give, and the logs of each.
func TestAPlantedSettingsKeyReachesNoSurface(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "credentials")
	keyPath, sealer := credtest.KeyFile(t)
	storeLogs := &captured{}
	s := storeAt(t, dir, sealer, creds.WithLogger(storeLogs.logger()))
	conn := forgeapi.Connection{WebBaseURL: "https://forge.example", Family: forgeapi.FamilyGitLab}
	draft := credtest.Record(t, forgeapi.FamilyGitLab, conn, forgeapi.CredKindStatic)
	draft.Token, draft.Settings = masked.NewSecret(plantedToken), plantedSettings(t)

	entry, err := s.Load("k")
	if err != nil {
		t.Fatalf("Setup: Load = %v", err)
	}
	created, ok, err := s.Create("k", entry.AbsentAt, draft)
	if err != nil || !ok {
		t.Fatalf("Setup: Create = %v, %v", ok, err)
	}
	next := created
	next.Settings = mustSettings(t, `{"client_key":"`+plantedKeyBody+`","slot":2}`)
	replaced, ok, err := s.Replace("k", created, next)
	if err != nil || !ok {
		t.Fatalf("Setup: Replace = %v, %v", ok, err)
	}
	loaded, err := s.Load("k")
	if err != nil {
		t.Fatalf("Setup: Load = %v", err)
	}
	settled, err := s.LoadSettled("k")
	if err != nil {
		t.Fatalf("Setup: LoadSettled = %v", err)
	}
	r := readerAt(t, dir, keyPath)
	snap, err := r.Snapshot(t.Context())
	if err != nil {
		t.Fatalf("Setup: Snapshot = %v", err)
	}
	if !snap.Load("k").Record.Settings.Equal(replaced.Settings) {
		t.Fatal("Setup: the snapshot does not hold the planted settings, so the checks prove nothing")
	}
	src := source(t, conn, s, created.Binding)
	git := gitServe(t, r, "forge.example")
	if !strings.Contains(git.out, "password="+plantedToken) {
		t.Fatalf("Setup: git was answered %q, want the record's token", git.out)
	}

	values := map[string]any{
		"create": created, "replace": replaced, "load": loaded, "load_settled": settled, "snapshot": snap,
		"snapshot_entry": snap.Load("k"), "stored_source": src, "committed_source": src.Committed(),
	}
	for name, v := range values {
		checkPrintsNone(t, name, v, plantedKeyBody, "planted-proxy-password", plantedToken)
	}
	for name, text := range map[string]string{
		"the store's log": storeLogs.String(), "git's answer": git.out, "the helper's line": git.diag, "the helper's log": git.log,
	} {
		for _, secret := range []string{plantedKeyBody, "planted-proxy-password"} {
			if maskedtest.Leak(text, secret) {
				t.Errorf("%s shows a planted secret: %s", name, text)
			}
		}
	}
}

// failing is one way a credential directory fails, answered with the
// sentinel it answers and, where git's helper reads the store, the reader.
type failing struct {
	answer   func(t *testing.T, dir string, logger *slog.Logger) (*creds.ReadOnlyFileStore, error)
	sentinel error
	name     string
}

// putPlanted puts a file holding plantedFile where dir's credential file is.
func putPlanted(t *testing.T, dir string) {
	t.Helper()
	restore(t, dir, []byte(`{"format":4,"`+plantedFile+`":"`+plantedFile+`"}`))
}

func failings(keyPath string, sealer *sealed.Sealer) []failing {
	opts := func(logger *slog.Logger) []creds.Option {
		return []creds.Option{creds.WithSealer(sealer), creds.WithLogger(logger)}
	}
	private := func(t *testing.T, dir string) {
		t.Helper()
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatalf("Setup: %v", err)
		}
	}
	writer := func(t *testing.T, dir string, logger *slog.Logger) *creds.FileStore {
		t.Helper()
		s := storeAt(t, dir, sealer, creds.WithLogger(logger))
		credtest.Seed(t, s, "k", hostRecord(t, "forge.example", plantedToken))
		return s
	}
	return []failing{
		{func(t *testing.T, dir string, logger *slog.Logger) (*creds.ReadOnlyFileStore, error) {
			_, err := creds.OpenFileStore(filepath.Join(dir, "missing", "credentials"), opts(logger)...)
			return nil, err
		}, creds.ErrStorageFailed, "a_writer_under_a_missing_parent"},
		{func(t *testing.T, dir string, logger *slog.Logger) (*creds.ReadOnlyFileStore, error) {
			if err := os.Mkdir(dir, 0o755); err != nil {
				t.Fatalf("Setup: %v", err)
			}
			_, err := creds.OpenFileStore(dir, opts(logger)...)
			return nil, err
		}, creds.ErrDirNotPrivate, "a_writer_of_a_directory_open_to_others"},
		{func(t *testing.T, dir string, logger *slog.Logger) (*creds.ReadOnlyFileStore, error) {
			writer(t, dir, logger)
			r := readerAt(t, dir, keyPath)
			if err := os.Chmod(dir, 0o705); err != nil {
				t.Fatalf("Setup: %v", err)
			}
			_, err := r.Snapshot(t.Context())
			return r, err
		}, creds.ErrDirNotPrivate, "a_reader_of_a_directory_opened_to_others"},
		{func(t *testing.T, dir string, logger *slog.Logger) (*creds.ReadOnlyFileStore, error) {
			private(t, dir)
			putPlanted(t, dir)
			_, err := creds.OpenFileStore(dir, opts(logger)...)
			return nil, err
		}, creds.ErrFileInvalid, "a_writer_of_a_file_that_does_not_decode"},
		{func(t *testing.T, dir string, logger *slog.Logger) (*creds.ReadOnlyFileStore, error) {
			writer(t, dir, logger)
			r := readerAt(t, dir, keyPath)
			putPlanted(t, dir)
			_, err := r.Snapshot(t.Context())
			return r, err
		}, creds.ErrFileInvalid, "a_reader_of_a_file_that_does_not_decode"},
		{func(t *testing.T, dir string, logger *slog.Logger) (*creds.ReadOnlyFileStore, error) {
			s := writer(t, dir, logger)
			earlier := fileAt(t, dir)
			entry, err := s.Load("k")
			if err != nil {
				t.Fatalf("Setup: Load = %v", err)
			}
			next := entry.Record
			next.Settings = mustSettings(t, `{"slot":2}`)
			if _, ok, err := s.Replace("k", entry.Record, next); err != nil || !ok {
				t.Fatalf("Setup: Replace = %v, %v", ok, err)
			}
			restore(t, dir, earlier)
			_, err = s.Load("k")
			return nil, err
		}, creds.ErrWriterLost, "a_writer_whose_file_was_restored"},
		{func(t *testing.T, dir string, logger *slog.Logger) (*creds.ReadOnlyFileStore, error) {
			s := writer(t, dir, logger)
			if err := os.Rename(dir, dir+"-moved"); err != nil {
				t.Fatalf("Setup: %v", err)
			}
			private(t, dir)
			_, err := s.Load("k")
			return nil, err
		}, creds.ErrWriterLost, "a_writer_whose_directory_was_replaced"},
		{func(t *testing.T, dir string, logger *slog.Logger) (*creds.ReadOnlyFileStore, error) {
			_, err := creds.OpenFileFloor(filepath.Join(dir, "missing", "floor"))
			return nil, err
		}, creds.ErrStorageFailed, "a_floor_under_a_missing_parent"},
		{func(t *testing.T, dir string, logger *slog.Logger) (*creds.ReadOnlyFileStore, error) {
			return nil, creds.ResetFileStore(filepath.Join(dir, "missing", "credentials"), nil)
		}, creds.ErrStorageFailed, "a_reset_under_a_missing_parent"},
		{func(t *testing.T, dir string, logger *slog.Logger) (*creds.ReadOnlyFileStore, error) {
			private(t, dir)
			putPlanted(t, dir)
			_, err := creds.ResealHook(dir, opts(logger)...).Pending(t.Context(), sealed.ResealInput{Sealer: sealer, Before: sealer})
			return nil, err
		}, creds.ErrFileInvalid, "a_reseal_count_over_a_file_that_does_not_decode"},
	}
}

// TestNoStoreErrorCarriesItsDirectoryOrItsFile plants a marker in the
// credential directory's path and bytes in its file, then fails the
// directory each way a writer, a reader, a floor, a reset and the re-seal
// hook meet: each error, through every printer, the store's log and git's
// helper over a failing reader carry neither, and the helper's line and log
// name one diagnostic id.
func TestNoStoreErrorCarriesItsDirectoryOrItsFile(t *testing.T) {
	keyPath, sealer := credtest.KeyFile(t)
	for _, c := range failings(keyPath, sealer) {
		t.Run(c.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), plantedDir)
			logs := &captured{}
			r, err := c.answer(t, dir, logs.logger())
			if !errors.Is(err, c.sentinel) {
				t.Fatalf("got %v, want %v", err, c.sentinel)
			}
			if err.Error() != c.sentinel.Error() {
				t.Errorf("the error reads %q, want the sentinel's text alone", err)
			}
			rendered := renderings(t, err)
			rendered["the store's log"] = logs.String()
			if r != nil {
				git := gitServe(t, r, "forge.example")
				if len(git.declined) != 1 || git.declined[0] != "store_unreadable" || strings.Contains(git.out, "password=") {
					t.Errorf("git's helper answered %q, declining %v, want store_unreadable and no password", git.out, git.declined)
				}
				_, after, _ := strings.Cut(git.diag, "(diag_id ")
				id, _, _ := strings.Cut(after, ")")
				if id == "" || !strings.Contains(git.log, "diag_id="+id) {
					t.Errorf("the helper's line %q and log %q, want one diagnostic id in both", git.diag, git.log)
				}
				rendered["the helper's line"], rendered["the helper's log"] = git.diag, git.log
			}
			for how, got := range rendered {
				for _, planted := range []string{plantedDir, plantedFile, plantedToken} {
					if strings.Contains(got, planted) {
						t.Errorf("%s carries %q: %s", how, planted, got)
					}
				}
			}
		})
	}
}
