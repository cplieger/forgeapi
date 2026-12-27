package creds

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
)

func TestAHoldWaitsForTheRefreshInFlight(t *testing.T) {
	f, arrived, release := blocking(t, answerJSON(http.StatusOK, rotation("bearer")))
	s := saveDue(t, f, nil, nil)
	done := make(chan struct{})
	go func() { defer close(done); _, _ = s.src.Token(context.Background()) }()
	<-arrived
	short, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancel()
	if _, err := s.custody.Hold(short, "k"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Hold during a refresh under a short context = %v, want its deadline", err)
	}
	release()
	free, err := s.custody.Hold(t.Context(), "k")
	if err != nil {
		t.Fatalf("Hold = %v", err)
	}
	defer free()
	if r := s.Saved(t, "k"); r.Token.Reveal() != "access-2" {
		t.Errorf("the held row reads %q, want the last pair the issuer gave", r.Token.Reveal())
	}
	within(t, "Token", done)
}

func TestAHoldKeepsRefreshesFromBeginning(t *testing.T) {
	f, ri := rotating(t)
	s := saveDue(t, f, nil, nil)
	free, err := s.custody.Hold(t.Context(), "k")
	if err != nil {
		t.Fatalf("Hold = %v", err)
	}
	short, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancel()
	if _, err := s.src.Token(short); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a due Token during a hold = %v, want its deadline", err)
	}
	if rotated, _ := ri.counts(); rotated != 0 {
		t.Errorf("the issuer rotated %d times during the hold, want none", rotated)
	}
	good := dueRecord(t, s.conn, s.opts)
	good.Expiry = time.Now().Add(time.Hour)
	made := s.Seed(t, "k", good)
	if tok, err := mustSource(t, s.conn, s.custody, "k", made.Binding, s.opts).Token(t.Context()); err != nil || tok != "access-1" {
		t.Errorf("a good Token during a hold = %q, %v, want it answered at once", tok, err)
	}
	free()
	free()
	again, err := s.custody.Hold(t.Context(), "k")
	if err != nil {
		t.Fatalf("Hold after the release = %v", err)
	}
	again()
	if _, err := s.custody.Hold(t.Context(), ""); !errors.Is(err, ErrRecordInvalid) {
		t.Errorf("Hold of no key = %v, want ErrRecordInvalid", err)
	}
}

func TestAHoldSavesWhatARefreshLeftUnsaved(t *testing.T) {
	f, _ := rotating(t)
	s := saveDue(t, f, nil, nil)
	s.failSecond(func(func() bool) (bool, error) { return false, errDisk })
	if _, err := s.src.Token(t.Context()); codeOf(err) != forgeapi.CodeStoreFailed {
		t.Fatalf("Setup: Token = %v, want the pair unsaved", err)
	}
	s.Script(func(context.Context, Stored, func() bool) (bool, error) { return false, errDisk })
	if _, err := s.custody.Hold(t.Context(), "k"); !errors.Is(err, errDisk) {
		t.Errorf("Hold over a store that does not save = %v, want its error", err)
	}
	s.Script(nil)
	free, err := s.custody.Hold(t.Context(), "k")
	if err != nil {
		t.Fatalf("Hold once the store saves = %v: a failed Hold kept the key", err)
	}
	free()
	if r := s.Saved(t, "k"); r.Token.Reveal() != "access-n" {
		t.Errorf("the held row reads %q, want the new pair saved", r.Token.Reveal())
	}
}

func TestShutdownWaitsForTheRefreshAndRefusesTheNext(t *testing.T) {
	f, arrived, release := blocking(t, answerJSON(http.StatusOK, rotation("bearer")))
	s := saveDue(t, f, nil, nil)
	done := make(chan struct{})
	go func() { defer close(done); _, _ = s.src.Token(context.Background()) }()
	<-arrived
	waiting := make(chan error, 1)
	go func() { _, err := s.custody.Hold(context.Background(), "k"); waiting <- err }()
	short, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if err := s.custody.Shutdown(short); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Shutdown during a refresh under a short context = %v, want its deadline", err)
	}
	if _, err := s.src.Token(t.Context()); codeOf(err) != forgeapi.CodeStoreFailed || !errors.Is(err, ErrClosed) {
		t.Errorf("Token after Shutdown = %v, want CodeStoreFailed reaching ErrClosed", err)
	}
	release()
	within(t, "Token", done)
	if err := <-waiting; !errors.Is(err, ErrClosed) {
		t.Errorf("a Hold that waited through Shutdown = %v, want ErrClosed", err)
	}
	if err := s.custody.Shutdown(t.Context()); err != nil {
		t.Errorf("Shutdown once the refresh ended = %v, want nil", err)
	}
	if r := s.Saved(t, "k"); r.Token.Reveal() != "access-2" {
		t.Errorf("the record holds %q, want the pair of the refresh Shutdown waited for", r.Token.Reveal())
	}
	if n := len(f.requests()); n != 1 {
		t.Errorf("the issuer saw %d request(s), want one", n)
	}
}

func TestShutdownSavesWhatARefreshLeftUnsaved(t *testing.T) {
	f, _ := rotating(t)
	s := saveDue(t, f, nil, nil)
	s.failSecond(func(func() bool) (bool, error) { return false, errDisk })
	if _, err := s.src.Token(t.Context()); codeOf(err) != forgeapi.CodeStoreFailed {
		t.Fatalf("Setup: Token = %v, want the pair unsaved", err)
	}
	s.Script(func(context.Context, Stored, func() bool) (bool, error) { return false, errDisk })
	if err := s.custody.Shutdown(t.Context()); !errors.Is(err, errDisk) {
		t.Errorf("Shutdown over a store that does not save = %v, want its error", err)
	}
	s.Script(nil)
	if err := s.custody.Shutdown(t.Context()); err != nil {
		t.Errorf("the second Shutdown = %v, want the pair saved", err)
	}
	if r := s.Saved(t, "k"); r.Token.Reveal() != "access-n" {
		t.Errorf("the record holds %q, want the new pair", r.Token.Reveal())
	}
}
