package forgewire

import (
	"context"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/go/core/masked"
	"github.com/cplieger/go/httpwire"
)

func TestSaveHandsTheCheckedCredentialToTheConsumer(t *testing.T) {
	f := newForge(t, 0)
	a := testStore(t)
	c := forgeConnector(t, a, func(cfg *Config) { cfg.Require = []forgeapi.GrantCap{forgeapi.CapReadMergeState} })
	d := patDraft(f, "ghp_one")
	v := mustSave(t, c, a, d, mustCheck(t, c, person, d).Ticket, "work")
	r := mustLoad(t, a, "forge").Record
	if r.Token.Reveal() != "ghp_one" || r.Kind != forgeapi.CredKindStatic || r.Account != "person" || v != VersionOf(r.Binding) || v != mustVersion(t, c, "forge") {
		t.Errorf("the row = kind %v, account %q at %v; want the checked token and its account at %v", r.Kind, r.Account, VersionOf(r.Binding), v)
	}
	if s := a.last; a.name("forge") != "work" || s.Caller != person || s.Connection.WebBaseURL != f.web || s.Expected != 0 || !s.Record.Equal(&r) {
		t.Errorf("Saving = %+v under the name %q; want the caller, the connection, the record and no row expected", s, a.name("forge"))
	}
	t.Run("a second credential over it draws a new binding", func(t *testing.T) {
		d := patDraft(f, "ghp_two")
		w := mustSave(t, c, a, d, mustCheck(t, c, person, d).Ticket, "work")
		e := mustLoad(t, a, "forge")
		if w == v || e.Record.Binding == r.Binding || e.Record.Token.Reveal() != "ghp_two" || a.last.Expected != r.Binding {
			t.Errorf("Save = %v over %v; want a new version and binding, the first one's expected", w, v)
		}
	})
	t.Run("the kept token stays as it is stored", func(t *testing.T) {
		before := mustLoad(t, a, "forge").Record
		_, stores := a.counts()
		d := &Draft{Key: "forge", Connection: f.conn(), Keep: Keep{Credential: true}}
		w := mustSave(t, c, a, d, mustCheck(t, c, person, d).Ticket, "renamed")
		after := mustLoad(t, a, "forge").Record
		if _, n := a.counts(); n != stores || !after.Equal(&before) || w != VersionOf(before.Binding) || a.name("forge") != "renamed" {
			t.Errorf("a save of the consumer's own data wrote %d credential(s), answering %v; want none and %v", n-stores, w, VersionOf(before.Binding))
		}
	})
}

func TestSaveRefusesACredentialItDidNotCheck(t *testing.T) {
	f := newForge(t, 0)
	a := testStore(t)
	c := forgeConnector(t, a, nil)
	ck := mustCheck(t, c, person, patDraft(f, "ghp_a"))
	sent := len(f.Requests())
	cases := map[string]struct {
		c      *Connector
		caller Caller
		d      *Draft
		ticket string
	}{
		"another token":                 {c, person, patDraft(f, "ghp_b"), ck.Ticket},
		"another session":               {c, Caller{Principal: person.Principal, Session: "s2"}, patDraft(f, "ghp_a"), ck.Ticket},
		"a kept token in place of A":    {c, person, &Draft{Key: "forge", Connection: f.conn(), Keep: Keep{Credential: true}}, ck.Ticket},
		"after the Connector restarted": {forgeConnector(t, a, nil), person, patDraft(f, "ghp_a"), ck.Ticket},
		"no ticket":                     {c, person, patDraft(f, "ghp_a"), "nope"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := tc.c.Save(t.Context(), tc.caller, tc.d, tc.ticket, a.save("x")); !errors.Is(err, ErrConnectionChanged) {
				t.Errorf("Save = %v; want ErrConnectionChanged", err)
			}
		})
	}
	t.Run("a cancelled context", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := c.Save(ctx, person, patDraft(f, "ghp_a"), ck.Ticket, a.save("x")); !errors.Is(err, context.Canceled) {
			t.Errorf("Save = %v; want context.Canceled", err)
		}
	})
	if saves, _ := a.counts(); len(f.Requests()) != sent || saves != 0 || mustLoad(t, a, "forge").Present {
		t.Errorf("%d forge requests, %d saves; want none and nothing stored", len(f.Requests())-sent, saves)
	}
}

