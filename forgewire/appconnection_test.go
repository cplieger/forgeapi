package forgewire

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
	"github.com/cplieger/forgeapi/v3/gitlab/gitlabtest"
	"github.com/cplieger/go/core/masked"
	"github.com/cplieger/go/httpwire"
)

// appForge is a GitHub serving the App 123456 and the account person, and a
// Connector over an app's store that reaches it.
type appForge struct {
	*githubtest.Fake
	store *app
	c     *Connector
	conn  forgeapi.Connection
	opts  []forgeapi.Option
}

func newAppForge(t *testing.T) *appForge {
	t.Helper()
	a := &appForge{Fake: githubtest.NewTLS(t, forgeapi.ProductGHES), store: testStore(t)}
	a.SetUser(&githubtest.User{Login: "person", ID: 7, Scopes: []string{"repo", "read:org"}})
	a.serve("an-app", 123456)
	a.conn, a.opts = a.Connection()
	a.opts = append(a.opts, forgeapi.WithRetries(0), forgeapi.WithLogger(slog.New(slog.DiscardHandler)))
	a.conn.Family = forgeapi.FamilyGitHub
	a.c = forgeConnector(t, a.store, a.config)
	return a
}

// config takes an App at a's forge.
func (a *appForge) config(c *Config) { c.ClientOptions, c.Apps = a.opts, true }

// serve makes the forge know the keys it is sent as those of the App id.
func (a *appForge) serve(slug string, id int64) {
	a.Apps.SetApp(&githubtest.App{ID: id, Slug: slug, Name: slug, ClientID: "Iv1.one"})
}

func (a *appForge) draft(cred Credential) *Draft {
	return &Draft{Key: "k", Connection: a.conn, Credential: cred, Keep: Keep{Credential: cred.App == nil && cred.Token.IsZero()}}
}

func theApp(key masked.Secret) Credential {
	return Credential{App: &AppKey{Issuer: "Iv1.one", PEM: key}}
}

func (a *appForge) connect(t *testing.T, d *Draft) (Checked, Version) {
	t.Helper()
	ck := mustCheck(t, a.c, person, d)
	return ck, mustSave(t, a.c, a.store, d, ck.Ticket, "x")
}

func TestAnAppIsCheckedAndSavedAsItself(t *testing.T) {
	a := newAppForge(t)
	d := a.draft(theApp(appPEM(t)))
	ck, v := a.connect(t, d)
	if ck.Account != "an-app" || len(ck.Caps.Owners) != 0 || !ck.Caps.OwnersPartial || !ck.Caps.App || ck.Result().Account != "an-app" || ck.Result().Credential != "app" {
		t.Errorf("Check = %+v, want the App by its short name and its owners not read", ck)
	}
	if a.Sent("GET /user") != 0 || a.Sent("GET /user/orgs") != 0 {
		t.Error("the App asked for a user's record")
	}
	rec := mustLoad(t, a.store, "k").Record
	if rec.Kind != forgeapi.CredKindAppJWT || rec.AccountID != 123456 || rec.Account != "an-app" || rec.ClientID != "Iv1.one" || rec.AppKey.IsZero() || !rec.Token.IsZero() {
		t.Errorf("the saved record = %+v, want the App and its key", rec)
	}
	if key, err := a.store.custody.AppKey(t.Context(), a.conn, "k", rec.Binding, a.opts...); err != nil || key == nil {
		t.Errorf("AppKey over the saved row = %v, want a key", err)
	}
	if again := mustSave(t, a.c, a.store, d, ck.Ticket, "x"); again != v {
		t.Errorf("the save sent again = %v, want %v, its own", again, v)
	}
}

func TestAKeptAppKeepsItsKey(t *testing.T) {
	a := newAppForge(t)
	_, v := a.connect(t, a.draft(theApp(appPEM(t))))
	ck, kept := a.connect(t, a.draft(Credential{}))
	if ck.Account != "an-app" || kept != v {
		t.Errorf("a save that keeps the App = %q at %v, want an-app at %v", ck.Account, kept, v)
	}
}

func TestANewKeyOfTheAppReplacesTheOldOne(t *testing.T) {
	a := newAppForge(t)
	_, v := a.connect(t, a.draft(theApp(appPEM(t))))
	old := mustLoad(t, a.store, "k").Record
	if _, next := a.connect(t, a.draft(theApp(pemOf(appKeys()[1])))); next == v {
		t.Error("a new key left the version as it was")
	}
	if rec := mustLoad(t, a.store, "k").Record; rec.AppKey.Equal(old.AppKey) || rec.Binding == old.Binding || rec.AccountID != old.AccountID {
		t.Errorf("the saved record = %+v, want the same App with its new key", rec)
	}
}

