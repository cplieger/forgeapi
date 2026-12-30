package credstest

import (
	"bytes"
	"context"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/go/core/masked"
)

// Subject is one empty store of an app under test. [TestKeeper] needs every
// member.
type Subject struct {
	// Keeper is the app's own.
	Keeper creds.Keeper
	// Put saves a row the way the app saves a new or a changed connection.
	Put func(ctx context.Context, key string, s creds.Stored) error
	// Remove removes a row the way the app removes a connection.
	Remove func(ctx context.Context, key string) error
	// Spoil leaves the row at key without a text that opens: missing, as
	// after a restored backup, or sealed under a key the app lost.
	Spoil func(ctx context.Context, key string) error
	// FailSaves makes every later save of the store fail while reads go on, as
	// a full disk does, and ends that with false.
	FailSaves func(fail bool) error
	// Reopen closes the store and answers the Keeper of the same store opened
	// again.
	Reopen func() (creds.Keeper, error)
	// Bytes answers every byte the store has on its disk, logs included.
	Bytes func() ([]byte, error)
	// Close closes the store. It runs once, last.
	Close func() error
}

// The tokens a store must never hold in clear.
const (
	plantedToken   = "credstest-access-token-in-clear"
	plantedRefresh = "credstest-refresh-token-in-clear"
)

// TestKeeper holds an app's [creds.Keeper] to what a [creds.Custody] relies
// on, each case in a store of its own that open makes. An app runs it over the
// store it ships. No test can see that a save answered before it survives a
// power cut: that is the app's to know.
func TestKeeper(t *testing.T, open func(t *testing.T) Subject) {
	t.Helper()
	cases := map[string]func(*testing.T, *Subject){
		"a row reads back as it was saved":               readsBack,
		"an update writes the row with its binding":      updates,
		"an update leaves a row with another binding":    refusesAnotherBinding,
		"an update makes no row":                         makesNoRow,
		"one row's update leaves the others":             keepsOthers,
		"rows are there after the store is opened again": survivesReopen,
		"a row whose text does not open is still a row":  spoiledIsARow,
		"no token lies on the disk in clear":             sealsTexts,
		"changes of many rows at once are all saved":     concurrentChanges,
		"an update beside a replacement or removal":      losesToTheApp,
		"a save that failed is an error":                 failedSavesAreErrors,
		"a failed call is an error, never false":         failsAsAnError,
	}
	for name, run := range cases {
		t.Run(name, func(t *testing.T) {
			s := open(t)
			if s.Keeper == nil || s.Put == nil || s.Remove == nil || s.Spoil == nil || s.FailSaves == nil || s.Reopen == nil || s.Bytes == nil || s.Close == nil {
				t.Fatal("Setup: the Subject lacks a member; every one is needed")
			}
			run(t, &s)
		})
	}
}

// record is a rotating credential with every field an app stores set, its
// tokens ending in n.
func record(t *testing.T, n string) creds.Record {
	t.Helper()
	dest, err := creds.DigestDestination(forgeapi.Connection{WebBaseURL: "https://forge.example.com", Family: forgeapi.FamilyGitLab})
	if err != nil {
		t.Fatalf("Setup: DigestDestination = %v", err)
	}
	at := time.Date(2026, 1, 2, 3, 4, 5, 678_901_234, time.UTC)
	return creds.Record{
		Family: forgeapi.FamilyGitLab, WebBaseURL: "https://forge.example.com", Kind: forgeapi.CredKindRotatingOAuth,
		Token: masked.NewSecret(plantedToken + n), RefreshToken: masked.NewSecret(plantedRefresh + n),
		Issued: at, IssuerCreated: at.Add(-time.Second), Expiry: at.Add(2 * time.Hour), RefreshExpiry: at.Add(720 * time.Hour),
		ClientID: "client", Scopes: []string{"api", "read_user"}, Account: "pérson", Destination: dest,
		Binding: creds.NewBinding(),
	}
}

func stored(t *testing.T, rec *creds.Record) creds.Stored {
	t.Helper()
	s, err := rec.Stored()
	if err != nil {
		t.Fatalf("Setup: Stored = %v", err)
	}
	return s
}

func (s *Subject) put(t *testing.T, key string, rec *creds.Record) {
	t.Helper()
	if err := s.Put(t.Context(), key, stored(t, rec)); err != nil {
		t.Fatalf("Put(%q) = %v", key, err)
	}
}

