package forgeapi

import (
	"errors"
	"net/http"
	"strings"

	"github.com/cplieger/forgeapi/v4/internal/githubwire"
	"github.com/cplieger/forgeapi/v4/internal/transport"
)

// The checks a decoded body can fail, each the cause its failure line names.
var (
	errGitHubFullNameEmpty      = errors.New("full_name is empty")
	errGitHubNameWithOwnerEmpty = errors.New("nameWithOwner is empty")
	errGitHubRepositoriesNull   = errors.New("repositories are null")
)

// unmapped is what every one of this family's totality tables does with a value it
// does not carry: count it by family and field, and log the value, which is what
// tells a maintainer the upstream enumeration grew rather than leaving an unknown
// with no cause. The value is the instance's own text, so it is quoted
// ([transport.Conn.Quote]) before it reaches a handler this library cannot see. The field names the TRANSPORT as well as the enumeration, because
// the two send the same members in two cases and which one grew is the first thing a
// maintainer needs.
func (c *githubClient) unmapped(field, value string) {
	if counters := c.core.Counters(); counters.UnknownEnumValue != nil {
		counters.UnknownEnumValue(transport.ProductGitHub, transport.Own(field))
	}
	c.core.Logger().Warn("forgeapi unmapped enumeration value",
		"family", FamilyGitHub.String(), "field", field, "value", c.core.Quote(value))
}

// githubMember folds an enumeration value onto the spelling the tables are keyed on, which
// is the lower-snake one both transports share.
func githubMember(raw string) string { return strings.ToLower(strings.TrimSpace(raw)) }

// githubSupportOf turns a boolean this product did send into a three-valued answer.
func githubSupportOf(b bool) Support {
	if b {
		return SupportYes
	}
	return SupportNo
}

// githubSupportOfPointer turns a flag the record may not carry into a three-valued answer,
// which is why those fields are pointers: an absent flag is unknown rather than
// false.
func githubSupportOfPointer(flag *bool) Support {
	if flag == nil {
		return SupportUnknown
	}
	return githubSupportOf(*flag)
}

// githubRepoRef derives the reference for one owner-and-repository selector. The
// identifier is derived from the selector rather than allocated, so it is the same
// value a consumer mints from a git remote with no round trip.
func githubRepoRef(selector string) RepoRef {
	ref := RepoRef{Family: FamilyGitHub, Selector: selector, DisplayPath: selector}
	ref.ID = ref.Encode()
	return ref
}

// githubNormalizeRepo is the repository normalizer.
func githubNormalizeRepo(r *githubwire.RestRepo) Repository {
	return Repository{
		Ref:         githubRepoRef(r.FullName),
		Description: r.Description,
		WebURL:      r.WebURL,
		CloneURL:    r.CloneURL,
		UpdatedAt:   r.UpdatedAt,
		Affordances: githubNormalizeAffordances(r),
		Private:     r.Private,
		Archived:    r.Archived,
		Fork:        r.Fork,
	}
}

// githubNormalizeAffordances reads one repository's affordances off its own record.
// A listing row's minimal representation omits the three strategy flags, so it
// answers an empty set with default evidence. A merge queue is a ruleset property
// whose only read costs a request per ruleset, so the merge train is unknown on
// both routes.
func githubNormalizeAffordances(r *githubwire.RestRepo) RepoAffordances {
	strategies := githubwire.ExposedStrategies(r)
	ev := map[Capability]Evidence{
		CapHasIssues:  githubAffordanceEvidence(r.HasIssues != nil, "has_issues"),
		CapCanPush:    githubAffordanceEvidence(r.Permissions != nil, "permissions.push"),
		CapMergeTrain: {Source: EvidenceDefault, Detail: "a merge queue is a ruleset property on this product, so no repository record carries a key for it on either route"},
	}
	return RepoAffordances{
		MergeStrategies: strategies,
		HasIssues:       githubSupportOfPointer(r.HasIssues),
		CanPush:         githubPushSupport(r.Permissions),
		MergeTrain:      SupportUnknown,
		Ev:              ev,
		DefaultBranch:   r.DefaultBranch,
	}
}

// normalizeOwnedRepo is the owner-scoped listing's row. The document carries no HTTPS
// clone field, so the clone URL is the repository URL with .git appended, the form
// REST's clone_url takes.
func (c *githubClient) normalizeOwnedRepo(r *githubwire.DocOwnedRepo) Repository {
	var branch string
	if r.DefaultBranchRef != nil {
		branch = r.DefaultBranchRef.Name
	}
	strategies := githubwire.ExposedStrategies(&githubwire.RestRepo{
		AllowMergeCommit: r.MergeCommitAllowed, AllowSquashMerge: r.SquashMergeAllowed, AllowRebaseMerge: r.RebaseMergeAllowed,
	})
	return Repository{
		Ref:         githubRepoRef(r.NameWithOwner),
		Description: r.Description,
		WebURL:      r.URL,
		CloneURL:    r.URL + ".git",
		UpdatedAt:   r.UpdatedAt,
		Affordances: RepoAffordances{
			MergeStrategies: strategies,
			HasIssues:       githubSupportOfPointer(r.HasIssuesEnabled),
			CanPush:         c.viewerPush(r.ViewerPermission),
			MergeTrain:      SupportUnknown,
			Ev: map[Capability]Evidence{
				CapHasIssues:  githubAffordanceEvidence(r.HasIssuesEnabled != nil, "hasIssuesEnabled"),
				CapCanPush:    githubAffordanceEvidence(r.ViewerPermission != "", "viewerPermission"),
				CapMergeTrain: {Source: EvidenceDefault, Detail: "a merge queue is a ruleset property on this product, so no repository record carries a key for it on either route"},
			},
			DefaultBranch: branch,
		},
		Private:  r.IsPrivate,
		Archived: r.IsArchived,
		Fork:     r.IsFork,
	}
}

// githubViewerPermissions maps the schema's RepositoryPermission onto the push affordance,
// totally; a null permission is unknown.
var githubViewerPermissions = map[string]Support{
	"admin":       SupportYes,
	"maintain":    SupportYes,
	"write":       SupportYes,
	"triage":      SupportNo,
	"triage_plus": SupportNo,
	"read":        SupportNo,
	"":            SupportUnknown,
}

func (c *githubClient) viewerPush(raw string) Support {
	support, ok := githubViewerPermissions[githubMember(raw)]
	if ok {
		return support
	}
	c.unmapped("viewer permission (document)", raw)
	return SupportUnknown
}

// githubAffordanceEvidence names where one affordance was read, which is the record's own
// body where the record carried the key and the default where it did not: this
// product's listing row omits keys its full record carries, so the source is per
// field rather than per call.
func githubAffordanceEvidence(present bool, key string) Evidence {
	if present {
		return Evidence{Source: EvidenceResponseBody, Detail: "the repository record's own " + key}
	}
	return Evidence{Source: EvidenceDefault, Detail: "the repository record this call read carries no " + key + " key"}
}

// githubPushSupport reads the push affordance off the permission object, unknown where the
// record carries none rather than a confident no: an anonymous read and a read by a
// credential with no permission are not the same answer.
func githubPushSupport(p *githubwire.RestPermissions) Support {
	if p == nil {
		return SupportUnknown
	}
	return githubSupportOf(p.Push)
}

// mapper is this connection's error mapping, [githubwire.Mapping] over whether
// this connection sends the version pin, which no answer can carry.
func (c *githubClient) mapper(_ string, status int, header http.Header, member transport.Member) transport.Verdict {
	return githubwire.Mapping(status, header, member, c.sendsPin())
}
