package forgewire

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
)

func TestRemoveRemovesTheConfirmedVersion(t *testing.T) {
	a := testStore(t)
	c := mustConnector(t, a)
	made := saveToken(t, a, "forge", githubConn, nil, "ghp_saved")
	stale := VersionOf(made.Binding)
	made = saveToken(t, a, "forge", githubConn, nil, "ghp_later")
	if _, err := c.Remove(t.Context(), person, "forge", stale, a.remove); !errors.Is(err, ErrConnectionChanged) {
		t.Errorf("Remove at a stale version = %v; want ErrConnectionChanged", err)
	}
	if _, err := c.Remove(t.Context(), person, "forge", Version{}, a.remove); !errors.Is(err, ErrConnectionChanged) {
		t.Errorf("Remove of a saved credential at no version = %v; want ErrConnectionChanged", err)
	}
	if saves, _ := a.counts(); saves != 0 || !mustLoad(t, a, "forge").Present {
		t.Errorf("a refused removal ran the consumer's %d time(s); want none", saves)
	}
	var got Removing
	run := func(ctx context.Context, r *Removing) error { got = *r; return a.remove(ctx, r) }
	if _, err := c.Remove(t.Context(), person, "forge", VersionOf(made.Binding), run); err != nil {
		t.Fatalf("Remove = %v", err)
	}
	if got.Key != "forge" || got.Caller != person || got.Expected != made.Binding || !got.Record.Equal(&made) || mustLoad(t, a, "forge").Present {
		t.Errorf("Removing = %+v; want the key, the caller and the saved record", got)
	}
	t.Run("sent again", func(t *testing.T) {
		if removed, err := c.Remove(t.Context(), person, "forge", VersionOf(made.Binding), a.remove); err != nil || removed.Revoked {
			t.Errorf("Remove again = %+v, %v; want success", removed, err)
		}
	})
}

// A connection whose credential is gone or does not open can go too.
func TestRemoveTakesAConnectionWithoutACredential(t *testing.T) {
	a := testStore(t)
	c := mustConnector(t, a)
	t.Run("no row", func(t *testing.T) {
		a.names["forge"] = "restored"
		if _, err := c.Remove(t.Context(), person, "forge", Version{}, a.remove); err != nil || a.name("forge") != "" {
			t.Errorf("Remove = %v, the name %q left; want it gone", err, a.name("forge"))
		}
	})
	t.Run("a row that does not open", func(t *testing.T) {
		a.Put("forge", creds.Stored{Binding: 7})
		if removed, err := c.Remove(t.Context(), person, "forge", VersionOf(7), a.remove); err != nil || removed.Revoked || mustLoad(t, a, "forge").Present {
			t.Errorf("Remove = %+v, %v; want it gone and nothing revoked", removed, err)
		}
	})
}

func TestRemoveAsksTheAuthorityAgainBeforeItsWrite(t *testing.T) {
	for _, call := range []int{1, 2} {
		t.Run(fmt.Sprintf("refused at call %d", call), func(t *testing.T) {
			a := testStore(t)
			calls := 0
			c := forgeConnector(t, a, func(cfg *Config) {
				cfg.Authorize = func(context.Context, string) error {
					if calls++; calls == call {
						return errNoSaveAuthority
					}
					return nil
				}
			})
			made := saveToken(t, a, "forge", githubConn, nil, "ghp_saved")
			if _, err := c.Remove(t.Context(), person, "forge", VersionOf(made.Binding), a.remove); !errors.Is(err, errNoSaveAuthority) {
				t.Errorf("Remove = %v; want the hook's error", err)
			}
			if saves, _ := a.counts(); saves != 0 || !mustLoad(t, a, "forge").Present {
				t.Errorf("a refused removal ran the consumer's %d time(s); want none", saves)
			}
		})
	}
}

// A removal whose answer was lost landed where its row is gone, and its token
// is ended then too.
func TestARemovalOfUnknownOutcomeIsLookedUp(t *testing.T) {
	t.Run("landed", func(t *testing.T) {
		rc := newRevokeCase(t, &issuerWire{status: http.StatusOK}, gitlabRevokeConn())
		rc.app.failSave, rc.app.landed = errStoreFault, true
		if removed := rc.remove(t); !removed.Revoked {
			t.Errorf("Remove = %+v; want the token of a removal that landed revoked", removed)
		}
	})
	t.Run("not to be looked up", func(t *testing.T) {
		rc := newRevokeCase(t, &issuerWire{status: http.StatusOK}, gitlabRevokeConn())
		rc.app.failSave, rc.app.landed = errStoreFault, true
		rc.app.inSave = func() { rc.app.setLoadErr(errStoreFault) }
		for _, try := range []string{"the first try", "a second one"} {
			_, err := rc.c.Remove(t.Context(), person, "forge", VersionOf(rc.rec.Binding), rc.run)
			if !errors.Is(err, ErrOutcomeUnknown) || wireCode(err) != "outcome_unknown" || len(rc.wire.sent()) != 0 {
				t.Errorf("%s = %v after %d request(s); want ErrOutcomeUnknown and the token left alone", try, err, len(rc.wire.sent()))
			}
		}
	})
	t.Run("not landed", func(t *testing.T) {
		rc := newRevokeCase(t, &issuerWire{status: http.StatusOK}, gitlabRevokeConn())
		rc.app.failSave = errStoreFault
		_, err := rc.c.Remove(t.Context(), person, "forge", VersionOf(rc.rec.Binding), rc.run)
		if fe, ok := errors.AsType[*forgeapi.Error](err); !ok || !errors.Is(err, ErrOutcomeUnknown) || fe.Op != opRemove || fe.Family != forgeapi.FamilyGitLab || len(rc.wire.sent()) != 0 {
			t.Fatalf("Remove = %v after %d request(s); want ErrOutcomeUnknown of Remove for gitlab and none", err, len(rc.wire.sent()))
		}
		rc.app.failSave = ErrNothingSaved
		if _, err := rc.c.Remove(t.Context(), person, "forge", VersionOf(rc.rec.Binding), rc.run); err == nil || errors.Is(err, ErrOutcomeUnknown) {
			t.Errorf("Remove once the row shows that nothing landed = %v; want a store failure", err)
		}
		if removed := rc.remove(t); !removed.Revoked {
			t.Errorf("Remove again = %+v; want it removed and revoked", removed)
		}
	})
}

// A refresh in flight ends before the removal, so the credential handed on to
// be revoked is the last one the forge gave.
func TestRemoveWaitsForTheRefresh(t *testing.T) {
	f := newRefreshingForge(t)
	a := testStore(t)
	made := dueToken(t, a, f)
	c := forgeConnector(t, a, nil)
	f.reached, f.stall = make(chan struct{}, 1), make(chan struct{})
	src, err := a.custody.Source(f.conn(), "forge", made.Binding, forgeOptions...)
	if err != nil {
		t.Fatalf("Setup: Source = %v", err)
	}
	refresh := make(chan struct{})
	go func() { defer close(refresh); _, _ = src.Token(context.Background()) }()
	<-f.reached
	var token string
	done := make(chan error, 1)
	go func() {
		_, err := c.Remove(context.Background(), person, "forge", VersionOf(made.Binding), func(ctx context.Context, r *Removing) error {
			token = r.Record.Token.Reveal()
			return a.remove(ctx, r)
		})
		done <- err
	}()
	close(f.stall)
	<-refresh
	if err := <-done; err != nil || token != "ghu_2" || mustLoad(t, a, "forge").Present {
		t.Errorf("Remove = %v with %q; want the refreshed token's row gone", err, token)
	}
}
