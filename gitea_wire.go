package forgeapi

import (
	"errors"
	"net/http"
	"time"

	"github.com/cplieger/forgeapi/v4/internal/codes"
	"github.com/cplieger/forgeapi/v4/internal/limits"
	"github.com/cplieger/forgeapi/v4/internal/transport"
)

// The checks a decoded body can fail, each the cause its failure line names.
var (
	errGiteaFullNameEmpty = errors.New("full_name is empty")
)

// The wire shapes this family reads. They are declared here and nowhere else, so
// nothing in a forgeapi signature spells a field of this product's API: the root
// never learns "allow_fast_forward_only_merge" any more than it learns another
// family's internal number.
type (
	giteaWireUser struct {
		Login    string `json:"login"`
		FullName string `json:"full_name"`
		Email    string `json:"email"`
		WebURL   string `json:"html_url"`
		// Type is absent on Forgejo, measured on codeberg.org 2026-10-11.
		Type   string   `json:"type"`
		Scopes []string `json:"scopes"`
	}

	giteaWirePermissions struct {
		Push bool `json:"push"`
	}

	giteaWireRepo struct { //nolint:govet // fieldalignment: the field order is the wire document's own, so a reader compares this type against the response it decodes
		FullName      string                `json:"full_name"`
		Description   string                `json:"description"`
		WebURL        string                `json:"html_url"`
		CloneURL      string                `json:"clone_url"`
		UpdatedAt     time.Time             `json:"updated_at"`
		DefaultBranch string                `json:"default_branch"`
		Permissions   *giteaWirePermissions `json:"permissions"`
		HasIssues     *bool                 `json:"has_issues"`
		Private       bool                  `json:"private"`
		Archived      bool                  `json:"archived"`
		Fork          bool                  `json:"fork"`

		// The merge-strategy flags. An absent flag reads false, which is its
		// meaning: a product whose record does not carry a style's flag does not
		// offer that style.
		AllowMerge          bool `json:"allow_merge_commits"`
		AllowSquash         bool `json:"allow_squash_merge"`
		AllowRebase         bool `json:"allow_rebase"`
		AllowRebaseExplicit bool `json:"allow_rebase_explicit"`
		AllowFastForward    bool `json:"allow_fast_forward_only_merge"`
		// DefaultMergeStyle is the style the repository's settings name as its
		// default merge, empty where the record carries none.
		DefaultMergeStyle string `json:"default_merge_style"`
	}

	giteaWireVersion struct {
		Version string `json:"version"`
	}

	// giteaWireSettings is the part of the instance's API settings this family reads:
	// the most rows one page of a list serves.
	giteaWireSettings struct {
		MaxResponseItems int `json:"max_response_items"`
	}
)

// The two merge-option spellings the intent resolves to without a caller naming a
// strategy of its own.
const (
	giteaStyleMerge  = "merge"
	giteaStyleSquash = "squash"
)

// giteaStrategyFlags pairs each merge-option spelling with the repository-record flag
// that switches it on, in the order a record lists them.
var giteaStrategyFlags = []struct { //nolint:govet // fieldalignment: the spelling leads because the pair reads as a name and how to read it
	name string
	read func(*giteaWireRepo) bool
}{
	{giteaStyleMerge, func(r *giteaWireRepo) bool { return r.AllowMerge }},
	{giteaStyleSquash, func(r *giteaWireRepo) bool { return r.AllowSquash }},
	{"rebase", func(r *giteaWireRepo) bool { return r.AllowRebase }},
	{"rebase-merge", func(r *giteaWireRepo) bool { return r.AllowRebaseExplicit }},
	{"fast-forward-only", func(r *giteaWireRepo) bool { return r.AllowFastForward }},
}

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
func (c *giteaClient) normalizeRepo(r *giteaWireRepo) Repository {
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
func (c *giteaClient) normalizeAffordances(r *giteaWireRepo) RepoAffordances {
	body := Evidence{Source: EvidenceResponseBody, Detail: "repository record"}
	return RepoAffordances{
		MergeStrategies: giteaExposedStrategies(r),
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

// giteaExposedStrategies is the merge-option spellings this repository allows, in the
// record's own order: a style whose flag the record switches on.
func giteaExposedStrategies(r *giteaWireRepo) []string {
	var out []string
	for _, f := range giteaStrategyFlags {
		if f.read(r) {
			out = append(out, f.name)
		}
	}
	return out
}

func giteaPushSupport(p *giteaWirePermissions) Support {
	if p == nil {
		return SupportUnknown
	}
	return giteaSupport(&p.Push)
}

// giteaConflictCodes is the code a 409 carries per operation, empty elsewhere. The merge
// route answers it for a head that moved ("head out of date"), for a merge that
// conflicts and for a merge asked to wait while one is already scheduled (which
// stands), in human text alone, so it names no cause; a creation's 409 is the pull
// request that already exists, a request upstream rejected as invalid.
var giteaConflictCodes = map[string]string{"MergePR": CodeNotMergeable, "CreatePR": CodeValidation}

// giteaMapper is this family's error mapping, [giteaStatusMapped]. No cell reads the body's
// members: this product names a missing scope in message text only.
func giteaMapper(op string, status int, header http.Header, _ transport.Member) transport.Verdict {
	kind, code := giteaStatusMapped(op, status, header)
	return transport.Verdict{Kind: kind, Code: code}
}

// giteaStatusMapped is the mapping by operation, status and the throttle header. A 409 is
// mapped per operation, by [giteaConflictCodes]. An archived repository is a permanent
// refusal an operator lifts, never retried or reported as a conflict, because no
// rebase and no re-read reaches that state. A 405 is the bare merge refusal: this
// product answers it for a disallowed merge style and every other refusal of its
// merge route alike, a pull request not yet mergeable among them.
func giteaStatusMapped(op string, status int, header http.Header) (kind codes.Kind, code string) {
	switch status {
	case http.StatusUnauthorized:
		return codes.KindUnauthorized, ""
	case http.StatusForbidden:
		if r, _ := limits.Read(limits.ProductGitea, status, header, nil); r.Limited {
			return codes.KindRateLimited, ""
		}
		return codes.KindForbidden, ""
	case http.StatusNotFound:
		// One REST status carries no evidence separating a pull request that
		// does not exist from a repository the credential cannot see, so this
		// cell reports the UNION rather than manufacturing the difference.
		return codes.KindNotFound, CodeRepoOrPRNotVisible
	case http.StatusMethodNotAllowed:
		return codes.KindNotMergeable, CodeNotMergeable
	case http.StatusConflict:
		return codes.KindConflict, giteaConflictCodes[op]
	case http.StatusUnprocessableEntity:
		return codes.KindNotMergeable, CodeValidation
	case http.StatusLocked:
		return codes.KindForbidden, CodeRepoArchived
	case http.StatusTooManyRequests:
		return codes.KindRateLimited, ""
	}
	return codes.KindUpstream, ""
}
