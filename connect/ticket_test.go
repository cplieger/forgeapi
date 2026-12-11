package connect

import (
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/go/masked"
)

func TestATicketOpensOnlyForTheDraftItChecked(t *testing.T) {
	f := newForge(t, 0)
	store := testStore(t)
	c := forgeConnector(t, store, nil)
	checked := func() *Draft {
		d := patDraft(f, "ghp_one")
		d.Probe = &Probe{Owner: "person", Needs: []string{"contents:read"}}
		d.Connection.Headers = []forgeapi.Header{{Name: "X-Gateway", Value: masked.NewSecret("gw")}}
		return d
	}
	ck := mustCheck(t, c, person, checked())
	open := func(c *Connector, caller Caller, d *Draft, scope [16]byte) error {
		_, err := c.openTicket(ck.Ticket, scope, new(mustCandidate(t, c, caller, d)))
		return err
	}
	t.Run("the same draft", func(t *testing.T) {
		if err := open(c, person, checked(), store.Scope()); err != nil {
			t.Errorf("openTicket = %v; want it open", err)
		}
	})
	other := forgeConnector(t, store, func(cfg *Config) { cfg.Owner = "someone" })
	other.k, other.tickets = c.k, c.tickets
	cases := map[string]func() error{
		"another principal": func() error {
			return open(c, Caller{Principal: "admin", Session: person.Session}, checked(), store.Scope())
		},
		"another session": func() error {
			return open(c, Caller{Principal: person.Principal, Session: "s2"}, checked(), store.Scope())
		},
		"another owner": func() error { return open(other, person, checked(), store.Scope()) },
		"another scope": func() error { return open(c, person, checked(), [16]byte{1}) },
		"another key": func() error {
			d := checked()
			d.Key = "other"
			return open(c, person, d, store.Scope())
		},
		"another token": func() error {
			d := checked()
			d.Credential.Token = masked.NewSecret("ghp_two")
			return open(c, person, d, store.Scope())
		},
		"another destination": func() error {
			d := checked()
			d.Connection.Headers[0].Value = masked.NewSecret("gw2")
			return open(c, person, d, store.Scope())
		},
		"another probe": func() error {
			d := checked()
			d.Probe.Needs = append(d.Probe.Needs, "issues:write")
			return open(c, person, d, store.Scope())
		},
		"another kept set": func() error {
			d := checked()
			d.Keep.Headers = []string{"X-Gateway"}
			return open(c, person, d, store.Scope())
		},
		"a kept credential in place of the token": func() error {
			d := checked()
			d.Credential, d.Keep.Credential = Credential{}, true
			return open(c, person, d, store.Scope())
		},
		"after a restart": func() error { return open(forgeConnector(t, store, nil), person, checked(), store.Scope()) },
	}
	for name, run := range cases {
		t.Run(name, func(t *testing.T) {
			if err := run(); !errors.Is(err, ErrConnectionChanged) {
				t.Errorf("openTicket = %v; want ErrConnectionChanged", err)
			}
		})
	}
	t.Run("a value that is no ticket", func(t *testing.T) {
		for _, v := range []string{"", "not a ticket", ck.Ticket[:len(ck.Ticket)-2]} {
			if _, err := c.openTicket(v, store.Scope(), new(mustCandidate(t, c, person, checked()))); !errors.Is(err, ErrConnectionChanged) {
				t.Errorf("openTicket(%q) = %v; want ErrConnectionChanged", v, err)
			}
		}
	})
}

func TestATicketExpiresAfterFifteenMinutes(t *testing.T) {
	store := testStore(t)
	synctest.Test(t, func(t *testing.T) {
		c := mustConnector(t, store)
		d := &Draft{Key: "k", Connection: githubConn, Credential: Credential{Token: masked.NewSecret("ghp_one")}}
		cand := mustCandidate(t, c, person, d)
		tk := ticket{scope: store.Scope(), who: cand.who, dest: cand.target.live, cred: cand.cred, probe: cand.probe, kept: cand.kept, from: cand.from, kind: cand.kind}
		v, err := c.sealTicket(&tk)
		if err != nil {
			t.Fatalf("sealTicket = %v", err)
		}
		time.Sleep(ticketTTL - time.Second)
		if _, err := c.openTicket(v, store.Scope(), &cand); err != nil {
			t.Errorf("openTicket before the expiry = %v; want it open", err)
		}
		time.Sleep(time.Second)
		if _, err := c.openTicket(v, store.Scope(), &cand); !errors.Is(err, ErrConnectionChanged) {
			t.Errorf("openTicket at the expiry = %v; want ErrConnectionChanged", err)
		}
	})
}

func TestATicketOpensOnlyForTheInstallationItChecked(t *testing.T) {
	store := testStore(t)
	c := mustConnector(t, store)
	draft := func(sel creds.Installation) *Draft {
		return &Draft{Key: "app", Connection: githubConn, Credential: Credential{App: &AppKey{
			Signer: appSigner(t), Issuer: "Iv1.one", Installation: sel, Grant: creds.FullGrant(),
		}}}
	}
	cand := mustCandidate(t, c, person, draft(creds.InstallationOfOrg("acme")))
	tk := ticket{scope: store.Scope(), who: cand.who, dest: cand.target.live, cred: cand.cred, grant: cand.target.grant, probe: cand.probe, kept: cand.kept, from: cand.from, kind: cand.kind}
	v, err := c.sealTicket(&tk)
	if err != nil {
		t.Fatalf("sealTicket = %v", err)
	}
	if _, err := c.openTicket(v, store.Scope(), &cand); err != nil {
		t.Errorf("openTicket = %v; want it open for its own installation", err)
	}
	other := mustCandidate(t, c, person, draft(creds.InstallationOfUser("acme")))
	if _, err := c.openTicket(v, store.Scope(), &other); !errors.Is(err, ErrConnectionChanged) {
		t.Errorf("openTicket = %v; want ErrConnectionChanged for another installation", err)
	}
}

