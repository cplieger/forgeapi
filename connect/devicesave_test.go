package connect

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/go/masked"
)

// scriptedStore answers its next Create as create says, then passes every
// later one to the inner store, and refuses LoadSettled with loadErr while
// it is set. It counts every Create that reached the inner store.
type scriptedStore struct {
	creds.Store
	s *script
}

type script struct {
	create func(inner creds.Store, key string, absentAt uint64, rec creds.Record) (creds.Record, bool, error)
	// onLoad runs once, at the next LoadSettled, before it reads.
	onLoad  func()
	loadErr error
	written int
	mu      sync.Mutex
}

func newScriptedStore(inner creds.Store, create func(creds.Store, string, uint64, creds.Record) (creds.Record, bool, error)) *scriptedStore {
	return &scriptedStore{Store: inner, s: &script{create: create}}
}

func (s *scriptedStore) Create(key string, absentAt uint64, rec creds.Record) (creds.Record, bool, error) {
	s.s.mu.Lock()
	create := s.s.create
	s.s.create = nil
	s.s.mu.Unlock()
	if create != nil {
		return create(s.Store, key, absentAt, rec)
	}
	s.s.mu.Lock()
	s.s.written++
	s.s.mu.Unlock()
	return s.Store.Create(key, absentAt, rec)
}

func (s *scriptedStore) LoadSettled(key string) (creds.Entry, error) {
	s.s.mu.Lock()
	err, onLoad := s.s.loadErr, s.s.onLoad
	s.s.onLoad = nil
	s.s.mu.Unlock()
	if onLoad != nil {
		onLoad()
	}
	if err != nil {
		return creds.Entry{}, err
	}
	return s.Store.LoadSettled(key)
}

func (s *scriptedStore) setLoadErr(err error) {
	s.s.mu.Lock()
	defer s.s.mu.Unlock()
	s.s.loadErr = err
}

func (s *scriptedStore) setOnLoad(f func()) {
	s.s.mu.Lock()
	defer s.s.mu.Unlock()
	s.s.onLoad = f
}

func (s *scriptedStore) writes() int {
	s.s.mu.Lock()
	defer s.s.mu.Unlock()
	return s.s.written
}

func (s *scriptedStore) Deferred(e *creds.Events) creds.Store {
	return &scriptedStore{Store: s.Store.Deferred(e), s: s.s}
}

// landedUnacknowledged writes rec and answers it unacknowledged.
func landedUnacknowledged(inner creds.Store, key string, absentAt uint64, rec creds.Record) (creds.Record, bool, error) {
	saved, ok, err := inner.Create(key, absentAt, rec)
	if err != nil {
		return saved, ok, err
	}
	return saved, ok, creds.ErrNotAcknowledged
}

func readState(t *testing.T, a *approved) Device {
	t.Helper()
	dev, err := a.c.ReadDevice(person, a.d.Credential.Device)
	if err != nil {
		t.Fatalf("ReadDevice = %v", err)
	}
	return dev
}

func TestTwoSavesOfOneSignInCommitOnce(t *testing.T) {
	store := newScriptedStore(testStore(t), nil)
	a := newApproved(t, store, nil)
	var (
		wg   sync.WaitGroup
		errs [2]error
	)
	for i := range errs {
		wg.Go(func() {
			_, errs[i] = a.c.Save(t.Context(), person, a.d, a.ticket, []byte(`{"tab":`+string(rune('1'+i))+`}`))
		})
	}
	wg.Wait()
	saved, consumed := 0, 0
	for _, err := range errs {
		switch {
		case err == nil:
			saved++
		case errors.Is(err, ErrGrantConsumed):
			consumed++
		default:
			t.Errorf("Save = %v; want success or ErrGrantConsumed", err)
		}
	}
	if saved != 1 || consumed != 1 || store.writes() != 1 {
		t.Errorf("two saves: %d saved, %d consumed, %d writes; want one of each", saved, consumed, store.writes())
	}
}

