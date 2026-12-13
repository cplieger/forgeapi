//go:build unix

package creds

import (
	"errors"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/go/sealed/v2"
)

// copyValues answers into with each sealed value of its row at toKey
// replaced by the one from's row at fromKey holds in that field.
func copyValues(t *testing.T, s *sealed.Sealer, from []byte, fromKey string, into []byte, toKey string) []byte {
	t.Helper()
	src, dst := decoded(t, s, from).records[fromKey], decoded(t, s, into).records[toKey]
	for f := range fieldCount {
		if src.sealed[f] != "" && dst.sealed[f] != "" {
			into = edit(t, into, dst.sealed[f], src.sealed[f])
		}
	}
	return into
}

// assertUnopenable checks that key's record answers the sealing failure:
// Unopenable with no token, and its source refuses with CodeReconnectRequired
// and textUnopenable before any request.
func assertUnopenable(t *testing.T, f *fakeIssuer, s *FileStore, conn forgeapi.Connection, key string, binding uint64) {
	t.Helper()
	if e := mustLoad(t, s, key); !e.Present || !e.Unopenable || !e.Record.Token.IsZero() || !e.Record.Settings.IsZero() {
		t.Errorf("Load(%q) = %+v, want a present record that is Unopenable with no token or settings", key, e)
	}
	src := mustSource(t, conn, s, key, binding, issuerOptions())
	tok, err := src.Token(t.Context())
	fe, ok := errors.AsType[*forgeapi.Error](err)
	if tok != "" || !ok || fe.Code != forgeapi.CodeReconnectRequired || fe.Message != textUnopenable {
		t.Errorf("Token = %q, %v, want no token and CodeReconnectRequired with %q", tok, err, textUnopenable)
	}
	if n := len(f.requests()); n != 0 {
		t.Errorf("the issuer saw %d request(s), want none", n)
	}
}

func TestAValueSealedForOneRecordDoesNotOpenInAnother(t *testing.T) {
	s := codecSealer()
	t.Run("another_key_at_the_same_binding", func(t *testing.T) {
		f, _ := rotating(t)
		conn := connection(f.srv, forgeapi.FamilyGitLab)
		fromDir, intoDir := storeDir(t), storeDir(t)
		from, into := openStore(t, fromDir), openStore(t, intoDir)
		a := mustCreate(t, from, "a", 0, dueRecord(t, conn, issuerOptions()))
		b := mustCreate(t, into, "b", 0, dueRecord(t, conn, issuerOptions()))
		if a.Binding != b.Binding {
			t.Fatalf("Setup: bindings %d and %d, want one", a.Binding, b.Binding)
		}
		closeStore(t, from)
		closeStore(t, into)
		putFile(t, intoDir, copyValues(t, s, fileOf(t, fromDir), "a", fileOf(t, intoDir), "b"))
		assertUnopenable(t, f, openStore(t, intoDir), conn, "b", b.Binding)
	})
	t.Run("another_record_of_the_store", func(t *testing.T) {
		f, _ := rotating(t)
		conn := connection(f.srv, forgeapi.FamilyGitLab)
		dir := storeDir(t)
		w := openStore(t, dir)
		mustCreate(t, w, "a", 0, dueRecord(t, conn, issuerOptions()))
		b := mustCreate(t, w, "b", 0, dueRecord(t, conn, issuerOptions()))
		closeStore(t, w)
		data := fileOf(t, dir)
		putFile(t, dir, copyValues(t, s, data, "a", data, "b"))
		r := openStore(t, dir)
		assertUnopenable(t, f, r, conn, "b", b.Binding)
		if e := mustLoad(t, r, "a"); e.Unopenable || e.Record.Token.IsZero() {
			t.Errorf("the record the values came from stopped opening: %+v", e)
		}
	})
	t.Run("an_earlier_binding_at_the_same_key", func(t *testing.T) {
		f, _ := rotating(t)
		conn := connection(f.srv, forgeapi.FamilyGitLab)
		dir := storeDir(t)
		w := openStore(t, dir)
		first := mustCreate(t, w, "k", 0, dueRecord(t, conn, issuerOptions()))
		earlier := fileOf(t, dir)
		if ok, err := w.Remove("k", first); err != nil || !ok {
			t.Fatalf("Setup: Remove = %v, %v", ok, err)
		}
		again := mustCreate(t, w, "k", first.Binding, dueRecord(t, conn, issuerOptions()))
		closeStore(t, w)
		putFile(t, dir, copyValues(t, s, earlier, "k", fileOf(t, dir), "k"))
		assertUnopenable(t, f, openStore(t, dir), conn, "k", again.Binding)
	})
	t.Run("the_same_key_and_binding_in_another_store", func(t *testing.T) {
		f, _ := rotating(t)
		conn := connection(f.srv, forgeapi.FamilyGitLab)
		fromDir, intoDir := storeDir(t), storeDir(t)
		from, into := openStore(t, fromDir), openStore(t, intoDir)
		a := mustCreate(t, from, "k", 0, dueRecord(t, conn, issuerOptions()))
		b := mustCreate(t, into, "k", 0, dueRecord(t, conn, issuerOptions()))
		if a.Binding != b.Binding {
			t.Fatalf("Setup: bindings %d and %d, want one", a.Binding, b.Binding)
		}
		closeStore(t, from)
		closeStore(t, into)
		putFile(t, intoDir, copyValues(t, s, fileOf(t, fromDir), "k", fileOf(t, intoDir), "k"))
		assertUnopenable(t, f, openStore(t, intoDir), conn, "k", b.Binding)
	})
	t.Run("the_same_key_and_binding_before_a_reset", func(t *testing.T) {
		f, _ := rotating(t)
		conn := connection(f.srv, forgeapi.FamilyGitLab)
		dir := storeDir(t)
		w := openStore(t, dir)
		first := mustCreate(t, w, "k", 0, dueRecord(t, conn, issuerOptions()))
		closeStore(t, w)
		earlier := fileOf(t, dir)
		if err := ResetFileStore(dir, nil); err != nil {
			t.Fatalf("Setup: ResetFileStore = %v", err)
		}
		w = openStore(t, dir)
		again := mustCreate(t, w, "k", 0, dueRecord(t, conn, issuerOptions()))
		closeStore(t, w)
		if again.Binding != first.Binding {
			t.Fatalf("Setup: bindings %d and %d, want one", first.Binding, again.Binding)
		}
		putFile(t, dir, copyValues(t, s, earlier, "k", fileOf(t, dir), "k"))
		assertUnopenable(t, f, openStore(t, dir), conn, "k", again.Binding)
	})
}

