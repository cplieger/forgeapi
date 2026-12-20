//go:build !windows

package creds

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
)

// within runs fn on another goroutine and answers what it panicked with, nil
// for none. A call still running after five seconds fails the test: that is
// how an observer run under a lock the call holds shows.
func within(t *testing.T, fn func()) (panicked any) {
	t.Helper()
	done := make(chan any, 1)
	go func() {
		var p any
		defer func() { done <- p }()
		defer func() { p = recover() }()
		fn()
	}()
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	select {
	case p := <-done:
		return p
	case <-timer.C:
		t.Fatal("the call did not return within five seconds")
		return nil
	}
}

// openObserved opens a store with codecSealer, closed at the test's end only
// where the test passed: a failed one may have left an observer holding the
// store's lock, and Close would wait on it.
func openObserved(t *testing.T, opts ...Option) *FileStore {
	t.Helper()
	s, err := OpenFileStore(storeDir(t), append([]Option{WithSealer(codecSealer())}, opts...)...)
	if err != nil {
		t.Fatalf("Setup: OpenFileStore = %v", err)
	}
	t.Cleanup(func() {
		if !t.Failed() {
			_ = s.Close()
		}
	})
	return s
}

// storeCalls records what an observer's calls on the store answered.
type storeCalls struct {
	loaded  Entry
	loadErr error
	keys    []string
	keysErr error
	syncErr error
	mu      sync.Mutex
	ran     int
}

func (c *storeCalls) read(s *FileStore, key string) {
	e, loadErr := s.Load(key)
	keys, keysErr := s.Keys()
	syncErr := s.Sync()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ran++
	c.loaded, c.loadErr, c.keys, c.keysErr, c.syncErr = e, loadErr, keys, keysErr, syncErr
}

func (c *storeCalls) runs() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ran
}

func TestANonDurableCounterMayReadTheStore(t *testing.T) {
	var calls storeCalls
	var s *FileStore
	counters := forgeapi.Counters{NonDurableCredentialWrite: func(forgeapi.Family) { calls.read(s, "k") }}
	s = openObserved(t, WithCounters(counters), WithLogger(slog.New(slog.DiscardHandler)))
	swapPublish(t, notDurable)

	var made Record
	var ok bool
	var err error
	if p := within(t, func() { made, ok, err = s.Create("k", 0, storeRecord(t, "token")) }); p != nil {
		t.Fatalf("Create panicked: %v", p)
	}
	if err != nil || !ok {
		t.Fatalf("Create = %v, %v, want an acknowledged write", ok, err)
	}
	if n := calls.runs(); n != 1 {
		t.Errorf("the counter ran %d times, want once", n)
	}
	if calls.loadErr != nil || !calls.loaded.Present || !calls.loaded.Record.Equal(&made) {
		t.Errorf("the counter's Load = present %v, %v, want the record the Create committed", calls.loaded.Present, calls.loadErr)
	}
	if calls.keysErr != nil || len(calls.keys) != 1 || calls.keys[0] != "k" {
		t.Errorf("the counter's Keys = %v, %v, want [k]", calls.keys, calls.keysErr)
	}
	if calls.syncErr != nil {
		t.Errorf("the counter's Sync = %v, want nil", calls.syncErr)
	}
}

// readingHandler calls read before handing each record on.
type readingHandler struct {
	slog.Handler
	read func()
}

func (h readingHandler) Handle(ctx context.Context, r slog.Record) error {
	// Reads only on the durability warning, the event under test: off Linux
	// the open also warns, of the directory's unproven reach.
	if r.Level == slog.LevelWarn && r.Message == "forgeapi credential write not proved durable" {
		h.read()
	}
	return h.Handler.Handle(ctx, r)
}

