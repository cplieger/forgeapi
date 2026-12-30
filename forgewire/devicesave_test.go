package forgewire

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
	"github.com/cplieger/go/core/masked"
)

func readState(t *testing.T, a *approved) Device {
	t.Helper()
	dev, err := a.c.ReadDevice(person, a.d.Credential.Device)
	if err != nil {
		t.Fatalf("ReadDevice = %v", err)
	}
	return dev
}

func TestTwoSavesOfOneSignInStoreItOnce(t *testing.T) {
	store := testStore(t)
	a := newApproved(t, store, nil)
	var wg sync.WaitGroup
	var versions [2]Version
	for i := range versions {
		wg.Go(func() {
			var err error
			if versions[i], err = a.c.Save(t.Context(), person, a.d, a.ticket, store.save("x")); err != nil {
				t.Errorf("Save = %v; want both requests answered", err)
			}
		})
	}
	wg.Wait()
	if _, stores := store.counts(); stores != 1 || versions[0] != versions[1] {
		t.Errorf("two saves wrote %d credentials at %v; want one at one version", stores, versions)
	}
}

func TestADeviceSaveThatWroteNothingCanBeSentAgain(t *testing.T) {
	for name, fail := range map[string]error{"nothing saved": ErrNothingSaved, "an unknown end": errStoreFault} {
		t.Run(name, func(t *testing.T) {
			store := testStore(t)
			a := newApproved(t, store, nil)
			store.failSave = fail
			if _, err := a.c.Save(t.Context(), person, a.d, a.ticket, store.save("x")); err == nil {
				t.Fatal("Save over a failing store = nil; want an error")
			}
			if dev := readState(t, a); dev.State != DeviceGranted {
				t.Errorf("the sign-in reads %v; want granted", dev.State)
			}
			v := mustSave(t, a.c, store, a.d, a.ticket, "x")
			if dev := readState(t, a); dev.State != DeviceSaved || dev.Version != v || v != mustVersion(t, a.c, "forge") {
				t.Errorf("the sign-in reads %v at %v; want saved at %v", dev.State, dev.Version, v)
			}
		})
	}
}

func TestADeviceSaveWhoseAnswerWasLostFindsItself(t *testing.T) {
	store := testStore(t)
	a := newApproved(t, store, nil)
	store.failSave, store.landed = errStoreFault, true
	if _, err := a.c.Save(t.Context(), person, a.d, a.ticket, store.save("x")); !errors.Is(err, ErrOutcomeUnknown) {
		t.Fatalf("Save = %v; want ErrOutcomeUnknown", err)
	}
	if dev := readState(t, a); dev.State != DeviceGranted {
		t.Errorf("the sign-in reads %v; want granted until the retry decides", dev.State)
	}
	v := mustSave(t, a.c, store, a.d, a.ticket, "x")
	if _, stores := store.counts(); stores != 1 || v != mustVersion(t, a.c, "forge") {
		t.Errorf("the same request = %v with %d credentials written; want the landed version and one", v, stores)
	}
	if dev := readState(t, a); dev.State != DeviceSaved || dev.Version != v {
		t.Errorf("the sign-in reads %v %v; want saved at %v", dev.State, dev.Version, v)
	}
}