func TestSaveRefusesARowThatMovedSinceItsCheck(t *testing.T) {
	f := newForge(t, 0)
	a := testStore(t)
	c := forgeConnector(t, a, nil)
	saveToken(t, a, "forge", f.conn(), forgeOptions, "ghp_saved")
	fresh := patDraft(f, "ghp_new")
	freshTicket := mustCheck(t, c, person, fresh).Ticket
	kept := &Draft{Key: "forge", Connection: f.conn(), Keep: Keep{Credential: true}}
	keptTicket := mustCheck(t, c, person, kept).Ticket
	other := patDraft(f, "ghp_other")
	winner := mustSave(t, c, a, other, mustCheck(t, c, person, other).Ticket, "tab two")
	sent := len(f.Requests())
	saves, _ := a.counts()
	for name, tc := range map[string]struct {
		d      *Draft
		ticket string
	}{"a new token": {fresh, freshTicket}, "the kept token": {kept, keptTicket}} {
		t.Run(name, func(t *testing.T) {
			if _, err := c.Save(t.Context(), person, tc.d, tc.ticket, a.save("tab one")); !errors.Is(err, ErrConnectionChanged) {
				t.Errorf("Save = %v; want ErrConnectionChanged", err)
			}
		})
	}
	if n, _ := a.counts(); len(f.Requests()) != sent || n != saves {
		t.Errorf("%d forge requests, %d saves; want none", len(f.Requests())-sent, n-saves)
	}
	if e := mustLoad(t, a, "forge"); VersionOf(e.Record.Binding) != winner || e.Record.Token.Reveal() != "ghp_other" || a.name("forge") != "tab two" {
		t.Errorf("the row moved from the winner's save")
	}
}

// Another process or a direct save of the consumer's may change the row while
// the check runs: the consumer's own compare refuses the save then.
func TestTheConsumersCompareRefusesARowChangedMeanwhile(t *testing.T) {
	f := newForge(t, 0)
	a := testStore(t)
	c := forgeConnector(t, a, nil)
	saveToken(t, a, "forge", f.conn(), forgeOptions, "ghp_saved")
	d := patDraft(f, "ghp_new")
	ticket := mustCheck(t, c, person, d).Ticket
	a.inSave = func() { saveToken(t, a, "forge", f.conn(), forgeOptions, "ghp_winner") }
	if _, err := c.Save(t.Context(), person, d, ticket, a.save("loser")); !errors.Is(err, ErrConnectionChanged) {
		t.Errorf("Save = %v; want ErrConnectionChanged", err)
	}
	if e := mustLoad(t, a, "forge"); e.Record.Token.Reveal() != "ghp_winner" {
		t.Errorf("the row holds %q; want the winner's kept", e.Record.Token.Reveal())
	}
}

func TestASaveSentAgainFindsItself(t *testing.T) {
	f := newForge(t, 0)
	a := testStore(t)
	c := forgeConnector(t, a, nil)
	again := func(t *testing.T, caller Caller, d *Draft) {
		t.Helper()
		ck, err := c.Check(t.Context(), caller, d)
		if err != nil {
			t.Fatalf("Check = %v", err)
		}
		v, err := c.Save(t.Context(), caller, d, ck.Ticket, a.save("first"))
		if err != nil {
			t.Fatalf("Save = %v", err)
		}
		saves, stores := a.counts()
		w, err := c.Save(t.Context(), caller, d, ck.Ticket, a.save("again"))
		if n, m := a.counts(); err != nil || w != v || n != saves+1 || m != stores || a.last.Stored != nil || VersionOf(a.last.Expected) != v {
			t.Errorf("Save again = %v, %v with %d saves and %d credentials written; want %v, the consumer asked once with nothing to store", w, err, n-saves, m-stores, v)
		}
	}
	retarget := person
	retarget.Retarget = true
	t.Run("a new token", func(t *testing.T) { again(t, person, patDraft(f, "ghp_one")) })
	t.Run("the kept token", func(t *testing.T) {
		again(t, person, &Draft{Key: "forge", Connection: f.conn(), Keep: Keep{Credential: true}})
	})
	t.Run("a retarget of the kept token", func(t *testing.T) {
		again(t, retarget, &Draft{Key: "forge", Connection: newForge(t, 0).conn(), Keep: Keep{Credential: true}})
	})
	t.Run("after its answer was lost", func(t *testing.T) {
		d := patDraft(f, "ghp_two")
		ticket := mustCheck(t, c, person, d).Ticket
		a.failSave, a.landed = errStoreFault, true
		if _, err := c.Save(t.Context(), person, d, ticket, a.save("lost")); !errors.Is(err, ErrOutcomeUnknown) {
			t.Fatalf("Save = %v; want ErrOutcomeUnknown", err)
		}
		_, stores := a.counts()
		sent := len(f.Requests())
		v := mustSave(t, c, a, d, ticket, "lost")
		if _, m := a.counts(); m != stores || v != mustVersion(t, c, "forge") || len(f.Requests()) != sent {
			t.Errorf("Save again = %v with %d credentials written and %d requests; want the landed version and none", v, m-stores, len(f.Requests())-sent)
		}
	})
}

