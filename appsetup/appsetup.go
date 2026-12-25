// Package appsetup makes a GitHub App of the person's own for a self-hosted
// app, on GitHub's form that is already filled in ("Registering a GitHub App
// from a manifest").
//
// Everybody who runs the app gets an App of their own, and its key stays with
// them. An App that all installations shared would let whoever controls it
// into the repositories of everybody who installed it.
//
//	start := setups.Start(appsetup.Ask{...})  // a call with a grave permission
//	form, err := setups.Form(start.Link)      // a page with one button, opened by a person
//	p, err := setups.Return(ctx, state, code) // GitHub sends the person back here
//	app, err := setups.Accept(p.ID)           // a call with the same permission: store app now
//
// The way back proves nothing about who came: whoever got hold of the link
// could bring an App they own, and keep a key to it. So [Setups.Return] only
// keeps a proposal, and a person or agent with the permission accepts it,
// after reading whose App it is and what it may do.
//
// Everything open is kept in memory, for an hour, and is gone after a restart.
package appsetup

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/apps"
	"github.com/cplieger/go/core/masked"
)

const (
	// openFor is how long a start or a proposal lasts, GitHub's own limit for
	// the whole way.
	openFor = time.Hour
	// most bounds what is kept at once.
	most = 20
)

var (
	// ErrNotOpen is a link, a state or a proposal that was never given out, was
	// used already, or has ended. The person starts again.
	ErrNotOpen = errors.New("appsetup: not open any more")
	// ErrTooMany is a start while 20 others are open.
	ErrTooMany = errors.New("appsetup: too many are open")
	// ErrAsk is an [Ask] that GitHub's form cannot take: a mistake of the app.
	ErrAsk = errors.New("appsetup: the ask is not complete")
	// ErrOtherApp is a key that belongs to another App.
	ErrOtherApp = errors.New("appsetup: the key belongs to another App")
)

// Ask is the App to make.
type Ask struct { //nolint:govet // fieldalignment: in reading order
	// Site is the GitHub server: its web address, and what a server of one's
	// own needs beside it, such as its certificate. No credential.
	Site forgeapi.Connection
	// Organization is the login of the organisation to own the App; empty for
	// the person who presses the button. A private App can be installed on its
	// owner's account alone, so each account needs one.
	Organization string
	// AnyAccount lets the App be installed on any account. Then anybody may do
	// that and put their texts before the app, so take only accounts the
	// person named.
	AnyAccount bool
	// Name is what GitHub's form suggests; the person may change it. It must
	// be free on all of GitHub, so put something of this installation in it.
	Name string
	// Homepage is the app's own page for people, such as its repository.
	Homepage string
	// ReturnURL is the app's address that calls [Setups.Return]. The person's
	// browser goes there, so an address only their home network knows will do.
	ReturnURL string
	// InstalledURL is where GitHub sends the person once the App is installed;
	// empty for GitHub's own page.
	InstalledURL string
	// Permissions maps each permission to "read", "write" or "admin", as
	// GitHub spells them.
	Permissions map[string]string
	// By names who started, for whoever accepts.
	By string
}

// Start is a way that is open.
type Start struct {
	Ends time.Time
	// Link opens the page with the button. Give it to the person who shall
	// press it, and to nobody else.
	Link string
}

// Form is what the page with the button sends to GitHub, as a POST. Opening
// the page changes nothing.
type Form struct {
	Fields map[string]string
	To     string
}

// App is a GitHub App and its key, for the app to store: the key sealed.
// Find it again by OwnerID, which stays when an account is renamed.
type App struct {
	Key         masked.Secret
	Permissions map[string]string // what GitHub says it may do
	WebBaseURL  string            // the GitHub server it lives on
	ClientID    string            // the issuer for [creds.ParseAppKeyPEM]
	Slug        string            // its name in addresses
	Name        string
	OwnerLogin  string
	InstallURL  string // where the person installs it and chooses repositories
	ID          int64
	OwnerID     int64
	OwnerIsOrg  bool
}

// Proposal is an App that somebody brought back from GitHub. It shows no key.
type Proposal struct { //nolint:govet // fieldalignment: in reading order
	Ends time.Time
	ID   string
	By   string // who started
	// Asked is the organisation that was asked for, empty for a person.
	Asked string
	// OtherOwner reports that the App belongs to another account than Asked:
	// the person chose it, or somebody else came back.
	OtherOwner bool
	// Missing are the permissions asked for that it does not have, and Beyond
	// those it has beyond.
	Missing []string
	Beyond  []string
	App     App // without its key
}

// Setups are the ways that are open. It is safe for concurrent use.
type Setups struct { //nolint:govet // fieldalignment: in reading order
	opts      []forgeapi.Option
	starts    map[string]*start // by link
	proposals map[string]*proposal
	mu        sync.Mutex
}

type start struct {
	ends  time.Time
	state string
	ask   Ask
}

type proposal struct {
	key   masked.Secret
	shown Proposal
}

// New answers an empty Setups whose requests go out under opts.
func New(opts ...forgeapi.Option) *Setups {
	return &Setups{opts: slices.Clone(opts), starts: map[string]*start{}, proposals: map[string]*proposal{}}
}

// Start opens a way for ask.
func (s *Setups) Start(ask Ask) (Start, error) { //nolint:gocritic // hugeParam: an ask is written in place
	if err := ask.check(); err != nil {
		return Start{}, err
	}
	ask.Permissions = maps.Clone(ask.Permissions)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweep()
	if len(s.starts)+len(s.proposals) >= most {
		return Start{}, ErrTooMany
	}
	link := rand.Text()
	st := &start{ends: time.Now().Add(openFor), state: rand.Text(), ask: ask}
	s.starts[link] = st
	return Start{Link: link, Ends: st.ends}, nil
}

