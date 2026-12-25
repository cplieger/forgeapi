package appsetup_test

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/appsetup"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
	"github.com/cplieger/forgeapi/v3/internal/leaktest"
	"github.com/cplieger/go/core/masked"
)

var asked = map[string]string{"pull_requests": "write", "checks": "read", "metadata": "read"}

func newKey(t *testing.T) string {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(k)}))
}

func ask(site *forgeapi.Connection, account string, org bool) appsetup.Ask {
	return appsetup.Ask{
		Site: *site, Account: account, Organization: org, Name: "scout-home", Homepage: "https://example.org", By: "ann",
		ReturnURL: "https://scout.home.example/api/github/return", Permissions: asked,
	}
}

// github is a GitHub that turns "code-1" into an App of owner.
func github(t *testing.T, key string, owner forgeapi.Owner, held map[string]string) (forgeapi.Connection, []forgeapi.Option, *githubtest.Fake) {
	t.Helper()
	f := githubtest.NewTLS(t, forgeapi.ProductGitHubCom)
	f.Owners.Add(owner)
	f.Apps.AddManifest("code-1", &githubtest.Manifest{PEM: key, ClientSecret: "client-secret", WebhookSecret: "hook-secret", App: githubtest.App{
		ID: 11, Slug: "scout-home", Name: "scout-home", ClientID: "Iv23abc", Owner: owner, Permissions: held,
	}})
	conn, opts := f.Connection()
	conn.Credential, conn.Anonymous = nil, false
	return conn, opts, f
}

func state(t *testing.T, form appsetup.Form) string {
	t.Helper()
	u, err := url.Parse(form.To)
	if err != nil {
		t.Fatal(err)
	}
	return u.Query().Get("state")
}

var octo = forgeapi.Owner{ForgeID: 7, Login: "octo-org", Kind: forgeapi.OwnerOrg}

func TestTheWholeWay(t *testing.T) {
	key := newKey(t)
	site, opts, _ := github(t, key, octo, map[string]string{"pull_requests": "read", "contents": "write", "metadata": "read"})
	s := appsetup.New(opts...)
	begun, err := s.Start(ask(&site, "Octo-Org", true))
	if err != nil {
		t.Fatal(err)
	}
	var form appsetup.Form
	for range 3 { // a preview in a chat opens the page too
		if form, err = s.Form(begun.Link); err != nil {
			t.Fatal(err)
		}
	}
	var manifest struct {
		Redirect    string            `json:"redirect_url"`
		Permissions map[string]string `json:"default_permissions"`
		Public      *bool             `json:"public"`
	}
	if err := json.Unmarshal([]byte(form.Fields["manifest"]), &manifest); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(form.To, site.WebBaseURL+"/organizations/Octo-Org/settings/apps/new?state=") || strings.Contains(form.To, begun.Link) ||
		manifest.Redirect != "https://scout.home.example/api/github/return" || manifest.Public == nil || *manifest.Public || !maps.Equal(manifest.Permissions, asked) {
		t.Errorf("the form goes to %s with %s", form.To, form.Fields["manifest"])
	}

	p, err := s.Return(t.Context(), state(t, form), "code-1")
	if err != nil {
		t.Fatal(err)
	}
	if p.By != "ann" || !slices.Equal(p.Missing, []string{"checks: read", "pull_requests: write"}) || !slices.Equal(p.Beyond, []string{"contents: write"}) {
		t.Errorf("proposal = %+v", p)
	}
	text, err := json.Marshal(p)
	if err != nil || leaktest.Leak(string(text)+fmt.Sprintf("%+v", s.Proposals()), key) || !p.App.Key.IsZero() {
		t.Error("the proposal shows the key")
	}

	p.App.Permissions["contents"] = "none" // a reader's copy
	full := errors.New("the disk is full")
	if err := s.Accept(p.ID, func(appsetup.App) error { return full }); !errors.Is(err, full) || len(s.Proposals()) != 1 {
		t.Errorf("an Accept that could not store = %v with %d proposals, want its error and the proposal still there", err, len(s.Proposals()))
	}
	var app appsetup.App
	store := func(a appsetup.App) error { app = a; return nil }
	if err := s.Accept(p.ID, store); err != nil || app.Key.Reveal() != key || app.ID != 11 || app.OwnerID != 7 || !app.OwnerIsOrg ||
		app.ClientID != "Iv23abc" || app.Permissions["contents"] != "write" {
		t.Errorf("Accept = %+v, %v", app, err)
	}
	if err := s.Accept(p.ID, store); !errors.Is(err, appsetup.ErrNotOpen) {
		t.Errorf("a second Accept = %v", err)
	}
	if _, err := s.Return(t.Context(), state(t, form), "code-1"); !errors.Is(err, appsetup.ErrNotOpen) {
		t.Errorf("the same way back again = %v", err)
	}
	if _, err := s.Form(begun.Link); !errors.Is(err, appsetup.ErrNotOpen) {
		t.Errorf("the used link = %v", err)
	}
}

