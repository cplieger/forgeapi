package forgeapi

import (
	"errors"

	"github.com/cplieger/forgeapi/v3/internal/giteawire"
)

// errGiteaFullNameEmpty is the check a decoded repository record can fail.
var errGiteaFullNameEmpty = errors.New("full_name is empty")

// giteaSupport turns a flag the record may not carry into a three-valued answer, which
// is the reason these fields are not bools: an absent flag is unknown rather than
// false.
func giteaSupport(flag *bool) Support {
	switch {
	case flag == nil:
		return SupportUnknown
	case *flag:
		return SupportYes
	}
	return SupportNo
}

// giteaRepoRef derives the reference for one repository record. The identifier is
// derived from the selector rather than allocated, so it is the same value a
// consumer mints from a git remote with no round trip.
func giteaRepoRef(fullName string) RepoRef {
	ref := RepoRef{Family: FamilyGitea, Selector: fullName, DisplayPath: fullName}
	ref.ID = ref.Encode()
	return ref
}

// normalizeRepo is the repository normalizer. The owner's kind is left
// unknown: only Gitea 28's record states it ([giteaClient.readRepo]).
func (c *giteaClient) normalizeRepo(r *giteawire.Repo) Repository {
	var parent RepoRef
	if r.Parent != nil && r.Parent.FullName != "" {
		parent = giteaRepoRef(r.Parent.FullName)
	}
	return Repository{
		Ref:         giteaRepoRef(r.FullName),
		Description: r.Description,
		WebURL:      r.WebURL,
		CloneURL:    r.CloneURL,
		UpdatedAt:   r.UpdatedAt,
		CreatedAt:   giteaStamp(r.CreatedAt),
		ArchivedAt:  giteaStamp(r.ArchivedAt),
		Parent:      parent,
		Topics:      r.Topics,
		Owner:       Owner{ForgeID: r.Owner.ID, Login: r.Owner.Login, WebURL: r.Owner.WebURL},
		Affordances: c.normalizeAffordances(r),
		ForgeID:     r.ID,
		Visibility:  giteaVisibility(r),
		Archived:    r.Archived,
		Fork:        r.Fork,
		IsTemplate:  r.Template,
		Mirror:      r.Mirror,
		Empty:       r.Empty,
	}
}

// giteaVisibility is a repository's visibility from its two flags: internal
// is a repository that is not private under an owner whose visibility is
// private (services/convert/repository.go:257 at v1.27.3 and v17.0.3).
func giteaVisibility(r *giteawire.Repo) Visibility {
	switch {
	case r.Private:
		return VisibilityPrivate
	case r.Internal:
		return VisibilityInternal
	}
	return VisibilityPublic
}

// normalizeAffordances reads one repository's affordances off its own record.
func (*giteaClient) normalizeAffordances(r *giteawire.Repo) RepoAffordances {
	body := Evidence{Source: EvidenceResponseBody, Detail: "repository record"}
	return RepoAffordances{
		MergeStrategies: giteawire.ExposedStrategies(r),
		caps: map[RepoCap]verdict{
			CapHasIssues: {s: giteaSupport(r.HasIssues), ev: body},
			CapHasRuns:   {s: giteaSupport(r.HasActions), ev: body},
			CapCanPush:   archivedOr(r.Archived, &verdict{s: giteaPushSupport(r.Permissions), ev: body}),
		},
		DefaultBranch: r.DefaultBranch,
	}
}

func giteaPushSupport(p *giteawire.Permissions) Support {
	if p == nil {
		return SupportUnknown
	}
	return giteaSupport(&p.Push)
}