func (a *Ask) check() error {
	web, err := url.Parse(a.Site.WebBaseURL)
	switch {
	case err != nil || web.Scheme != "https" || web.Host == "" || a.Site.Credential != nil:
		return fmt.Errorf("%w: the site is an https address without a credential", ErrAsk)
	case a.Name == "" || a.Homepage == "" || a.ReturnURL == "" || len(a.Permissions) == 0:
		return fmt.Errorf("%w: a name, a homepage, a way back and permissions are needed", ErrAsk)
	case strings.Trim(strings.ToLower(a.Organization), "abcdefghijklmnopqrstuvwxyz0123456789-") != "":
		return fmt.Errorf("%w: this is no organisation's login", ErrAsk)
	}
	return nil
}

// Form answers what the page of link shows and sends, or [ErrNotOpen].
func (s *Setups) Form(link string) (Form, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweep()
	st, ok := s.starts[link]
	if !ok {
		return Form{}, ErrNotOpen
	}
	manifest := map[string]any{
		"name": st.ask.Name, "url": st.ask.Homepage, "redirect_url": st.ask.ReturnURL,
		"public": st.ask.AnyAccount, "default_permissions": st.ask.Permissions,
	}
	if st.ask.InstalledURL != "" {
		manifest["setup_url"] = st.ask.InstalledURL
	}
	text, err := json.Marshal(manifest)
	if err != nil {
		return Form{}, fmt.Errorf("appsetup: %w", err)
	}
	to := strings.TrimSuffix(st.ask.Site.WebBaseURL, "/")
	if st.ask.Organization != "" {
		to += "/organizations/" + st.ask.Organization
	}
	return Form{To: to + "/settings/apps/new?state=" + st.state, Fields: map[string]string{"manifest": string(text)}}, nil
}

// Return takes state and code from the address GitHub sent the person back
// to, gets the new App and its key from GitHub, and keeps a proposal. The
// state is used up, whatever comes of it: after an error the person starts
// again. An App that GitHub made although the answer was lost stays at GitHub
// without anybody holding its key; the person deletes it there.
func (s *Setups) Return(ctx context.Context, state, code string) (Proposal, error) {
	st, ok := s.take(state)
	if !ok || code == "" {
		return Proposal{}, ErrNotOpen
	}
	site := st.ask.Site
	site.Family, site.Anonymous = forgeapi.FamilyGitHub, true
	client, err := forgeapi.Open(ctx, site, s.opts...)
	if err != nil {
		return Proposal{}, err
	}
	defer client.Close()
	made, err := apps.ConvertManifest(ctx, client, masked.NewSecret(code))
	if err != nil {
		return Proposal{}, err
	}
	p := &proposal{key: made.Key, shown: Proposal{
		ID: rand.Text(), By: st.ask.By, Asked: st.ask.Organization, Ends: st.ends,
		App: App{
			ID: made.App.ID, ClientID: made.App.ClientID, Slug: made.App.Slug, Name: made.App.Name, InstallURL: made.App.InstallURL,
			WebBaseURL: site.WebBaseURL, Permissions: made.App.Permissions,
			OwnerID: made.App.Owner.ForgeID, OwnerLogin: made.App.Owner.Login, OwnerIsOrg: made.App.Owner.Kind == forgeapi.OwnerOrg,
		},
	}}
	p.shown.Missing, p.shown.Beyond = Compare(st.ask.Permissions, made.App.Permissions)
	p.shown.OtherOwner = p.shown.App.OwnerIsOrg != (st.ask.Organization != "") ||
		st.ask.Organization != "" && !strings.EqualFold(st.ask.Organization, p.shown.App.OwnerLogin)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.proposals[p.shown.ID] = p
	return p.shown, nil
}

// take ends the start of state and answers it.
func (s *Setups) take(state string) (*start, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweep()
	for link, st := range s.starts {
		if st.state == state {
			delete(s.starts, link)
			return st, true
		}
	}
	return nil, false
}

// Proposals answers what waits for a yes, the one that ends first in front.
func (s *Setups) Proposals() []Proposal {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweep()
	out := make([]Proposal, 0, len(s.proposals))
	for _, p := range s.proposals {
		out = append(out, p.shown)
	}
	slices.SortFunc(out, func(a, b Proposal) int { return a.Ends.Compare(b.Ends) })
	return out
}

// Accept ends the proposal and answers its App with the key, once: store it
// before anything else. Refuse an account you hold an App of already.
func (s *Setups) Accept(id string) (App, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweep()
	p, ok := s.proposals[id]
	if !ok {
		return App{}, ErrNotOpen
	}
	delete(s.proposals, id)
	app := p.shown.App
	app.Key = p.key
	return app, nil
}

// Drop ends the proposal with its key. The App stays at GitHub until the
// person deletes it there.
func (s *Setups) Drop(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.proposals, id)
}

// sweep drops what has ended; the caller holds mu.
func (s *Setups) sweep() {
	now := time.Now()
	maps.DeleteFunc(s.starts, func(_ string, st *start) bool { return !now.Before(st.ends) })
	maps.DeleteFunc(s.proposals, func(_ string, p *proposal) bool { return !now.Before(p.shown.Ends) })
}
