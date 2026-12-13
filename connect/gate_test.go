package connect

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/go/masked"
	"github.com/cplieger/go/sealed/v2"
)

// gatewayConn is f's connection behind a gateway header.
func gatewayConn(f *fakeForge, value string) forgeapi.Connection {
	conn := f.conn()
	conn.Headers = []forgeapi.Header{{Name: "X-Gateway", Value: masked.NewSecret(value)}}
	return conn
}

func TestTheGateRefusesARetargetBeforeAnyRequest(t *testing.T) {
	saved, moved := newForge(t, 0), newForge(t, 0)
	store := testStore(t)
	saveToken(t, store, "forge", gatewayConn(saved, "gw"), forgeOptions, "ghp_saved")
	c := forgeConnector(t, store, nil)
	keepHeader := func(conn forgeapi.Connection) *Draft {
		return &Draft{Key: "forge", Connection: conn, Credential: Credential{Token: masked.NewSecret("ghp_new")}, Keep: Keep{Headers: []string{"x-gateway"}}}
	}
	keepToken := func(conn forgeapi.Connection) *Draft {
		return &Draft{Key: "forge", Connection: conn, Keep: Keep{Credential: true}}
	}
	sent := func() int { return len(saved.Requests()) + len(moved.Requests()) }
	refusals := map[string]struct {
		d    *Draft
		c    *Connector
		want error
	}{
		"a new token beside a kept header, at another host": {keepHeader(gatewayConn(moved, "gw")), c, ErrSecretRetarget},
		"the kept token at another host":                    {keepToken(gatewayConn(moved, "gw")), c, ErrSecretRetarget},
		"the kept token behind another gateway value":       {keepToken(gatewayConn(saved, "gw2")), c, ErrSecretRetarget},
		"a kept header of a key with no saved record":       {func() *Draft { d := keepHeader(gatewayConn(saved, "gw")); d.Key = "unsaved"; return d }(), c, ErrConnectionChanged},
		"a kept App key over a saved token": {
			&Draft{Key: "forge", Connection: gatewayConn(saved, "gw"), Keep: Keep{Credential: true}, Credential: Credential{App: &AppKey{Signer: appSigner(t), Issuer: "Iv1", Installation: creds.OnlyInstallation(), Grant: creds.FullGrant()}}},
			c, ErrDraftInvalid,
		},
	}
	for name, tc := range refusals {
		t.Run(name, func(t *testing.T) {
			if _, err := tc.c.Check(t.Context(), person, tc.d); !errors.Is(err, tc.want) {
				t.Errorf("Check = %v; want %v", err, tc.want)
			}
			if n := sent(); n != 0 {
				t.Errorf("the forges saw %d requests; want none", n)
			}
		})
	}
	t.Run("the person's authorised retarget sends the saved token there", func(t *testing.T) {
		ck, err := c.Check(t.Context(), Caller{Principal: person.Principal, Session: person.Session, Retarget: true}, keepToken(gatewayConn(moved, "gw")))
		if err != nil || ck.Ticket == "" {
			t.Fatalf("Check = %v; want the check answered", err)
		}
		if moved.Sent("GET /user") == 0 || len(saved.Requests()) != 0 {
			t.Errorf("requests: moved %d to GET /user, saved %d; want the moved forge alone", moved.Sent("GET /user"), len(saved.Requests()))
		}
	})
	t.Run("a new token beside a kept header at the saved destination", func(t *testing.T) {
		if _, err := c.Check(t.Context(), person, keepHeader(gatewayConn(saved, "gw"))); err != nil {
			t.Errorf("Check = %v; want the check answered", err)
		}
	})
	t.Run("the kept token at the saved destination", func(t *testing.T) {
		before := saved.Sent("GET /user")
		if _, err := c.Check(t.Context(), person, keepToken(gatewayConn(saved, "gw"))); err != nil || saved.Sent("GET /user") == before {
			t.Errorf("Check = %v; want the check answered at the saved forge", err)
		}
	})
}

