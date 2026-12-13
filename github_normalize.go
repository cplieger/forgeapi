package forgeapi

import (
	"errors"
	"net/http"
	"strings"

	"github.com/cplieger/forgeapi/v3/internal/githubwire"
	"github.com/cplieger/forgeapi/v3/internal/transport"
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
// with no cause. The value is the instance's own text, so it is logged only in an
// enumeration member's shape ([transport.Conn.Enumerated]). The field names the TRANSPORT as well as the enumeration, because
// the two send the same members in two cases and which one grew is the first thing a
// maintainer needs.
func (c *githubClient) unmapped(field, value string) { c.unmappedQuoted(transport.Own(field), value) }

// unmappedQuoted is [githubClient.unmapped] for a field named in library
// words.
func (c *githubClient) unmappedQuoted(field transport.Quoted, value string) {
	if counters := c.core.Counters(); counters.UnknownEnumValue != nil {
		counters.UnknownEnumValue(transport.ProductGitHub, field)
	}
	c.core.Logger().Warn("forgeapi unmapped enumeration value",
		"family", FamilyGitHub.String(), "field", field.String(), "value", c.core.Enumerated(nil, value))
}

// githubMember folds an enumeration value onto the spelling the tables are keyed on, which
// is the lower-snake one both transports share. A member is an ASCII name, so only ASCII
// case folds: a value outside ASCII matches no member.
func githubMember(raw string) string { return transport.FoldASCII(strings.TrimSpace(raw)) }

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

// githubRepoVisibilities maps a repository's visibility, totally over the REST
// visibility's "public, private, or internal" and the schema's
// RepositoryVisibility, folded.
var githubRepoVisibilities = map[string]Visibility{
	githubPrivate: VisibilityPrivate, memberPublic: VisibilityPublic, memberInternal: VisibilityInternal,
}

// githubNormalizeRepo is the repository normalizer, unmapped values counted
// and logged on core. A record with no visibility key reads its private
// flag, which counts an internal repository private: the schema does not
// require the key.
func githubNormalizeRepo(core *transport.Conn, r *githubwire.RestRepo) Repository {
	visibility := memberOf(core, "repository visibility (rest)", githubMember(r.Visibility), githubRepoVisibilities)
	switch {
	case r.Visibility != "":
	case r.Private:
		visibility = VisibilityPrivate
	default:
		visibility = VisibilityPublic
	}
	var parent RepoRef
	if r.Parent != nil && r.Parent.FullName != "" {
		parent = githubRepoRef(r.Parent.FullName)
	}
	return Repository{
		Ref:         githubRepoRef(r.FullName),
		Description: r.Description,
		WebURL:      r.WebURL,
		CloneURL:    r.CloneURL,
		UpdatedAt:   r.UpdatedAt,
		CreatedAt:   r.CreatedAt,
		PushedAt:    timeOf(r.PushedAt),
		Parent:      parent,
		Topics:      r.Topics,
		Owner:       Owner{ForgeID: r.Owner.ID, Login: r.Owner.Login, Kind: ownerKindOf(r.Owner.Type), WebURL: r.Owner.WebURL},
		Affordances: githubNormalizeAffordances(r),
		ForgeID:     r.ID,
		Visibility:  visibility,
		Archived:    r.Archived,
		Fork:        r.Fork,
		IsTemplate:  r.IsTemplate,
		Mirror:      r.MirrorURL != "",
	}
}

// githubNormalizeAffordances reads one repository's affordances off its own record.
// A listing row's minimal representation omits the three strategy flags, so it
// answers an empty set.
func githubNormalizeAffordances(r *githubwire.RestRepo) RepoAffordances {
	return RepoAffordances{
		MergeStrategies: githubwire.ExposedStrategies(r),
		caps: map[RepoCap]verdict{
			CapHasIssues: {s: githubSupportOfPointer(r.HasIssues), ev: githubAffordanceEvidence(r.HasIssues != nil, "has_issues")},
			CapCanPush:   archivedOr(r.Archived, &verdict{s: githubPushSupport(r.Permissions), ev: githubAffordanceEvidence(r.Permissions != nil, "permissions.push")}),
		},
		DefaultBranch: r.DefaultBranch,
	}
}

// normalizeOwnedRepo is the owner-scoped listing's row, owned by owner, the
// document's own repositoryOwner. The document carries no HTTPS clone field, so
// the clone URL is the repository URL with .git appended, the form REST's
// clone_url takes.
func (c *githubClient) normalizeOwnedRepo(r *githubwire.DocOwnedRepo, owner Owner) Repository {
	var branch string
	if r.DefaultBranchRef != nil {
		branch = r.DefaultBranchRef.Name
	}
	strategies := githubwire.ExposedStrategies(&githubwire.RestRepo{
		AllowMergeCommit: r.MergeCommitAllowed, AllowSquashMerge: r.SquashMergeAllowed, AllowRebaseMerge: r.RebaseMergeAllowed,
	})
	var parent RepoRef
	if r.Parent != nil && r.Parent.NameWithOwner != "" {
		parent = githubRepoRef(r.Parent.NameWithOwner)
	}
	topics := make([]string, 0, len(r.Topics.Nodes))
	for _, n := range r.Topics.Nodes {
		topics = append(topics, n.Topic.Name)
	}
	return Repository{
		Ref:         githubRepoRef(r.NameWithOwner),
		Description: r.Description,
		WebURL:      r.URL,
		CloneURL:    r.URL + ".git",
		UpdatedAt:   r.UpdatedAt,
		CreatedAt:   r.CreatedAt,
		PushedAt:    timeOf(r.PushedAt),
		ArchivedAt:  timeOf(r.ArchivedAt),
		Parent:      parent,
		Topics:      topics,
		Affordances: RepoAffordances{
			MergeStrategies: strategies,
			caps: map[RepoCap]verdict{
				CapHasIssues: {s: githubSupportOfPointer(r.HasIssuesEnabled), ev: githubAffordanceEvidence(r.HasIssuesEnabled != nil, "hasIssuesEnabled")},
				CapCanPush:   archivedOr(r.IsArchived, &verdict{s: c.viewerPush(r.ViewerPermission), ev: githubAffordanceEvidence(r.ViewerPermission != "", "viewerPermission")}),
			},
			DefaultBranch: branch,
		},
		Owner:      owner,
		ForgeID:    r.DatabaseID,
		Visibility: githubMapped(c, "repository visibility (document)", r.Visibility, githubRepoVisibilities),
		Archived:   r.IsArchived,
		Fork:       r.IsFork,
		IsTemplate: r.IsTemplate,
		Mirror:     r.IsMirror,
		Empty:      r.IsEmpty,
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

// githubMapper is this product's error mapping, [githubwire.Mapping].
func githubMapper(op string, status int, header http.Header, member transport.Member) transport.Verdict {
	return githubwire.Mapping(op, status, header, member)
}