func TestSaveAsksTheAuthorityAndTheTicketAgainBeforeItsWrite(t *testing.T) {
	f := newForge(t, 0)
	a := testStore(t)
	revoked := errors.New("not an owner any more")
	refuse := 0
	c := forgeConnector(t, a, func(cfg *Config) {
		cfg.Authorize = func(context.Context, string) error {
			if refuse == 0 {
				return nil
			}
			if refuse--; refuse == 0 {
				return revoked
			}
			return nil
		}
	})
	d := patDraft(f, "ghp_one")
	ticket := mustCheck(t, c, person, d).Ticket
	t.Run("revoked before the save", func(t *testing.T) {
		refuse = 1
		sent := len(f.Requests())
		if _, err := c.Save(t.Context(), person, d, ticket, a.save("x")); !errors.Is(err, revoked) || len(f.Requests()) != sent {
			t.Errorf("Save = %v with %d requests; want the hook's error and none", err, len(f.Requests())-sent)
		}
	})
	t.Run("revoked during its check", func(t *testing.T) {
		refuse = 2
		if _, err := c.Save(t.Context(), person, d, ticket, a.save("x")); !errors.Is(err, revoked) {
			t.Errorf("Save = %v; want the hook's error", err)
		}
	})
	t.Run("expired by the connector's clock", func(t *testing.T) {
		c.now = func() time.Time { return time.Now().Add(ticketTTL) }
		defer func() { c.now = time.Now }()
		if _, err := c.Save(t.Context(), person, d, ticket, a.save("x")); !errors.Is(err, ErrConnectionChanged) {
			t.Errorf("Save = %v; want ErrConnectionChanged", err)
		}
	})
	if saves, _ := a.counts(); saves != 0 {
		t.Errorf("a refused save ran the consumer's %d time(s); want none", saves)
	}
	t.Run("a landed save sent again after the authority was revoked", func(t *testing.T) {
		mustSave(t, c, a, d, ticket, "x")
		refuse = 1
		if _, err := c.Save(t.Context(), person, d, ticket, a.save("x")); !errors.Is(err, revoked) {
			t.Errorf("Save = %v; want the hook's error, never the landed version", err)
		}
	})
}

// A consumer with a version of its own data, written as docs/rows.md says:
// a save sent again is answered, and one that would undo another tab's rename
// is refused.
func TestAConsumerWithAVersionOfItsOwn(t *testing.T) {
	f := newForge(t, 0)
	a := testStore(t)
	c := forgeConnector(t, a, nil)
	version := 0
	save := func(name string, loaded int) func(context.Context, *Saving) error {
		return func(ctx context.Context, s *Saving) error {
			if s.Stored == nil && a.name(s.Key) == name {
				return nil
			}
			if version != loaded {
				return ErrConnectionChanged
			}
			err := a.save(name)(ctx, s)
			if err == nil || a.name(s.Key) == name {
				version++
			}
			return err
		}
	}
	kept := &Draft{Key: "forge", Connection: f.conn(), Keep: Keep{Credential: true}}
	for name, d := range map[string]*Draft{"a new token": patDraft(f, "ghp_one"), "the kept token": kept} {
		t.Run(name, func(t *testing.T) {
			if d == kept {
				saveToken(t, a, "forge", f.conn(), forgeOptions, "ghp_saved")
			}
			ticket, loaded := mustCheck(t, c, person, d).Ticket, version
			a.failSave, a.landed = errStoreFault, true
			if _, err := c.Save(t.Context(), person, d, ticket, save("work "+name, loaded)); !errors.Is(err, ErrOutcomeUnknown) {
				t.Fatalf("Save = %v; want ErrOutcomeUnknown", err)
			}
			if v, err := c.Save(t.Context(), person, d, ticket, save("work "+name, loaded)); err != nil || v != mustVersion(t, c, "forge") {
				t.Errorf("Save again = %v, %v; want it answered as saved", v, err)
			}
			rename := mustCheck(t, c, person, kept).Ticket
			if _, err := c.Save(t.Context(), person, kept, rename, save("home "+name, version)); err != nil {
				t.Fatalf("the other tab's rename = %v", err)
			}
			if _, err := c.Save(t.Context(), person, d, ticket, save("work "+name, loaded)); !errors.Is(err, ErrConnectionChanged) || a.name("forge") != "home "+name {
				t.Errorf("Save again after the rename = %v, the name %q; want ErrConnectionChanged and the rename kept", err, a.name("forge"))
			}
		})
	}
}