func TestALogHandlerMayReadTheStore(t *testing.T) {
	var calls storeCalls
	var logged bytes.Buffer
	var s *FileStore
	h := readingHandler{Handler: slog.NewTextHandler(&logged, nil), read: func() { calls.read(s, "k") }}
	s = openObserved(t, WithLogger(slog.New(h)))
	swapPublish(t, notDurable)

	var made Record
	var err error
	if p := within(t, func() { made, _, err = s.Create("k", 0, storeRecord(t, "token")) }); p != nil || err != nil {
		t.Fatalf("Create = %v, panicked %v, want an acknowledged write", err, p)
	}
	if n := calls.runs(); n != 1 {
		t.Errorf("the handler ran %d times, want once", n)
	}
	if calls.loadErr != nil || !calls.loaded.Record.Equal(&made) {
		t.Errorf("the handler's Load = %v, want the record the Create committed", calls.loadErr)
	}
	if !strings.Contains(logged.String(), "level=WARN") {
		t.Errorf("logged %q, want the Warn line", logged.String())
	}
}

// counted counts NonDurableCredentialWrite calls and Warn lines.
type counted struct {
	mu           sync.Mutex
	writes, logs int
}

func (c *counted) add(n *int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	*n++
}

func (c *counted) now() (writes, logs int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.writes, c.logs
}

func (c *counted) open(t *testing.T) *FileStore {
	t.Helper()
	counters := forgeapi.Counters{NonDurableCredentialWrite: func(forgeapi.Family) { c.add(&c.writes) }}
	h := readingHandler{Handler: slog.NewTextHandler(io.Discard, nil), read: func() { c.add(&c.logs) }}
	s := openObserved(t, WithCounters(counters), WithLogger(slog.New(h)))
	swapPublish(t, notDurable)
	return s
}

func TestADeferredViewDeliversOnlyAtDeliver(t *testing.T) {
	var c counted
	s := c.open(t)
	var e Events
	v := s.Deferred(&e)

	made := mustCreate(t, v, "k", 0, storeRecord(t, "token"))
	next := made
	next.Settings = codecSettings(t, `{"slot":2}`)
	if _, ok, err := v.Replace("k", made, next); err != nil || !ok {
		t.Fatalf("Setup: Replace = %v, %v", ok, err)
	}
	if w, l := c.now(); w != 0 || l != 0 {
		t.Errorf("before Deliver the observers ran %d counts and %d lines, want none", w, l)
	}
	if e := mustLoad(t, s, "k"); e.Record.Revision != 2 {
		t.Errorf("the store read through itself is at revision %d, want the view's writes", e.Record.Revision)
	}
	if p := within(t, e.Deliver); p != nil {
		t.Fatalf("Deliver panicked: %v", p)
	}
	if w, l := c.now(); w != 2 || l != 1 {
		t.Errorf("Deliver ran %d counts and %d lines, want two and the one Warn line", w, l)
	}
	e.Deliver()
	if w, _ := c.now(); w != 2 {
		t.Errorf("a second Deliver ran the counts again: %d, want 2", w)
	}

	mustCreate(t, v, "later", 0, storeRecord(t, "token"))
	if w, _ := c.now(); w != 3 {
		t.Errorf("a write through the delivered view counted %d at its return, want 3", w)
	}
	mustCreate(t, s, "direct", 0, storeRecord(t, "token"))
	if w, _ := c.now(); w != 4 {
		t.Errorf("a write through the store itself counted %d at its return, want 4", w)
	}
	mustCreate(t, s.Deferred(nil), "unbatched", 0, storeRecord(t, "token"))
	if w, _ := c.now(); w != 5 {
		t.Errorf("a write through a view of no Events counted %d at its return, want 5", w)
	}
}

// recordingStore records the keys its Create is asked for.
type recordingStore struct {
	Store
	created *[]string
}

func (r recordingStore) Create(key string, absentAt uint64, rec Record) (Record, bool, error) {
	*r.created = append(*r.created, key)
	return r.Store.Create(key, absentAt, rec)
}

func (r recordingStore) Deferred(e *Events) Store {
	return recordingStore{Store: r.Store.Deferred(e), created: r.created}
}

