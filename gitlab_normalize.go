package forgeapi

import (
	"errors"

	"github.com/cplieger/forgeapi/v3/internal/gitlabwire"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// errGitLabGlobalIDUnreadable is the check an owner lookup's decoded body can fail.
var errGitLabGlobalIDUnreadable = errors.New("group or user id is not a gid://gitlab/ id")

// gitlabDeveloperAccess is the project role integer at which an account may push. This
// product answers a role INTEGER rather than a boolean, so no permission and no
// visibility are not the same answer.
const gitlabDeveloperAccess = 30

// gitlabSupportOf turns a boolean this product did send into a three-valued answer.
func gitlabSupportOf(b bool) Support {
	if b {
		return SupportYes
	}
	return SupportNo
}

// gitlabRepoRef derives the reference for one project path. The identifier is derived from
// the selector rather than allocated, so it is the same value a consumer mints from a
// git remote with no round trip, and the selector is stored UNENCODED because it is
// what the derivation is computed over.
func gitlabRepoRef(path string) RepoRef {
	ref := RepoRef{Family: FamilyGitLab, Selector: path, DisplayPath: path}
	ref.ID = ref.Encode()
	return ref
}

// gitlabRepoVisibilities maps a project's visibility, totally over
// Gitlab::VisibilityLevel's string levels.
var gitlabRepoVisibilities = map[string]Visibility{
	githubPrivate: VisibilityPrivate, memberPublic: VisibilityPublic, memberInternal: VisibilityInternal,
}

// gitlabNormalizeRepo is the repository normalizer, unmapped values counted
// and logged on core.
func gitlabNormalizeRepo(core *transport.Conn, r *gitlabwire.RestProject) Repository {
	var parent RepoRef
	if r.ForkedFrom != nil && r.ForkedFrom.PathWithNamespace != "" {
		parent = gitlabRepoRef(r.ForkedFrom.PathWithNamespace)
	}
	return Repository{
		Ref:         gitlabRepoRef(r.PathWithNamespace),
		Description: r.Description,
		WebURL:      r.WebURL,
		CloneURL:    r.CloneURL,
		UpdatedAt:   r.LastActivityAt,
		CreatedAt:   r.CreatedAt,
		Parent:      parent,
		Topics:      r.Topics,
		Owner:       Owner{ForgeID: r.Namespace.ID, Login: r.Namespace.FullPath, Kind: gitlabOwnerKinds[r.Namespace.Kind], WebURL: r.Namespace.WebURL},
		Affordances: gitlabNormalizeAffordances(r),
		ForgeID:     r.ID,
		Visibility:  memberOf(core, "project visibility (rest)", r.Visibility, gitlabRepoVisibilities),
		Archived:    r.Archived,
		Fork:        r.ForkedFrom != nil,
		Mirror:      r.Mirror,
		Empty:       r.EmptyRepo,
	}
}

// gitlabNormalizeAffordances reads one project's affordances off its own record.
// Issues vary with the caller's permission and push is a role integer, so an
// absent key is unknown rather than no. The issues answer's evidence is zero
// because the anonymously measured record carries neither of its keys. A push
// the role allows is the account's, not yet the token's: [gitlabClient.narrowPush]
// settles it.
func gitlabNormalizeAffordances(r *gitlabwire.RestProject) RepoAffordances {
	return RepoAffordances{
		MergeStrategies: gitlabwire.ExposedStrategies(r),
		caps: map[RepoCap]verdict{
			CapHasIssues: {s: gitlabIssuesSupport(r)},
			CapHasRuns:   {s: gitlabAccessSupport(r.BuildsAccessLevel)},
			CapCanPush:   archivedOr(r.Archived, new(gitlabPushSupport(r))),
		},
		DefaultBranch: r.DefaultBranch,
	}
}

// gitlabIssuesSupport reads whether issues are enabled from either of the two keys this
// product answers it with, the boolean and the access level, and reports unknown
// where the record carries neither, which is what an anonymous read gets.
func gitlabIssuesSupport(r *gitlabwire.RestProject) Support {
	if r.IssuesEnabled != nil {
		return gitlabSupportOf(*r.IssuesEnabled)
	}
	return gitlabAccessSupport(r.IssuesAccessLevel)
}

// gitlabAccessSupport reads whether a project has a feature from who may use
// it, unknown where the record does not say.
func gitlabAccessSupport(level string) Support {
	switch transport.FoldASCII(level) {
	case "enabled", "private":
		return SupportYes
	case "disabled":
		return SupportNo
	}
	return SupportUnknown
}

// gitlabPushSupport reads the push affordance off the role INTEGER this product answers,
// taking the higher of the project and group grants, and reports unknown where the
// record carries neither rather than a confident no.
func gitlabPushSupport(r *gitlabwire.RestProject) verdict {
	body := Evidence{Source: EvidenceResponseBody, Detail: "the project record's own permissions"}
	level, seen := 0, false
	if p := r.Permissions; p != nil {
		for _, access := range []*gitlabwire.RestAccess{p.ProjectAccess, p.GroupAccess} {
			if access != nil {
				seen = true
				level = max(level, access.AccessLevel)
			}
		}
	}
	if !seen {
		return verdict{s: SupportUnknown, ev: Evidence{Source: EvidenceDefault, Detail: "the project record this call read carries no project or group access"}}
	}
	return verdict{s: gitlabSupportOf(level >= gitlabDeveloperAccess), ev: body}
}