func update(t *testing.T, k creds.Keeper, key string, rec *creds.Record, want bool) {
	t.Helper()
	if ok, err := k.Update(t.Context(), key, stored(t, rec)); err != nil || ok != want {
		t.Errorf("Update(%q) = %v, %v, want %v, nil", key, ok, err, want)
	}
}

// holds fails t where key's row is not want.
func holds(t *testing.T, k creds.Keeper, key string, want *creds.Record) {
	t.Helper()
	got, present, err := k.Load(t.Context(), key)
	if err != nil || !present {
		t.Errorf("Load(%q) = present %v, %v, want the row", key, present, err)
		return
	}
	rec, err := got.Record()
	if err != nil || !rec.Equal(want) {
		t.Errorf("Load(%q) reads as %+v, %v, want %+v", key, rec, err, *want)
	}
}

// absent fails t where k has a row at key.
func absent(t *testing.T, k creds.Keeper, key string) {
	t.Helper()
	if got, present, err := k.Load(t.Context(), key); err != nil || present {
		t.Errorf("Load(%q) = binding %d, present %v, %v, want no row", key, got.Binding, present, err)
	}
}

func readsBack(t *testing.T, s *Subject) {
	absent(t, s.Keeper, "k")
	rec := record(t, "-1")
	s.put(t, "k", &rec)
	holds(t, s.Keeper, "k", &rec)
	other := record(t, "-2")
	s.put(t, "k", &other)
	holds(t, s.Keeper, "k", &other)
	if err := s.Remove(t.Context(), "k"); err != nil {
		t.Fatalf("Remove = %v", err)
	}
	absent(t, s.Keeper, "k")
}

func updates(t *testing.T, s *Subject) {
	rec := record(t, "-1")
	s.put(t, "k", &rec)
	update(t, s.Keeper, "k", &rec, true)
	holds(t, s.Keeper, "k", &rec)
	next := record(t, "-2")
	next.Binding, next.Usability = rec.Binding, creds.UsabilityReconnectRequired
	update(t, s.Keeper, "k", &next, true)
	holds(t, s.Keeper, "k", &next)
}

func refusesAnotherBinding(t *testing.T, s *Subject) {
	rec, next := record(t, "-1"), record(t, "-2")
	s.put(t, "k", &rec)
	update(t, s.Keeper, "k", &next, false)
	holds(t, s.Keeper, "k", &rec)
}

func makesNoRow(t *testing.T, s *Subject) {
	rec := record(t, "-1")
	update(t, s.Keeper, "k", &rec, false)
	absent(t, s.Keeper, "k")
	s.put(t, "k", &rec)
	if err := s.Remove(t.Context(), "k"); err != nil {
		t.Fatalf("Remove = %v", err)
	}
	update(t, s.Keeper, "k", &rec, false)
	absent(t, s.Keeper, "k")
}

func keepsOthers(t *testing.T, s *Subject) {
	a, b := record(t, "-a"), record(t, "-b")
	s.put(t, "a", &a)
	s.put(t, "b", &b)
	next := record(t, "-2")
	next.Binding = a.Binding
	update(t, s.Keeper, "a", &next, true)
	holds(t, s.Keeper, "a", &next)
	holds(t, s.Keeper, "b", &b)
}

func survivesReopen(t *testing.T, s *Subject) {
	rec := record(t, "-1")
	s.put(t, "k", &rec)
	next := record(t, "-2")
	next.Binding = rec.Binding
	update(t, s.Keeper, "k", &next, true)
	k, err := s.Reopen()
	if err != nil {
		t.Fatalf("Reopen = %v", err)
	}
	holds(t, k, "k", &next)
	update(t, k, "k", &rec, true)
	holds(t, k, "k", &rec)
}

func spoiledIsARow(t *testing.T, s *Subject) {
	rec := record(t, "-1")
	s.put(t, "k", &rec)
	if err := s.Spoil(t.Context(), "k"); err != nil {
		t.Fatalf("Spoil = %v", err)
	}
	got, present, err := s.Keeper.Load(t.Context(), "k")
	if err != nil || !present || got.Binding != rec.Binding || !got.Text.IsZero() {
		t.Errorf("Load of a spoiled row = binding %d, text %v, present %v, %v, want binding %d, no text, true, nil",
			got.Binding, got.Text, present, err, rec.Binding)
	}
	next := record(t, "-2")
	s.put(t, "k", &next)
	holds(t, s.Keeper, "k", &next)
}