func TestAKeptTokenIsSentThroughTheStore(t *testing.T) {
	f := newForge(t, 0)
	store := testStore(t)
	tg := mustTarget(t, f.conn(), [32]byte{}, forgeOptions...)
	rec := tg.record(&creds.Record{Kind: forgeapi.CredKindStatic, Token: masked.NewSecret("ghp_saved")}, "person", settingsOf(t, `{}`))
	rec.Usability = creds.UsabilityReconnectRequired
	if _, ok, err := store.Create("forge", 0, rec); err != nil || !ok {
		t.Fatalf("Setup: Create = %v, %v", ok, err)
	}
	c := forgeConnector(t, store, nil)
	var fe *forgeapi.Error
	if _, err := c.Check(t.Context(), person, &Draft{Key: "forge", Connection: f.conn(), Keep: Keep{Credential: true}}); !errors.As(err, &fe) || fe.Code != forgeapi.CodeReconnectRequired {
		t.Errorf("Check = %v; want %s for a token marked for reconnection", err, forgeapi.CodeReconnectRequired)
	}
	if n := f.Sent("GET /user"); n != 0 {
		t.Errorf("the forge read the account %d times; want the marked token never sent", n)
	}
}

func TestTheGateComparesWithTheOptionsOfTheSave(t *testing.T) {
	store := testStore(t)
	saveToken(t, store, "forge", gheConn, nil, "ghp_saved")
	c := forgeConnector(t, store, nil)
	if _, err := c.Check(t.Context(), person, &Draft{Key: "forge", Connection: gheConn, Keep: Keep{Credential: true}}); !errors.Is(err, ErrSecretRetarget) {
		t.Errorf("Check = %v; want ErrSecretRetarget for private addresses and plain HTTP allowed since the save", err)
	}
}

func TestTheGateRefusesAKeptAppKeyForAnotherInstallation(t *testing.T) {
	f := newForge(t, 0)
	store := testStore(t)
	org := creds.InstallationOfOrg("acme")
	tg := mustTarget(t, f.conn(), creds.DigestGrant(org, creds.FullGrant()), forgeOptions...)
	if _, ok, err := store.Create("app", 0, tg.record(&creds.Record{Kind: forgeapi.CredKindAppInstallation}, "", settingsOf(t, `{}`))); err != nil || !ok {
		t.Fatalf("Setup: Create = %v, %v", ok, err)
	}
	c := forgeConnector(t, store, nil)
	d := &Draft{Key: "app", Connection: f.conn(), Keep: Keep{Credential: true}, Credential: Credential{App: &AppKey{
		Signer: appSigner(t), Issuer: "Iv1.one", Installation: creds.InstallationOfUser("acme"), Grant: creds.FullGrant(),
	}}}
	if _, err := c.Check(t.Context(), person, d); !errors.Is(err, ErrSecretRetarget) {
		t.Errorf("Check = %v; want ErrSecretRetarget", err)
	}
	d.Credential.App = nil
	if _, err := c.Check(t.Context(), person, d); !errors.Is(err, ErrDraftInvalid) {
		t.Errorf("Check of a kept token over an App record = %v; want ErrDraftInvalid", err)
	}
	if n := len(f.Requests()); n != 0 {
		t.Errorf("the forge saw %d requests; want none", n)
	}
}

