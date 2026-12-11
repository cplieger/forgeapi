// Package apps reads and changes a GitHub App's own state the base does not
// carry: the App, its installations and their suspension, an installation's
// repositories, the installations an App user token reaches and their
// repositories, and the conversion of an App manifest's code into the App it
// created.
// It answers github.com and GHES; on any other product every function
// answers [forgeapi.KindUnsupported] with [forgeapi.CodeCapabilityUnsupported]
// before any request.
//
// Each function names the credential its routes take: the App's JWT, an
// installation token or an App user token, each a client of its own. Every
// write is sent once and never retried: a write whose answer was lost
// answers [forgeapi.CodeOutcomeUnknown], and the caller reads back to learn
// whether GitHub acted.
package apps

import (
	"strconv"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// Feature names a group of this package's functions for [Offered].
type Feature int

// The features. FeatureUnknown, the zero value, names none.
const (
	FeatureUnknown Feature = iota
	// FeatureApp is every function under the App's JWT: [ReadApp] and the
	// App's installations with their writes.
	FeatureApp
	// FeatureInstallations is the installation inventory under an
	// installation token: [ListInstallationRepos] and
	// [ReadInstallationRepo].
	FeatureInstallations
	// FeatureUserInstallations is every function under an App user token.
	FeatureUserInstallations
	// FeatureManifestConversion is [ConvertManifest].
	FeatureManifestConversion
)

// Offered is whether c serves every function of f, and why, from what c
// holds; it sends nothing. A GHES client answers [forgeapi.SupportUnknown]
// until a read of the instance's version answered.
func Offered(c *forgeapi.Client, f Feature) (forgeapi.Support, forgeapi.Evidence) {
	x := seam.Of(c)
	v := func(s forgeapi.Support, ev forgeapi.Evidence) support { return support{s: s, ev: ev} }
	switch f {
	case FeatureApp:
		return every(
			v(x.Support(opReadApp)), v(x.Support(opListInstallations)), v(x.Support(opReadInstallation)),
			v(x.Support(opDeleteInstallation)), v(x.Support(opSuspendInstallation)), v(x.Support(opUnsuspendInstallation)),
		)
	case FeatureInstallations:
		return every(v(x.Support(opListInstallationRepos)), v(x.Support(opReadInstallationRepo)))
	case FeatureUserInstallations:
		return every(
			v(x.Support(opListUserInstallations)), v(x.Support(opListUserInstallationRepos)),
			v(x.Support(opAddUserInstallationRepo)), v(x.Support(opRemoveUserInstallationRepo)),
		)
	case FeatureManifestConversion:
		return x.Support(opConvertManifest)
	}
	return forgeapi.SupportUnknown, forgeapi.Evidence{Source: forgeapi.EvidenceDefault, Detail: "no feature named"}
}

// support is one operation's verdict.
type support struct {
	ev forgeapi.Evidence
	s  forgeapi.Support
}

// every is the first verdict that is not yes, or the last.
func every(verdicts ...support) (forgeapi.Support, forgeapi.Evidence) {
	for _, v := range verdicts {
		if v.s != forgeapi.SupportYes {
			return v.s, v.ev
		}
	}
	last := verdicts[len(verdicts)-1]
	return last.s, last.ev
}

// App is one GitHub App
// (https://docs.github.com/en/rest/apps/apps#get-the-authenticated-app).
type App struct {
	// CreatedAt and UpdatedAt are when the App was registered and last
	// changed.
	CreatedAt time.Time
	UpdatedAt time.Time
	// Permissions maps each permission the App requests to its level, in
	// GitHub's spelling, the shape an installation's Permissions holds, so
	// the two compare directly.
	Permissions map[string]string
	// Events are the webhook events the App subscribes to.
	Events []string
	// Slug is the App's name in its URLs.
	Slug string
	// Name is the App's display name.
	Name string
	// ClientID is the App's OAuth client id.
	ClientID string
	// Description is the App's description, empty where it has none.
	Description string
	// ExternalURL is the App's homepage.
	ExternalURL string
	// WebURL is the App's page on the instance.
	WebURL string
	// InstallURL is the page that installs the App on an account, empty
	// where GitHub sends no WebURL.
	InstallURL string
	// Owner is the account that owns the App; an enterprise owner holds its
	// id and page alone, with Enterprise set.
	Owner forgeapi.Owner
	// ID is the App's id.
	ID int64
	// InstallationsCount is how many installations the App has, which
	// GitHub answers only to the App itself; 0 elsewhere.
	InstallationsCount int
	// Enterprise reports that an enterprise owns the App.
	Enterprise bool
}

// wireApp is GitHub's integration record.
type wireApp struct {
	CreatedAt          time.Time           `json:"created_at"`
	UpdatedAt          time.Time           `json:"updated_at"`
	Owner              *seam.GitHubAccount `json:"owner"`
	Permissions        map[string]string   `json:"permissions"`
	Slug               string              `json:"slug"`
	Name               string              `json:"name"`
	ClientID           string              `json:"client_id"`
	Description        string              `json:"description"`
	ExternalURL        string              `json:"external_url"`
	WebURL             string              `json:"html_url"`
	Events             []string            `json:"events"`
	ID                 int64               `json:"id"`
	InstallationsCount int                 `json:"installations_count"`
}

func app(x *seam.Conn, w *wireApp) App {
	owner, enterprise := account(x, w.Owner)
	install := ""
	if w.WebURL != "" {
		install = w.WebURL + "/installations/new"
	}
	return App{
		CreatedAt: w.CreatedAt, UpdatedAt: w.UpdatedAt, Permissions: w.Permissions, Owner: owner,
		Slug: w.Slug, Name: w.Name, ClientID: w.ClientID, Description: w.Description, ExternalURL: w.ExternalURL,
		WebURL: w.WebURL, InstallURL: install, Events: w.Events, ID: w.ID,
		InstallationsCount: w.InstallationsCount, Enterprise: enterprise,
	}
}

// account is w as the base decodes it, and whether it is an enterprise,
// which carries a slug and no login; nil is the zero owner.
func account(x *seam.Conn, w *seam.GitHubAccount) (forgeapi.Owner, bool) {
	if w == nil {
		return forgeapi.Owner{}, false
	}
	return x.DecodeGitHubOwner(w), w.Login == "" && w.Slug != ""
}

// Installation is one installation of a GitHub App on an account
// (https://docs.github.com/en/rest/apps/apps#get-an-installation-for-the-authenticated-app).
type Installation struct {
	// CreatedAt and UpdatedAt are when the App was installed and the
	// installation last changed.
	CreatedAt time.Time
	UpdatedAt time.Time
	// SuspendedAt is when the installation was suspended, zero while it is
	// not.
	SuspendedAt time.Time
	// Permissions maps each permission the installation holds to its level,
	// in GitHub's spelling, the shape creds.AppGrant.Permissions takes, so
	// held and needed compare directly.
	Permissions map[string]string
	// SuspendedBy is the user who suspended the installation, zero where
	// GitHub names none.
	SuspendedBy forgeapi.Owner
	// Events are the webhook events the installation subscribes to.
	Events []string
	// SingleFilePaths are the files a single-file permission reaches.
	SingleFilePaths []string
	// AppSlug is the installed App's slug.
	AppSlug string
	// ClientID is the installed App's OAuth client id.
	ClientID string
	// WebURL is the installation's settings page.
	WebURL string
	// TargetType is the kind of account the App is installed on, an open
	// string GitHub enumerates no members of ("Organization", "User");
	// compare it yourself.
	TargetType string
	// SingleFileName is the one file a single-file permission reaches,
	// empty where the installation holds none.
	SingleFileName string
	// ContactEmail is the installation's contact address, empty where
	// GitHub sends none.
	ContactEmail string
	// Owner is the account the App is installed on; an enterprise account
	// holds its id and page alone, with Enterprise set.
	Owner forgeapi.Owner
	// ID is the installation's id.
	ID int64
	// AppID is the installed App's id.
	AppID int64
	// TargetID is the id of the account the App is installed on.
	TargetID int64
	// AllRepositories reports that the installation reaches every
	// repository of its account, GitHub's repository_selection "all".
	AllRepositories bool
	// Enterprise reports that the App is installed on an enterprise.
	Enterprise bool
	// HasMultipleSingleFiles reports that the single-file permission reaches
	// more than SingleFileName.
	HasMultipleSingleFiles bool
}

// wireInstallation is GitHub's installation record.
type wireInstallation struct {
	CreatedAt              time.Time           `json:"created_at"`
	UpdatedAt              time.Time           `json:"updated_at"`
	SuspendedAt            time.Time           `json:"suspended_at"`
	Account                *seam.GitHubAccount `json:"account"`
	SuspendedBy            *seam.GitHubAccount `json:"suspended_by"`
	Permissions            map[string]string   `json:"permissions"`
	RepositorySelection    string              `json:"repository_selection"`
	AppSlug                string              `json:"app_slug"`
	ClientID               string              `json:"client_id"`
	WebURL                 string              `json:"html_url"`
	TargetType             string              `json:"target_type"`
	SingleFileName         string              `json:"single_file_name"`
	ContactEmail           string              `json:"contact_email"`
	Events                 []string            `json:"events"`
	SingleFilePaths        []string            `json:"single_file_paths"`
	ID                     int64               `json:"id"`
	AppID                  int64               `json:"app_id"`
	TargetID               int64               `json:"target_id"`
	HasMultipleSingleFiles bool                `json:"has_multiple_single_files"`
}

// The repository_selection members
// (https://docs.github.com/en/rest/apps/apps#get-an-installation-for-the-authenticated-app).
const (
	selectionAll      = "all"
	selectionSelected = "selected"
)

func installation(x *seam.Conn, w *wireInstallation) Installation {
	owner, enterprise := account(x, w.Account)
	by, _ := account(x, w.SuspendedBy)
	switch w.RepositorySelection {
	case selectionAll, selectionSelected, "":
	default:
		x.Unmapped(seam.Say("installation repository selection (rest)"), w.RepositorySelection)
	}
	return Installation{
		CreatedAt: w.CreatedAt, UpdatedAt: w.UpdatedAt, SuspendedAt: w.SuspendedAt, Permissions: w.Permissions,
		Owner: owner, SuspendedBy: by, AppSlug: w.AppSlug, ClientID: w.ClientID, WebURL: w.WebURL,
		TargetType: w.TargetType, SingleFileName: w.SingleFileName, ContactEmail: w.ContactEmail,
		Events: w.Events, SingleFilePaths: w.SingleFilePaths, ID: w.ID, AppID: w.AppID, TargetID: w.TargetID,
		AllRepositories: w.RepositorySelection == selectionAll, Enterprise: enterprise,
		HasMultipleSingleFiles: w.HasMultipleSingleFiles,
	}
}

// id is a positive id as a route segment, or the refusal of one that is
// not positive, which names no record GitHub holds.
func id(n int64) (string, error) {
	if n < 1 {
		return "", seam.Invalid(seam.Say("the id is not positive"))
	}
	return strconv.FormatInt(n, 10), nil
}
