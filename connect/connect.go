// Package connect is the calls through which a person gives a self-hosted app
// a GitHub App of their own: [appsetup] as part of the app's API, for its page,
// its commands and agents alike.
//
//	calls, err := connect.Calls(connect.Config{
//		Setups: appsetup.New(), Needs: "sites.manage",
//		Ask: app.ask, Store: app.storeGitHubApp, Address: app.address, Page: "/settings/sites",
//	})
//
// Somebody who holds the permission starts it and gets a link. The link opens a
// page with one button, for the person who may make Apps at GitHub; it can be
// somebody else. GitHub sends that person back, and the App waits as a proposal
// until somebody with the permission accepts it. Only then does the app store
// it.
//
// Where GitHub cannot send a browser back to the app, the person makes the App
// by hand and brings its key: github_apps.by_hand and github_apps.bring.
package connect

import (
	"context"
	"errors"
	"log/slog"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/appsetup"
	"github.com/cplieger/go/api"
	"github.com/cplieger/go/core/masked"
)

const (
	base       = "/api/github-apps"
	pagePath   = base + "/page"
	returnPath = base + "/return"
	donePath   = base + "/done"

	// Outcome is the name in the query of [Config.Page] that says how the way
	// back from GitHub ended.
	Outcome = "github_app"
	// Waiting is the [Outcome] of an App that waits for a yes.
	Waiting = "waiting"

	// exchange is how long GitHub may take to hand over a new App. The code
	// it is changed for works once, so this goes on when the browser leaves.
	exchange = time.Minute
)

// The refusals of the calls. NotOpen, OtherAccount and GitHubFailed are also
// an [Outcome] of the way back.
var (
	NotOpen      = api.Code{Name: "github_app_not_open", Status: 404, About: "This was used already, has ended after an hour, or never was. Start again."}
	TooMany      = api.Code{Name: "github_app_too_many", Status: 409, About: "Too many Apps wait for a yes. Accept or drop some first."}
	OtherAccount = api.Code{Name: "github_app_other_account", Status: 409, About: "The App belongs to another account than the one asked for. Start again with the right account. If it was made just now, its owner deletes it at GitHub."}
	WrongKey     = api.Code{Name: "github_app_wrong_key", Status: 422, About: "GitHub does not know this App with this key. Check the number, the server, and that the key file is from this App."}
	GitHubFailed = api.Code{Name: "github_failed", Status: 502, About: "GitHub gave no usable answer. Try again; an App it made all the same is deleted there."}
	NoAddress    = api.Code{Name: "github_app_no_address", Status: 409, About: "The app does not know its own https address, so GitHub cannot send anybody back. Set the address, or make the App by hand."}
)

// Config is what the calls need from the app.
type Config struct {
	// Setups keeps what is open. The app has one.
	Setups *appsetup.Setups
	// Needs is the permission for all calls but the two a browser opens on its
	// way to GitHub and back. Make it a grave one: whoever holds it decides
	// which App the app works with, and sends its key.
	Needs string
	// Ask makes the order out of what the person wants: the server, a name,
	// the homepage and the permissions. Account, Organization, AnyAccount, By
	// and ReturnURL are filled in afterwards. It refuses a server or a wish the
	// app does not have, with [api.Faulty] or one of Codes.
	Ask func(ctx context.Context, want *GitHubAppWant) (appsetup.Ask, error)
	// Store puts the accepted App into the app's own database, its key sealed.
	// It refuses an account the app holds an App of already, with one of
	// Codes; the proposal then waits on. Look and save in one transaction, by
	// WebBaseURL and OwnerID: two Apps can be accepted at the same time.
	Store func(ctx context.Context, app appsetup.App) error
	// Address is the app's own address, such as https://scout.example, or ""
	// while it knows none. Without it, only an App made by hand can be brought.
	// Take it from the app's settings, never from a request: GitHub sends the
	// code for the App's key there.
	Address func() string
	// Page is the page of the app to which a person comes back from GitHub.
	// ?github_app= says how it went: waiting, or the name of a refusal. The
	// page shows words of its own for it and no more: anybody can open it with
	// any word. An app without a page leaves it empty: then the person gets a
	// line of text that says how it went.
	Page string
	// Codes are the refusals of Ask and Store.
	Codes []api.Code
	// AnyAccount offers Apps that can be installed on any account. Anybody can
	// then install one and put their texts before the app, so an app that
	// offers it works only with the accounts a person named.
	AnyAccount bool
	// Changes hears when the proposals change, as the kind github_apps.
	Changes *api.Changes
	// Log hears why a way back failed; slog.Default when nil.
	Log *slog.Logger
}

type calls struct {
	changed func()
	Config
}

func (c *Config) check() error {
	switch {
	case c.Setups == nil || c.Ask == nil || c.Store == nil || c.Address == nil:
		return errors.New("connect: Setups, Ask, Store and Address are needed")
	case c.Needs == "" || c.Needs == api.Public || c.Needs == api.SignedIn:
		return errors.New("connect: Needs is a permission of the app")
	case c.Page != "" && !strings.HasPrefix(c.Page, "/") || strings.HasPrefix(c.Page, "//") || strings.ContainsAny(c.Page, "?#\\"):
		return errors.New("connect: Page is a path of the app")
	}
	return nil
}

