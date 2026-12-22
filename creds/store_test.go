package creds

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/go/masked"
	"github.com/cplieger/go/sealed/v2"
)

func storeDir(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "credentials")
}

// privateDir makes a store directory with nothing in it.
func privateDir(t *testing.T) string {
	t.Helper()
	dir := storeDir(t)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	return dir
}

func openStore(t *testing.T, dir string, opts ...Option) *FileStore {
	t.Helper()
	s, err := OpenFileStore(dir, append([]Option{WithSealer(codecSealer())}, opts...)...)
	if err != nil {
		t.Fatalf("Setup: OpenFileStore = %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func storeRecord(t *testing.T, token string) Record {
	t.Helper()
	return Record{
		Family: forgeapi.FamilyGitHub, WebBaseURL: "https://github.com", Kind: forgeapi.CredKindStatic,
		Token: masked.NewSecret(token), Scopes: []string{"repo"}, Account: "person",
		Destination: DestinationDigest{sum: [32]byte{1}}, Settings: codecSettings(t, `{"slot":1}`),
	}
}

func mustCreate(t *testing.T, s Store, key string, absentAt uint64, rec Record) Record {
	t.Helper()
	got, ok, err := s.Create(key, absentAt, rec)
	if err != nil || !ok {
		t.Fatalf("Setup: Create(%q, %d) = %v, %v", key, absentAt, ok, err)
	}
	return got
}

func mustLoad(t *testing.T, s *FileStore, key string) Entry {
	t.Helper()
	e, err := s.Load(key)
	if err != nil {
		t.Fatalf("Setup: Load(%q) = %v", key, err)
	}
	return e
}

func fileOf(t *testing.T, dir string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, fileName))
	if err != nil {
		t.Fatalf("Setup: reading the store's file: %v", err)
	}
	return data
}

func putFile(t *testing.T, dir string, data []byte) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, fileName), data, 0o600); err != nil {
		t.Fatalf("Setup: writing the store's file: %v", err)
	}
}

func assertUnchanged(t *testing.T, dir string, want []byte) {
	t.Helper()
	if got := fileOf(t, dir); !bytes.Equal(got, want) {
		t.Error("the store's file changed")
	}
}

func TestCreateRefusesAStaleAbsentAt(t *testing.T) {
	dir := storeDir(t)
	s := openStore(t, dir)
	ticket := mustLoad(t, s, "k")
	other := mustCreate(t, s, "k", ticket.AbsentAt, storeRecord(t, "tab-two"))
	if ok, err := s.Remove("k", other); err != nil || !ok {
		t.Fatalf("Setup: Remove = %v, %v", ok, err)
	}
	before := fileOf(t, dir)

	_, ok, err := s.Create("k", ticket.AbsentAt, storeRecord(t, "tab-one"))
	if err != nil || ok {
		t.Errorf("Create at the absence the ticket saw = %v, %v, want false and no error", ok, err)
	}
	assertUnchanged(t, dir, before)
	if e := mustLoad(t, s, "k"); e.Present || e.AbsentAt != other.Binding {
		t.Errorf("Load = present %v at %d, want absent at the removed binding %d", e.Present, e.AbsentAt, other.Binding)
	}
	if _, ok, err := s.Create("k", other.Binding, storeRecord(t, "tab-one")); err != nil || !ok {
		t.Errorf("Create at the current absence = %v, %v, want true", ok, err)
	}
}

func TestATicketsAbsenceIsRefusedAfterItsOwnCreateAndARemoval(t *testing.T) {
	dir := storeDir(t)
	s := openStore(t, dir)
	ticket := mustLoad(t, s, "k")
	made := mustCreate(t, s, "k", ticket.AbsentAt, storeRecord(t, "first"))
	if ok, err := s.Remove("k", made); err != nil || !ok {
		t.Fatalf("Setup: Remove = %v, %v", ok, err)
	}
	before := fileOf(t, dir)

	if _, ok, err := s.Create("k", ticket.AbsentAt, storeRecord(t, "again")); err != nil || ok {
		t.Errorf("a second Create on a used ticket = %v, %v, want false", ok, err)
	}
	assertUnchanged(t, dir, before)
}