func TestAConnectionKeepsItsAccount(t *testing.T) {
	token := Credential{Token: masked.NewSecret("ghp_one")}
	for name, tc := range map[string]struct {
		first, second Credential
		before        func(*appForge)
		saved, found  string
	}{
		"another App":                     {theApp(appPEM(t)), theApp(pemOf(appKeys()[1])), func(a *appForge) { a.serve("other-app", 9) }, "an-app", "other-app"},
		"another person":                  {token, Credential{Token: masked.NewSecret("ghp_two")}, func(a *appForge) { a.SetUser(&githubtest.User{Login: "somebody", ID: 8}) }, "person", "somebody"},
		"a person in an App's place":      {theApp(appPEM(t)), token, func(*appForge) {}, "an-app", "person"},
		"an App in a person's place":      {token, theApp(appPEM(t)), func(*appForge) {}, "person", "an-app"},
		"an App with the person's number": {token, theApp(appPEM(t)), func(a *appForge) { a.serve("an-app", 7) }, "person", "an-app"},
	} {
		t.Run(name, func(t *testing.T) {
			a := newAppForge(t)
			a.connect(t, a.draft(tc.first))
			before := mustLoad(t, a.store, "k").Record
			tc.before(a)
			_, err := a.c.Check(t.Context(), person, a.draft(tc.second))
			changed, ok := errors.AsType[*AccountChangedError](err)
			if !ok || changed.Saved != tc.saved || changed.Found != tc.found {
				t.Errorf("Check = %v, want the change from %s to %s refused", err, tc.saved, tc.found)
			}
			if now := mustLoad(t, a.store, "k").Record; !now.Equal(&before) {
				t.Error("the saved record moved")
			}
		})
	}
	t.Run("a row whose account was never saved takes any", func(t *testing.T) {
		a := newAppForge(t)
		a.unnumbered(t)
		a.connect(t, a.draft(token))
		if rec := mustLoad(t, a.store, "k").Record; rec.AccountID != 7 {
			t.Errorf("the saved account = %d, want 7", rec.AccountID)
		}
	})
	t.Run("the first account that changes between check and save", func(t *testing.T) {
		a := newAppForge(t)
		d := a.draft(token)
		ck := mustCheck(t, a.c, person, d)
		a.SetUser(&githubtest.User{Login: "somebody", ID: 8})
		if _, err := a.c.Save(t.Context(), person, d, ck.Ticket, noSave); !errors.Is(err, ErrConnectionChanged) {
			t.Errorf("Save = %v, want ErrConnectionChanged: the person was shown another account", err)
		}
	})
	t.Run("at another address the login counts too", func(t *testing.T) {
		for login, want := range map[string]bool{"person": true, "PERSON": true, "admin": false} {
			a, b := newAppForge(t), newAppForge(t)
			a.connect(t, a.draft(token))
			b.SetUser(&githubtest.User{Login: login, ID: 7})
			d := b.draft(Credential{Token: masked.NewSecret("ghp_two")})
			c := forgeConnector(t, a.store, b.config)
			if _, err := c.Check(t.Context(), person, d); (err == nil) != want || !want && !errors.Is(err, ErrAccountChanged) {
				t.Errorf("Check of %s, number 7 at another forge = %v, want it taken: %v", login, err, want)
			}
		}
	})
	t.Run("the account that changes between check and save", func(t *testing.T) {
		a := newAppForge(t)
		a.connect(t, a.draft(token))
		d := a.draft(Credential{Token: masked.NewSecret("ghp_two")})
		ck := mustCheck(t, a.c, person, d)
		a.SetUser(&githubtest.User{Login: "somebody", ID: 8})
		if _, err := a.c.Save(t.Context(), person, d, ck.Ticket, noSave); !errors.As(err, new(*AccountChangedError)) {
			t.Errorf("Save = %v, want the change refused", err)
		}
	})
}