func TestADeviceSaveThatWroteNothingCanBeSentAgain(t *testing.T) {
	store := newFaultStore(testStore(t), creds.ErrStorageFailed)
	a := newApproved(t, store, nil)
	_, err := a.c.Save(t.Context(), person, a.d, a.ticket, []byte(`{}`))
	if fe, ok := errors.AsType[*forgeapi.Error](err); !ok || fe.Code != forgeapi.CodeStoreFailed || !fe.Retryable {
		t.Fatalf("Save over a failing write = %v; want a retryable %s", err, forgeapi.CodeStoreFailed)
	}
	if dev := readState(t, a); dev.State != DeviceGranted {
		t.Errorf("the sign-in after a write that failed reads %v; want granted", dev.State)
	}
	if _, err := a.c.Save(t.Context(), person, a.d, a.ticket, []byte(`{"a":1}`)); err != nil {
		t.Errorf("Save once the store writes = %v; want success", err)
	}
}

func TestADeviceSaveOverALostStoreEndsTheSignIn(t *testing.T) {
	store := newFaultStore(testStore(t), creds.ErrWriterLost)
	a := newApproved(t, store, nil)
	_, err := a.c.Save(t.Context(), person, a.d, a.ticket, []byte(`{}`))
	if fe, ok := errors.AsType[*forgeapi.Error](err); !ok || fe.Code != forgeapi.CodeStoreFailed || fe.Retryable {
		t.Fatalf("Save over a lost store = %v; want a %s not retryable", err, forgeapi.CodeStoreFailed)
	}
	if dev := readState(t, a); dev.State != DeviceEnded {
		t.Errorf("the sign-in reads %v; want ended", dev.State)
	}
	if _, again := a.c.Save(t.Context(), person, a.d, a.ticket, []byte(`{}`)); !errors.Is(again, creds.ErrWriterLost) || store.writes() != 1 {
		t.Errorf("Save again = %v after %d writes; want the same refusal and no write", again, store.writes())
	}
}