func TestReplaceAndRemoveRefuseARecordChangedOnlyInRevision(t *testing.T) {
	dir := storeDir(t)
	s := openStore(t, dir)
	made := mustCreate(t, s, "k", 0, storeRecord(t, "token"))
	now, ok, err := s.Replace("k", made, made)
	if err != nil || !ok || now.Revision != 2 {
		t.Fatalf("Setup: Replace = %+v, %v, %v", now, ok, err)
	}
	stale := now
	stale.Revision--
	stale.SettingsRevision = now.SettingsRevision
	before := fileOf(t, dir)

	next := now
	next.Settings = codecSettings(t, `{"slot":2}`)
	if _, ok, err := s.Replace("k", stale, next); err != nil || ok {
		t.Errorf("Replace over a stale revision = %v, %v, want false", ok, err)
	}
	if ok, err := s.Remove("k", stale); err != nil || ok {
		t.Errorf("Remove over a stale revision = %v, %v, want false", ok, err)
	}
	assertUnchanged(t, dir, before)
}

func TestReplaceWithBindingZeroDrawsANewBinding(t *testing.T) {
	s := openStore(t, storeDir(t))
	a := mustCreate(t, s, "a", 0, storeRecord(t, "a-token"))
	b := mustCreate(t, s, "b", 0, storeRecord(t, "b-token"))
	if ok, err := s.Remove("b", b); err != nil || !ok {
		t.Fatalf("Setup: Remove = %v, %v", ok, err)
	}

	next := a
	next.Binding, next.Token = 0, masked.NewSecret("another-token")
	got, ok, err := s.Replace("a", a, next)
	if err != nil || !ok {
		t.Fatalf("Replace = %v, %v", ok, err)
	}
	if got.Binding <= b.Binding || got.Binding <= a.Binding {
		t.Errorf("the new binding is %d, want above %d and the absence %d", got.Binding, a.Binding, b.Binding)
	}
	if got.Revision != 2 || got.SettingsRevision != 2 {
		t.Errorf("revisions = %d, %d, want 2, 2", got.Revision, got.SettingsRevision)
	}
	if e := mustLoad(t, s, "a"); !e.Record.Equal(&got) {
		t.Error("Load does not answer the committed record")
	}
}

func TestReplaceRefusesAForeignBinding(t *testing.T) {
	dir := storeDir(t)
	s := openStore(t, dir)
	a := mustCreate(t, s, "a", 0, storeRecord(t, "a-token"))
	b := mustCreate(t, s, "b", 0, storeRecord(t, "b-token"))
	before := fileOf(t, dir)

	next := a
	next.Binding = b.Binding
	if _, ok, err := s.Replace("a", a, next); !errors.Is(err, ErrRecordInvalid) || ok {
		t.Errorf("Replace with another record's binding = %v, %v, want ErrRecordInvalid", ok, err)
	}
	assertUnchanged(t, dir, before)
}

// TestAKeptBindingChangesOnlySettings changes each field but the ones the
// store sets alone, by reflection, under the kept binding.
func TestAKeptBindingChangesOnlySettings(t *testing.T) {
	dir := storeDir(t)
	s := openStore(t, dir)
	made := mustCreate(t, s, "k", 0, storeRecord(t, "token"))
	before := fileOf(t, dir)
	alternates := map[reflect.Type]reflect.Value{
		reflect.TypeFor[forgeapi.Family]():   reflect.ValueOf(forgeapi.FamilyGitLab),
		reflect.TypeFor[string]():            reflect.ValueOf("another"),
		reflect.TypeFor[forgeapi.CredKind](): reflect.ValueOf(forgeapi.CredKindRotatingOAuth),
		reflect.TypeFor[masked.Secret]():     reflect.ValueOf(masked.NewSecret("another")),
		reflect.TypeFor[time.Time]():         reflect.ValueOf(time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)),
		reflect.TypeFor[[]string]():          reflect.ValueOf([]string{"read"}),
		reflect.TypeFor[Usability]():         reflect.ValueOf(UsabilitySpent),
		reflect.TypeFor[DestinationDigest](): reflect.ValueOf(DestinationDigest{sum: [32]byte{2}}),
		reflect.TypeFor[[32]byte]():          reflect.ValueOf([32]byte{2}),
	}
	setByStore := []string{"Binding", "Revision", "SettingsRevision", "Settings"}
	rt := reflect.TypeFor[Record]()
	for i := range rt.NumField() {
		f := rt.Field(i)
		if slices.Contains(setByStore, f.Name) {
			continue
		}
		t.Run(f.Name, func(t *testing.T) {
			alt, ok := alternates[f.Type]
			if !ok {
				t.Fatalf("no alternate value for a %s field", f.Type)
			}
			next := made
			next.Scopes = slices.Clone(made.Scopes)
			reflect.ValueOf(&next).Elem().Field(i).Set(alt)
			if _, ok, err := s.Replace("k", made, next); !errors.Is(err, ErrRecordInvalid) || ok {
				t.Errorf("Replace changing %s under the kept binding = %v, %v, want ErrRecordInvalid", f.Name, ok, err)
			}
		})
	}
	assertUnchanged(t, dir, before)

	t.Run("settings", func(t *testing.T) {
		next := made
		next.Settings = codecSettings(t, `{"slot":2}`)
		got, ok, err := s.Replace("k", made, next)
		if err != nil || !ok {
			t.Fatalf("Replace changing Settings = %v, %v", ok, err)
		}
		if got.Binding != made.Binding || got.Revision != 2 || got.SettingsRevision != 2 || !got.Settings.Equal(next.Settings) {
			t.Errorf("committed %+v, want the kept binding, revisions 2 and the new settings", got)
		}
	})
}