// An attempt that finds its credential saved never says that nothing was.
func TestALandedSaveNeverReadsAsNothingSaved(t *testing.T) {
	f := newForge(t, 0)
	a := testStore(t)
	c := forgeConnector(t, a, nil)
	d := patDraft(f, "ghp_one")
	ticket := mustCheck(t, c, person, d).Ticket
	mustSave(t, c, a, d, ticket, "x")
	a.failSave = ErrNothingSaved
	if v, err := c.Save(t.Context(), person, d, ticket, a.save("x")); !errors.Is(err, ErrOutcomeUnknown) || v != (Version{}) || wireCode(err) != "outcome_unknown" {
		t.Errorf("Save again = %v, %v; want ErrOutcomeUnknown", v, err)
	}
	mustSave(t, c, a, d, ticket, "x")
}

// A save sent again after somebody removed the connection brings nothing back,
// whichever check it carries, and a new check saves again.
func TestASaveFromBeforeARemovalIsRefused(t *testing.T) {
	f := newForge(t, 0)
	a := testStore(t)
	c := forgeConnector(t, a, nil)
	d, other := patDraft(f, "ghp_one"), patDraft(f, "ghp_two")
	other.Key = "other"
	first, unused := mustCheck(t, c, person, d).Ticket, mustCheck(t, c, person, d).Ticket
	v := mustSave(t, c, a, d, first, "x")
	w := mustSave(t, c, a, other, mustCheck(t, c, person, other).Ticket, "y")
	for key, at := range map[string]Version{"forge": v, "other": w} {
		if _, err := c.Remove(t.Context(), person, key, at, a.remove); err != nil {
			t.Fatalf("Remove of %s = %v", key, err)
		}
	}
	third := patDraft(f, "ghp_three")
	third.Key = "third"
	elsewhere := mustCheck(t, c, person, third).Ticket
	if _, err := c.Remove(t.Context(), person, "fourth", Version{}, a.remove); err != nil {
		t.Fatalf("Remove of a connection without a credential = %v", err)
	}
	for name, ticket := range map[string]string{"the one that saved it": first, "one never used": unused} {
		if _, err := c.Save(t.Context(), person, d, ticket, noSave); !errors.Is(err, ErrConnectionChanged) {
			t.Errorf("Save with %s = %v; want ErrConnectionChanged", name, err)
		}
	}
	if mustLoad(t, a, "forge").Present {
		t.Error("the removed connection is back")
	}
	mustSave(t, c, a, third, elsewhere, "another key is not concerned")
	fresh := mustCheck(t, c, person, d).Ticket
	if _, err := c.Remove(t.Context(), person, "forge", v, a.remove); err != nil {
		t.Fatalf("Remove sent again = %v", err)
	}
	mustSave(t, c, a, d, fresh, "a check after the removal")
}

// A connection that lost its credential has no row either: its removal counts.
func TestASaveFromBeforeTheRemovalOfAnEmptyConnection(t *testing.T) {
	f := newForge(t, 0)
	a := testStore(t)
	c := forgeConnector(t, a, nil)
	d := patDraft(f, "ghp_one")
	ticket := mustCheck(t, c, person, d).Ticket
	if _, err := c.Remove(t.Context(), person, "forge", Version{}, a.remove); err != nil {
		t.Fatalf("Remove = %v", err)
	}
	if _, err := c.Save(t.Context(), person, d, ticket, noSave); !errors.Is(err, ErrConnectionChanged) {
		t.Errorf("Save = %v; want ErrConnectionChanged", err)
	}
}

// A check can take long, and its ticket opens for its whole time after that.
func TestARemovalIsRememberedLongerThanATicketOpens(t *testing.T) {
	var l lately
	start := time.Now()
	before := l.last()
	l.add("forge", start)
	l.add("other", start.Add(ticketTTL+10*time.Minute))
	if !l.since("forge", before) || l.since("forge", l.last()) {
		t.Error("a removal 25 minutes ago is forgotten, or counts for a check after it")
	}
	l.add("other", start.Add(2*ticketTTL+time.Second))
	if len(l.at) != 1 {
		t.Errorf("%d removals are kept for good", len(l.at))
	}
	if !l.since("forge", before) || l.since("forge", l.last()) {
		t.Error("a ticket from before a forgotten removal passes, which a clock set back lets open, or one from now does not")
	}
}