func TestADeviceSaveWhoseAnswerWasLost(t *testing.T) {
	t.Run("landed", func(t *testing.T) {
		store := newScriptedStore(testStore(t), landedUnacknowledged)
		a := newApproved(t, store, nil)
		if _, err := a.c.Save(t.Context(), person, a.d, a.ticket, []byte(`{"a":1,"b":2}`)); !errors.Is(err, ErrOutcomeUnknown) {
			t.Fatalf("Save = %v; want ErrOutcomeUnknown", err)
		}
		if dev := readState(t, a); dev.State != DeviceGranted {
			t.Errorf("the sign-in reads %v; want granted until the retry decides", dev.State)
		}
		if _, err := a.c.Save(t.Context(), person, a.d, a.ticket, []byte(`{"a":2}`)); !errors.Is(err, ErrGrantConsumed) {
			t.Errorf("another request = %v; want ErrGrantConsumed", err)
		}
		if _, err := a.c.Check(t.Context(), person, a.d); !errors.Is(err, ErrGrantConsumed) {
			t.Errorf("Check while the outcome is unknown = %v; want ErrGrantConsumed", err)
		}
		e := mustLoad(t, store, "forge")
		v, err := a.c.Save(t.Context(), person, a.d, a.ticket, []byte(`{"b":2,"a":1}`))
		if err != nil || v != a.c.VersionOf(e.Record) || store.writes() != 0 {
			t.Errorf("the same request = %v, %v after %d more writes; want %v and none", v, err, store.writes(), a.c.VersionOf(e.Record))
		}
		if dev := readState(t, a); dev.State != DeviceSaved || dev.Version != v {
			t.Errorf("the sign-in reads %v %v; want saved at %v", dev.State, dev.Version, v)
		}
	})
	t.Run("not landed", func(t *testing.T) {
		store := newScriptedStore(testStore(t), func(creds.Store, string, uint64, creds.Record) (creds.Record, bool, error) {
			return creds.Record{Binding: 42}, true, creds.ErrNotAcknowledged
		})
		a := newApproved(t, store, nil)
		if _, err := a.c.Save(t.Context(), person, a.d, a.ticket, []byte(`{}`)); !errors.Is(err, ErrOutcomeUnknown) {
			t.Fatalf("Save = %v; want ErrOutcomeUnknown", err)
		}
		v, err := a.c.Save(t.Context(), person, a.d, a.ticket, []byte(`{}`))
		if err != nil || store.writes() != 1 {
			t.Fatalf("the same request = %v after %d writes; want it saved by one write", err, store.writes())
		}
		if e := mustLoad(t, store, "forge"); !e.Present || a.c.VersionOf(e.Record) != v {
			t.Errorf("the key holds %v; want the record at %v", e.Present, v)
		}
	})
	t.Run("not decided while the store cannot settle", func(t *testing.T) {
		store := newScriptedStore(testStore(t), landedUnacknowledged)
		a := newApproved(t, store, nil)
		if _, err := a.c.Save(t.Context(), person, a.d, a.ticket, []byte(`{}`)); !errors.Is(err, ErrOutcomeUnknown) {
			t.Fatalf("Save = %v; want ErrOutcomeUnknown", err)
		}
		store.setLoadErr(creds.ErrStorageFailed)
		if _, err := a.c.Save(t.Context(), person, a.d, a.ticket, []byte(`{}`)); !errors.Is(err, ErrOutcomeUnknown) {
			t.Errorf("the same request over a store that cannot settle = %v; want ErrOutcomeUnknown", err)
		}
		store.setLoadErr(nil)
		v, err := a.c.Save(t.Context(), person, a.d, a.ticket, []byte(`{}`))
		if e := mustLoad(t, store, "forge"); err != nil || v != a.c.VersionOf(e.Record) || store.writes() != 0 {
			t.Errorf("the same request once it settles = %v, %v after %d writes; want the landed version and none", v, err, store.writes())
		}
	})
	t.Run("a write naming no binding", func(t *testing.T) {
		store := newScriptedStore(testStore(t), func(creds.Store, string, uint64, creds.Record) (creds.Record, bool, error) {
			return creds.Record{}, false, errors.New("the database went away")
		})
		a := newApproved(t, store, nil)
		if _, err := a.c.Save(t.Context(), person, a.d, a.ticket, []byte(`{}`)); !errors.Is(err, ErrConnectionChanged) {
			t.Errorf("Save = %v; want ErrConnectionChanged, nothing to match a retry with", err)
		}
		if dev := readState(t, a); dev.State != DeviceEnded {
			t.Errorf("the sign-in reads %v; want ended", dev.State)
		}
	})
}

func TestADeviceSaveChecksItsTicket(t *testing.T) {
	t.Run("an expired ticket ends the sign-in", func(t *testing.T) {
		store := newScriptedStore(testStore(t), nil)
		a := newApproved(t, store, nil)
		a.c.now = func() time.Time { return time.Now().Add(ticketTTL) }
		if _, err := a.c.Save(t.Context(), person, a.d, a.ticket, []byte(`{}`)); !errors.Is(err, ErrConnectionChanged) || store.writes() != 0 {
			t.Errorf("Save = %v with %d writes; want ErrConnectionChanged and none", err, store.writes())
		}
		if dev := readState(t, a); dev.State != DeviceEnded {
			t.Errorf("the sign-in reads %v; want ended", dev.State)
		}
	})
	t.Run("a ticket that does not open", func(t *testing.T) {
		a := newApproved(t, testStore(t), nil)
		other := *a.d
		other.Credential.Device = handleID()
		if _, err := a.c.Save(t.Context(), person, &other, a.ticket, []byte(`{}`)); !errors.Is(err, ErrDeviceNotFound) {
			t.Errorf("Save under an unknown handle = %v; want ErrDeviceNotFound", err)
		}
		if _, err := a.c.Save(t.Context(), person, a.d, "", []byte(`{}`)); !errors.Is(err, ErrConnectionChanged) {
			t.Errorf("Save with no ticket = %v; want ErrConnectionChanged", err)
		}
		if dev := readState(t, a); dev.State != DeviceEnded {
			t.Errorf("the sign-in reads %v; want ended", dev.State)
		}
	})
}