func TestAPublicWriteRefusesAZeroDestination(t *testing.T) {
	dir := storeDir(t)
	s := openStore(t, dir)
	made := mustCreate(t, s, "k", 0, storeRecord(t, "token"))
	before := fileOf(t, dir)
	refusals := []struct {
		change func(*Record)
		name   string
	}{
		{func(r *Record) { r.Destination = DestinationDigest{} }, "zero_destination"},
		{func(r *Record) { r.Settings = Settings{} }, "zero_settings"},
		{func(r *Record) { r.Usability = UsabilityRefreshing }, "marked_refreshing"},
	}
	for _, c := range refusals {
		t.Run(c.name, func(t *testing.T) {
			rec := storeRecord(t, "token")
			c.change(&rec)
			if _, ok, err := s.Create("other", 0, rec); !errors.Is(err, ErrRecordInvalid) || ok {
				t.Errorf("Create = %v, %v, want ErrRecordInvalid", ok, err)
			}
			next := made
			next.Binding = 0
			c.change(&next)
			if _, ok, err := s.Replace("k", made, next); !errors.Is(err, ErrRecordInvalid) || ok {
				t.Errorf("Replace = %v, %v, want ErrRecordInvalid", ok, err)
			}
		})
	}
	t.Run("from_the_arguments_alone", func(t *testing.T) {
		closed := openStore(t, storeDir(t))
		if err := closed.Close(); err != nil {
			t.Fatalf("Setup: Close = %v", err)
		}
		for _, c := range refusals {
			rec := storeRecord(t, "token")
			c.change(&rec)
			if _, _, err := closed.Create("k", 0, rec); !errors.Is(err, ErrRecordInvalid) {
				t.Errorf("Create %s on a closed store = %v, want ErrRecordInvalid before anything is read", c.name, err)
			}
		}
	})
	t.Run("set_binding_or_revision", func(t *testing.T) {
		for _, rec := range []Record{{Binding: 1}, {Revision: 1}} {
			full := storeRecord(t, "token")
			full.Binding, full.Revision = rec.Binding, rec.Revision
			if _, ok, err := s.Create("other", 0, full); !errors.Is(err, ErrRecordInvalid) || ok {
				t.Errorf("Create with binding %d, revision %d = %v, %v, want ErrRecordInvalid", rec.Binding, rec.Revision, ok, err)
			}
		}
	})
	t.Run("invalid_key", func(t *testing.T) {
		for _, key := range []string{"", strings.Repeat("k", maxKeyBytes+1), "a\nb", "\xff"} {
			if _, ok, err := s.Create(key, 0, storeRecord(t, "token")); !errors.Is(err, ErrRecordInvalid) || ok {
				t.Errorf("Create(%q) = %v, %v, want ErrRecordInvalid", key, ok, err)
			}
			if _, err := s.Load(key); !errors.Is(err, ErrRecordInvalid) {
				t.Errorf("Load(%q) = %v, want ErrRecordInvalid", key, err)
			}
		}
	})
	assertUnchanged(t, dir, before)
}