// A removal that may have landed counts as one, and one that did not takes no
// ticket along.
func TestATicketAfterARemovalNobodyKnowsTheEndOf(t *testing.T) {
	for _, landed := range []bool{true, false} {
		f := newForge(t, 0)
		a := testStore(t)
		c := forgeConnector(t, a, nil)
		d := patDraft(f, "ghp_one")
		ticket := mustCheck(t, c, person, d).Ticket
		v := mustSave(t, c, a, d, ticket, "x")
		if landed {
			a.failSave, a.landed = errStoreFault, true
			a.inSave = func() { a.setLoadErr(errStoreFault) }
		} else {
			a.failSave = ErrNothingSaved
		}
		_, err := c.Remove(t.Context(), person, "forge", v, a.remove)
		if err == nil || errors.Is(err, ErrOutcomeUnknown) != landed {
			t.Fatalf("Remove = %v; want an unknown outcome: %v", err, landed)
		}
		a.setLoadErr(nil)
		a.inSave = nil
		if _, err := c.Save(t.Context(), person, d, ticket, a.save("x")); errors.Is(err, ErrConnectionChanged) != landed {
			t.Errorf("landed %v: Save = %v", landed, err)
		}
	}
}

// Where an earlier try of the same save may have landed, a store that cannot be
// read does not say that nothing was written.
func TestASaveSentAgainOverAStoreThatCannotReadIsUnknown(t *testing.T) {
	f := newForge(t, 0)
	a := testStore(t)
	c := forgeConnector(t, a, nil)
	d := patDraft(f, "ghp_one")
	ticket := mustCheck(t, c, person, d).Ticket
	a.setLoadErr(errStoreFault)
	if _, err := c.Save(t.Context(), person, d, ticket, noSave); errors.Is(err, ErrOutcomeUnknown) || wireCode(err) == "outcome_unknown" {
		t.Errorf("the first Save = %v; want a store failure, since nothing was sent before", err)
	}
	a.setLoadErr(nil)
	a.failSave, a.landed = errStoreFault, true
	if _, err := c.Save(t.Context(), person, d, ticket, a.save("x")); !errors.Is(err, ErrOutcomeUnknown) {
		t.Fatalf("Save = %v; want ErrOutcomeUnknown", err)
	}
	a.setLoadErr(errStoreFault)
	if _, err := c.Save(t.Context(), person, d, ticket, noSave); !errors.Is(err, ErrOutcomeUnknown) || wireCode(err) != "outcome_unknown" {
		t.Errorf("Save again = %v; want ErrOutcomeUnknown", err)
	}
	a.Remove("forge") // as if it had not landed
	a.setLoadErr(nil)
	a.failSave, a.landed = ErrNothingSaved, false
	if _, err := c.Save(t.Context(), person, d, ticket, a.save("x")); err == nil || errors.Is(err, ErrOutcomeUnknown) {
		t.Errorf("Save once the row shows that nothing landed = %v; want a store failure", err)
	}
	a.setLoadErr(errStoreFault)
	fresh := mustCheckLater(t, a, func() string { return mustCheck(t, c, person, d).Ticket })
	if _, err := c.Save(t.Context(), person, d, fresh, noSave); errors.Is(err, ErrOutcomeUnknown) {
		t.Errorf("a save of another check = %v; want a store failure", err)
	}
	a.setLoadErr(nil)
	mustSave(t, c, a, d, ticket, "x")
}

// Two checks that keep the same token leave the same Binding: only the request that
// landed is one nobody knows the end of.
func TestAnUnknownOutcomeIsItsRequestsOwn(t *testing.T) {
	f := newForge(t, 0)
	a := testStore(t)
	saveToken(t, a, "forge", f.conn(), forgeOptions, "ghp_one")
	c := forgeConnector(t, a, nil)
	d := &Draft{Key: "forge", Connection: f.conn(), Keep: Keep{Credential: true}}
	first, second := mustCheck(t, c, person, d).Ticket, mustCheck(t, c, person, d).Ticket
	mustSave(t, c, a, d, first, "x")
	a.setLoadErr(errStoreFault)
	for ticket, unknown := range map[string]bool{first: true, second: false} {
		if _, err := c.Save(t.Context(), person, d, ticket, noSave); err == nil || errors.Is(err, ErrOutcomeUnknown) != unknown {
			t.Errorf("Save over a store that cannot read = %v; want an unknown outcome: %v", err, unknown)
		}
	}
}