func TestAWrapperOverridingDeferredKeepsItsOverrides(t *testing.T) {
	var c counted
	var w Store = recordingStore{Store: c.open(t), created: new([]string)}
	var e Events
	v := w.Deferred(&e)
	if _, ok, err := v.Create("k", 0, storeRecord(t, "token")); err != nil || !ok {
		t.Fatalf("Setup: Create = %v, %v", ok, err)
	}
	if got := *w.(recordingStore).created; len(got) != 1 || got[0] != "k" {
		t.Errorf("the wrapper's Create saw %v through its view, want [k]", got)
	}
	if n, _ := c.now(); n != 0 {
		t.Errorf("the view's write counted %d before Deliver, want 0", n)
	}
	e.Deliver()
	if n, _ := c.now(); n != 1 {
		t.Errorf("Deliver counted %d, want the view's write", n)
	}
}

func TestAPanickingCounterLeavesTheStoreFree(t *testing.T) {
	var once sync.Once
	counters := forgeapi.Counters{NonDurableCredentialWrite: func(forgeapi.Family) {
		once.Do(func() { panic("counter") })
	}}
	s := openObserved(t, WithCounters(counters), WithLogger(slog.New(slog.DiscardHandler)))
	swapPublish(t, notDurable)

	if p := within(t, func() { _, _, _ = s.Create("k", 0, storeRecord(t, "token")) }); p != "counter" {
		t.Fatalf("Create panicked with %v, want the counter's panic", p)
	}
	var e Entry
	var err error
	if p := within(t, func() { e, err = s.Load("k") }); p != nil || err != nil || !e.Present {
		t.Fatalf("Load after the panic = present %v, %v, panicked %v, want the committed record", e.Present, err, p)
	}
	next := e.Record
	next.Settings = codecSettings(t, `{"slot":2}`)
	var ok bool
	if p := within(t, func() { _, ok, err = s.Replace("k", e.Record, next) }); p != nil || err != nil || !ok {
		t.Errorf("Replace after the panic = %v, %v, panicked %v, want a commit", ok, err, p)
	}

	var ev Events
	v := s.Deferred(&ev)
	mustCreate(t, v, "a", 0, storeRecord(t, "token"))
	once = sync.Once{}
	if p := within(t, ev.Deliver); p != "counter" {
		t.Fatalf("Deliver panicked with %v, want the counter's panic", p)
	}
	if p := within(t, func() { _, err = s.Keys() }); p != nil || err != nil {
		t.Errorf("Keys after a panicking Deliver = %v, panicked %v, want the keys", err, p)
	}
}

func TestADeferredViewIsTheSameStore(t *testing.T) {
	s := openObserved(t)
	var e Events
	defer e.Deliver()
	v := s.Deferred(&e)
	made := mustCreate(t, v, "k", 0, storeRecord(t, "token"))
	if v.ID() != s.ID() || v.Scope() != s.Scope() {
		t.Errorf("the view's ID and Scope are %x and %x, want the store's %x and %x", v.ID(), v.Scope(), s.ID(), s.Scope())
	}
	if keys, err := v.Keys(); err != nil || len(keys) != 1 || keys[0] != "k" {
		t.Errorf("the view's Keys = %v, %v, want [k]", keys, err)
	}
	if got, err := v.LoadSettled("k"); err != nil || !got.Record.Equal(&made) {
		t.Errorf("the view's LoadSettled = %+v, %v, want the record it created", got, err)
	}
	if err := v.Sync(); err != nil {
		t.Errorf("the view's Sync = %v", err)
	}
	if err := v.AwaitRefresh(t.Context(), "k"); err != nil {
		t.Errorf("the view's AwaitRefresh = %v", err)
	}
	if ok, err := v.Remove("k", made); err != nil || !ok {
		t.Errorf("the view's Remove = %v, %v", ok, err)
	}
	if got := mustLoad(t, s, "k"); got.Present || got.AbsentAt != made.Binding {
		t.Errorf("the store after the view's Remove = %+v, want the absence at binding %d", got, made.Binding)
	}
}