// oldLineDir is a directory as the earlier release left it: its record file
// with two records, a sibling file and a subdirectory.
func oldLineDir(t *testing.T, dir string) map[string]os.FileInfo {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o700); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	old := `{"github":{"kind":"static","token":"ghp_old"},"gitlab":{"kind":"static","token":"glold"}}`
	for name, data := range map[string]string{oldFileName: old, "notes.txt": "kept"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600); err != nil {
			t.Fatalf("Setup: %v", err)
		}
	}
	return entriesOf(t, dir)
}

func entriesOf(t *testing.T, dir string) map[string]os.FileInfo {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	out := map[string]os.FileInfo{}
	for _, e := range ents {
		fi, err := e.Info()
		if err != nil {
			t.Fatalf("Setup: %v", err)
		}
		out[e.Name()] = fi
	}
	return out
}

func assertEntriesKept(t *testing.T, dir string, want map[string]os.FileInfo) {
	t.Helper()
	assertInfosKept(t, dir, want)
	if data, err := os.ReadFile(filepath.Join(dir, oldFileName)); err != nil || !strings.Contains(string(data), "ghp_old") {
		t.Errorf("the earlier release's file reads %q, %v", data, err)
	}
}

func assertInfosKept(t *testing.T, dir string, want map[string]os.FileInfo) {
	t.Helper()
	got := entriesOf(t, dir)
	for name, w := range want {
		g, ok := got[name]
		switch {
		case !ok:
			t.Errorf("%s is gone", name)
		case g.Mode() != w.Mode() || !g.ModTime().Equal(w.ModTime()) || g.Size() != w.Size():
			t.Errorf("%s changed: mode %v, time %v, size %d", name, g.Mode(), g.ModTime(), g.Size())
		}
	}
}

func TestAStoreStartsEmptyBesideAnOldRecordFile(t *testing.T) {
	dir := storeDir(t)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	kept := oldLineDir(t, dir)
	s := openStore(t, dir)

	if keys, err := s.Keys(); err != nil || len(keys) != 0 {
		t.Errorf("Keys = %v, %v, want none", keys, err)
	}
	for _, key := range []string{"github", "gitlab"} {
		if e := mustLoad(t, s, key); e.Present || e.AbsentAt != 0 {
			t.Errorf("Load(%q) = present %v at %d, want never held", key, e.Present, e.AbsentAt)
		}
	}
	mustCreate(t, s, "github", 0, storeRecord(t, "new-token"))
	if err := s.Close(); err != nil {
		t.Fatalf("Close = %v", err)
	}
	assertEntriesKept(t, dir, kept)
}

func TestTheOldRecordDirIsReportedAsAFact(t *testing.T) {
	t.Run("present", func(t *testing.T) {
		old := t.TempDir()
		kept := oldLineDir(t, old)
		s := openStore(t, storeDir(t), WithOldRecordDir(old))
		path, present := s.OldRecordFile()
		if want := filepath.Join(old, oldFileName); path != want || !present {
			t.Errorf("OldRecordFile = %q, %v, want %q, true", path, present, want)
		}
		made := mustCreate(t, s, "k", 0, storeRecord(t, "token"))
		if _, err := s.Remove("k", made); err != nil {
			t.Fatalf("Remove = %v", err)
		}
		if err := s.Close(); err != nil {
			t.Fatalf("Close = %v", err)
		}
		assertEntriesKept(t, old, kept)
	})
	t.Run("an_empty_dir", func(t *testing.T) {
		old := t.TempDir()
		s := openStore(t, storeDir(t), WithOldRecordDir(old))
		if path, present := s.OldRecordFile(); path != filepath.Join(old, oldFileName) || present {
			t.Errorf("OldRecordFile = %q, %v, want the path and false", path, present)
		}
	})
	t.Run("a_relative_dir", func(t *testing.T) {
		old := t.TempDir()
		oldLineDir(t, old)
		t.Chdir(old)
		s := openStore(t, storeDir(t), WithOldRecordDir("."))
		if path, present := s.OldRecordFile(); path != filepath.Join(old, oldFileName) || !present {
			t.Errorf("OldRecordFile = %q, %v, want the absolute path and true", path, present)
		}
	})
	t.Run("a_symlink_at_the_name", func(t *testing.T) {
		old := t.TempDir()
		if err := os.Symlink(filepath.Join(old, "nowhere"), filepath.Join(old, oldFileName)); err != nil {
			t.Fatalf("Setup: %v", err)
		}
		s := openStore(t, storeDir(t), WithOldRecordDir(old))
		if _, present := s.OldRecordFile(); !present {
			t.Error("a symlink at the name, dangling, is not present: it was followed")
		}
	})
	for _, opts := range []struct {
		opt  []Option
		name string
	}{{nil, "no_option"}, {[]Option{WithOldRecordDir("")}, "an_empty_name"}} {
		t.Run(opts.name, func(t *testing.T) {
			calls := 0
			was := lstatOld
			lstatOld = func(name string) (os.FileInfo, error) { calls++; return was(name) }
			t.Cleanup(func() { lstatOld = was })
			s := openStore(t, storeDir(t), opts.opt...)
			if path, present := s.OldRecordFile(); path != "" || present || calls != 0 {
				t.Errorf("OldRecordFile = %q, %v after %d stats, want \"\", false and none", path, present, calls)
			}
		})
	}
}

