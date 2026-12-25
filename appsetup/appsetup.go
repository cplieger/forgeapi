// Package appsetup makes a GitHub App of the person's own for a self-hosted
// app, on GitHub's form that is already filled in ("Registering a GitHub App
// from a manifest").
//
// Everybody who runs the app gets an App of their own, and its key stays with
// them. An App that all installations shared would let whoever controls it
// into the repositories of everybody who installed it.
//
//	start, err := setups.Start(appsetup.Ask{...})  // a call with a grave permission
//	form, err := setups.Form(start.Link)           // a page with one button, opened by a person
//	p, err := setups.Return(ctx, state, code)      // GitHub sends the person back here
//	err = setups.Accept(p.ID, store)               // a call with the same permission
//
// The way back proves nothing about who came. So the ask names the account
// the App is for, an App of any other account is refused, and what comes back
// is only a proposal until somebody with the permission accepts it.
//
// The address of the page and the one GitHub comes back to are as good as a
// key while they are open: log neither, and answer the person who comes back
// with a fixed sentence, not with the proposal or the text of an error.
//
// Where no browser can come back to the app, the person uses the page of
// [ByHand], makes the key there, and [Setups.Bring] takes it from here on.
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
	"strconv"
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
	// most bounds what is open at once.
	most = 20
)

var (
	// ErrNotOpen is a link, a state or a proposal that was never given out, was
	// used already, or has ended. The person starts again.
	ErrNotOpen = errors.New("appsetup: not open any more")
	// ErrTooMany is a start while 20 proposals wait for a yes.
	ErrTooMany = errors.New("appsetup: too many are open")
	// ErrAsk is an [Ask] that GitHub's form cannot take: a mistake of the app.
	ErrAsk = errors.New("appsetup: the ask is not complete")
	// ErrOtherAccount is an App of another account than the one asked for. The
	// person chose it by mistake, or somebody else came back. It is dropped
	// with its key; its owner deletes it at GitHub.
	ErrOtherAccount = errors.New("appsetup: the App belongs to another account")
	// ErrOtherApp is a key that belongs to another App.
	ErrOtherApp = errors.New("appsetup: the key belongs to another App")
)

// Ask is the App to make.
type Ask struct { //nolint:govet // fieldalignment: in reading order
	// Site is the GitHub server: its web address, and what a server of one's
	// own needs beside it, such as its certificate. No credential.
	Site forgeapi.Connection
	// Account is the login of the person or organisation to own the App. A
	// private App can be installed on its owner's account alone, so each
	// account needs one.
	Account string
	// Organization says that Account is an organisation. The person who presses
	// the button has to be one of its owners, or named by one.
	Organization bool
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
	// browser goes there, so an address only their home network knows will do;
	// https, since what comes there can be changed for the App's key.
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
	InstallURL  string // where the person installs it and chooses repositories; empty if GitHub named none
	ID          int64
	OwnerID     int64
	OwnerIsOrg  bool
}