func TestADeviceSaveRefusedAuthorityKeepsTheSignIn(t *testing.T) {
	store := newScriptedStore(testStore(t), nil)
	var (
		mu      sync.Mutex
		refused bool
	)
	errNoAuthority := errors.New("no save authority")
	a := newApproved(t, store, func(cfg *Config) {
		cfg.Authorize = func(context.Context, string) error {
			mu.Lock()
			defer mu.Unlock()
			if refused {
				return errNoAuthority
			}
			return nil
		}
	})
	mu.Lock()
	refused = true
	mu.Unlock()
	if _, err := a.c.Save(t.Context(), person, a.d, a.ticket, []byte(`{}`)); !errors.Is(err, errNoAuthority) || store.writes() != 0 {
		t.Errorf("Save without authority = %v with %d writes; want the hook's error and none", err, store.writes())
	}
	if dev := readState(t, a); dev.State != DeviceGranted {
		t.Errorf("the sign-in reads %v; want granted", dev.State)
	}
	mu.Lock()
	refused = false
	mu.Unlock()
	if _, err := a.c.Save(t.Context(), person, a.d, a.ticket, []byte(`{}`)); err != nil || store.writes() != 1 {
		t.Errorf("Save once authorised = %v with %d writes; want it saved by one write", err, store.writes())
	}
}

// notWritten answers rec unacknowledged under a binding it never wrote.
func notWritten(binding uint64) func(creds.Store, string, uint64, creds.Record) (creds.Record, bool, error) {
	return func(_ creds.Store, _ string, _ uint64, rec creds.Record) (creds.Record, bool, error) {
		rec.Binding = binding
		return rec, true, creds.ErrNotAcknowledged
	}
}

func TestADeviceRetryIsNotAnotherWritersRecord(t *testing.T) {
	t.Run("another binding with the same settings", func(t *testing.T) {
		store := newScriptedStore(testStore(t), notWritten(7))
		a := newApproved(t, store, nil)
		if _, err := a.c.Save(t.Context(), person, a.d, a.ticket, []byte(`{}`)); !errors.Is(err, ErrOutcomeUnknown) {
			t.Fatalf("Save = %v; want ErrOutcomeUnknown", err)
		}
		saveToken(t, store, "forge", a.d.Connection, a.w.options(), "ghp_other")
		if _, err := a.c.Save(t.Context(), person, a.d, a.ticket, []byte(`{}`)); !errors.Is(err, ErrConnectionChanged) {
			t.Errorf("the same request over another writer's record = %v; want ErrConnectionChanged", err)
		}
		if e := mustLoad(t, store, "forge"); e.Record.Token.Reveal() != "ghp_other" {
			t.Errorf("the key holds %q; want the other writer's record kept", e.Record.Token.Reveal())
		}
	})
	t.Run("the attempted binding with other settings", func(t *testing.T) {
		store := newScriptedStore(testStore(t), landedUnacknowledged)
		a := newApproved(t, store, nil)
		if _, err := a.c.Save(t.Context(), person, a.d, a.ticket, []byte(`{"a":1}`)); !errors.Is(err, ErrOutcomeUnknown) {
			t.Fatalf("Save = %v; want ErrOutcomeUnknown", err)
		}
		e := mustLoad(t, store, "forge")
		next := e.Record
		next.Settings = settingsOf(t, `{"a":2}`)
		if _, ok, err := store.Replace("forge", e.Record, next); !ok || err != nil {
			t.Fatalf("Setup: Replace = %v, %v", ok, err)
		}
		if _, err := a.c.Save(t.Context(), person, a.d, a.ticket, []byte(`{"a":1}`)); !errors.Is(err, ErrConnectionChanged) {
			t.Errorf("the same request after a settings save under its binding = %v; want ErrConnectionChanged", err)
		}
	})
}

