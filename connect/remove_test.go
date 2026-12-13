package connect

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/go/masked"
)

// unacknowledgedStore publishes every removal and answers it as a write the
// store could not acknowledge, as a removal whose floor failed to settle
// answers.
type unacknowledgedStore struct{ creds.Store }

func (s *unacknowledgedStore) Remove(key string, prev creds.Record) (bool, error) {
	ok, err := s.Store.Remove(key, prev)
	if err != nil || !ok {
		return ok, err
	}
	return true, creds.ErrNotAcknowledged
}

func (s *unacknowledgedStore) Deferred(e *creds.Events) creds.Store {
	return &unacknowledgedStore{Store: s.Store.Deferred(e)}
}

// unsettledStore answers every LoadSettled with err.
type unsettledStore struct {
	creds.Store
	err error
}

func (s *unsettledStore) LoadSettled(string) (creds.Entry, error) { return creds.Entry{}, s.err }

func (s *unsettledStore) Deferred(e *creds.Events) creds.Store {
	return &unsettledStore{Store: s.Store.Deferred(e), err: s.err}
}

func TestRemoveRemovesTheConfirmedVersion(t *testing.T) {
	f := newForge(t, 0)
	store := newFaultStore(testStore(t))
	c := forgeConnector(t, store, nil)
	saveToken(t, store, "forge", f.conn(), forgeOptions, "ghp_saved")
	v := mustVersion(t, c, "forge")
	if _, err := c.Remove(t.Context(), person, "forge", v); err != nil {
		t.Fatalf("Remove = %v", err)
	}
	if _, ok, err := c.Version(t.Context(), "forge"); ok || err != nil || len(f.Requests()) != 0 {
		t.Errorf("Version = %v, %v after %d forge requests; want an absence and none", ok, err, len(f.Requests()))
	}
	t.Run("sent again after it landed", func(t *testing.T) {
		writes := store.writes()
		if _, err := c.Remove(t.Context(), person, "forge", v); err != nil || store.writes() != writes {
			t.Errorf("Remove = %v with %d writes; want nil and none", err, store.writes()-writes)
		}
	})
	t.Run("a version older than the absence's", func(t *testing.T) {
		d := patDraft(f, "ghp_again")
		later := mustSave(t, c, d, mustCheck(t, c, person, d).Ticket, `{}`)
		if _, err := c.Remove(t.Context(), person, "forge", later); err != nil {
			t.Fatalf("Remove = %v", err)
		}
		if _, err := c.Remove(t.Context(), person, "forge", v); err != nil {
			t.Errorf("Remove of the earlier version = %v; want nil, a later removal took it too", err)
		}
	})
}

func TestRemoveRefusesAVersionTheKeyDoesNotHold(t *testing.T) {
	f := newForge(t, 0)
	store := testStore(t)
	c := forgeConnector(t, store, nil)
	saveToken(t, store, "forge", f.conn(), forgeOptions, "ghp_saved")
	stale := mustVersion(t, c, "forge")
	d := patDraft(f, "ghp_new")
	replaced := mustSave(t, c, d, mustCheck(t, c, person, d).Ticket, `{}`)
	t.Run("a replaced record", func(t *testing.T) {
		if _, err := c.Remove(t.Context(), person, "forge", stale); !errors.Is(err, ErrConnectionChanged) {
			t.Errorf("Remove = %v; want ErrConnectionChanged", err)
		}
		if mustVersion(t, c, "forge") != replaced {
			t.Errorf("the replacement moved")
		}
	})
	t.Run("a key that never held it", func(t *testing.T) {
		if _, err := c.Remove(t.Context(), person, "never", replaced); !errors.Is(err, ErrConnectionChanged) {
			t.Errorf("Remove = %v; want ErrConnectionChanged", err)
		}
	})
	t.Run("an absence in another store's scope", func(t *testing.T) {
		other := testStore(t)
		oc := forgeConnector(t, other, nil)
		saveToken(t, other, "forge", f.conn(), forgeOptions, "ghp_other")
		ov := mustVersion(t, oc, "forge")
		saveToken(t, other, "gone", f.conn(), forgeOptions, "ghp_gone")
		if _, err := oc.Remove(t.Context(), person, "gone", mustVersion(t, oc, "gone")); err != nil {
			t.Fatalf("Setup: Remove = %v", err)
		}
		v := Version{scope: c.cfg.Store.Scope(), binding: ov.binding, settingsRevision: ov.settingsRevision}
		if _, err := oc.Remove(t.Context(), person, "gone", v); !errors.Is(err, ErrConnectionChanged) {
			t.Errorf("Remove = %v; want ErrConnectionChanged", err)
		}
	})
	t.Run("a version naming no state", func(t *testing.T) {
		if _, err := c.Remove(t.Context(), person, "forge", Version{}); !errors.Is(err, ErrVersionInvalid) {
			t.Errorf("Remove = %v; want ErrVersionInvalid", err)
		}
	})
}

func TestRemoveWritesAgainOverARefreshedRecord(t *testing.T) {
	f := newForge(t, 0)
	inner := testStore(t)
	saveToken(t, inner, "forge", f.conn(), forgeOptions, "ghp_saved")
	store := newFaultStore(inner, errLost)
	c := forgeConnector(t, store, nil)
	if _, err := c.Remove(t.Context(), person, "forge", mustVersion(t, c, "forge")); err != nil || store.writes() != 2 {
		t.Errorf("Remove = %v with %d writes; want the second to land", err, store.writes())
	}
	if mustLoad(t, store, "forge").Present {
		t.Errorf("the record is still stored")
	}
}

