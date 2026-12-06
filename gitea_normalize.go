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

// normalizeRepo is the repository normalizer.
func (c *giteaClient) normalizeRepo(r *giteawire.Repo) Repository {
	return Repository{
		Ref:         giteaRepoRef(r.FullName),
		Description: r.Description,
		WebURL:      r.WebURL,
		CloneURL:    r.CloneURL,
		UpdatedAt:   r.UpdatedAt,
		Affordances: c.normalizeAffordances(r),
		Private:     r.Private,
		Archived:    r.Archived,
		Fork:        r.Fork,
	}
}

// normalizeAffordances reads one repository's affordances off its own record.
//
// [RepoAffordances.MergeTrain] is [SupportNo] on every
// repository this family serves, and its evidence is the version body rather than
// the record: no field of the record answers it, and what does is the product the
// version identified.
func (c *giteaClient) normalizeAffordances(r *giteawire.Repo) RepoAffordances {
	body := Evidence{Source: EvidenceResponseBody, Detail: "repository record"}
	return RepoAffordances{
		MergeStrategies: giteawire.ExposedStrategies(r),
		HasIssues:       giteaSupport(r.HasIssues),
		CanPush:         giteaPushSupport(r.Permissions),
		MergeTrain:      SupportNo,
		Ev: map[Capability]Evidence{
			CapHasIssues:  body,
			CapCanPush:    body,
			CapMergeTrain: {Source: EvidenceVersion, Detail: c.productDetail()},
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