// mustCheckLater runs check over a store that reads for its time.
func mustCheckLater(t *testing.T, a *app, check func() string) string {
	t.Helper()
	a.setLoadErr(nil)
	defer a.setLoadErr(errStoreFault)
	return check()
}

// The authority is asked again after the wait for a refresh, before the kept
// token goes to a new address.
func TestAMoveAsksTheAuthorityAgainBeforeItSends(t *testing.T) {
	saved, moved := newForge(t, 0), newForge(t, 0)
	a := testStore(t)
	saveToken(t, a, "forge", saved.conn(), forgeOptions, "ghp_saved")
	calls, refuseAt := 0, 0
	c := forgeConnector(t, a, func(cfg *Config) {
		cfg.Authorize = func(context.Context, string) error {
			if calls++; calls == refuseAt {
				return errNoSaveAuthority
			}
			return nil
		}
	})
	retarget := person
	retarget.Retarget = true
	d := &Draft{Key: "forge", Connection: moved.conn(), Keep: Keep{Credential: true}}
	ck, err := c.Check(t.Context(), retarget, d)
	if err != nil {
		t.Fatalf("Check = %v", err)
	}
	sent := len(moved.Requests())
	calls, refuseAt = 0, 2
	if _, err := c.Save(t.Context(), retarget, d, ck.Ticket, a.save("x")); !errors.Is(err, errNoSaveAuthority) || len(moved.Requests()) != sent {
		t.Errorf("Save = %v after %d requests to the new address; want the refusal and none", err, len(moved.Requests())-sent)
	}
}

func TestAStaleSaveRefreshesNobodysToken(t *testing.T) {
	f := newRefreshingForge(t)
	a := testStore(t)
	saveToken(t, a, "forge", f.conn(), forgeOptions, "ghp_saved")
	c := forgeConnector(t, a, nil)
	d := &Draft{Key: "forge", Connection: f.conn(), Keep: Keep{Credential: true}}
	ticket := mustCheck(t, c, person, d).Ticket
	dueToken(t, a, f) // another tab's sign-in, due for a refresh
	sent := len(f.Requests())
	if _, err := c.Save(t.Context(), person, d, ticket, a.save("x")); !errors.Is(err, ErrConnectionChanged) || f.refreshed() != 0 || len(f.Requests()) != sent {
		t.Errorf("Save = %v with %d refreshes; want ErrConnectionChanged and nothing sent", err, f.refreshed())
	}
}

func TestTheConsumersErrorIsAnsweredAsItsClass(t *testing.T) {
	own := &httpwire.Error{Code: "name_taken"}
	refused := &RefusedError{Reason: "one_host_only"}
	for name, tc := range map[string]struct {
		fail error
		code string
		is   error
		wire string
		line string
	}{
		"changed":       {fail: ErrConnectionChanged, is: ErrConnectionChanged, wire: "connection_changed"},
		"nothing saved": {fail: fmt.Errorf("%w: %w", ErrNothingSaved, errStoreFault), code: forgeapi.CodeStoreFailed, is: errStoreFault, wire: "store_unavailable", line: "WARN forgewire credential store failed op=Save"},
		"its own error": {fail: own, is: own, wire: "name_taken"},
		"its refusal":   {fail: refused, is: refused, wire: "connection_refused"},
		"any other":     {fail: errStoreFault, code: forgeapi.CodeOutcomeUnknown, is: ErrOutcomeUnknown, wire: "outcome_unknown", line: "WARN forgewire write outcome unknown op=Save"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newForge(t, 0)
			a := testStore(t)
			logs := &logRecords{}
			c := forgeConnector(t, a, func(cfg *Config) { cfg.Logger = slog.New(logs) })
			d := patDraft(f, "ghp_one")
			ticket := mustCheck(t, c, person, d).Ticket
			a.failSave = tc.fail
			_, err := c.Save(t.Context(), person, d, ticket, a.save("x"))
			fe, _ := errors.AsType[*forgeapi.Error](err)
			if !errors.Is(err, tc.is) || (fe != nil) != (tc.code != "") || fe != nil && (fe.Code != tc.code || !fe.Retryable || fe.Op != opSave || fe.DiagID == "") {
				t.Errorf("Save = %v; want %q reaching %v", err, tc.code, tc.is)
			}
			if got := wireCode(err); got != tc.wire {
				t.Errorf("on the wire %q; want %q", got, tc.wire)
			}
			lines := logs.lines()
			if tc.line == "" && len(lines) != 0 || tc.line != "" && (len(lines) != 1 || !strings.HasPrefix(lines[0], tc.line) || !strings.Contains(lines[0], fe.DiagID)) {
				t.Errorf("logs = %q; want %q alone, with the DiagID", lines, tc.line)
			}
			for _, text := range append(lines, err.Error(), fmt.Sprintf("%+v", err)) {
				if strings.Contains(text, "secret-text") {
					t.Errorf("%q carries the store's own text", text)
				}
			}
			if mustLoad(t, a, "forge").Present {
				t.Error("a failed save stored a row")
			}
		})
	}
}