func TestTheGateRefusesARecordThatNoLongerOpens(t *testing.T) {
	f := newForge(t, 0)
	dir := filepath.Join(t.TempDir(), "credentials")
	first := openAt(t, dir)
	saveToken(t, first, "forge", f.conn(), forgeOptions, "ghp_saved")
	if err := first.Close(); err != nil {
		t.Fatalf("Setup: Close = %v", err)
	}
	store, err := creds.OpenFileStore(dir, creds.WithSealer(sealed.New([32]byte{1, 2, 3})))
	if err != nil {
		t.Fatalf("Setup: OpenFileStore = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	c := forgeConnector(t, store, nil)
	if _, err := c.Check(t.Context(), person, &Draft{Key: "forge", Connection: f.conn(), Keep: Keep{Credential: true}}); !errors.Is(err, ErrReconnectRequired) {
		t.Errorf("Check = %v; want ErrReconnectRequired", err)
	}
	if n := len(f.Requests()); n != 0 {
		t.Errorf("the forge saw %d requests; want none", n)
	}
}

// errNoSaveAuthority is an Authorize refusal.
var errNoSaveAuthority = errors.New("no save authority")

func TestARetargetAsksTheSaveAuthority(t *testing.T) {
	saved, moved := newForge(t, 0), newForge(t, 0)
	store := testStore(t)
	saveToken(t, store, "forge", saved.conn(), forgeOptions, "ghp_saved")
	asked := 0
	c := forgeConnector(t, store, func(cfg *Config) {
		cfg.Authorize = func(context.Context, string) error {
			asked++
			return errNoSaveAuthority
		}
	})
	retarget := Caller{Principal: person.Principal, Session: person.Session, Retarget: true}
	t.Run("a kept token for another host", func(t *testing.T) {
		d := &Draft{Key: "forge", Connection: moved.conn(), Keep: Keep{Credential: true}}
		if _, err := c.Check(t.Context(), retarget, d); !errors.Is(err, errNoSaveAuthority) {
			t.Errorf("Check = %v; want Authorize's refusal", err)
		}
		if n := len(moved.Requests()); n != 0 {
			t.Errorf("the new host saw %d requests; want none", n)
		}
	})
	t.Run("a kept token at its saved host", func(t *testing.T) {
		asked = 0
		d := &Draft{Key: "forge", Connection: saved.conn(), Keep: Keep{Credential: true}}
		if _, err := c.Check(t.Context(), retarget, d); err != nil || asked != 0 {
			t.Errorf("Check = %v with Authorize asked %d times; want the check answered and Authorize not asked", err, asked)
		}
	})
}

func TestARetargetRefusesATokenTheStoreHandsToNoOne(t *testing.T) {
	for _, test := range []struct {
		mark func(*creds.Record)
		name string
	}{
		{name: "reconnect required", mark: func(r *creds.Record) { r.Usability = creds.UsabilityReconnectRequired }},
		{name: "spent", mark: func(r *creds.Record) { r.Usability = creds.UsabilitySpent }},
		{name: "expired", mark: func(r *creds.Record) { r.Expiry = time.Now().Add(-time.Minute) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			saved, moved := newForge(t, 0), newForge(t, 0)
			store := testStore(t)
			tg := mustTarget(t, saved.conn(), [32]byte{}, forgeOptions...)
			rec := tg.record(&creds.Record{Kind: forgeapi.CredKindStatic, Token: masked.NewSecret("ghp_saved")}, "person", settingsOf(t, `{}`))
			test.mark(&rec)
			if _, ok, err := store.Create("forge", 0, rec); err != nil || !ok {
				t.Fatalf("Setup: Create = %v, %v", ok, err)
			}
			c := forgeConnector(t, store, nil)
			d := &Draft{Key: "forge", Connection: moved.conn(), Keep: Keep{Credential: true}}
			_, err := c.Check(t.Context(), Caller{Principal: person.Principal, Session: person.Session, Retarget: true}, d)
			if fe, ok := errors.AsType[*forgeapi.Error](err); !ok || fe.Code != forgeapi.CodeReconnectRequired || strings.Contains(err.Error(), "ghp_saved") {
				t.Errorf("Check = %v; want %s naming no token", err, forgeapi.CodeReconnectRequired)
			}
			if n := len(moved.Requests()) + len(saved.Requests()); n != 0 {
				t.Errorf("the forges saw %d requests; want none", n)
			}
		})
	}
}

// TestARetargetRefusesATokenARefreshHolds stalls the store's own refresh of
// a saved rotating token, so the record carries the store's refreshing mark,
// and retargets the token meanwhile.
func TestARetargetRefusesATokenARefreshHolds(t *testing.T) {
	saved, moved := newRefreshingForge(t), newForge(t, 0)
	saved.mu.Lock()
	saved.reached, saved.stall = make(chan struct{}), make(chan struct{})
	saved.mu.Unlock()
	release := sync.OnceFunc(func() { close(saved.stall) })
	t.Cleanup(release)
	store := testStore(t)
	tg := mustTarget(t, saved.conn(), [32]byte{}, forgeOptions...)
	now := time.Now()
	rec := tg.record(&creds.Record{
		Kind: forgeapi.CredKindRotatingOAuth, Token: masked.NewSecret("ghu_1"), RefreshToken: masked.NewSecret("ghr_1"),
		ClientID: "Iv1.client", Issued: now.Add(-8 * time.Hour), Expiry: now.Add(time.Minute), RefreshExpiry: now.Add(time.Hour),
	}, "person", settingsOf(t, `{}`))
	if _, ok, err := store.Create("forge", 0, rec); err != nil || !ok {
		t.Fatalf("Setup: Create = %v, %v", ok, err)
	}
	c := forgeConnector(t, store, nil)
	done := make(chan error, 1)
	go func() {
		_, err := c.Check(t.Context(), person, &Draft{Key: "forge", Connection: saved.conn(), Keep: Keep{Credential: true}})
		done <- err
	}()
	<-saved.reached
	if e := mustLoad(t, store, "forge"); e.Record.Usability != creds.UsabilityRefreshing {
		t.Fatalf("Setup: the stored record is %s; want refreshing", e.Record.Usability)
	}
	d := &Draft{Key: "forge", Connection: moved.conn(), Keep: Keep{Credential: true}}
	_, err := c.Check(t.Context(), Caller{Principal: person.Principal, Session: person.Session, Retarget: true}, d)
	release()
	if fe, ok := errors.AsType[*forgeapi.Error](err); !ok || fe.Code != forgeapi.CodeReconnectRequired || fe.Op != opCheck || strings.Contains(err.Error(), "ghu_1") {
		t.Errorf("Check = %v; want %s of Check naming no token", err, forgeapi.CodeReconnectRequired)
	}
	if n := len(moved.Requests()); n != 0 {
		t.Errorf("the moved forge saw %d requests; want none", n)
	}
	if err := <-done; err != nil {
		t.Errorf("the refreshing Check = %v; want it answered", err)
	}
}

func TestCheckAnswersTheStoresRefusal(t *testing.T) {
	f := newForge(t, 0)
	t.Run("a key the store refuses", func(t *testing.T) {
		c := forgeConnector(t, testStore(t), nil)
		d := &Draft{Key: "a\x01b", Connection: f.conn(), Keep: Keep{Credential: true}}
		if _, err := c.Check(t.Context(), person, d); !errors.Is(err, ErrDraftInvalid) {
			t.Errorf("Check = %v; want ErrDraftInvalid", err)
		}
	})
	t.Run("a closed store", func(t *testing.T) {
		store := testStore(t)
		var logs strings.Builder
		c := forgeConnector(t, store, func(cfg *Config) { cfg.Logger = slog.New(slog.NewTextHandler(&logs, nil)) })
		if err := store.Close(); err != nil {
			t.Fatalf("Setup: Close = %v", err)
		}
		_, err := c.Check(t.Context(), person, patDraft(f, "ghp_one"))
		if fe, ok := errors.AsType[*forgeapi.Error](err); !ok || fe.Code != forgeapi.CodeStoreFailed || fe.Op != opCheck || fe.Retryable {
			t.Errorf("Check = %v; want a store failure of Check, not retryable", err)
		}
		if !strings.Contains(logs.String(), "op=Check") || strings.Count(logs.String(), "\n") != 1 {
			t.Errorf("logs = %q; want one line for the Check", logs.String())
		}
	})
	if n := len(f.Requests()); n != 0 {
		t.Errorf("the forge saw %d requests; want none", n)
	}
}

// TestAReadBeforeAnyWriteAnswersAStoreFailure fails the load a check, a
// save's preflight and a device start read before writing anything: each
// answers a retryable store failure, never an unknown outcome.
func TestAReadBeforeAnyWriteAnswersAStoreFailure(t *testing.T) {
	foreign := errors.New("wrapper said secret-text")
	for name, fault := range map[string]error{
		"a storage failure":           creds.ErrStorageFailed,
		"an unsettled write":          creds.ErrNotAcknowledged,
		"an error naming no sentinel": foreign,
	} {
		t.Run(name, func(t *testing.T) {
			f := newForge(t, 0)
			store := newScriptedStore(testStore(t), nil)
			c := forgeConnector(t, store, nil)
			d := patDraft(f, "ghp_one")
			ticket := mustCheck(t, c, person, d).Ticket
			sent := len(f.Requests())
			store.setLoadErr(fault)
			w := newDeviceWire(codesOf(dotCom+"/login/device", 5, 900))
			dc := deviceConnector(t, store, w, nil)
			for op, run := range map[string]func() error{
				opCheck: func() error { _, err := c.Check(t.Context(), person, d); return err },
				opSave:  func() error { _, err := c.Save(t.Context(), person, d, ticket, []byte(`{}`)); return err },
				opStartDevice: func() error {
					_, err := dc.StartDevice(t.Context(), person, deviceDraft("forge"), deviceRequest)
					return err
				},
			} {
				err := run()
				fe, ok := errors.AsType[*forgeapi.Error](err)
				if !ok || fe.Code != forgeapi.CodeStoreFailed || !fe.Retryable || fe.Op != op || errors.Is(err, ErrOutcomeUnknown) {
					t.Errorf("%s = %v; want a retryable store failure of %s, never an unknown outcome", op, err, op)
				}
				if errors.Is(err, foreign) || strings.Contains(err.Error(), "secret-text") {
					t.Errorf("%s = %v; carries the wrapper's error", op, err)
				}
				if e, ok := errors.AsType[*httpwire.Error](wireError(err)); !ok || e.Code != codeStoreDown {
					t.Errorf("%s on the wire = %v; want %s", op, wireError(err), codeStoreDown)
				}
			}
			if store.writes() != 0 || len(f.Requests()) != sent || w.count("start") != 0 {
				t.Errorf("%d write(s), %d forge request(s), %d start(s); want none", store.writes(), len(f.Requests())-sent, w.count("start"))
			}
		})
	}
}

// TestUsableRefusesWhatARetargetCannotSend holds, by a fixed clock, each
// saved token a retarget may not send as saved, stamped with the caller's
// operation.
func TestUsableRefusesWhatARetargetCannotSend(t *testing.T) {
	now := time.Unix(1_900_000_000, 0)
	c := &Connector{now: func() time.Time { return now }}
	live := creds.Record{Kind: forgeapi.CredKindRotatingOAuth, Family: forgeapi.FamilyGitLab, Expiry: now.Add(time.Hour), RefreshExpiry: now.Add(24 * time.Hour)}
	for _, test := range []struct {
		edit    func(*creds.Record)
		name    string
		refused bool
	}{
		{name: "live", edit: func(*creds.Record) {}},
		{name: "stating no expiry", edit: func(r *creds.Record) { r.Expiry, r.RefreshExpiry = time.Time{}, time.Time{} }},
		{name: "marked refreshing", edit: func(r *creds.Record) { r.Usability = creds.UsabilityRefreshing }, refused: true},
		{name: "past its expiry", edit: func(r *creds.Record) { r.Expiry = now }, refused: true},
		{name: "past its refresh token's expiry", edit: func(r *creds.Record) { r.RefreshExpiry = now }, refused: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			rec := live
			test.edit(&rec)
			err := c.usable(opSave, &rec)
			if !test.refused {
				if err != nil {
					t.Errorf("usable = %v; want nil", err)
				}
				return
			}
			if fe, ok := errors.AsType[*forgeapi.Error](err); !ok || fe.Code != forgeapi.CodeReconnectRequired || fe.Op != opSave || fe.Family != forgeapi.FamilyGitLab {
				t.Errorf("usable = %#v; want %s of Save for gitlab", err, forgeapi.CodeReconnectRequired)
			}
		})
	}
}