func TestADeviceSaveWhoseStoreCouldNotReadWroteNothing(t *testing.T) {
	store := newScriptedStore(testStore(t), nil)
	var once sync.Once
	a := newApproved(t, store, func(cfg *Config) {
		cfg.Commit = func(ctx context.Context, fn func(context.Context) error) error {
			once.Do(func() { store.setLoadErr(creds.ErrStorageFailed) })
			return fn(ctx)
		}
	})
	if _, err := a.c.Save(t.Context(), person, a.d, a.ticket, []byte(`{}`)); !errors.Is(err, ErrOutcomeUnknown) {
		t.Fatalf("Save over a store that cannot read = %v; want ErrOutcomeUnknown", err)
	}
	store.setLoadErr(nil)
	if dev := readState(t, a); dev.State != DeviceGranted {
		t.Errorf("the sign-in reads %v; want granted, no write attempted", dev.State)
	}
	if _, err := a.c.Save(t.Context(), person, a.d, a.ticket, []byte(`{}`)); err != nil || store.writes() != 1 {
		t.Errorf("the same request = %v with %d writes; want it saved by one write", err, store.writes())
	}
}

// TestADeviceSaveWhoseFirstReadFailsKeepsTheSignIn fails the device save's
// read before any write: it answers a retryable store failure, never an
// unknown outcome, with nothing sent or written, and the sign-in stays
// granted for the same request sent again.
func TestADeviceSaveWhoseFirstReadFailsKeepsTheSignIn(t *testing.T) {
	store := newScriptedStore(testStore(t), nil)
	a := newApproved(t, store, nil)
	sent := len(a.f.Requests())
	store.setLoadErr(creds.ErrStorageFailed)
	_, err := a.c.Save(t.Context(), person, a.d, a.ticket, []byte(`{}`))
	fe, ok := errors.AsType[*forgeapi.Error](err)
	if !ok || fe.Code != forgeapi.CodeStoreFailed || !fe.Retryable || fe.Op != opSave || errors.Is(err, ErrOutcomeUnknown) {
		t.Fatalf("Save over a store that cannot read = %v; want a retryable store failure of %s, never an unknown outcome", err, opSave)
	}
	if store.writes() != 0 || len(a.f.Requests()) != sent {
		t.Errorf("Save wrote %d time(s) and sent %d request(s); want none", store.writes(), len(a.f.Requests())-sent)
	}
	store.setLoadErr(nil)
	if dev := readState(t, a); dev.State != DeviceGranted {
		t.Errorf("the sign-in reads %v; want granted", dev.State)
	}
	if _, err := a.c.Save(t.Context(), person, a.d, a.ticket, []byte(`{}`)); err != nil || store.writes() != 1 {
		t.Errorf("the same request = %v with %d writes; want it saved by one write", err, store.writes())
	}
}

// TestADeviceSaveAsksTheSaveAuthorityFirst refuses the save of an approved
// sign-in: it answers ErrNotAuthorized with nothing sent or written, and
// the sign-in stays granted for a principal that may save it.
func TestADeviceSaveAsksTheSaveAuthorityFirst(t *testing.T) {
	store := newScriptedStore(testStore(t), nil)
	var deny atomic.Bool
	a := newApproved(t, store, func(cfg *Config) {
		cfg.Authorize = func(context.Context, string) error {
			if deny.Load() {
				return fmt.Errorf("%w: a viewer", ErrNotAuthorized)
			}
			return nil
		}
	})
	deny.Store(true)
	sent := len(a.f.Requests())
	if _, err := a.c.Save(t.Context(), person, a.d, a.ticket, []byte(`{}`)); !errors.Is(err, ErrNotAuthorized) {
		t.Fatalf("Save = %v; want ErrNotAuthorized", err)
	}
	if store.writes() != 0 || len(a.f.Requests()) != sent {
		t.Errorf("Save wrote %d time(s) and sent %d request(s); want none", store.writes(), len(a.f.Requests())-sent)
	}
	if dev := readState(t, a); dev.State != DeviceGranted {
		t.Errorf("the sign-in reads %v; want granted", dev.State)
	}
}

