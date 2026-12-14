// Package gitlabwire holds GitLab's wire layer: the JSON shapes its REST routes
// and GraphQL documents answer, the documents' texts and envelope, the error
// mapping, the throttle overlap and the API-root derivation. It needs no type of
// the root package.
package gitlabwire

import (
	"net/url"
	"strings"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// The GraphQL wire shapes. No struct serves both transports: a merge request's
// number is an integer over REST and a digit-only string over GraphQL, and its
// enumeration members are screaming snake here and lower snake there.
type (
	// DocComplexity is the query complexity a document selects.
	DocComplexity struct {
		Score int `json:"score"`
	}

	// OwnerPayload is [OwnerLookup]'s answer: the group and the user the name
	// resolves to, each null where none holds it.
	OwnerPayload struct {
		Group           *DocOwner      `json:"group"`
		User            *DocOwner      `json:"user"`
		QueryComplexity *DocComplexity `json:"queryComplexity"`
	}

	// DocOwner is a group or user node: its global id, its path (a group's
	// fullPath, a user's username), its page, and a user's personal
	// namespace.
	DocOwner struct {
		Namespace *DocNamespace `json:"namespace"`
		ID        string        `json:"id"`
		FullPath  string        `json:"fullPath"`
		Username  string        `json:"username"`
		WebURL    string        `json:"webUrl"`
	}

	// DocNamespace is a namespace node: its global id and its full path.
	DocNamespace struct {
		ID       string `json:"id"`
		FullPath string `json:"fullPath"`
	}

	// CurrentPayload is [CurrentNamespace]'s answer: the authenticated user,
	// null where the request carried no credential the instance accepts.
	CurrentPayload struct {
		CurrentUser *struct {
			Namespace *DocNamespace `json:"namespace"`
			WebURL    string        `json:"webUrl"`
		} `json:"currentUser"`
		QueryComplexity *DocComplexity `json:"queryComplexity"`
	}
)

// Complexity is what the endpoint charged for the namespace read.
func (p *CurrentPayload) Complexity() int {
	if p.QueryComplexity == nil {
		return 0
	}
	return p.QueryComplexity.Score
}

// Complexity is what the endpoint charged for the owner lookup.
func (p *OwnerPayload) Complexity() int {
	if p.QueryComplexity == nil {
		return 0
	}
	return p.QueryComplexity.Score
}

// The REST wire shapes.
type (
	// RestToken is the token route's record of the token a request carries
	// (lib/api/entities/personal_access_token.rb). Granular is absent before
	// GitLab 19.0 and GranularScopes before 19.5; the instants and ExpiresAt,
	// a date, are empty where the answer is null.
	RestToken struct {
		Scopes         []string        `json:"scopes"`
		CreatedAt      string          `json:"created_at"`
		LastUsedAt     string          `json:"last_used_at"`
		ExpiresAt      string          `json:"expires_at"`
		LastUsedIPs    []string        `json:"last_used_ips"`
		GranularScopes []GranularScope `json:"granular_scopes"`
		Granular       bool            `json:"granular"`
	}
	// GranularScope is one entry of a granular token's grant: its permissions
	// and the boundary they hold at. ProjectID or GroupID names the boundary
	// only where Access is selected_memberships.
	GranularScope struct {
		ProjectID   *int64   `json:"project_id"`
		GroupID     *int64   `json:"group_id"`
		Access      string   `json:"access"`
		Permissions []string `json:"permissions"`
	}
	// RestUser is a user record.
	RestUser struct {
		// Bot is absent on an issue row's author, measured on gitlab.com
		// 2026-10-11, and present on a merge request row's.
		Bot *bool `json:"bot"`
		// CreatedAt is the account's creation, which the User entity sends
		// to a reader of the profile (lib/api/entities/user.rb:10-12).
		CreatedAt time.Time `json:"created_at"`
		Username  string    `json:"username"`
		Name      string    `json:"name"`
		Email     string    `json:"email"`
		WebURL    string    `json:"web_url"`
		ID        int64     `json:"id"`
	}

	// RestNamespace is a namespace record: a user's or a group's.
	RestNamespace struct {
		Kind     string `json:"kind"`
		FullPath string `json:"full_path"`
		WebURL   string `json:"web_url"`
		ID       int64  `json:"id"`
	}

	// RestAccess is one role grant: GitLab answers a role integer, not a boolean.
	RestAccess struct {
		AccessLevel int `json:"access_level"`
	}

	// RestPermissions is a project record's project and group grants.
	RestPermissions struct {
		ProjectAccess *RestAccess `json:"project_access"`
		GroupAccess   *RestAccess `json:"group_access"`
	}

	// RestProject is a project record.
	RestProject struct { //nolint:govet // fieldalignment: the field order is the wire document's own, so a reader compares this type against the response it decodes
		ID                int64            `json:"id"`
		PathWithNamespace string           `json:"path_with_namespace"`
		Namespace         RestNamespace    `json:"namespace"`
		Description       string           `json:"description"`
		WebURL            string           `json:"web_url"`
		CloneURL          string           `json:"http_url_to_repo"`
		CreatedAt         time.Time        `json:"created_at"`
		LastActivityAt    time.Time        `json:"last_activity_at"`
		Topics            []string         `json:"topics"`
		EmptyRepo         bool             `json:"empty_repo"`
		Mirror            bool             `json:"mirror"`
		Visibility        string           `json:"visibility"`
		DefaultBranch     string           `json:"default_branch"`
		IssuesEnabled     *bool            `json:"issues_enabled"`
		IssuesAccessLevel string           `json:"issues_access_level"`
		Permissions       *RestPermissions `json:"permissions"`
		MergeMethod       string           `json:"merge_method"`
		SquashOption      string           `json:"squash_option"`
		// MergeTrains is nil where the instance does not expose it, which only
		// Enterprise Edition with merged results pipelines does
		// (ee/lib/ee/api/entities/project.rb:62).
		MergeTrains *bool           `json:"merge_trains_enabled"`
		Archived    bool            `json:"archived"`
		ForkedFrom  *RestProjectRef `json:"forked_from_project"`
	}

	// RestProjectRef is a fork's parent, a BasicProjectDetails
	// (lib/api/entities/project_details.rb:6-11).
	RestProjectRef struct {
		PathWithNamespace string `json:"path_with_namespace"`
	}

	// RestMetadata is the metadata endpoint's answer.
	RestMetadata struct {
		Enterprise *bool  `json:"enterprise"`
		Version    string `json:"version"`
	}
)

// ExposedStrategies is the merge strategies a project's record exposes, which on
// GitLab is display text rather than a selector: its merge endpoint takes a
// squash flag and no strategy. The set is the project's merge method, plus squash
// where its squash option admits it.
func ExposedStrategies(r *RestProject) []string {
	var out []string
	if r.MergeMethod != "" {
		out = append(out, r.MergeMethod)
	}
	if squash := transport.FoldASCII(r.SquashOption); squash != "" && squash != "never" {
		out = append(out, "squash")
	}
	return out
}

// APIRoot is GitLab's API root under a web base, used where the connection names
// no API base of its own.
func APIRoot(web *url.URL) string {
	return strings.TrimSuffix(web.String(), "/") + "/api/v4"
}
