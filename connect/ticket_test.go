package connect

import (
	"errors"
	"slices"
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
	open := func(c *Connector, caller Caller, d *Draft) error {
		_, err := c.openTicket(ck.Ticket, new(mustCandidate(t, c, caller, d)))
		return err
	}
	t.Run("the same draft", func(t *testing.T) {
		if err := open(c, person, checked()); err != nil {
			t.Errorf("openTicket = %v; want it open", err)
		}
	})
	cases := map[string]func() error{
		"another principal": func() error {
			return open(c, Caller{Principal: "admin", Session: person.Session}, checked())
		},
		"another session": func() error {
			return open(c, Caller{Principal: person.Principal, Session: "s2"}, checked())
		},
		"another key": func() error {
			d := checked()
			d.Key = "other"
			return open(c, person, d)
		},
		"another token": func() error {
			d := checked()
			d.Credential.Token = masked.NewSecret("ghp_two")
			return open(c, person, d)
		},
		"another destination": func() error {
			d := checked()
			d.Connection.Headers[0].Value = masked.NewSecret("gw2")
			return open(c, person, d)
		},
		"another probe": func() error {
			d := checked()
			d.Probe.Needs = append(d.Probe.Needs, "issues:write")
			return open(c, person, d)
		},
		"another kept set": func() error {
			d := checked()
			d.Keep.Headers = []string{"X-Gateway"}
			return open(c, person, d)
		},
		"a kept credential in place of the token": func() error {
			d := checked()
			d.Credential, d.Keep.Credential = Credential{}, true
			return open(c, person, d)
		},
		"after a restart": func() error { return open(forgeConnector(t, store, nil), person, checked()) },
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
			if _, err := c.openTicket(v, new(mustCandidate(t, c, person, checked()))); !errors.Is(err, ErrConnectionChanged) {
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
		tk := ticket{who: cand.who, dest: cand.target.live, cred: cand.cred, probe: cand.probe, kept: cand.kept}
		v, err := c.sealTicket(&tk)
		if err != nil {
			t.Fatalf("sealTicket = %v", err)
		}
		time.Sleep(ticketTTL - time.Second)
		if _, err := c.openTicket(v, &cand); err != nil {
			t.Errorf("openTicket before the expiry = %v; want it open", err)
		}
		time.Sleep(time.Second)
		if _, err := c.openTicket(v, &cand); !errors.Is(err, ErrConnectionChanged) {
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
	tk := ticket{who: cand.who, dest: cand.target.live, cred: cand.cred, grant: cand.target.grant, probe: cand.probe, kept: cand.kept}
	v, err := c.sealTicket(&tk)
	if err != nil {
		t.Fatalf("sealTicket = %v", err)
	}
	if _, err := c.openTicket(v, &cand); err != nil {
		t.Errorf("openTicket = %v; want it open for its own installation", err)
	}
	other := mustCandidate(t, c, person, draft(creds.InstallationOfUser("acme")))
	if _, err := c.openTicket(v, &other); !errors.Is(err, ErrConnectionChanged) {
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
		expected: 7, next: 1<<63 - 1, expires: 1_900_000_000, who: [32]byte{1}, dest: [32]byte{2}, cred: [32]byte{3},
		grant: [32]byte{5}, probe: [32]byte{6}, kept: [32]byte{7},
	}
	b := want.encode()
	if got, ok := decodeTicket(b); !ok || got != want {
		t.Fatalf("decodeTicket(encode) = %+v, %v; want %+v", got, ok, want)
	}
	for name, bad := range map[string][]byte{"short": b[:len(b)-1], "long": append(slices.Clip(b), 0), "empty": nil} {
		t.Run(name, func(t *testing.T) {
			if _, ok := decodeTicket(bad); ok {
				t.Error("decodeTicket accepted it")
			}
		})
	}
}

// A kept token that stays at its address keeps its binding; every other save
// draws a new one when it is checked.
func TestATicketNamesTheRowBeforeAndAfter(t *testing.T) {
	f := newForge(t, 0)
	store := testStore(t)
	saved := saveToken(t, store, "forge", f.conn(), forgeOptions, "ghp_saved")
	c := forgeConnector(t, store, nil)
	retarget := person
	retarget.Retarget = true
	kept := Keep{Credential: true}
	unsaved := patDraft(f, "ghp_new")
	unsaved.Key = "new"
	for name, tc := range map[string]struct {
		d        *Draft
		expected int64
		stays    bool
	}{
		"the kept token":                 {&Draft{Key: "forge", Connection: f.conn(), Keep: kept}, saved.Binding, true},
		"the kept token at another host": {&Draft{Key: "forge", Connection: newForge(t, 0).conn(), Keep: kept}, saved.Binding, false},
		"a new token":                    {patDraft(f, "ghp_new"), saved.Binding, false},
		"a new connection":               {unsaved, 0, false},
	} {
		t.Run(name, func(t *testing.T) {
			ck, err := c.Check(t.Context(), retarget, tc.d)
			if err != nil {
				t.Fatalf("Check = %v", err)
			}
			tk, err := c.openTicket(ck.Ticket, new(mustCandidate(t, c, retarget, tc.d)))
			if err != nil || tk.expected != tc.expected || tk.next <= 0 || (tk.next == tc.expected) != tc.stays {
				t.Errorf("ticket = %d to %d, %v; want %d, kept %v", tk.expected, tk.next, err, tc.expected, tc.stays)
			}
		})
	}
}