// Proposal is an App that somebody brought back from GitHub. It shows no key.
type Proposal struct {
	Ends time.Time
	ID   string
	By   string // who started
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
	busy      int // ways back and accepts under way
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

// Start opens a way for ask. While 20 are open the oldest one nobody has come
// back from gives way.
func (s *Setups) Start(ask Ask) (Start, error) { //nolint:gocritic // hugeParam: an ask is written in place
	if err := ask.check(); err != nil {
		return Start{}, err
	}
	if !secure(ask.ReturnURL) {
		return Start{}, fmt.Errorf("%w: the way back is an https address", ErrAsk)
	}
	ask.Permissions = maps.Clone(ask.Permissions)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweep()
	if len(s.starts)+len(s.proposals)+s.busy >= most && !s.dropOldest() {
		return Start{}, ErrTooMany
	}
	link := rand.Text()
	st := &start{ends: time.Now().Add(openFor), state: rand.Text(), ask: ask}
	s.starts[link] = st
	return Start{Link: link, Ends: st.ends}, nil
}

// dropOldest ends the start that ends first, if there is one; the caller holds mu.
func (s *Setups) dropOldest() bool {
	oldest := ""
	for link, st := range s.starts {
		if oldest == "" || st.ends.Before(s.starts[oldest].ends) {
			oldest = link
		}
	}
	delete(s.starts, oldest)
	return oldest != ""
}

func (a *Ask) check() error {
	if !secure(a.Site.WebBaseURL) {
		return fmt.Errorf("%w: the site is an https address", ErrAsk)
	}
	for name, level := range a.Permissions {
		if !slices.Contains(levels, level) {
			return fmt.Errorf("%w: the level of %q is none GitHub has", ErrAsk, name)
		}
	}
	switch {
	case a.Site.Credential != nil:
		return fmt.Errorf("%w: the site comes without a credential", ErrAsk)
	case a.Name == "" || a.Homepage == "" || len(a.Permissions) == 0:
		return fmt.Errorf("%w: a name, a homepage and permissions are needed", ErrAsk)
	case a.Account == "" || strings.Trim(strings.ToLower(a.Account), "abcdefghijklmnopqrstuvwxyz0123456789-_") != "":
		return fmt.Errorf("%w: the login of the account is needed", ErrAsk)
	}
	return nil
}

func secure(address string) bool {
	u, err := url.Parse(address)
	return err == nil && u.Scheme == "https" && u.Host != "" && u.User == nil
}

// page is GitHub's form for a new App of a's account.
func (a *Ask) page() string {
	to := strings.TrimSuffix(a.Site.WebBaseURL, "/")
	if a.Organization {
		to += "/organizations/" + a.Account
	}
	return to + "/settings/apps/new"
}

// ByHand answers a link to GitHub's form filled in from ask, for a person
// whose browser cannot come back to the app. They press the button there,
// make a private key on the App's page, and give the app the key file and the
// App's number for [Setups.Bring]. ReturnURL is not used.
func ByHand(ask Ask) (string, error) { //nolint:gocritic // hugeParam: as Start
	if err := ask.check(); err != nil {
		return "", err
	}
	q := url.Values{
		"name": {ask.Name}, "url": {ask.Homepage}, "webhook_active": {"false"}, "public": {strconv.FormatBool(ask.AnyAccount)},
	}
	if ask.InstalledURL != "" {
		q.Set("setup_url", ask.InstalledURL)
	}
	for name, level := range ask.Permissions {
		q.Set(name, level)
	}
	return ask.page() + "?" + q.Encode(), nil
}

// Bring takes an App the person made by hand: issuer is its number or client
// ID, key the content of the key file. It asks GitHub whose App that is, holds
// it to ask as [Setups.Return] does, and keeps a proposal.
func (s *Setups) Bring(ctx context.Context, ask Ask, issuer string, key masked.Secret) (Proposal, error) { //nolint:gocritic // hugeParam: as Start
	if err := ask.check(); err != nil {
		return Proposal{}, err
	}
	s.mu.Lock()
	s.sweep()
	if len(s.starts)+len(s.proposals)+s.busy >= most && !s.dropOldest() {
		s.mu.Unlock()
		return Proposal{}, ErrTooMany
	}
	s.busy++
	s.mu.Unlock()
	return s.keep(s.brought(ctx, &ask, issuer, key))
}

func (s *Setups) brought(ctx context.Context, ask *Ask, issuer string, key masked.Secret) (*proposal, error) {
	client, err := openAs(ctx, ask.Site, issuer, key, s.opts)
	if err != nil {
		return nil, err
	}
	defer client.Close()
	made, err := apps.ReadApp(ctx, client)
	if err != nil {
		return nil, err
	}
	return propose(ask, &made, key)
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
	return Form{To: st.ask.page() + "?state=" + st.state, Fields: map[string]string{"manifest": string(text)}}, nil
}

// Return takes state and code from the address GitHub sent the person back
// to, gets the new App and its key from GitHub, and keeps a proposal. The
// state is used up, whatever comes of it: after an error the person starts
// again. An App that GitHub made although its answer was lost, or that was
// refused here, stays at GitHub; its owner deletes it there.
func (s *Setups) Return(ctx context.Context, state, code string) (Proposal, error) {
	if code == "" {
		return Proposal{}, ErrNotOpen
	}
	st, ok := s.take(state)
	if !ok {
		return Proposal{}, ErrNotOpen
	}
	return s.keep(s.fetch(ctx, st, code))
}

// keep ends one busy way and keeps the proposal it brought.
func (s *Setups) keep(p *proposal, err error) (Proposal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.busy--
	if err != nil {
		return Proposal{}, err
	}
	s.proposals[p.shown.ID] = p
	return p.shown.clone(), nil
}

// fetch changes code for the App and holds it to st's ask.
func (s *Setups) fetch(ctx context.Context, st *start, code string) (*proposal, error) {
	site := st.ask.Site
	site.Family, site.Anonymous = forgeapi.FamilyGitHub, true
	client, err := forgeapi.Open(ctx, site, s.opts...)
	if err != nil {
		return nil, err
	}
	defer client.Close()
	made, err := apps.ConvertManifest(ctx, client, masked.NewSecret(code))
	if err != nil {
		return nil, err
	}
	return propose(&st.ask, &made.App, made.Key)
}

// propose holds the App GitHub answered to ask.
func propose(ask *Ask, made *apps.App, key masked.Secret) (*proposal, error) {
	owner := made.Owner
	if !strings.EqualFold(owner.Login, ask.Account) || (owner.Kind == forgeapi.OwnerOrg) != ask.Organization {
		return nil, ErrOtherAccount
	}
	install := made.InstallURL
	if !strings.HasPrefix(install, strings.TrimSuffix(ask.Site.WebBaseURL, "/")+"/") {
		install = ""
	}
	p := &proposal{key: key, shown: Proposal{
		ID: rand.Text(), By: ask.By, Ends: time.Now().Add(openFor),
		App: App{
			ID: made.ID, ClientID: made.ClientID, Slug: made.Slug, Name: made.Name, InstallURL: install,
			WebBaseURL: ask.Site.WebBaseURL, Permissions: made.Permissions,
			OwnerID: owner.ForgeID, OwnerLogin: owner.Login, OwnerIsOrg: ask.Organization,
		},
	}}
	p.shown.Missing, p.shown.Beyond = Compare(ask.Permissions, made.Permissions)
	return p, nil
}

// clone is p with nothing its reader could change for others.
func (p *Proposal) clone() Proposal {
	out := *p
	out.Missing, out.Beyond, out.App.Permissions = slices.Clone(p.Missing), slices.Clone(p.Beyond), maps.Clone(p.App.Permissions)
	return out
}

// take ends the start of state and answers it, counted as busy.
func (s *Setups) take(state string) (*start, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweep()
	for link, st := range s.starts {
		if st.state == state {
			delete(s.starts, link)
			s.busy++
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
		out = append(out, p.shown.clone())
	}
	slices.SortFunc(out, func(a, b Proposal) int { return a.Ends.Compare(b.Ends) })
	return out
}

// Accept hands the App of the proposal, with its key, to store, which puts it
// into the app's own database and refuses an account it holds an App of
// already. The proposal ends once store answers nil; after an error it waits
// on, and Accept answers that error.
func (s *Setups) Accept(id string, store func(App) error) error {
	s.mu.Lock()
	s.sweep()
	p, ok := s.proposals[id]
	if !ok {
		s.mu.Unlock()
		return ErrNotOpen
	}
	delete(s.proposals, id) // a second accept at the same time finds nothing
	s.busy++
	s.mu.Unlock()

	app := p.shown.clone().App
	app.Key = p.key
	err := store(app)

	s.mu.Lock()
	defer s.mu.Unlock()
	s.busy--
	if err != nil {
		s.proposals[id] = p
	}
	return err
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