// Somebody else caught the link and comes back with an App of their own.
func TestAnotherAccountsAppIsRefused(t *testing.T) {
	for name, owner := range map[string]forgeapi.Owner{
		"another_person":                       {ForgeID: 66, Login: "mallory", Kind: forgeapi.OwnerUser},
		"a_person_named_like_the_organisation": {ForgeID: 66, Login: "octo-org", Kind: forgeapi.OwnerUser},
	} {
		t.Run(name, func(t *testing.T) {
			site, opts, _ := github(t, newKey(t), owner, asked)
			s := appsetup.New(opts...)
			begun, err := s.Start(ask(&site, "octo-org", true))
			if err != nil {
				t.Fatal(err)
			}
			form, err := s.Form(begun.Link)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.Return(t.Context(), state(t, form), "code-1"); !errors.Is(err, appsetup.ErrOtherAccount) || len(s.Proposals()) != 0 {
				t.Errorf("Return = %v with %d proposals, want a refusal and none", err, len(s.Proposals()))
			}
		})
	}
}

func TestAWayBackWithoutAStartDoesNothing(t *testing.T) {
	site, opts, f := github(t, newKey(t), octo, asked)
	s := appsetup.New(opts...)
	begun, err := s.Start(ask(&site, "ann", false))
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range []string{"", "guess", begun.Link} {
		if _, err := s.Return(t.Context(), st, "code-1"); !errors.Is(err, appsetup.ErrNotOpen) {
			t.Errorf("Return(%q) = %v", st, err)
		}
	}
	if len(f.Requests()) != 0 {
		t.Error("GitHub was asked for a way nobody opened")
	}
}

// Two tabs come back at once: one gets the App.
func TestTwoWaysBackAtOnce(t *testing.T) {
	site, opts, _ := github(t, newKey(t), octo, asked)
	s := appsetup.New(opts...)
	begun, _ := s.Start(ask(&site, "octo-org", true))
	form, err := s.Form(begun.Link)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var won, lost int
	var mu sync.Mutex
	for range 5 {
		wg.Go(func() {
			_, err := s.Return(t.Context(), state(t, form), "code-1")
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				won++
			} else if errors.Is(err, appsetup.ErrNotOpen) {
				lost++
			}
		})
	}
	wg.Wait()
	if won != 1 || lost != 4 || len(s.Proposals()) != 1 {
		t.Errorf("%d won, %d were turned away, %d proposals", won, lost, len(s.Proposals()))
	}
}

func TestAnHourEndsIt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		site := forgeapi.Connection{WebBaseURL: "https://github.com"}
		s := appsetup.New()
		var last appsetup.Start
		for range 25 { // the oldest gives way
			var err error
			if last, err = s.Start(ask(&site, "ann", false)); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := s.Form(last.Link); err != nil {
			t.Errorf("the newest of 25 = %v", err)
		}
		time.Sleep(time.Hour)
		if _, err := s.Form(last.Link); !errors.Is(err, appsetup.ErrNotOpen) {
			t.Errorf("after an hour = %v", err)
		}
		if _, err := s.Start(ask(&site, "ann", false)); err != nil {
			t.Errorf("after an hour a new start = %v", err)
		}
	})
}

func TestAnAskThatCannotWork(t *testing.T) {
	for name, change := range map[string]func(*appsetup.Ask){
		"plain_http":       func(a *appsetup.Ask) { a.Site.WebBaseURL = "http://github.example" },
		"no_way_back":      func(a *appsetup.Ask) { a.ReturnURL = "" },
		"a_plain_way_back": func(a *appsetup.Ask) { a.ReturnURL = "http://scout.home.example/return" },
		"no_account":       func(a *appsetup.Ask) { a.Account = "" },
		"no_such_level":    func(a *appsetup.Ask) { a.Permissions = map[string]string{"checks": "all"} },
		"no_permissions":   func(a *appsetup.Ask) { a.Permissions = nil },
		"a_path_as_a_name": func(a *appsetup.Ask) { a.Account = "octo/../settings" },
	} {
		a := ask(&forgeapi.Connection{WebBaseURL: "https://github.com"}, "ann", false)
		change(&a)
		if _, err := appsetup.New().Start(a); !errors.Is(err, appsetup.ErrAsk) {
			t.Errorf("%s = %v, want ErrAsk", name, err)
		}
	}
}