// rotated commits a record and then a change to it, answering the file as
// it stood between the two and the record committed last.
func rotated(t *testing.T, dir string, s *FileStore) ([]byte, Record) {
	t.Helper()
	made := mustCreate(t, s, "k", 0, storeRecord(t, "token"))
	earlier := fileOf(t, dir)
	next := made
	next.Settings = codecSettings(t, `{"slot":2}`)
	now, ok, err := s.Replace("k", made, next)
	if err != nil || !ok {
		t.Fatalf("Setup: Replace = %v, %v", ok, err)
	}
	return earlier, now
}

func assertLost(t *testing.T, s *FileStore) {
	t.Helper()
	if e, err := s.Load("k"); !errors.Is(err, ErrWriterLost) || e.Present || !e.Record.Token.IsZero() {
		t.Errorf("Load = %+v, %v, want ErrWriterLost and the zero Entry", e.Present, err)
	}
	if keys, err := s.Keys(); !errors.Is(err, ErrWriterLost) || keys != nil {
		t.Errorf("Keys = %v, %v, want ErrWriterLost", keys, err)
	}
	if _, ok, err := s.Create("j", 0, storeRecord(t, "token")); !errors.Is(err, ErrWriterLost) || ok {
		t.Errorf("Create = %v, %v, want ErrWriterLost", ok, err)
	}
}

func TestARestoredFileUnderTheWriterIsWriterLost(t *testing.T) {
	t.Run("an_earlier_copy", func(t *testing.T) {
		dir := storeDir(t)
		s := openStore(t, dir)
		earlier, now := rotated(t, dir, s)
		putFile(t, dir, earlier)
		if _, ok, err := s.Replace("k", now, now); !errors.Is(err, ErrWriterLost) || ok {
			t.Errorf("Replace = %v, %v, want ErrWriterLost", ok, err)
		}
		assertUnchanged(t, dir, earlier)
		assertLost(t, s)
	})
	t.Run("the_same_seq_another_digest", func(t *testing.T) {
		dir := storeDir(t)
		s := openStore(t, dir)
		_, _ = rotated(t, dir, s)
		st := decoded(t, codecSealer(), fileOf(t, dir))
		st.records["k"].rec.Account = "someone-else"
		same := encoded(t, codecSealer(), st)
		putFile(t, dir, same)
		if ok, err := s.Remove("k", st.records["k"].rec); !errors.Is(err, ErrWriterLost) || ok {
			t.Errorf("Remove = %v, %v, want ErrWriterLost", ok, err)
		}
		assertUnchanged(t, dir, same)
		assertLost(t, s)
	})
	t.Run("a_file_removed", func(t *testing.T) {
		dir := storeDir(t)
		s := openStore(t, dir)
		_, _ = rotated(t, dir, s)
		if err := os.Remove(filepath.Join(dir, fileName)); err != nil {
			t.Fatalf("Setup: %v", err)
		}
		assertLost(t, s)
	})
	t.Run("a_file_put_before_any_commit", func(t *testing.T) {
		dir := storeDir(t)
		other := storeDir(t)
		w := openStore(t, other)
		mustCreate(t, w, "k", 0, storeRecord(t, "token"))
		s := openStore(t, dir)
		putFile(t, dir, fileOf(t, other))
		assertLost(t, s)
	})
}