func TestASignInEndedDuringItsSaveStaysEnded(t *testing.T) {
	store := testStore(t)
	saved := saveToken(t, store, "forge", deviceDraft("forge").Connection, nil, "ghp_saved")
	var (
		once sync.Once
		c    *Connector
	)
	a := newApproved(t, store, func(cfg *Config) {
		cfg.Commit = func(ctx context.Context, fn func(context.Context) error) error {
			first := false
			once.Do(func() { first = true })
			if !first {
				return fn(ctx)
			}
			if _, err := c.Remove(ctx, person, "forge", c.VersionOf(saved)); err != nil {
				t.Errorf("Remove inside the save's Commit = %v", err)
			}
			return errors.New("the consumer's lock timed out")
		}
	})
	c = a.c
	_, err := a.c.Save(t.Context(), person, a.d, a.ticket, []byte(`{}`))
	if fe, ok := errors.AsType[*forgeapi.Error](err); !ok || fe.Code != forgeapi.CodeStoreFailed {
		t.Fatalf("Save = %v; want %s", err, forgeapi.CodeStoreFailed)
	}
	if dev := readState(t, a); dev.State != DeviceEnded || !errors.Is(dev.Err, ErrConnectionChanged) {
		t.Errorf("the sign-in reads %v %v; want ended by the removal", dev.State, dev.Err)
	}
}

func TestACancelWhileARetryReadsEndsIt(t *testing.T) {
	store := newScriptedStore(testStore(t), notWritten(7))
	a := newApproved(t, store, nil)
	if _, err := a.c.Save(t.Context(), person, a.d, a.ticket, []byte(`{}`)); !errors.Is(err, ErrOutcomeUnknown) {
		t.Fatalf("Save = %v; want ErrOutcomeUnknown", err)
	}
	store.setOnLoad(func() {
		if err := a.c.CancelDevice(person, a.d.Credential.Device); err != nil {
			t.Errorf("CancelDevice = %v", err)
		}
	})
	if _, err := a.c.Save(t.Context(), person, a.d, a.ticket, []byte(`{}`)); !errors.Is(err, ErrDeviceNotFound) || store.writes() != 0 {
		t.Errorf("the retry of a sign-in cancelled under it = %v with %d writes; want ErrDeviceNotFound and none", err, store.writes())
	}
}

func TestADeviceSaveAsksTheRetargetAgain(t *testing.T) {
	store := testStore(t)
	saveToken(t, store, "forge", forgeapi.Connection{WebBaseURL: "https://ghe.example", Family: forgeapi.FamilyGitHub}, nil, "ghp_saved")
	d := deviceDraft("forge")
	d.Connection.Headers = []forgeapi.Header{{Name: "X-Gateway", Value: masked.NewSecret("gw")}}
	d.Keep.Headers = []string{"X-Gateway"}
	retarget := person
	retarget.Retarget = true
	a := newApprovedFor(t, store, nil, retarget, d)
	if _, err := a.c.Save(t.Context(), person, a.d, a.ticket, []byte(`{}`)); !errors.Is(err, ErrSecretRetarget) {
		t.Errorf("Save without the retarget's authorisation = %v; want ErrSecretRetarget", err)
	}
	if _, err := a.c.Save(t.Context(), retarget, a.d, a.ticket, []byte(`{}`)); err != nil {
		t.Errorf("Save with it = %v; want success", err)
	}
}