// TestAPersonWantsAnotherAccount signs somebody else in where a person is connected.
func TestAPersonWantsAnotherAccount(t *testing.T) {
	a := newAppForge(t)
	a.store.seedSecret(t, "k", a.conn, a.opts, creds.Record{Kind: forgeapi.CredKindStatic, Token: masked.NewSecret("gho_one"), ClientID: "client-1"})
	before := mustLoad(t, a.store, "k").Record
	a.SetUser(&githubtest.User{Login: "somebody", ID: 8})
	d := a.draft(Credential{Token: masked.NewSecret("ghp_two")})
	d.OtherAccount = true
	ck := mustCheck(t, a.c, person, d)
	if now := mustLoad(t, a.store, "k").Record; ck.Account != "somebody" || !now.Equal(&before) {
		t.Errorf("the check names %q, and the saved record is %+v, want it as before", ck.Account, now)
	}
	d.OtherAccount = false
	if _, err := a.c.Save(t.Context(), person, d, ck.Ticket, noSave); !errors.As(err, new(*AccountChangedError)) {
		t.Errorf("Save without the word = %v, want the change refused", err)
	}
	d.OtherAccount = true
	a.SetUser(&githubtest.User{Login: "a third", ID: 9})
	if _, err := a.c.Save(t.Context(), person, d, ck.Ticket, noSave); !errors.Is(err, ErrConnectionChanged) {
		t.Errorf("Save of an account that nobody checked = %v, want ErrConnectionChanged", err)
	}
	a.SetUser(&githubtest.User{Login: "somebody", ID: 8})
	a.connect(t, d)
	if now := mustLoad(t, a.store, "k").Record; now.AccountID != 8 || now.Account != "somebody" || now.Binding == before.Binding || now.ClientID != "" || !now.Token.Equal(masked.NewSecret("ghp_two")) {
		t.Errorf("the saved record = %+v, want the other account under a new version, with nothing of the sign-in before", now)
	}
	kept := a.draft(Credential{})
	kept.Keep.Credential, kept.OtherAccount = true, true
	if _, err := a.c.Check(t.Context(), person, kept); !errors.Is(err, ErrDraftInvalid) {
		t.Errorf("another account by the saved token = %v, want ErrDraftInvalid", err)
	}
}

// unnumbered saves person's token at k as a version did that kept no number.
func (a *appForge) unnumbered(t *testing.T) {
	t.Helper()
	rec := saveToken(t, a.store, "k", a.conn, a.opts, "ghp_old")
	rec.AccountID = 0
	a.store.seed(t, "k", rec)
}

func TestAKeptTokensSaveNamesItsAccount(t *testing.T) {
	for name, tc := range map[string]struct {
		before func(*testing.T, *appForge)
		login  string
	}{
		"a row without a number": {func(t *testing.T, a *appForge) { a.unnumbered(t) }, "person"},
		"a renamed account": {func(t *testing.T, a *appForge) {
			saveToken(t, a.store, "k", a.conn, a.opts, "ghp_old")
			a.SetUser(&githubtest.User{Login: "newname", ID: 7})
		}, "newname"},
	} {
		t.Run(name, func(t *testing.T) {
			a := newAppForge(t)
			tc.before(t, a)
			old := mustLoad(t, a.store, "k").Record
			d := a.draft(Credential{})
			ck, v := a.connect(t, d)
			rec := mustLoad(t, a.store, "k").Record
			if rec.AccountID != 7 || rec.Account != tc.login || !rec.Token.Equal(old.Token) || rec.Binding == old.Binding {
				t.Errorf("the saved record = %+v, want the same token for %s, number 7", rec, tc.login)
			}
			if again := mustSave(t, a.c, a.store, d, ck.Ticket, "x"); again != v {
				t.Errorf("the save sent again = %v, want %v, its own", again, v)
			}
			if _, next := a.connect(t, d); next != v {
				t.Errorf("a further save = %v, want the row left at %v", next, v)
			}
		})
	}
}

// TestARenamedAccountMovesWithItsToken moves a kept token of an account that
// was renamed since its save, which the person approved.
func TestARenamedAccountMovesWithItsToken(t *testing.T) {
	for id, want := range map[int64]bool{7: true, 8: false} {
		a, b := newAppForge(t), newAppForge(t)
		saveToken(t, a.store, "k", a.conn, a.opts, "ghp_old")
		b.SetUser(&githubtest.User{Login: "newname", ID: id})
		c := forgeConnector(t, a.store, b.config)
		mover := person
		mover.Retarget = true
		if _, err := c.Check(t.Context(), mover, b.draft(Credential{})); (err == nil) != want || !want && !errors.Is(err, ErrAccountChanged) {
			t.Errorf("Check of number %d under another name at the new address = %v, want it taken: %v", id, err, want)
		}
	}
}

