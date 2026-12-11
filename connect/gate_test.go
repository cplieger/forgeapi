package connect

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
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