func TestATicketExpiresAtItsSecond(t *testing.T) {
	tk := ticket{expires: 1_900_000_000}
	if tk.expired(time.Unix(tk.expires-1, 999_999_999)) || !tk.expired(time.Unix(tk.expires, 0)) {
		t.Error("expired is false at its second, or true before it")
	}
}

func TestTicketPayloadRoundTrips(t *testing.T) {
	want := ticket{
		expected: expectation{binding: 7, settingsRevision: 3, absentAt: 2, present: true},
		expires:  1_900_000_000, who: [32]byte{1}, dest: [32]byte{2}, cred: [32]byte{3}, stored: [32]byte{4},
		grant: [32]byte{5}, probe: [32]byte{6}, kept: [32]byte{7}, scope: [16]byte{8}, from: fromDevice,
		kind: forgeapi.CredKindRotatingOAuth,
	}
	b := want.encode()
	if got, ok := decodeTicket(b); !ok || got != want {
		t.Fatalf("decodeTicket(encode) = %+v, %v; want %+v", got, ok, want)
	}
	cases := map[string]func([]byte) []byte{
		"short":           func(b []byte) []byte { return b[:len(b)-1] },
		"long":            func(b []byte) []byte { return append(b, 0) },
		"another format":  func(b []byte) []byte { b[0] = ticketFormat + 1; return b },
		"no provenance":   func(b []byte) []byte { b[1] = 0; return b },
		"past provenance": func(b []byte) []byte { b[1] = byte(fromDevice) + 1; return b },
		"a presence of 2": func(b []byte) []byte { b[3] = 2; return b },
	}
	for name, mod := range cases {
		t.Run(name, func(t *testing.T) {
			if _, ok := decodeTicket(mod(want.encode())); ok {
				t.Error("decodeTicket accepted it")
			}
		})
	}
}

func TestATicketHoldsItsRecordAcrossARefresh(t *testing.T) {
	scope := [16]byte{4}
	rec := creds.Record{Binding: 5, SettingsRevision: 2, Revision: 1, Token: masked.NewSecret("gho_one")}
	tk := ticket{scope: scope, expected: expectationOf(creds.Entry{Record: rec, Present: true})}
	refreshed := rec
	refreshed.Revision, refreshed.Token = 2, masked.NewSecret("gho_two")
	resaved := rec
	resaved.SettingsRevision = 3
	rebound := rec
	rebound.Binding = 6
	cases := []struct {
		name  string
		entry creds.Entry
		scope [16]byte
		want  bool
	}{
		{"the record refreshed", creds.Entry{Record: refreshed, Present: true}, scope, true},
		{"its settings saved again", creds.Entry{Record: resaved, Present: true}, scope, false},
		{"another binding", creds.Entry{Record: rebound, Present: true}, scope, false},
		{"removed since", creds.Entry{AbsentAt: 5}, scope, false},
		{"another scope", creds.Entry{Record: rec, Present: true}, [16]byte{5}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tk.holds(tc.scope, tc.entry); got != tc.want {
				t.Errorf("holds = %v; want %v", got, tc.want)
			}
		})
	}
	t.Run("an absence by its generation", func(t *testing.T) {
		absent := ticket{scope: scope, expected: expectationOf(creds.Entry{AbsentAt: 5})}
		if !absent.holds(scope, creds.Entry{AbsentAt: 5}) || absent.holds(scope, creds.Entry{AbsentAt: 6}) {
			t.Error("an absence held another generation, or not its own")
		}
	})
}

func TestAKeptCredentialsTicketNamesItsLineage(t *testing.T) {
	f := newForge(t, 0)
	store := testStore(t)
	saved := saveToken(t, store, "forge", f.conn(), forgeOptions, "ghp_saved")
	c := forgeConnector(t, store, nil)
	d := &Draft{Key: "forge", Connection: f.conn(), Keep: Keep{Credential: true}}
	ck := mustCheck(t, c, person, d)
	tk, err := c.openTicket(ck.Ticket, store.Scope(), new(mustCandidate(t, c, person, d)))
	if err != nil {
		t.Fatalf("openTicket = %v", err)
	}
	if !tk.holds(store.Scope(), creds.Entry{Record: saved, Present: true}) {
		t.Error("the ticket does not expect the saved record")
	}
	if tk.cred != [32]byte{} || tk.kind != forgeapi.CredKindStatic || tk.from != fromStore {
		t.Errorf("ticket = print %v, %v, %v; want no print, the record's kind, from the store", tk.cred != [32]byte{}, tk.kind, tk.from)
	}
	if tk.stored != c.tokenPrint(saved.Kind, saved.Token, saved.RefreshToken, saved.ClientID) {
		t.Error("the ticket does not print the saved secret the check read")
	}
}