// TestANewTokenOfAGitLabGroup replaces a group's token by a new one, whose bot
// user is new too.
func TestANewTokenOfAGitLabGroup(t *testing.T) {
	for next, want := range map[gitlabUser]bool{
		{"group_42_bot_two", 51, true}:   true,
		{"group_43_bot_two", 51, true}:   false,
		{"project_42_bot_two", 51, true}: false,
		{"group_42_bot_two", 51, false}:  false,
		{"person", 51, true}:             false,
	} {
		f := gitlabtest.New(t)
		conn, opts := f.Connection()
		conn.Family = forgeapi.FamilyGitLab
		store := testStore(t)
		c := forgeConnector(t, store, func(c *Config) { c.ClientOptions = opts })
		draft := func(token string) *Draft {
			return &Draft{Key: "k", Connection: conn, Credential: Credential{Token: masked.NewSecret(token)}}
		}
		f.SetUser(&gitlabtest.User{Username: "group_42_bot_one", ID: 50, NamespaceID: 50, Bot: true})
		one := draft("glpat-one")
		mustSave(t, c, store, one, mustCheck(t, c, person, one).Ticket, "x")
		f.SetUser(&gitlabtest.User{Username: next.login, ID: next.id, NamespaceID: next.id, Bot: next.bot})
		if _, err := c.Check(t.Context(), person, draft("glpat-two")); (err == nil) != want || !want && !errors.Is(err, ErrAccountChanged) {
			t.Errorf("Check of a token of %+v = %v, want it taken: %v", next, err, want)
		}
	}
}

type gitlabUser struct {
	login string
	id    int64
	bot   bool
}

func TestAnAppNeedsAConsumerThatTakesThem(t *testing.T) {
	a := newAppForge(t)
	c := forgeConnector(t, a.store, func(c *Config) { c.ClientOptions = a.opts })
	d := a.draft(theApp(appPEM(t)))
	for name, call := range map[string]func() error{
		"Check": func() error { _, err := c.Check(t.Context(), person, d); return err },
		"Save":  func() error { _, err := c.Save(t.Context(), person, d, "x", noSave); return err },
	} {
		if r, ok := errors.AsType[*RefusedError](call()); !ok || r.Reason != ReasonAppUnsupported {
			t.Errorf("%s of an App = %v, want %s", name, r, ReasonAppUnsupported)
		}
	}
	if n := len(a.Requests()); n != 0 {
		t.Errorf("the forge saw %d request(s), want none", n)
	}
}

func TestAnAppIsNotProbed(t *testing.T) {
	a := newAppForge(t)
	d := a.draft(theApp(appPEM(t)))
	d.Probe = &Probe{Owner: "acme"}
	if _, err := a.c.Check(t.Context(), person, d); !errors.Is(err, ErrDraftInvalid) {
		t.Errorf("Check = %v, want ErrDraftInvalid", err)
	}
	if n := len(a.Requests()); n != 0 {
		t.Errorf("the forge saw %d request(s), want none", n)
	}
	a.connect(t, a.draft(theApp(appPEM(t))))
	kept := a.draft(Credential{})
	kept.Probe = d.Probe
	if _, err := a.c.Check(t.Context(), person, kept); !errors.Is(err, ErrDraftInvalid) {
		t.Errorf("Check of the kept App = %v, want ErrDraftInvalid", err)
	}
}