// Calls answers the calls, for the app's own list. It refuses a Config that
// lacks something.
func Calls(cfg Config) ([]api.Call, error) { //nolint:gocritic // hugeParam: a Config is written in place
	if err := cfg.check(); err != nil {
		return nil, err
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	noPage := cfg.Page == ""
	if noPage {
		cfg.Page = donePath
	}
	c := &calls{Config: cfg, changed: func() {}}
	var shows []string
	if cfg.Changes != nil {
		kind := cfg.Changes.Kind("github_apps", cfg.Needs)
		c.changed, shows = func() { kind.Changed() }, []string{"github_apps"}
	}
	row := func(name, method, path, needs, about string, h api.Handler, codes ...api.Code) api.Call {
		return api.Call{Name: "github_apps." + name, Method: method, Path: path, Needs: needs, About: about, Codes: codes, Handle: h}
	}
	own := func(codes ...api.Code) []api.Code { return append(slices.Clone(cfg.Codes), codes...) }
	list := row("list", "GET", base+"/waiting", cfg.Needs, "Lists the Apps that were made at GitHub and wait for a yes.", api.Do(c.list))
	list.Shows = shows
	rows := []api.Call{
		row("start", "POST", base, cfg.Needs, "Begins to make a GitHub App of one's own. Answers a link with one button on it, for the person who shall make it: open it in a browser, within an hour. Afterwards the App stands in github_apps.list.", api.Do(c.start), own(NoAddress, TooMany)...),
		row("page", "GET", pagePath, api.Public, "The page behind the link of github_apps.start. Its button goes to GitHub.", api.Do(c.page), NotOpen),
		row("return", "GET", returnPath, api.Public, "Takes the browser back from GitHub and leads to a page of the app.", api.Do(c.back)),
		row("by_hand", "POST", base+"/by-hand", cfg.Needs, "For a browser that cannot come back here: answers a link to GitHub's own form, filled in. Make the App there, then a private key on its page, and send both with github_apps.bring.", api.Do(c.byHand), own()...),
		row("bring", "POST", base+"/bring", cfg.Needs, "Takes an App made by hand, with its key. GitHub is asked whose it is, and it waits for a yes like any other.", api.Do(c.bring), own(TooMany, OtherAccount, WrongKey, GitHubFailed)...),
		list,
		row("accept", "POST", base+"/waiting/{id}/accept", cfg.Needs, "Accepts an App that waits: from now on the app works with it. Look at its owner and permissions first. Afterwards its owner installs it at GitHub, with the link in the answer.", api.Do(c.accept), own(NotOpen)...),
		row("drop", "DELETE", base+"/waiting/{id}", cfg.Needs, "Drops an App that waits, with its key. At GitHub its owner deletes it.", api.Do(c.drop)),
	}
	if noPage {
		done := row("done", "GET", donePath, api.Public, "Says to the person who came back from GitHub how it went.", api.Do(done))
		done.Types = []string{"text/plain; charset=utf-8"}
		rows = append(rows, done)
	}
	return rows, nil
}

func (c *calls) start(ctx context.Context, in struct{ Body GitHubAppWant }) (GitHubAppLink, error) {
	address := strings.TrimSuffix(c.Address(), "/")
	if address == "" {
		return GitHubAppLink{}, api.Refuse(NoAddress, "")
	}
	if u, err := url.Parse(address); err != nil || u.Scheme != "https" || address != "https://"+u.Host {
		return GitHubAppLink{}, errors.New("connect: Address is https:// and a host, with nothing behind it")
	}
	ask, err := c.order(ctx, &in.Body)
	if err != nil {
		return GitHubAppLink{}, err
	}
	ask.ReturnURL = address + returnPath
	start, err := c.Setups.Start(ask)
	if err != nil {
		return GitHubAppLink{}, refusal(err)
	}
	return GitHubAppLink{Link: address + pagePath + "?link=" + url.QueryEscape(start.Link), Ends: &start.Ends}, nil
}

func (c *calls) byHand(ctx context.Context, in struct{ Body GitHubAppWant }) (GitHubAppLink, error) {
	ask, err := c.order(ctx, &in.Body)
	if err != nil {
		return GitHubAppLink{}, err
	}
	link, err := appsetup.ByHand(ask)
	return GitHubAppLink{Link: link}, err
}

// order is the app's ask for want.
func (c *calls) order(ctx context.Context, want *GitHubAppWant) (appsetup.Ask, error) {
	if strings.Trim(strings.ToLower(want.Account), "abcdefghijklmnopqrstuvwxyz0123456789-_") != "" {
		return appsetup.Ask{}, api.Faulty("account", "malformed")
	}
	if want.AnyAccount && !c.AnyAccount {
		return appsetup.Ask{}, api.Faulty("any_account", "not_allowed", "false")
	}
	ask, err := c.Ask(ctx, want)
	ask.Account, ask.Organization, ask.AnyAccount = want.Account, want.Organization, want.AnyAccount
	ask.By = api.Caller(ctx).Name
	return ask, err
}

type opened struct {
	Link string `query:"link" max:"100"`
}

func (c *calls) page(_ context.Context, in opened) (api.Form, error) {
	form, err := c.Setups.Form(in.Link)
	if err != nil {
		return api.Form{}, refusal(err)
	}
	return api.Form{
		To: form.To, Fields: form.Fields, Title: "Make a GitHub App", Button: "Go to GitHub",
		Text: "GitHub shows a form that is filled in already, and one press there makes the App. Then you come back here. Check on GitHub's page that the account is yours: whoever sent you this link gets to use the App.",
	}, nil
}

// back never answers an error: the browser comes from outside, and the page it
// lands on has the words.
func (c *calls) back(ctx context.Context, in struct{ Query api.AnyQuery }) (api.Redirect, error) {
	outcome := Waiting
	if err := c.fetch(ctx, url.Values(in.Query)); err != nil {
		outcome = GitHubFailed.Name
		if known, ok := errors.AsType[*api.Error](refusal(err)); ok {
			outcome = known.Code.Name
		}
		if outcome != NotOpen.Name { // that one anybody can cause, as often as they like
			c.Log.WarnContext(ctx, "no GitHub App came back from GitHub", "outcome", outcome, "error", err)
		}
	}
	return api.Redirect(c.Page + "?" + Outcome + "=" + outcome), nil
}

type outcome struct {
	Word string `query:"github_app,optional" max:"100"`
}

func done(_ context.Context, in outcome) (api.File, error) {
	text := "Go back to where you got the link."
	if in.Word == Waiting {
		text = "The App is made. Go back to where you got the link: the App waits there for a yes."
	}
	for _, code := range []api.Code{NotOpen, OtherAccount, GitHubFailed} {
		if in.Word == code.Name {
			text = "No App was taken. " + code.About
		}
	}
	return api.File{Content: strings.NewReader(text + "\n")}, nil
}

func (c *calls) fetch(ctx context.Context, q url.Values) error {
	if len(q["state"]) != 1 || len(q["code"]) != 1 {
		return appsetup.ErrNotOpen
	}
	ctx, stop := context.WithTimeout(context.WithoutCancel(ctx), exchange)
	defer stop()
	if _, err := c.Setups.Return(ctx, q.Get("state"), q.Get("code")); err != nil {
		return err
	}
	c.changed()
	return nil
}

func (c *calls) bring(ctx context.Context, in struct{ Body GitHubAppByHand }) (GitHubAppWaiting, error) {
	key := masked.NewSecret(in.Body.Key)
	ask, err := c.order(ctx, &in.Body.GitHubAppWant)
	if err != nil {
		return GitHubAppWaiting{}, err
	}
	p, err := c.Setups.Bring(ctx, ask, in.Body.App, key)
	if err != nil {
		if wrongKey(err) {
			err = api.Refuse(WrongKey, "")
		}
		return GitHubAppWaiting{}, refusal(err)
	}
	c.changed()
	return waiting(&p), nil
}

func (c *calls) list(context.Context, struct{}) (GitHubAppList, error) {
	open := c.Setups.Proposals()
	out := GitHubAppList{Items: make([]GitHubAppWaiting, len(open))}
	for i := range open {
		out.Items[i] = waiting(&open[i])
	}
	return out, nil
}

type one struct {
	ID string `path:"id" max:"100"`
}

func (c *calls) accept(ctx context.Context, in one) (GitHubAppAccepted, error) {
	var out GitHubAppAccepted
	err := c.Setups.Accept(in.ID, func(app appsetup.App) error {
		out = GitHubAppAccepted{Number: app.ID, Server: app.WebBaseURL, Owner: app.OwnerLogin, InstallLink: app.InstallURL}
		return c.Store(ctx, app)
	})
	if err != nil {
		return GitHubAppAccepted{}, refusal(err)
	}
	c.changed()
	return out, nil
}

func (c *calls) drop(_ context.Context, in one) (api.None, error) {
	c.Setups.Drop(in.ID)
	c.changed()
	return api.None{}, nil
}

// wrongKey reports that a key brought by hand is none, or not that App's.
func wrongKey(err error) bool {
	fail, ok := errors.AsType[*forgeapi.Error](err)
	return ok && (fail.Code == forgeapi.CodeAppKeyInvalid || fail.Kind == forgeapi.KindUnauthorized || fail.Kind == forgeapi.KindNotFound)
}

// refusal is err as the calls answer it. What it does not know stays as it is:
// the app's own refusals, and mistakes of the app, which are internal errors.
func refusal(err error) error {
	switch {
	case errors.Is(err, appsetup.ErrNotOpen):
		return api.Refuse(NotOpen, "")
	case errors.Is(err, appsetup.ErrTooMany):
		return api.Refuse(TooMany, "")
	case errors.Is(err, appsetup.ErrOtherAccount):
		return api.Refuse(OtherAccount, "")
	}
	if _, ok := errors.AsType[*forgeapi.Error](err); ok {
		return api.Refuse(GitHubFailed, "")
	}
	return err
}
