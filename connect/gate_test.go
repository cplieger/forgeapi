package connect

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/go/masked"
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

func TestAMarkedKeptTokenIsNeverSent(t *testing.T) {
	f := newForge(t, 0)
	store := testStore(t)
	store.seedSecret(t, "forge", f.conn(), [32]byte{}, forgeOptions, creds.Record{
		Kind: forgeapi.CredKindStatic, Token: masked.NewSecret("ghp_saved"), Usability: creds.UsabilityReconnectRequired,
	})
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
	store.seedSecret(t, "app", f.conn(), creds.DigestGrant(org, creds.FullGrant()), forgeOptions, creds.Record{Kind: forgeapi.CredKindAppInstallation})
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

func TestARowThatDoesNotOpenAsksForANewCredential(t *testing.T) {
	f := newForge(t, 0)
	store := testStore(t)
	store.Put("forge", creds.Stored{Binding: 7})
	c := forgeConnector(t, store, nil)
	if _, err := c.Check(t.Context(), person, &Draft{Key: "forge", Connection: f.conn(), Keep: Keep{Credential: true}}); !errors.Is(err, ErrReconnectRequired) || len(f.Requests()) != 0 {
		t.Errorf("Check = %v after %d requests; want ErrReconnectRequired and none", err, len(f.Requests()))
	}
	d := patDraft(f, "ghp_new")
	mustSave(t, c, store, d, mustCheck(t, c, person, d).Ticket, "x")
	if r := mustLoad(t, store, "forge").Record; r.Token.Reveal() != "ghp_new" || store.last.Expected != 7 {
		t.Errorf("the row holds %q over binding %d; want the new token over 7", r.Token.Reveal(), store.last.Expected)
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
			rec := creds.Record{Kind: forgeapi.CredKindStatic, Token: masked.NewSecret("ghp_saved")}
			test.mark(&rec)
			store.seedSecret(t, "forge", saved.conn(), [32]byte{}, forgeOptions, rec)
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

func TestCheckAnswersTheStoresRefusal(t *testing.T) {
	f := newForge(t, 0)
	t.Run("a key the store refuses", func(t *testing.T) {
		c := forgeConnector(t, testStore(t), nil)
		d := &Draft{Key: "a\x01b", Connection: f.conn(), Keep: Keep{Credential: true}}
		if _, err := c.Check(t.Context(), person, d); !errors.Is(err, ErrDraftInvalid) {
			t.Errorf("Check = %v; want ErrDraftInvalid", err)
		}
	})
	t.Run("a store that does not read", func(t *testing.T) {
		store := testStore(t)
		var logs strings.Builder
		c := forgeConnector(t, store, func(cfg *Config) { cfg.Logger = slog.New(slog.NewTextHandler(&logs, nil)) })
		store.setLoadErr(errStoreFault)
		_, err := c.Check(t.Context(), person, patDraft(f, "ghp_one"))
		if fe, ok := errors.AsType[*forgeapi.Error](err); !ok || fe.Code != forgeapi.CodeStoreFailed || fe.Op != opCheck || !fe.Retryable {
			t.Errorf("Check = %v; want a retryable store failure of Check", err)
		}
		if !strings.Contains(logs.String(), "op=Check") || strings.Count(logs.String(), "\n") != 1 {
			t.Errorf("logs = %q; want one line for the Check", logs.String())
		}
	})
	t.Run("a custody that was shut down", func(t *testing.T) {
		store := testStore(t)
		saveToken(t, store, "forge", f.conn(), forgeOptions, "ghp_saved")
		if err := store.custody.Shutdown(t.Context()); err != nil {
			t.Fatalf("Setup: Shutdown = %v", err)
		}
		_, err := forgeConnector(t, store, nil).Check(t.Context(), person, &Draft{Key: "forge", Connection: f.conn(), Keep: Keep{Credential: true}})
		if fe, ok := errors.AsType[*forgeapi.Error](err); !ok || fe.Code != forgeapi.CodeStoreFailed || !errors.Is(err, creds.ErrClosed) {
			t.Errorf("Check of a kept token = %v; want a store failure reaching ErrClosed", err)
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
	f := newForge(t, 0)
	store := testStore(t)
	c := forgeConnector(t, store, nil)
	d := patDraft(f, "ghp_one")
	ticket := mustCheck(t, c, person, d).Ticket
	sent := len(f.Requests())
	store.setLoadErr(errStoreFault)
	w := newDeviceWire(codesOf(dotCom+"/login/device", 5, 900))
	dc := deviceConnector(t, store, w, nil)
	for op, run := range map[string]func() error{
		opCheck:  func() error { _, err := c.Check(t.Context(), person, d); return err },
		opSave:   func() error { _, err := c.Save(t.Context(), person, d, ticket, store.save("x")); return err },
		opRemove: func() error { _, err := c.Remove(t.Context(), person, "forge", VersionOf(1), store.remove); return err },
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
		if strings.Contains(err.Error(), "secret-text") {
			t.Errorf("%s = %v; carries the store's own text", op, err)
		}
		if e, ok := errors.AsType[*httpwire.Error](wireError(err)); !ok || e.Code != httpwire.CodeStoreUnavailable {
			t.Errorf("%s on the wire = %v; want %s", op, wireError(err), httpwire.CodeStoreUnavailable)
		}
	}
	if saves, _ := store.counts(); saves != 0 || len(f.Requests()) != sent || w.count("start") != 0 {
		t.Errorf("%d save(s), %d forge request(s), %d start(s); want none", saves, len(f.Requests())-sent, w.count("start"))
	}
}

// TestUsableRefusesATokenThatIsOver holds, by a fixed clock, each saved token
// that may or may not be sent as it is saved: every end reason Standing
// answers for a token record, a token past its expiry a refresh could renew,
// and the due or lapsed ones that go.
func TestUsableRefusesATokenThatIsOver(t *testing.T) {
	now := time.Unix(1_900_000_000, 0)
	rotating := creds.Record{
		Kind: forgeapi.CredKindRotatingOAuth, Family: forgeapi.FamilyGitLab,
		Token: masked.NewSecret("glat_saved"), RefreshToken: masked.NewSecret("glrt_saved"),
		Issued: now.Add(-time.Hour), Expiry: now.Add(time.Hour), RefreshExpiry: now.Add(24 * time.Hour),
	}
	static := creds.Record{Kind: forgeapi.CredKindStatic, Family: forgeapi.FamilyGitLab, Token: masked.NewSecret("glpat_saved")}
	for _, test := range []struct {
		edit   func(*creds.Record)
		name   string
		reason string
		from   creds.Record
	}{
		{name: "a live rotating token", from: rotating, edit: func(*creds.Record) {}},
		{name: "a static token stating no expiry", from: static, edit: func(*creds.Record) {}},
		{name: "a static token before its expiry", from: static, edit: func(r *creds.Record) { r.Expiry = now.Add(time.Minute) }},
		{name: "a token due for a refresh", from: rotating, edit: func(r *creds.Record) { r.Expiry = now.Add(time.Minute) }},
		{name: "a fresh token whose refresh token lapsed", from: rotating, edit: func(r *creds.Record) { r.RefreshExpiry = now }},
		{name: "a static token past its expiry", from: static, edit: func(r *creds.Record) { r.Expiry = now }, reason: "expired"},
		{name: "a rotating token past its expiry with no refresh token", from: rotating, edit: func(r *creds.Record) {
			r.Expiry, r.RefreshToken, r.RefreshExpiry = now, masked.Secret{}, time.Time{}
		}, reason: "expired"},
		{name: "a rotating token stating no expiry", from: rotating, edit: func(r *creds.Record) { r.Expiry = time.Time{} }, reason: "cannot_refresh"},
		{name: "a due token whose refresh token lapsed", from: rotating, edit: func(r *creds.Record) {
			r.Expiry, r.RefreshExpiry = now.Add(time.Minute), now
		}, reason: "grant_lapsed"},
		{name: "a spent token", from: rotating, edit: func(r *creds.Record) { r.Usability = creds.UsabilitySpent }, reason: "spent"},
		{name: "a token marked for reconnection", from: static, edit: func(r *creds.Record) { r.Usability = creds.UsabilityReconnectRequired }, reason: "refused"},
		{name: "a token past its expiry the store would refresh", from: rotating, edit: func(r *creds.Record) { r.Expiry = now }, reason: "expired_unrefreshed"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var logs strings.Builder
			untimed := &slog.HandlerOptions{ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
				if a.Key == slog.TimeKey {
					return slog.Attr{}
				}
				return a
			}}
			c := &Connector{now: func() time.Time { return now }, cfg: Config{Logger: slog.New(slog.NewTextHandler(&logs, untimed))}}
			rec := test.from
			test.edit(&rec)
			err := c.usable(opSave, &rec)
			switch test.reason {
			case "":
				if err != nil {
					t.Errorf("usable = %v; want nil", err)
				}
			default:
				if fe, ok := errors.AsType[*forgeapi.Error](err); !ok || fe.Code != forgeapi.CodeReconnectRequired || fe.Op != opSave || fe.Family != forgeapi.FamilyGitLab {
					t.Errorf("usable = %#v; want %s of Save for gitlab", err, forgeapi.CodeReconnectRequired)
				}
			}
			want := ""
			if test.reason != "" {
				want = "level=WARN msg=\"connect refused the saved token\" op=Save family=gitlab reason=" + test.reason + "\n"
			}
			if logs.String() != want {
				t.Errorf("logs = %q; want %q", logs.String(), want)
			}
		})
	}
}