func TestABadAppKeyShowsNothingOfItself(t *testing.T) {
	a := newAppForge(t)
	const planted = "planted-key-text"
	_, err := a.c.Check(t.Context(), person, a.draft(theApp(masked.NewSecret(planted))))
	fe, ok := errors.AsType[*forgeapi.Error](err)
	if !ok || fe.Code != forgeapi.CodeAppKeyInvalid || strings.Contains(fmt.Sprintf("%v %+v", err, *fe), planted) {
		t.Errorf("Check = %v, want %s without the key's text", err, forgeapi.CodeAppKeyInvalid)
	}
	body := DraftRequest[string]{Token: &Token{httpwire.NewSecret(planted)}, App: &AppRequest{Issuer: "Iv1.one", PrivateKey: PrivateKey{httpwire.NewSecret(planted)}}}
	var log strings.Builder
	for _, h := range []slog.Handler{slog.NewTextHandler(&log, nil), slog.NewJSONHandler(&log, nil)} {
		slog.New(h).Info("x", "token", *body.Token, "key", body.App.PrivateKey, "app", *body.App, "request", body, "several", []any{body.Token, &body}, "inside", struct{ app AppRequest }{*body.App})
	}
	if s := fmt.Sprintf("%v %+v %#v %s %q", *body.App, *body.App, *body.App, body.App.PrivateKey, *body.Token) + log.String(); strings.Contains(s, planted) {
		t.Errorf("a printed request shows a secret: %s", s)
	}
	if s := fmt.Sprintf("%v %+v", a.draft(theApp(masked.NewSecret(planted))).Credential.App, theApp(masked.NewSecret(planted))); strings.Contains(s, planted) {
		t.Errorf("a printed draft shows the key: %s", s)
	}
}

func TestTheReachIsOneConnections(t *testing.T) {
	f := newForge(t, 0)
	store := testStore(t)
	c := forgeConnector(t, store, func(c *Config) {
		c.ClientOptions = []forgeapi.Option{forgeapi.WithRetries(0), forgeapi.WithLogger(slog.New(slog.DiscardHandler))}
	})
	home := patDraft(f, "ghp_one")
	home.Reach = Reach{PrivateAddresses: true, PlaintextHTTP: true}
	ck := mustCheck(t, c, person, home)
	mustSave(t, c, store, home, ck.Ticket, "home")
	if store.last.Reach != home.Reach {
		t.Errorf("the consumer was handed reach %+v, want %+v", store.last.Reach, home.Reach)
	}
	sent := len(f.Requests())
	other := patDraft(f, "ghp_one")
	other.Key = "other"
	if _, err := c.Check(t.Context(), person, other); err == nil {
		t.Error("a second connection used the first one's permission for the home network")
	}
	saveToken(t, store, "public", githubConn, c.cfg.ClientOptions, "ghp_public")
	wider := &Draft{Key: "public", Connection: githubConn, Keep: Keep{Credential: true}, Reach: Reach{PrivateAddresses: true}}
	if _, err := c.Check(t.Context(), person, wider); !errors.Is(err, ErrSecretRetarget) {
		t.Errorf("Check of a kept token under a wider reach = %v, want ErrSecretRetarget", err)
	}
	if n := len(f.Requests()); n != sent {
		t.Errorf("the forge saw %d more request(s), want none", n-sent)
	}
	if _, err := c.Detect(t.Context(), f.conn(), Reach{}); err == nil {
		t.Error("Detect reached the home network without its permission")
	}
	if got, err := c.Detect(t.Context(), f.conn(), home.Reach); err != nil || got.Family != forgeapi.FamilyGitHub {
		t.Errorf("Detect = %+v, %v, want GitHub", got, err)
	}
}

// quiet is a Connector's own options where each connection says itself how far
// it reaches.
func quiet(c *Config) {
	c.ClientOptions = []forgeapi.Option{forgeapi.WithRetries(0), forgeapi.WithLogger(slog.New(slog.DiscardHandler))}
}

func TestAPrivateAddressAllowsNoPlainHTTP(t *testing.T) {
	f := newForge(t, 0)
	d := patDraft(f, "ghp_one")
	d.Reach = Reach{PrivateAddresses: true}
	_, err := forgeConnector(t, testStore(t), quiet).Check(t.Context(), person, d)
	if fe, ok := errors.AsType[*forgeapi.Error](err); !ok || fe.Code != forgeapi.CodePlaintextRefused {
		t.Errorf("Check = %v, want %s", err, forgeapi.CodePlaintextRefused)
	}
	if n := len(f.Requests()); n != 0 {
		t.Errorf("the forge saw %d request(s), want none", n)
	}
}