// assertOpens checks that dir's records a and b load as want under s, every
// value current, and that a value of a copied into b still does not open.
func assertOpens(t *testing.T, dir string, s *sealed.Sealer, want map[string]Record) {
	t.Helper()
	assertAllCurrent(t, dir, s)
	r := openKeyed(t, dir, s)
	for key, rec := range want {
		if e := mustLoad(t, r, key); e.Unopenable || !e.Record.Equal(&rec) {
			t.Errorf("record %s = %+v, want %+v", key, e, rec)
		}
	}
	closeStore(t, r)
	data := fileOf(t, dir)
	putFile(t, dir, copyValues(t, s, data, "a", data, "b"))
	r = openKeyed(t, dir, s)
	if e := mustLoad(t, r, "b"); !e.Unopenable || !e.Record.Token.IsZero() {
		t.Errorf("a value of a re-sealed and copied into b opened: %+v", e)
	}
	closeStore(t, r)
}

func TestAReSealKeepsEachValueBoundToItsRecord(t *testing.T) {
	t.Run("rotate_key", func(t *testing.T) {
		kf := keyFile(t)
		dir := storeDir(t)
		a, b := storedPair(t, dir, kf.Sealer())
		rotate(t, kf, ResealHook(dir))
		assertOpens(t, dir, kf.Sealer(), map[string]Record{"a": a, "b": b})
	})
	t.Run("a_writers_read", func(t *testing.T) {
		kf := keyFile(t)
		dir := storeDir(t)
		a, b := storedPair(t, dir, kf.Sealer())
		rotateIdle(t, kf)
		w := openKeyed(t, dir, kf.Sealer())
		mustLoad(t, w, "a")
		mustLoad(t, w, "b")
		closeStore(t, w)
		assertOpens(t, dir, kf.Sealer(), map[string]Record{"a": a, "b": b})
	})
}

func TestARecordOpensAfterAnExportAndRestore(t *testing.T) {
	s := codecSealer()
	dir := storeDir(t)
	a, b := storedPair(t, dir, s)
	exported := fileOf(t, dir)
	w := openKeyed(t, dir, s)
	mustCreate(t, w, "c", 0, storeRecord(t, "access-c"))
	closeStore(t, w)
	t.Run("over_the_store", func(t *testing.T) {
		putFile(t, dir, exported)
		assertOpens(t, dir, s, map[string]Record{"a": a, "b": b})
	})
	t.Run("into_another_directory", func(t *testing.T) {
		other := privateDir(t)
		putFile(t, other, exported)
		assertOpens(t, other, s, map[string]Record{"a": a, "b": b})
	})
}