// wireCode is the code a row answers err with.
func wireCode(err error) string {
	err = wireError(err)
	if c := sentinelCode(err); c != "" {
		return string(c)
	}
	if errors.As(err, new(*RefusedError)) {
		return string(codeRefusedByApp)
	}
	if e, ok := errors.AsType[*httpwire.Error](err); ok {
		return string(e.Code)
	}
	return ""
}

// refreshingForge fronts a GHES fake with a token endpoint rotating its
// refresh token, so a stored rotating record refreshes on its way there, and
// with a device sign-in the person approves at once.
// A non-nil stall holds each refresh until it is closed, after signalling
// reached.
type refreshingForge struct {
	*fakeForge
	srv       *httptest.Server
	reached   chan struct{}
	stall     chan struct{}
	refreshes int
	mu        sync.Mutex
}

func newRefreshingForge(t *testing.T) *refreshingForge {
	t.Helper()
	f := &refreshingForge{fakeForge: newForge(t, 0)}
	target, err := url.Parse(f.web)
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	proxy := httputil.NewSingleHostReverseProxy(target)
	f.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/login/oauth/access_token":
		case "/login/device/code":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, codesOf(f.srv.URL+"/login/device", 1, 900))
			return
		default:
			proxy.ServeHTTP(w, r)
			return
		}
		f.mu.Lock()
		reached, stall := f.reached, f.stall
		f.mu.Unlock()
		if stall != nil {
			reached <- struct{}{}
			<-stall
		}
		f.mu.Lock()
		f.refreshes++
		n := f.refreshes + 1
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"access_token":"ghu_%d","refresh_token":"ghr_%d","expires_in":28800,"refresh_token_expires_in":15897600,"token_type":"bearer","scope":""}`, n, n)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *refreshingForge) conn() forgeapi.Connection {
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: f.srv.Certificate().Raw})
	return forgeapi.Connection{WebBaseURL: f.srv.URL, Family: forgeapi.FamilyGitHub, CABytes: ca}
}

// dueToken saves f's rotating token at "forge", due within a minute.
func dueToken(t *testing.T, a *app, f *refreshingForge) creds.Record {
	t.Helper()
	return dueTokenUnder(t, a, f, forgeOptions)
}

func dueTokenUnder(t *testing.T, a *app, f *refreshingForge, opts []forgeapi.Option) creds.Record {
	t.Helper()
	now := time.Now()
	return a.seedSecret(t, "forge", f.conn(), opts, creds.Record{
		Kind: forgeapi.CredKindRotatingOAuth, Token: masked.NewSecret("ghu_1"), RefreshToken: masked.NewSecret("ghr_1"),
		ClientID: "Iv1.client", Issued: now.Add(-8 * time.Hour), Expiry: now.Add(time.Minute), RefreshExpiry: now.Add(time.Hour),
	})
}

func (f *refreshingForge) refreshed() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.refreshes
}

func TestAKeptTokenIsRefreshedBeforeItsCheck(t *testing.T) {
	f := newRefreshingForge(t)
	a := testStore(t)
	saved := dueToken(t, a, f)
	c := forgeConnector(t, a, nil)
	d := &Draft{Key: "forge", Connection: f.conn(), Keep: Keep{Credential: true}}
	ticket := mustCheck(t, c, person, d).Ticket
	v := mustSave(t, c, a, d, ticket, "renamed")
	r := mustLoad(t, a, "forge").Record
	if r.Binding != saved.Binding || r.Token.Reveal() != "ghu_2" || r.RefreshToken.Reveal() != "ghr_2" || v != VersionOf(saved.Binding) || a.name("forge") != "renamed" || f.refreshed() != 1 {
		t.Errorf("the row = binding %d after %d refreshes; want binding %d with the refreshed pair, one refresh", r.Binding, f.refreshed(), saved.Binding)
	}
	if _, stores := a.counts(); stores != 0 {
		t.Errorf("the save wrote %d credentials; want none", stores)
	}
}

// A refresh that began before a retarget's save is waited for, and none begins
// during it, so the moved row holds the last pair the forge gave.
func TestARetargetMovesTheLastPair(t *testing.T) {
	saved := newRefreshingForge(t)
	moved := newForge(t, 0)
	a := testStore(t)
	rec := dueToken(t, a, saved)
	c := forgeConnector(t, a, nil)
	retarget := person
	retarget.Retarget = true
	d := &Draft{Key: "forge", Connection: moved.conn(), Keep: Keep{Credential: true}}
	ck, err := c.Check(t.Context(), retarget, d)
	if err != nil {
		t.Fatalf("Check = %v", err)
	}
	if saved.refreshed() != 0 {
		t.Errorf("the check refreshed the token %d time(s); want it sent as it is saved", saved.refreshed())
	}
	saved.mu.Lock()
	saved.reached, saved.stall = make(chan struct{}, 1), make(chan struct{})
	saved.mu.Unlock()
	src, err := a.custody.Source(saved.conn(), "forge", rec.Binding, forgeOptions...)
	if err != nil {
		t.Fatalf("Setup: Source = %v", err)
	}
	refresh := make(chan error, 1)
	go func() { _, err := src.Token(context.Background()); refresh <- err }()
	<-saved.reached
	done := make(chan error, 1)
	go func() {
		_, err := c.Save(context.Background(), retarget, d, ck.Ticket, a.save("moved"))
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("Save = %v during the refresh; want it to wait", err)
	case <-time.After(50 * time.Millisecond):
	}
	close(saved.stall)
	if err := <-refresh; err != nil {
		t.Errorf("the refresh = %v", err)
	}
	if err := <-done; err != nil {
		t.Fatalf("Save after the refresh = %v; want it saved", err)
	}
	r := mustLoad(t, a, "forge").Record
	if want := mustTarget(t, moved.conn(), forgeOptions...); !want.heldBy(&r) || r.Token.Reveal() != "ghu_2" || r.RefreshToken.Reveal() != "ghr_2" || r.Binding == rec.Binding {
		t.Errorf("the row = %q at %s; want the refreshed pair at the new address under a new binding", r.Token.Reveal(), r.WebBaseURL)
	}
	if _, err := src.Token(t.Context()); err == nil {
		t.Error("the old address's source still hands out a token; want it to ask for a sign-in")
	}
}

// TestRequireRefusesAGrantReadAsNotHeld drives require over a hand-built
// grant answer, since no shipped family reads a grant as SupportNo.
func TestRequireRefusesAGrantReadAsNotHeld(t *testing.T) {
	answer := func(no ...forgeapi.GrantCap) func(forgeapi.GrantCap) (forgeapi.Support, forgeapi.Evidence) {
		return func(g forgeapi.GrantCap) (forgeapi.Support, forgeapi.Evidence) {
			if slices.Contains(no, g) {
				return forgeapi.SupportNo, forgeapi.Evidence{}
			}
			return forgeapi.SupportUnknown, forgeapi.Evidence{}
		}
	}
	c := &Connector{cfg: Config{Require: []forgeapi.GrantCap{forgeapi.CapReadMergeState}}}
	t.Run("a grant read as not held", func(t *testing.T) {
		err := c.require(answer(forgeapi.CapReadMergeState))
		m, ok := errors.AsType[*MissingGrantsError](err)
		if !ok || !errors.Is(err, ErrCapsInsufficient) || !slices.Equal(m.Grants, []forgeapi.GrantCap{forgeapi.CapReadMergeState}) {
			t.Fatalf("require = %v; want a MissingGrantsError naming read_merge_state", err)
		}
		i := slices.IndexFunc(ownerCodes, func(o httpwire.OwnerCode) bool { return o.Type == reflect.TypeOf(wireError(err)) })
		if i < 0 {
			t.Fatalf("no owner code answers %T", err)
		}
		e := ownerCodes[i].Answer(err, time.Now())
		d, ok := e.Detail.(CapsDetail)
		if e.Code != "forge_caps_insufficient" || !ok || !slices.Equal(d.Missing, []string{"read_merge_state"}) {
			t.Errorf("answer = %+v; want forge_caps_insufficient naming read_merge_state", e)
		}
	})
	t.Run("a grant read as unknown", func(t *testing.T) {
		if err := c.require(answer()); err != nil {
			t.Errorf("require = %v; want nil", err)
		}
	})
}
