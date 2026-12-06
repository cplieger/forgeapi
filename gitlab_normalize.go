package forgeapi

import (
	"errors"
	"strings"

	"github.com/cplieger/forgeapi/v4/internal/gitlabwire"
)

// errGitLabGlobalIDUnreadable is the check an owner lookup's decoded body can fail.
var errGitLabGlobalIDUnreadable = errors.New("group or user id is not a gid://gitlab/ id")

// gitlabDeveloperAccess is the project role integer at which a credential may push, which
// is what the push affordance reports. This product answers a role INTEGER rather
// than a boolean, so no permission and no visibility are not the same answer.
const gitlabDeveloperAccess = 30

// gitlabSupportOf turns a boolean this product did send into a three-valued answer.
func gitlabSupportOf(b bool) Support {
	if b {
		return SupportYes
	}
	return SupportNo
}

// gitlabSupportOfPointer turns a flag the record may not carry into a three-valued answer,
// which is why these fields are pointers: an absent flag is unknown rather than
// false.
func gitlabSupportOfPointer(flag *bool) Support {
	if flag == nil {
		return SupportUnknown
	}
	return gitlabSupportOf(*flag)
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

// gitlabNormalizeRepo is the repository normalizer.
func gitlabNormalizeRepo(r *gitlabwire.RestProject) Repository {
	return Repository{
		Ref:         gitlabRepoRef(r.PathWithNamespace),
		Description: r.Description,
		WebURL:      r.WebURL,
		CloneURL:    r.CloneURL,
		UpdatedAt:   r.LastActivityAt,
		Affordances: gitlabNormalizeAffordances(r),
		Private:     r.Visibility != "" && r.Visibility != "public",
		Archived:    r.Archived,
		Fork:        r.ForkedFrom != nil,
	}
}

// gitlabNormalizeAffordances reads one project's affordances off its own record.
// Issues vary with the caller's permission and push is a role integer, so an
// absent key is unknown rather than no. The evidence map is empty because the
// anonymously measured record carries none of the keys the capabilities would
// name a source for.
func gitlabNormalizeAffordances(r *gitlabwire.RestProject) RepoAffordances {
	return RepoAffordances{
		MergeStrategies: gitlabwire.ExposedStrategies(r),
		HasIssues:       gitlabIssuesSupport(r),
		CanPush:         gitlabPushSupport(r.Permissions),
		MergeTrain:      gitlabSupportOfPointer(r.MergeTrains),
		DefaultBranch:   r.DefaultBranch,
	}
}

// gitlabIssuesSupport reads whether issues are enabled from either of the two keys this
// product answers it with, the boolean and the access level, and reports unknown
// where the record carries neither, which is what an anonymous read gets.
func gitlabIssuesSupport(r *gitlabwire.RestProject) Support {
	if r.IssuesEnabled != nil {
		return gitlabSupportOf(*r.IssuesEnabled)
	}
	switch strings.ToLower(r.IssuesAccessLevel) {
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
func gitlabPushSupport(p *gitlabwire.RestPermissions) Support {
	if p == nil {
		return SupportUnknown
	}
	level := 0
	seen := false
	for _, access := range []*gitlabwire.RestAccess{p.ProjectAccess, p.GroupAccess} {
		if access == nil {
			continue
		}
		seen = true
		level = max(level, access.AccessLevel)
	}
	if !seen {
		return SupportUnknown
	}
	return gitlabSupportOf(level >= gitlabDeveloperAccess)
}
