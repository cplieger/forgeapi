// Package giteawire holds the Gitea family's wire layer, Gitea's and Forgejo's
// alike: the JSON shapes their API answers, the error mapping and the API-root
// derivation. It needs no type of the root package.
package giteawire

import (
	"net/url"
	"strings"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// ForgejoMarker is the substring in the version body that separates the two
// products this family serves: the one that is not Gitea reports the Gitea
// version it is compatible with alongside its own.
const ForgejoMarker = "+gitea-"

// The wire shapes the Gitea family's driver reads.
type (
	// User is a user record.
	User struct {
		Created  time.Time `json:"created"`
		Login    string    `json:"login"`
		FullName string    `json:"full_name"`
		Email    string    `json:"email"`
		WebURL   string    `json:"html_url"`
		// Type is absent before Gitea 28 and on Forgejo
		// (modules/structs/user.go at v1.27.3, v28.4.0 and v17.0.3).
		Type string `json:"type"`
		// IsBot is absent on Forgejo 17 and on Gitea, and sent by Forgejo's
		// development branch (modules/structs/user.go:51 at fd3f0d9b).
		IsBot  *bool    `json:"is_bot"`
		Scopes []string `json:"scopes"`
		ID     int64    `json:"id"`
	}

	// RepoName is a repository named alone, a fork's parent.
	RepoName struct {
		FullName string `json:"full_name"`
	}

	// Org is an organization record, which carries no page URL.
	Org struct {
		Name string `json:"name"`
		ID   int64  `json:"id"`
	}

	// Permissions is a repository record's permission object.
	Permissions struct {
		Push bool `json:"push"`
	}

	// Repo is a repository record.
	Repo struct { //nolint:govet // fieldalignment: the field order is the wire document's own, so a reader compares this type against the response it decodes
		ID            int64        `json:"id"`
		FullName      string       `json:"full_name"`
		Owner         User         `json:"owner"`
		Description   string       `json:"description"`
		WebURL        string       `json:"html_url"`
		CloneURL      string       `json:"clone_url"`
		CreatedAt     time.Time    `json:"created_at"`
		UpdatedAt     time.Time    `json:"updated_at"`
		ArchivedAt    time.Time    `json:"archived_at"`
		Parent        *RepoName    `json:"parent"`
		Topics        []string     `json:"topics"`
		DefaultBranch string       `json:"default_branch"`
		Permissions   *Permissions `json:"permissions"`
		HasIssues     *bool        `json:"has_issues"`
		Private       bool         `json:"private"`
		Internal      bool         `json:"internal"`
		Archived      bool         `json:"archived"`
		Fork          bool         `json:"fork"`
		Template      bool         `json:"template"`
		Mirror        bool         `json:"mirror"`
		Empty         bool         `json:"empty"`

		// The merge-strategy flags. An absent flag reads false, which is its
		// meaning: a product whose record does not carry a style's flag does not
		// offer that style.
		AllowMerge          bool `json:"allow_merge_commits"`
		AllowSquash         bool `json:"allow_squash_merge"`
		AllowRebase         bool `json:"allow_rebase"`
		AllowRebaseExplicit bool `json:"allow_rebase_explicit"`
		AllowFastForward    bool `json:"allow_fast_forward_only_merge"`
		AllowManualMerge    bool `json:"allow_manual_merge"`
		// DefaultMergeStyle is the style the repository's settings name as its
		// default merge, empty where the record carries none.
		DefaultMergeStyle string `json:"default_merge_style"`
	}

	// Version is the version endpoint's answer.
	Version struct {
		Version string `json:"version"`
	}

	// Settings is the part of the instance's API settings the driver reads: the
	// most rows one page of a list serves, and the most entries one page of a
	// tree read serves.
	Settings struct {
		MaxResponseItems       int `json:"max_response_items"`
		DefaultGitTreesPerPage int `json:"default_git_trees_per_page"`
	}

	// SwaggerDoc is the part of the instance's swagger document the driver
	// reads: the title, the product mark detection reads. Everything else is
	// skipped, which keeps a near-megabyte read bounded.
	SwaggerDoc struct {
		Info struct {
			Title string `json:"title"`
		} `json:"info"`
	}
)

// strategyFlags pairs each merge-option spelling with the repository-record flag
// that switches it on, in the order a record lists them.
var strategyFlags = []struct { //nolint:govet // fieldalignment: the spelling leads because the pair reads as a name and how to read it
	name string
	read func(*Repo) bool
}{
	{"merge", func(r *Repo) bool { return r.AllowMerge }},
	{"squash", func(r *Repo) bool { return r.AllowSquash }},
	{"rebase", func(r *Repo) bool { return r.AllowRebase }},
	{"rebase-merge", func(r *Repo) bool { return r.AllowRebaseExplicit }},
	{"fast-forward-only", func(r *Repo) bool { return r.AllowFastForward }},
	{"manually-merged", func(r *Repo) bool { return r.AllowManualMerge }},
}

// ExposedStrategies is the merge-option spellings a repository allows, in the
// record's own order.
func ExposedStrategies(r *Repo) []string {
	var out []string
	for _, f := range strategyFlags {
		if f.read(r) {
			out = append(out, f.name)
		}
	}
	return out
}

// APIRoot is the family's API root under a web base, used where the connection
// names no API base of its own.
func APIRoot(web *url.URL) string {
	return strings.TrimSuffix(web.String(), "/") + restPath
}

// restPath is the REST root both products mount, and forgejoVersionPath the
// version route Forgejo mounts beside it on every release from 1.19, whatever
// its document switch says
// (https://codeberg.org/forgejo/forgejo/src/tag/v17.0.0/routers/init.go#L181);
// Gitea mounts none
// (https://github.com/go-gitea/gitea/blob/v1.26.0/routers/init.go#L189-L191).
const (
	restPath           = "/api/v1"
	forgejoVersionPath = "/api/forgejo/v1/version"
)

// ForgejoVersionURL is Forgejo's own version route for a connection whose REST
// root is api: api with its final /api/v1 replaced by /api/forgejo/v1/version.
// ok is false for a root not ending in /api/v1, beside which no such route is
// known.
func ForgejoVersionURL(api *url.URL) (string, bool) {
	return transport.Beside(api, restPath, forgejoVersionPath)
}

// The commit status wire shapes (modules/structs/status.go at Gitea v1.27.3
// and Forgejo v17.0.3).
type (
	// Status is one commit status.
	Status struct {
		CreatedAt   time.Time `json:"created_at"`
		UpdatedAt   time.Time `json:"updated_at"`
		Context     string    `json:"context"`
		Description string    `json:"description"`
		TargetURL   string    `json:"target_url"`
		Status      string    `json:"status"`
	}

	// CombinedStatus is one page of a commit's latest statuses.
	CombinedStatus struct {
		SHA        string   `json:"sha"`
		Statuses   []Status `json:"statuses"`
		TotalCount int      `json:"total_count"`
	}
)