func sealsTexts(t *testing.T, s *Subject) {
	rec := record(t, "-1")
	s.put(t, "k", &rec)
	update(t, s.Keeper, "k", &rec, true)
	data, err := s.Bytes()
	if err != nil {
		t.Fatalf("Bytes = %v", err)
	}
	for _, planted := range []string{plantedToken, plantedRefresh} {
		if bytes.Contains(data, []byte(planted)) {
			t.Error("the store holds a token in clear")
		}
	}
}

// concurrentChanges updates, saves and removes rows at once, each its own: a
// store that writes all its rows together must not write back an old one.
func concurrentChanges(t *testing.T, s *Subject) {
	const each = 10
	changes := make([]func() error, 0, 3*each)
	want, gone := map[string]creds.Record{}, make([]string, 0, each)
	for i := range each {
		updated, added, removed := "updated-"+strconv.Itoa(i), "added-"+strconv.Itoa(i), "removed-"+strconv.Itoa(i)
		old, add := record(t, "-old"), record(t, "-added")
		s.put(t, updated, &old)
		s.put(t, removed, &old)
		next := old
		next.Account = "another"
		want[updated], want[added], gone = next, add, append(gone, removed)
		nextText, addText := stored(t, &next), stored(t, &add)
		changes = append(changes,
			func() error { _, err := s.Keeper.Update(t.Context(), updated, nextText); return err },
			func() error { return s.Put(t.Context(), added, addText) },
			func() error { return s.Remove(t.Context(), removed) })
	}
	var wg sync.WaitGroup
	for _, change := range changes {
		wg.Go(func() {
			if err := change(); err != nil {
				t.Errorf("a change beside others = %v", err)
			}
		})
	}
	wg.Wait()
	for key, rec := range want {
		holds(t, s.Keeper, key, &rec)
	}
	for _, key := range gone {
		absent(t, s.Keeper, key)
	}
}

// losesToTheApp runs an update of the old credential beside the app's own
// replacement or removal of its row. Whatever the order, the app's change is
// what stays: a keeper that reads the binding in one step and writes in
// another puts the old text into the new row.
func losesToTheApp(t *testing.T, s *Subject) {
	for i := range 60 {
		key, old, next := strconv.Itoa(i), record(t, "-old"), record(t, "-new")
		s.put(t, key, &old)
		text, replaced := stored(t, &old), stored(t, &next)
		change := func() error { return s.Put(t.Context(), key, replaced) }
		if i%2 == 1 {
			change = func() error { return s.Remove(t.Context(), key) }
		}
		start := make(chan struct{})
		var wg sync.WaitGroup
		var updated, changed error
		wg.Go(func() { <-start; _, updated = s.Keeper.Update(t.Context(), key, text) })
		wg.Go(func() { <-start; changed = change() })
		close(start)
		wg.Wait()
		if updated != nil || changed != nil {
			t.Errorf("Update beside the app's own change = %v, the change = %v, want nil", updated, changed)
		}
		if i%2 == 1 {
			absent(t, s.Keeper, key)
			continue
		}
		holds(t, s.Keeper, key, &next)
	}
}

// failedSavesAreErrors holds Update to answering what its save answered: a
// refresh is sent on its word that the store can save.
func failedSavesAreErrors(t *testing.T, s *Subject) {
	rec := record(t, "-1")
	s.put(t, "k", &rec)
	if err := s.FailSaves(true); err != nil {
		t.Fatalf("FailSaves(true) = %v", err)
	}
	if ok, err := s.Keeper.Update(t.Context(), "k", stored(t, &rec)); err == nil {
		t.Errorf("Update of a store that does not save = %v, nil, want an error", ok)
	}
	if err := s.FailSaves(false); err != nil {
		t.Fatalf("FailSaves(false) = %v", err)
	}
	holds(t, s.Keeper, "k", &rec)
	update(t, s.Keeper, "k", &rec, true)
}

func failsAsAnError(t *testing.T, s *Subject) {
	rec := record(t, "-1")
	s.put(t, "k", &rec)
	fails := func(how string, ctx context.Context) {
		if _, present, err := s.Keeper.Load(ctx, "k"); err == nil {
			t.Errorf("Load %s = present %v, nil, want an error", how, present)
		}
		if ok, err := s.Keeper.Update(ctx, "k", stored(t, &rec)); err == nil {
			t.Errorf("Update %s = %v, nil, want an error", how, ok)
		}
	}
	done, cancel := context.WithCancel(t.Context())
	cancel()
	fails("under a done context", done)
	if err := s.Close(); err != nil {
		t.Fatalf("Close = %v", err)
	}
	fails("of a closed store", t.Context())
}
