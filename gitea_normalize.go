package forgeapi

import (
	"errors"

	"github.com/cplieger/forgeapi/v4/internal/giteawire"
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
	return Repository{
		Ref:         giteaRepoRef(r.FullName),
		Description: r.Description,
		WebURL:      r.WebURL,
		CloneURL:    r.CloneURL,
		UpdatedAt:   r.UpdatedAt,
		Owner:       Owner{ForgeID: r.Owner.ID, Login: r.Owner.Login, WebURL: r.Owner.WebURL},
		Affordances: c.normalizeAffordances(r),
		ForgeID:     r.ID,
		Private:     r.Private,
		Archived:    r.Archived,
		Fork:        r.Fork,
	}
}

// normalizeAffordances reads one repository's affordances off its own record.
func (c *giteaClient) normalizeAffordances(r *giteawire.Repo) RepoAffordances {
	body := Evidence{Source: EvidenceResponseBody, Detail: "repository record"}
	return RepoAffordances{
		MergeStrategies: giteawire.ExposedStrategies(r),
		caps: map[RepoCap]verdict{
			CapHasIssues: {s: giteaSupport(r.HasIssues), ev: body},
			CapCanPush:   {s: giteaPushSupport(r.Permissions), ev: body},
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