func TestTheServingInvariantRefusesARestoredRow(t *testing.T) {
	dir := storeDir(t)
	s := openStore(t, dir)
	earlier, _ := rotated(t, dir, s)
	current := fileOf(t, dir)
	putFile(t, dir, earlier)

	assertLost(t, s)
	src, err := NewStoredSource(forgeapi.Connection{WebBaseURL: "https://github.com", Family: forgeapi.FamilyGitHub}, s, "k", 1)
	if err != nil {
		t.Fatalf("Setup: NewStoredSource = %v", err)
	}
	if tok, err := src.Token(t.Context()); tok != "" || !errors.Is(err, ErrWriterLost) || codeOf(err) != forgeapi.CodeStoreFailed {
		t.Errorf("a stored source's Token = %q, %v, want no token and CodeStoreFailed carrying ErrWriterLost", tok, err)
	}
	if tok, _, err := src.StoredToken(); !tok.IsZero() || !errors.Is(err, ErrWriterLost) {
		t.Errorf("a stored source's StoredToken = %v, %v, want no token and ErrWriterLost", tok, err)
	}
	putFile(t, dir, current)
	if _, err := s.Load("k"); !errors.Is(err, ErrWriterLost) {
		t.Errorf("Load after the file was put back = %v, want ErrWriterLost latched", err)
	}
}

func TestANoFloorReopenAcceptsABackup(t *testing.T) {
	dir := storeDir(t)
	s := openStore(t, dir)
	mustCreate(t, s, "a", 0, storeRecord(t, "a-token"))
	backup, mark := fileOf(t, dir), s.Mark()
	lost := mustCreate(t, s, "b", 0, storeRecord(t, "b-token"))
	mustCreate(t, s, "c", 0, storeRecord(t, "c-token"))
	if err := s.Close(); err != nil {
		t.Fatalf("Close = %v", err)
	}
	putFile(t, dir, backup)

	r := openStore(t, dir)
	if r.Mark() != mark || r.ID() != mark.Store {
		t.Errorf("the reopened store's mark is %+v, want the backup's %+v", r.Mark(), mark)
	}
	if again := mustCreate(t, r, "d", 0, storeRecord(t, "d-token")); again.Binding != lost.Binding {
		t.Errorf("the next Create drew binding %d, want %d, the one the lost create drew", again.Binding, lost.Binding)
	}
}

func TestARelativeDirSurvivesAChdir(t *testing.T) {
	parent := t.TempDir()
	t.Chdir(parent)
	s := openStore(t, "credentials")
	made := mustCreate(t, s, "k", 0, storeRecord(t, "token"))
	t.Chdir(t.TempDir())

	next := made
	next.Settings = codecSettings(t, `{"slot":2}`)
	if _, ok, err := s.Replace("k", made, next); err != nil || !ok {
		t.Errorf("Replace after a chdir = %v, %v, want a commit", ok, err)
	}
	if _, err := os.Stat(filepath.Join(parent, "credentials", fileName)); err != nil {
		t.Errorf("the file is not in the directory opened: %v", err)
	}
}

