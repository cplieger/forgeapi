//go:build !windows

package creds

import (
	"errors"
	"runtime"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/observe"
)

// closing starts s's Close on another goroutine and answers once Close has
// stopped admitting calls; the channel carries what Close answered.
func closing(t *testing.T, s *FileStore) chan error {
	t.Helper()
	closed := make(chan error, 1)
	go func() { closed <- s.Close() }()
	deadline := time.Now().Add(5 * time.Second)
	for !s.core.isClosing() {
		if time.Now().After(deadline) {
			t.Fatal("Close did not begin within five seconds")
		}
		time.Sleep(time.Millisecond)
	}
	return closed
}

func openUnclosed(t *testing.T, dir string) *FileStore {
	t.Helper()
	s, err := OpenFileStore(dir, WithSealer(codecSealer()))
	if err != nil {
		t.Fatalf("Setup: OpenFileStore = %v", err)
	}
	return s
}

func TestCloseDrainsAnAdmittedRefresh(t *testing.T) {
	t.Run("the_owed_write_lands_before_Close_returns", func(t *testing.T) {
		dir := storeDir(t)
		s := openUnclosed(t, dir)
		made := mustCreate(t, s, "k", 0, rotatingRecord(t, "access-1", "refresh-1"))
		f := startRefresh(t, s, "k")
		waiting := make(chan error, 1)
		go func() { waiting <- s.AwaitRefresh(t.Context(), "k") }()
		closed := closing(t, s)
		if _, err := s.Load("k"); !errors.Is(err, ErrClosed) {
			t.Errorf("Load during the drain = %v, want ErrClosed", err)
		}
		if _, err := s.Keys(); !errors.Is(err, ErrClosed) {
			t.Errorf("Keys during the drain = %v, want ErrClosed", err)
		}
		if _, _, err := s.Replace("k", made, made); !errors.Is(err, ErrClosed) {
			t.Errorf("Replace during the drain = %v, want ErrClosed", err)
		}
		if err := s.AwaitRefresh(t.Context(), "j"); !errors.Is(err, ErrClosed) {
			t.Errorf("AwaitRefresh during the drain = %v, want ErrClosed", err)
		}
		if err := s.Close(); !errors.Is(err, ErrClosed) {
			t.Errorf("a second Close = %v, want ErrClosed", err)
		}
		if runtime.GOOS == "linux" {
			if r, err := OpenFileStore(dir, WithSealer(codecSealer())); !errors.Is(err, ErrWriterHeld) {
				t.Errorf("OpenFileStore during the drain = %v, %v, want ErrWriterHeld", r, err)
			}
		}
		select {
		case err := <-closed:
			t.Fatalf("Close returned %v while a refresh was in flight", err)
		default:
		}
		if r := f.settle(t); r.err != nil || !r.ok {
			t.Errorf("the settlement during the drain = %v, %v, want it committed", r.ok, r.err)
		}
		if err := <-closed; err != nil {
			t.Errorf("Close = %v", err)
		}
		if err := <-waiting; !errors.Is(err, ErrClosed) {
			t.Errorf("AwaitRefresh waiting for the key = %v, want ErrClosed", err)
		}
		next := openStore(t, dir)
		if e := mustLoad(t, next, "k"); e.Record.Token.Reveal() != "access-2" || e.Record.Usability != UsabilityUnmarked {
			t.Errorf("the next writer reads %+v, want the settled successor", e.Record)
		}
	})
	t.Run("an_owed_write_failing_during_the_drain", func(t *testing.T) {
		dir := storeDir(t)
		s := openUnclosed(t, dir)
		mustCreate(t, s, "k", 0, rotatingRecord(t, "access-1", "refresh-1"))
		l := watchPhases(t, dir, "k")
		f := startRefresh(t, s, "k")
		closed := closing(t, s)
		l.failNext("settle", refused)
		if r := f.settle(t); !errors.Is(r.err, ErrStorageFailed) {
			t.Errorf("the settlement = %v, want ErrStorageFailed", r.err)
		}
		if err := <-closed; err != nil {
			t.Errorf("Close = %v", err)
		}
		assertPhases(t, l, "claim", "settle")
		next := openStore(t, dir)
		if e, foreign, err := ownerLoad(t, next, "k"); err != nil || !foreign || e.Record.Usability != UsabilitySpent {
			t.Errorf("the next writer's owner reads %+v, %v, %v, want the claim marked spent", e.Record, foreign, err)
		}
	})
	t.Run("an_owner_claims_nothing_once_Close_began", func(t *testing.T) {
		dir := storeDir(t)
		s := openUnclosed(t, dir)
		made := mustCreate(t, s, "k", 0, rotatingRecord(t, "access-1", "refresh-1"))
		before := fileOf(t, dir)
		c := mustAcquire(t, s, "k")
		closed := closing(t, s)
		var b observe.Batch
		if _, ok, err := s.core.claim(&b, c, &made); !errors.Is(err, ErrClosed) || ok {
			t.Errorf("claim once Close began = %v, %v, want ErrClosed", ok, err)
		}
		if _, _, err := s.core.load(&b, c); !errors.Is(err, ErrClosed) {
			t.Errorf("the owner's load once Close began = %v, want ErrClosed", err)
		}
		s.core.leave(c)
		if err := <-closed; err != nil {
			t.Errorf("Close = %v", err)
		}
		assertUnchanged(t, dir, before)
	})
}
