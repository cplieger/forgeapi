package appsetup

import (
	"context"
	"fmt"
	"slices"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/forgeapi/v3/github/apps"
	"github.com/cplieger/go/core/masked"
)

// levels are GitHub's permission levels, each holding those before it.
var levels = []string{"read", "write", "admin"}

// Compare answers the permissions of asked that held lacks, or has at a lower
// level, and those held has beyond asked, sorted. Reading an account's
// metadata comes with every App and is not counted.
func Compare(asked, held map[string]string) (missing, beyond []string) {
	for name, level := range asked {
		if slices.Index(levels, held[name]) < slices.Index(levels, level) {
			missing = append(missing, name+": "+level)
		}
	}
	for name, level := range held {
		// A level GitHub adds one day counts as beyond every one we know.
		if name != "metadata" && (!slices.Contains(levels, level) || slices.Index(levels, level) > slices.Index(levels, asked[name])) {
			beyond = append(beyond, name+": "+level)
		}
	}
	slices.Sort(missing)
	slices.Sort(beyond)
	return missing, beyond
}

// Place is one account the App is installed on.
type Place struct { //nolint:govet // fieldalignment: in reading order
	Owner       forgeapi.Owner
	Missing     []string // asked for and not held here: the owner has not agreed yet
	Beyond      []string
	SettingsURL string // where its owner changes the repositories
	ID          int64  // for [creds.InstallationByID]
	All         bool   // every repository of the account, and not chosen ones
	Suspended   bool
}

// mostPlaces bounds [Places]: an App for any account can be installed by
// anybody.
const mostPlaces = 500

// Places answers where app is installed and what it may do there, against
// asked. An App nobody installed yet has none. whole is false where there are
// more than the 500 answered. site is as in [Ask], and the server app lives on.
func Places(ctx context.Context, site forgeapi.Connection, app App, asked map[string]string, opts ...forgeapi.Option) (places []Place, whole bool, err error) { //nolint:gocritic // hugeParam: an App is a value the app stores
	client, err := open(ctx, site, &app, app.Key, opts)
	if err != nil {
		return nil, false, err
	}
	defer client.Close()
	var out []Place
	var after forgeapi.Cursor
	for {
		var list []forgeapi.ListOption
		if after != "" {
			list = append(list, forgeapi.WithAfter(after))
		}
		page, err := apps.ListInstallations(ctx, client, list...)
		if err != nil {
			return nil, false, err
		}
		for i := range page.Items {
			in := &page.Items[i]
			p := Place{ID: in.ID, Owner: in.Owner, All: in.AllRepositories, Suspended: !in.SuspendedAt.IsZero(), SettingsURL: in.WebURL}
			p.Missing, p.Beyond = Compare(asked, in.Permissions)
			out = append(out, p)
		}
		if page.Next == "" || len(out) >= mostPlaces {
			return out, page.Next == "" && page.Partial == nil, nil
		}
		after = page.Next
	}
}

// CheckKey asks GitHub whether key belongs to app, before a new key takes the
// place of the stored one: nil if it does, [ErrOtherApp] if it is another
// App's.
func CheckKey(ctx context.Context, site forgeapi.Connection, app App, key masked.Secret, opts ...forgeapi.Option) error { //nolint:gocritic // hugeParam: as Places
	client, err := open(ctx, site, &app, key, opts)
	if err != nil {
		return err
	}
	defer client.Close()
	got, err := apps.ReadApp(ctx, client)
	if err != nil {
		return err
	}
	if got.ID != app.ID {
		return ErrOtherApp
	}
	return nil
}

// open answers a client that calls as app itself, with key, and only on the
// server app lives on: another one could use what it is sent there.
func open(ctx context.Context, site forgeapi.Connection, app *App, key masked.Secret, opts []forgeapi.Option) (*forgeapi.Client, error) { //nolint:gocritic // hugeParam: as DestinationOf
	if site.WebBaseURL != app.WebBaseURL {
		return nil, fmt.Errorf("%w: the App lives on another server", ErrAsk)
	}
	return openAs(ctx, site, app.ClientID, key, opts)
}

func openAs(ctx context.Context, site forgeapi.Connection, issuer string, key masked.Secret, opts []forgeapi.Option) (*forgeapi.Client, error) { //nolint:gocritic // hugeParam: as DestinationOf
	k, err := creds.ParseAppKeyPEM(issuer, []byte(key.Reveal()))
	if err != nil {
		return nil, err
	}
	site.Family = forgeapi.FamilyGitHub
	src, err := creds.NewAppJWTSource(site, k, opts...)
	if err != nil {
		return nil, err
	}
	site.Credential = src
	return forgeapi.Open(ctx, site, opts...)
}