func TestCopiesAtTheStoresBoundaries(t *testing.T) {
	s := openStore(t, storeDir(t))
	in := storeRecord(t, "token")
	in.Scopes = []string{"repo", "read"}
	made := mustCreate(t, s, "k", 0, in)
	in.Scopes[0] = "changed-input"
	if made.Scopes[0] != "repo" {
		t.Errorf("changing Create's input changed its answer to %v", made.Scopes)
	}
	made.Scopes[0] = "changed-answer"
	loaded := mustLoad(t, s, "k")
	if !slices.Equal(loaded.Record.Scopes, []string{"repo", "read"}) {
		t.Fatalf("after changing Create's input and answer, Load answers %v", loaded.Record.Scopes)
	}
	loaded.Record.Scopes[0] = "changed-load"
	again := mustLoad(t, s, "k")
	if !slices.Equal(again.Record.Scopes, []string{"repo", "read"}) {
		t.Errorf("after changing Load's answer, Load answers %v", again.Record.Scopes)
	}
	next := again.Record
	next.Binding = 0
	next.Scopes = []string{"repo"}
	replaced, ok, err := s.Replace("k", again.Record, next)
	if err != nil || !ok {
		t.Fatalf("Replace = %v, %v", ok, err)
	}
	next.Scopes[0] = "changed-next"
	if replaced.Scopes[0] != "repo" {
		t.Errorf("changing Replace's input changed its answer to %v", replaced.Scopes)
	}
	replaced.Scopes[0] = "changed-replaced"
	if got := mustLoad(t, s, "k").Record.Scopes; !slices.Equal(got, []string{"repo"}) {
		t.Errorf("after changing Replace's input and answer, Load answers %v", got)
	}
}

func TestOpenWithoutASealerIsRefused(t *testing.T) {
	for _, c := range []struct {
		opts []Option
		name string
	}{
		{nil, "no_option"},
		{[]Option{WithSealer(nil)}, "a_nil_sealer"},
		{[]Option{WithSealer(sealed.New([32]byte{}))}, "a_sealer_with_no_key"},
		{[]Option{WithSealer(codecSealer()), WithSealer(nil)}, "the_last_option_winning"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := storeDir(t)
			s, err := OpenFileStore(dir, c.opts...)
			if !errors.Is(err, ErrNoSealer) || s != nil {
				t.Errorf("OpenFileStore = %v, %v, want ErrNoSealer", s, err)
			}
			if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the directory was created: %v", err)
			}
		})
	}
}

func TestACloseEndsTheStore(t *testing.T) {
	s := openStore(t, storeDir(t))
	made := mustCreate(t, s, "k", 0, storeRecord(t, "token"))
	if err := s.Close(); err != nil {
		t.Fatalf("Close = %v", err)
	}
	if err := s.Close(); !errors.Is(err, ErrClosed) {
		t.Errorf("a second Close = %v, want ErrClosed", err)
	}
	if _, err := s.Load("k"); !errors.Is(err, ErrClosed) {
		t.Errorf("Load = %v, want ErrClosed", err)
	}
	if _, err := s.Keys(); !errors.Is(err, ErrClosed) {
		t.Errorf("Keys = %v, want ErrClosed", err)
	}
	if _, _, err := s.Create("j", 0, storeRecord(t, "token")); !errors.Is(err, ErrClosed) {
		t.Errorf("Create = %v, want ErrClosed", err)
	}
	if _, _, err := s.Replace("k", made, made); !errors.Is(err, ErrClosed) {
		t.Errorf("Replace = %v, want ErrClosed", err)
	}
	if _, err := s.Remove("k", made); !errors.Is(err, ErrClosed) {
		t.Errorf("Remove = %v, want ErrClosed", err)
	}
}

func TestAStoreReopensWhereItLeftOff(t *testing.T) {
	dir := storeDir(t)
	s := openStore(t, dir)
	made := mustCreate(t, s, "k", 0, storeRecord(t, "token"))
	id, mark := s.ID(), s.Mark()
	if mark.Seq != 1 || mark.Store != id {
		t.Errorf("the first commit's mark is %+v, want seq 1 under the store's identity", mark)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close = %v", err)
	}
	r := openStore(t, dir)
	if r.ID() != id || r.Mark() != mark || r.Scope() == s.Scope() {
		t.Error("a reopened store has another identity or mark, or the same scope")
	}
	if e := mustLoad(t, r, "k"); !e.Present || !e.Record.Equal(&made) {
		t.Error("the reopened store does not answer the committed record")
	}
}

// copyDir puts a private copy of from's store file at to.
func copyDir(t *testing.T, from, to string) {
	t.Helper()
	if err := os.Mkdir(to, 0o700); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	putFile(t, to, fileOf(t, from))
}