func TestPlacesAndANewKey(t *testing.T) {
	key := newKey(t)
	site, opts, f := github(t, key, octo, asked)
	f.Apps.SetApp(&githubtest.App{ID: 11, Slug: "scout-home", ClientID: "Iv23abc", Owner: octo, Permissions: asked})
	ann := forgeapi.Owner{ForgeID: 8, Login: "ann", Kind: forgeapi.OwnerUser}
	f.Owners.Add(ann)
	f.Apps.AddInstallation(&githubtest.Installation{ID: 1, Account: octo, Permissions: asked})
	f.Apps.AddInstallation(&githubtest.Installation{ID: 2, Account: ann, Selected: true, SuspendedAt: time.Now(), Permissions: map[string]string{"metadata": "read", "checks": "read"}})
	app := appsetup.App{ID: 11, ClientID: "Iv23abc", Key: masked.NewSecret(key), WebBaseURL: site.WebBaseURL}
	places, whole, err := appsetup.Places(t.Context(), site, app, asked, opts...)
	if err != nil || !whole || len(places) != 2 {
		t.Fatalf("Places = %+v, %v", places, err)
	}
	slices.SortFunc(places, func(a, b appsetup.Place) int { return int(a.ID - b.ID) })
	if p := places[0]; !p.All || p.Suspended || len(p.Missing)+len(p.Beyond) != 0 || p.Owner.Login != "octo-org" {
		t.Errorf("the organisation = %+v", p)
	}
	if p := places[1]; p.All || !p.Suspended || !slices.Equal(p.Missing, []string{"pull_requests: write"}) {
		t.Errorf("the person = %+v", p)
	}
	if err := appsetup.CheckKey(t.Context(), site, app, masked.NewSecret(key), opts...); err != nil {
		t.Errorf("its own key = %v", err)
	}
	app.ID = 12
	if err := appsetup.CheckKey(t.Context(), site, app, masked.NewSecret(key), opts...); !errors.Is(err, appsetup.ErrOtherApp) {
		t.Errorf("another App's key = %v", err)
	}
	app.WebBaseURL = "https://github.elsewhere.example"
	sent := len(f.Requests())
	if err := appsetup.CheckKey(t.Context(), site, app, app.Key, opts...); !errors.Is(err, appsetup.ErrAsk) || len(f.Requests()) != sent {
		t.Errorf("a server the App does not live on = %v", err)
	}
}

// The app has no open port: the person fills in nothing, makes the key on
// GitHub's page and pipes it to the app.
func TestAnAppMadeByHand(t *testing.T) {
	key := newKey(t)
	site, opts, f := github(t, key, octo, asked)
	f.Apps.SetApp(&githubtest.App{ID: 11, Slug: "scout-home", ClientID: "Iv23abc", Owner: octo, Permissions: map[string]string{"metadata": "read", "checks": "read"}})
	a := ask(&site, "octo-org", true)
	a.ReturnURL = "" // nobody can come back
	link, err := appsetup.ByHand(a)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(link)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if !strings.HasPrefix(link, site.WebBaseURL+"/organizations/octo-org/settings/apps/new?") || q.Get("name") != "scout-home" || q.Get("public") != "false" ||
		q.Get("webhook_active") != "false" || q.Get("pull_requests") != "write" || q.Get("checks") != "read" {
		t.Errorf("the link = %s", link)
	}
	s := appsetup.New(opts...)
	for _, issuer := range []string{"11", "Iv23abc"} {
		p, err := s.Bring(t.Context(), a, issuer, masked.NewSecret(key))
		if err != nil || p.App.ID != 11 || p.App.ClientID != "Iv23abc" || !slices.Equal(p.Missing, []string{"pull_requests: write"}) || !p.App.Key.IsZero() {
			t.Fatalf("Bring(%s) = %+v, %v", issuer, p, err)
		}
		var got appsetup.App
		if err := s.Accept(p.ID, func(app appsetup.App) error { got = app; return nil }); err != nil || got.Key.Reveal() != key {
			t.Errorf("Accept = %v", err)
		}
	}
	a.Account = "another-org"
	if _, err := s.Bring(t.Context(), a, "11", masked.NewSecret(key)); !errors.Is(err, appsetup.ErrOtherAccount) || len(s.Proposals()) != 0 {
		t.Errorf("an App of another account = %v", err)
	}
	if _, err := s.Bring(t.Context(), a, "11", masked.NewSecret("no key")); err == nil || strings.Contains(err.Error(), "no key") {
		t.Errorf("a text that is no key = %v", err)
	}
	if _, err := s.Start(a); !errors.Is(err, appsetup.ErrAsk) {
		t.Errorf("Start without a way back = %v", err)
	}
}