// A check between a lost answer and its retry ends the sign-in, and the retry
// still finds what the first attempt saved; so does one after a cancel.
func TestALandedDeviceSaveOutlivesItsSignIn(t *testing.T) {
	for name, between := range map[string]func(*testing.T, *approved){
		"a check": func(t *testing.T, a *approved) {
			if _, err := a.c.Check(t.Context(), person, a.d); !errors.Is(err, ErrConnectionChanged) {
				t.Errorf("Check = %v; want ErrConnectionChanged", err)
			}
		},
		"a cancel": func(t *testing.T, a *approved) {
			if err := a.c.CancelDevice(person, a.d.Credential.Device); err != nil {
				t.Errorf("CancelDevice = %v", err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			store := testStore(t)
			a := newApproved(t, store, nil)
			store.failSave, store.landed = errStoreFault, true
			if _, err := a.c.Save(t.Context(), person, a.d, a.ticket, store.save("x")); !errors.Is(err, ErrOutcomeUnknown) {
				t.Fatalf("Save = %v; want ErrOutcomeUnknown", err)
			}
			between(t, a)
			v := mustSave(t, a.c, store, a.d, a.ticket, "x")
			if _, stores := store.counts(); stores != 1 || v != mustVersion(t, a.c, "forge") {
				t.Errorf("the retry = %v with %d credentials written; want the landed version and one", v, stores)
			}
		})
	}
}

func TestACancelDuringTheCheckSavesNothing(t *testing.T) {
	store := testStore(t)
	var a *approved
	var armed atomic.Bool
	a = newApproved(t, store, func(cfg *Config) {
		cfg.Checks = []Check{{Name: "cancels", Run: func(context.Context, *forgeapi.Client, Caps) (any, error) {
			if armed.Load() {
				if err := a.c.CancelDevice(person, a.d.Credential.Device); err != nil {
					t.Errorf("CancelDevice = %v", err)
				}
			}
			return nil, nil
		}}}
	})
	armed.Store(true)
	_, err := a.c.Save(t.Context(), person, a.d, a.ticket, store.save("x"))
	if saves, _ := store.counts(); !errors.Is(err, ErrDeviceNotFound) || saves != 0 || mustLoad(t, store, "forge").Present {
		t.Errorf("Save of a sign-in cancelled meanwhile = %v with %d saves; want ErrDeviceNotFound and none", err, saves)
	}
}

// A save of the consumer's own data leaves another tab's sign-in alone.
func TestARenameKeepsAnotherTabsSignIn(t *testing.T) {
	store := testStore(t)
	conn := deviceDraft("forge").Connection
	w := newDeviceWire("")
	saveToken(t, store, "forge", conn, w.options(), "ghp_saved")
	a := newApproved(t, store, nil)
	kept := &Draft{Key: "forge", Connection: conn, Keep: Keep{Credential: true}}
	mustSave(t, a.c, store, kept, mustCheck(t, a.c, person, kept).Ticket, "renamed")
	if dev := readState(t, a); dev.State != DeviceGranted {
		t.Errorf("the other tab's sign-in reads %v (%v); want granted", dev.State, dev.Err)
	}
	mustSave(t, a.c, store, a.d, a.ticket, "renamed")
}

func TestADeviceRetryIsNotAnotherWritersRow(t *testing.T) {
	store := testStore(t)
	a := newApproved(t, store, nil)
	store.failSave = errStoreFault
	if _, err := a.c.Save(t.Context(), person, a.d, a.ticket, store.save("x")); !errors.Is(err, ErrOutcomeUnknown) {
		t.Fatalf("Save = %v; want ErrOutcomeUnknown", err)
	}
	saveToken(t, store, "forge", a.d.Connection, a.w.options(), "ghp_other")
	if _, err := a.c.Save(t.Context(), person, a.d, a.ticket, store.save("x")); !errors.Is(err, ErrConnectionChanged) {
		t.Errorf("the same request over another writer's row = %v; want ErrConnectionChanged", err)
	}
	if e := mustLoad(t, store, "forge"); e.Record.Token.Reveal() != "ghp_other" {
		t.Errorf("the key holds %q; want the other writer's row kept", e.Record.Token.Reveal())
	}
	if dev := readState(t, a); dev.State != DeviceEnded {
		t.Errorf("the sign-in reads %v; want ended", dev.State)
	}
}

func TestADeviceSaveChecksItsTicket(t *testing.T) {
	t.Run("an expired ticket", func(t *testing.T) {
		store := testStore(t)
		a := newApproved(t, store, nil)
		a.c.now = func() time.Time { return time.Now().Add(ticketTTL) }
		_, err := a.c.Save(t.Context(), person, a.d, a.ticket, store.save("x"))
		if saves, _ := store.counts(); !errors.Is(err, ErrConnectionChanged) || saves != 0 {
			t.Errorf("Save = %v with %d saves; want ErrConnectionChanged and none", err, saves)
		}
	})
	t.Run("an unknown handle and no ticket", func(t *testing.T) {
		store := testStore(t)
		a := newApproved(t, store, nil)
		if _, err := a.c.Save(t.Context(), person, a.d, "", store.save("x")); !errors.Is(err, ErrConnectionChanged) {
			t.Errorf("Save with no ticket = %v; want ErrConnectionChanged", err)
		}
		other := Caller{Principal: "someone", Session: "s9"}
		if _, err := a.c.Check(t.Context(), other, a.d); !errors.Is(err, ErrDeviceNotFound) {
			t.Errorf("Check by another caller = %v; want ErrDeviceNotFound", err)
		}
		if dev := readState(t, a); dev.State != DeviceGranted {
			t.Errorf("the sign-in reads %v; want granted: neither request was its own", dev.State)
		}
	})
}

// A save the authority refuses answers ErrNotAuthorized with nothing sent or
// written, and the sign-in stays for a principal that may save it.
func TestADeviceSaveAsksTheSaveAuthorityFirst(t *testing.T) {
	store := testStore(t)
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
	_, err := a.c.Save(t.Context(), person, a.d, a.ticket, store.save("x"))
	if saves, _ := store.counts(); !errors.Is(err, ErrNotAuthorized) || saves != 0 || len(a.f.Requests()) != sent {
		t.Errorf("Save = %v with %d saves and %d requests; want ErrNotAuthorized and none", err, saves, len(a.f.Requests())-sent)
	}
	if dev := readState(t, a); dev.State != DeviceGranted {
		t.Errorf("the sign-in reads %v; want granted", dev.State)
	}
	deny.Store(false)
	mustSave(t, a.c, store, a.d, a.ticket, "x")
}

// A read that fails before any write is a store failure that may pass, never
// an unknown outcome, and keeps the sign-in for the same request.
func TestADeviceSaveWhoseReadFailsKeepsTheSignIn(t *testing.T) {
	store := testStore(t)
	a := newApproved(t, store, nil)
	sent := len(a.f.Requests())
	store.setLoadErr(errStoreFault)
	_, err := a.c.Save(t.Context(), person, a.d, a.ticket, store.save("x"))
	fe, ok := errors.AsType[*forgeapi.Error](err)
	if !ok || fe.Code != forgeapi.CodeStoreFailed || !fe.Retryable || fe.Op != opSave || errors.Is(err, ErrOutcomeUnknown) {
		t.Fatalf("Save over a store that cannot read = %v; want a retryable store failure of %s", err, opSave)
	}
	if saves, _ := store.counts(); saves != 0 || len(a.f.Requests()) != sent {
		t.Errorf("Save ran the consumer's %d time(s) and sent %d request(s); want none", saves, len(a.f.Requests())-sent)
	}
	store.setLoadErr(nil)
	if dev := readState(t, a); dev.State != DeviceGranted {
		t.Errorf("the sign-in reads %v; want granted", dev.State)
	}
	mustSave(t, a.c, store, a.d, a.ticket, "x")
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
	if _, err := a.c.Save(t.Context(), person, a.d, a.ticket, store.save("x")); !errors.Is(err, ErrSecretRetarget) {
		t.Errorf("Save without the retarget's authorisation = %v; want ErrSecretRetarget", err)
	}
	if _, err := a.c.Save(t.Context(), retarget, a.d, a.ticket, store.save("x")); err != nil {
		t.Errorf("Save with it = %v; want success", err)
	}
}

func TestASignInReplacesAnotherAccounts(t *testing.T) {
	store := testStore(t)
	a := newApproved(t, store, nil)
	mustSave(t, a.c, store, a.d, a.ticket, "x")
	a.f.SetUser(&githubtest.User{Login: "somebody", ID: 8})
	a.d.Credential.Device = a.approve(t, person, a.d)
	if _, err := a.c.Check(t.Context(), person, a.d); !errors.As(err, new(*AccountChangedError)) {
		t.Errorf("Check without the word = %v, want the change refused", err)
	}
	a.d.OtherAccount = true
	mustSave(t, a.c, store, a.d, mustCheck(t, a.c, person, a.d).Ticket, "x")
	if r := mustLoad(t, store, "forge").Record; r.AccountID != 8 || r.Account != "somebody" || r.RefreshToken.Reveal() != "ghr_device" {
		t.Errorf("the saved record = %+v, want the second sign-in's", r)
	}
}