func TestRemoveChecksTheAuthorityInsideTheCommit(t *testing.T) {
	f := newForge(t, 0)
	store := testStore(t)
	revoked := errors.New("not an owner any more")
	calls := 0
	c := forgeConnector(t, store, func(cfg *Config) {
		cfg.Authorize = func(context.Context, string) error {
			if calls++; calls == 2 {
				return revoked
			}
			return nil
		}
	})
	saveToken(t, store, "forge", f.conn(), forgeOptions, "ghp_saved")
	if _, err := c.Remove(t.Context(), person, "forge", mustVersion(t, c, "forge")); !errors.Is(err, revoked) || calls != 2 {
		t.Errorf("Remove = %v after %d authority reads; want the hook's error from the second", err, calls)
	}
	if !mustLoad(t, store, "forge").Present {
		t.Errorf("a refused removal removed the record")
	}
}

func TestRemoveAnswersAnUnknownOutcome(t *testing.T) {
	f := newForge(t, 0)
	inner := testStore(t)
	c := forgeConnector(t, &unacknowledgedStore{Store: inner}, nil)
	saveToken(t, inner, "forge", f.conn(), forgeOptions, "ghp_saved")
	v := mustVersion(t, c, "forge")
	_, err := c.Remove(t.Context(), person, "forge", v)
	var fe *forgeapi.Error
	if !errors.As(err, &fe) || fe.Code != forgeapi.CodeOutcomeUnknown || fe.Op != opRemove || fe.Family != forgeapi.FamilyGitHub || !errors.Is(err, ErrOutcomeUnknown) {
		t.Fatalf("Remove = %v; want %s for github", err, forgeapi.CodeOutcomeUnknown)
	}
	if _, err := c.Remove(t.Context(), person, "forge", v); err != nil {
		t.Errorf("Remove sent again = %v; want nil for the removal that landed", err)
	}
	t.Run("a store that cannot settle", func(t *testing.T) {
		unsettled := forgeConnector(t, &unsettledStore{Store: inner, err: creds.ErrNotAcknowledged}, nil)
		if _, err := unsettled.Remove(t.Context(), person, "forge", v); !errors.Is(err, ErrOutcomeUnknown) {
			t.Errorf("Remove = %v; want ErrOutcomeUnknown, never nil", err)
		}
		if _, ok, err := unsettled.Version(t.Context(), "forge"); ok || !errors.Is(err, creds.ErrNotAcknowledged) {
			t.Errorf("Version = %v, %v; want the store's error, never an absence", ok, err)
		}
	})
	t.Run("a lost store", func(t *testing.T) {
		lost := forgeConnector(t, &unsettledStore{Store: inner, err: creds.ErrWriterLost}, nil)
		_, err := lost.Remove(t.Context(), person, "forge", v)
		if !errors.As(err, &fe) || fe.Code != forgeapi.CodeStoreFailed || fe.Retryable {
			t.Errorf("Remove = %v; want a %s that is not retryable", err, forgeapi.CodeStoreFailed)
		}
	})
}

func TestRemoveRefusesAChangeBetweenItsReadAndItsCommit(t *testing.T) {
	f := newForge(t, 0)
	store := testStore(t)
	commit := &countedCommit{}
	c := forgeConnector(t, store, func(cfg *Config) { cfg.Commit = commit.commit })
	saveToken(t, store, "forge", f.conn(), forgeOptions, "ghp_saved")
	v := mustVersion(t, c, "forge")
	var winner creds.Record
	commit.before = func() {
		e := mustLoad(t, store, "forge")
		next := e.Record
		next.Settings = settingsOf(t, `{"winner":1}`)
		var ok bool
		var err error
		if winner, ok, err = store.Replace("forge", e.Record, next); err != nil || !ok {
			t.Fatalf("Setup: Replace = %v, %v", ok, err)
		}
	}
	if _, err := c.Remove(t.Context(), person, "forge", v); !errors.Is(err, ErrConnectionChanged) {
		t.Errorf("Remove = %v; want ErrConnectionChanged", err)
	}
	if e := mustLoad(t, store, "forge"); !e.Present || !e.Record.Equal(&winner) {
		t.Errorf("the winner's record changed")
	}
}

func TestRemoveAfterARefreshRemovesTheRecord(t *testing.T) {
	f := newRefreshingForge(t)
	store := testStore(t)
	tg := mustTarget(t, f.conn(), [32]byte{}, forgeOptions...)
	now := time.Now()
	rec := tg.record(&creds.Record{
		Kind: forgeapi.CredKindRotatingOAuth, Token: masked.NewSecret("ghu_1"), RefreshToken: masked.NewSecret("ghr_1"),
		ClientID: "Iv1.client", Issued: now.Add(-8 * time.Hour), Expiry: now.Add(time.Minute), RefreshExpiry: now.Add(time.Hour),
	}, "person", settingsOf(t, `{}`))
	if _, ok, err := store.Create("forge", 0, rec); err != nil || !ok {
		t.Fatalf("Setup: Create = %v, %v", ok, err)
	}
	c := forgeConnector(t, store, nil)
	v := mustVersion(t, c, "forge")
	mustCheck(t, c, person, &Draft{Key: "forge", Connection: f.conn(), Keep: Keep{Credential: true}})
	if e := mustLoad(t, store, "forge"); e.Record.Token.Reveal() != "ghu_2" {
		t.Fatalf("Setup: the check did not refresh the record")
	}
	if _, err := c.Remove(t.Context(), person, "forge", v); err != nil {
		t.Errorf("Remove = %v; want the refreshed record removed", err)
	}
	if mustLoad(t, store, "forge").Present {
		t.Errorf("the record is still stored")
	}
}