// TestTheReachHoldsForEveryCredential connects a forge of the home network,
// which only the connection's own reach allows, by each way in.
func TestTheReachHoldsForEveryCredential(t *testing.T) {
	home := Reach{PrivateAddresses: true}
	t.Run("an App", func(t *testing.T) {
		a := newAppForge(t)
		a.c = forgeConnector(t, a.store, func(c *Config) { quiet(c); c.Apps = true })
		d := a.draft(theApp(appPEM(t)))
		d.Reach = home
		a.connect(t, d)
		if rec := mustLoad(t, a.store, "k").Record; rec.Kind != forgeapi.CredKindAppJWT {
			t.Errorf("the saved record is of kind %v, want the App", rec.Kind)
		}
	})
	t.Run("a device sign-in", func(t *testing.T) {
		f, store := newRefreshingForge(t), testStore(t)
		c := forgeConnector(t, store, quiet)
		d := &Draft{Key: "forge", Connection: f.conn(), Reach: home}
		dev := mustStart(t, c, person, d)
		if got := awaitDevice(t, c, person, dev.Handle); got.State != DeviceGranted {
			t.Fatalf("the sign-in reads %v (%v), want granted", got.State, got.Err)
		}
		d.Credential.Device = dev.Handle
		mustSave(t, c, store, d, mustCheck(t, c, person, d).Ticket, "x")
	})
	t.Run("a kept token that is due", func(t *testing.T) {
		f, store := newRefreshingForge(t), testStore(t)
		c := forgeConnector(t, store, quiet)
		dueTokenUnder(t, store, f, c.options(home))
		d := &Draft{Key: "forge", Connection: f.conn(), Keep: Keep{Credential: true}, Reach: home}
		mustSave(t, c, store, d, mustCheck(t, c, person, d).Ticket, "x")
		if n := f.refreshed(); n != 1 {
			t.Errorf("the token was refreshed %d time(s), want once", n)
		}
	})
}

func TestAConsumersCheckRefuses(t *testing.T) {
	f := newForge(t, 0)
	c := forgeConnector(t, testStore(t), func(c *Config) {
		c.Checks = []Check{{Name: "own", Run: func(context.Context, *forgeapi.Client, Caps) (any, error) {
			return nil, fmt.Errorf("own: %w", &RefusedError{Reason: "one_host_only"})
		}}}
	})
	_, err := c.Check(t.Context(), person, patDraft(f, "ghp_one"))
	if r, ok := errors.AsType[*RefusedError](err); !ok || r.Reason != "one_host_only" {
		t.Errorf("Check = %v, want the consumer's own refusal", err)
	}
}

// TestACheckedAppRunsTheConsumersChecks hands a consumer's check the App's
// own client, which lists the App's installations.
func TestACheckedAppRunsTheConsumersChecks(t *testing.T) {
	a := newAppForge(t)
	var who string
	c := forgeConnector(t, a.store, func(c *Config) {
		a.config(c)
		c.Checks = []Check{{Name: "own", Run: func(ctx context.Context, cl *forgeapi.Client, _ Caps) (any, error) {
			me, err := cl.Whoami(ctx)
			who = me.Login
			return nil, err
		}}}
	})
	if mustCheck(t, c, person, a.draft(theApp(appPEM(t)))); who != "an-app" {
		t.Errorf("the consumer's check ran as %q, want the App", who)
	}
}

// TestARemovalRevokesWithinItsReach ends a token at a forge of the home
// network, which only the connection's own reach allows.
func TestARemovalRevokesWithinItsReach(t *testing.T) {
	var ended atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete && r.URL.Path == "/api/v4/personal_access_tokens/self" {
			ended.Add(1)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(srv.Close)
	for name, tc := range map[string]struct {
		reach Reach
		want  bool
	}{"with it": {Reach{PrivateAddresses: true, PlaintextHTTP: true}, true}, "without it": {Reach{}, false}} {
		t.Run(name, func(t *testing.T) {
			ended.Store(0)
			store := testStore(t)
			c := forgeConnector(t, store, func(c *Config) {
				c.ClientOptions = []forgeapi.Option{forgeapi.WithRetries(0), forgeapi.WithLogger(slog.New(slog.DiscardHandler))}
			})
			conn := forgeapi.Connection{WebBaseURL: srv.URL, Family: forgeapi.FamilyGitLab}
			rec := saveToken(t, store, "home", conn, c.options(Reach{PrivateAddresses: true, PlaintextHTTP: true}), "glpat-home")
			removed, err := c.Remove(t.Context(), person, "home", VersionOf(rec.Binding), func(ctx context.Context, r *Removing) error {
				r.Connection, r.Reach, r.EndToken = conn, tc.reach, true
				return store.remove(ctx, r)
			})
			if err != nil || removed.Revoked != tc.want || (ended.Load() == 1) != tc.want {
				t.Errorf("Remove = %+v, %v after %d revoke(s), want revoked: %v", removed, err, ended.Load(), tc.want)
			}
		})
	}
}