func TestAReplacedDirectoryIsWriterLost(t *testing.T) {
	replacements := []struct {
		put  func(t *testing.T, aside, path string)
		name string
		// reopens is whether a second writer then opens on the path.
		reopens bool
	}{
		{copyDir, "a_copy_restored_at_the_path", true},
		{func(*testing.T, string, string) {}, "nothing_put_back", true},
		{func(t *testing.T, aside, path string) {
			if err := os.Symlink(aside, path); err != nil {
				t.Fatalf("Setup: %v", err)
			}
		}, "a_symlink_to_the_moved_directory", false},
	}
	for _, c := range replacements {
		t.Run(c.name, func(t *testing.T) {
			path := storeDir(t)
			aside := path + ".aside"
			s := openStore(t, path)
			_, now := rotated(t, path, s)
			if err := os.Rename(path, aside); err != nil {
				t.Fatalf("Setup: %v", err)
			}
			c.put(t, aside, path)
			before := fileOf(t, aside)

			next := now
			next.Settings = codecSettings(t, `{"slot":3}`)
			if _, ok, err := s.Replace("k", now, next); !errors.Is(err, ErrWriterLost) || ok {
				t.Errorf("Replace = %v, %v, want ErrWriterLost", ok, err)
			}
			assertUnchanged(t, aside, before)
			assertLost(t, s)

			r, err := OpenFileStore(path, WithSealer(codecSealer()))
			switch {
			case c.reopens && err != nil:
				t.Fatalf("a second OpenFileStore on the path = %v", err)
			case !c.reopens && err == nil:
				_ = r.Close()
				t.Fatal("a second OpenFileStore through a symlink at the path opened")
			case c.reopens:
				t.Cleanup(func() { _ = r.Close() })
				if _, err := r.Keys(); err != nil {
					t.Errorf("the reopened store's Keys = %v", err)
				}
			}
		})
	}
}

func TestAWidenedDirectoryStaysServed(t *testing.T) {
	dir := storeDir(t)
	s := openStore(t, dir)
	made := mustCreate(t, s, "k", 0, storeRecord(t, "token"))
	if err := os.Chmod(dir, 0o750); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	if e, err := s.Load("k"); err != nil || !e.Present {
		t.Errorf("Load = %v, %v, want the record", e.Present, err)
	}
	if _, ok, err := s.Replace("k", made, withSettings(t, made, `{"slot":2}`)); err != nil || !ok {
		t.Errorf("Replace = %v, %v, want it saved", ok, err)
	}
}

func TestNoStoreErrorNamesItsDirectory(t *testing.T) {
	const marker = "place-only-the-caller-knows"
	refusals := []struct {
		answer   func(t *testing.T, dir string) error
		sentinel error
		name     string
	}{
		{func(t *testing.T, dir string) error {
			_, err := OpenFileStore(filepath.Join(dir, "missing-parent", "credentials"), WithSealer(codecSealer()))
			return err
		}, ErrStorageFailed, "a_missing_parent"},
		{func(t *testing.T, dir string) error {
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatalf("Setup: %v", err)
			}
			putFile(t, dir, []byte(`{"format":4}`))
			_, err := OpenFileStore(dir, WithSealer(codecSealer()))
			return err
		}, ErrFileInvalid, "a_file_that_does_not_decode"},
		{func(t *testing.T, dir string) error {
			s := openStore(t, dir)
			earlier, _ := rotated(t, dir, s)
			putFile(t, dir, earlier)
			_, err := s.Load("k")
			return err
		}, ErrWriterLost, "a_restored_file"},
		{func(t *testing.T, dir string) error {
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatalf("Setup: %v", err)
			}
			if err := os.Mkdir(filepath.Join(dir, fileName), 0o700); err != nil {
				t.Fatalf("Setup: %v", err)
			}
			_, err := OpenFileStore(dir, WithSealer(codecSealer()))
			return err
		}, ErrStorageFailed, "a_directory_at_the_file"},
	}
	for _, c := range refusals {
		t.Run(c.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), marker)
			err := c.answer(t, dir)
			if !errors.Is(err, c.sentinel) {
				t.Fatalf("got %v, want %v", err, c.sentinel)
			}
			if err.Error() != c.sentinel.Error() || strings.Contains(err.Error(), marker) {
				t.Errorf("the error reads %q, want the sentinel's text alone", err)
			}
			if _, ok := errors.AsType[*fs.PathError](err); ok {
				t.Error("the error carries a *fs.PathError, whose text names the path")
			}
		})
	}
}
