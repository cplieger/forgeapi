package gitea

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/cplieger/forgeapi/v4"
	"github.com/cplieger/forgeapi/v4/internal/codes"
	"github.com/cplieger/forgeapi/v4/internal/transport"
)

// The checks a decoded body can fail, each the cause its failure line names.
var (
	errFullNameEmpty = errors.New("full_name is empty")
)

// The wire shapes this family reads. They are declared here and nowhere else, so
// nothing in a forgeapi signature spells a field of this product's API: the root
// never learns "allow_fast_forward_only_merge" any more than it learns another
// family's internal number.
type (
	wireUser struct {
		Login    string `json:"login"`
		FullName string `json:"full_name"`
		Email    string `json:"email"`
		WebURL   string `json:"html_url"`
		// Type is absent on Forgejo, measured on codeberg.org 2026-10-11.
		Type   string   `json:"type"`
		Scopes []string `json:"scopes"`
	}

	wirePermissions struct {
		Push bool `json:"push"`
	}

	wireRepo struct { //nolint:govet // fieldalignment: the field order is the wire document's own, so a reader compares this type against the response it decodes
		FullName      string           `json:"full_name"`
		Description   string           `json:"description"`
		WebURL        string           `json:"html_url"`
		CloneURL      string           `json:"clone_url"`
		UpdatedAt     time.Time        `json:"updated_at"`
		DefaultBranch string           `json:"default_branch"`
		Permissions   *wirePermissions `json:"permissions"`
		HasIssues     *bool            `json:"has_issues"`
		Private       bool             `json:"private"`
		Archived      bool             `json:"archived"`
		Fork          bool             `json:"fork"`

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

	wireVersion struct {
		Version string `json:"version"`
	}

	// wireSettings is the part of the instance's API settings this family reads:
	// the most rows one page of a list serves.
	wireSettings struct {
		MaxResponseItems int `json:"max_response_items"`
	}
)

// The two merge-option spellings the intent resolves to without a caller naming a
// strategy of its own.
const (
	styleMerge  = "merge"
	styleSquash = "squash"
)

// strategyFlags pairs each merge-option spelling with the repository-record flag
// that switches it on, in the order a record lists them.
var strategyFlags = []struct { //nolint:govet // fieldalignment: the spelling leads because the pair reads as a name and how to read it
	name string
	read func(*wireRepo) bool
}{
	{styleMerge, func(r *wireRepo) bool { return r.AllowMerge }},
	{styleSquash, func(r *wireRepo) bool { return r.AllowSquash }},
	{"rebase", func(r *wireRepo) bool { return r.AllowRebase }},
	{"rebase-merge", func(r *wireRepo) bool { return r.AllowRebaseExplicit }},
	{"fast-forward-only", func(r *wireRepo) bool { return r.AllowFastForward }},
}

// support turns a flag the record may not carry into a three-valued answer, which
// is the reason these fields are not bools: an absent flag is unknown rather than
// false.
func support(flag *bool) forgeapi.Support {
	switch {
	case flag == nil:
		return forgeapi.SupportUnknown
	case *flag:
		return forgeapi.SupportYes
	}
	return forgeapi.SupportNo
}

// repoRef derives the reference for one repository record. The identifier is
// derived from the selector rather than allocated, so it is the same value a
// consumer mints from a git remote with no round trip.
func repoRef(fullName string) forgeapi.RepoRef {
	ref := forgeapi.RepoRef{Family: forgeapi.FamilyGitea, Selector: fullName, DisplayPath: fullName}
	ref.ID = ref.Encode()
	return ref
}

// normalizeRepo is the repository normalizer.
func (c *Client) normalizeRepo(r *wireRepo) forgeapi.Repository {
	return forgeapi.Repository{
		Ref:         repoRef(r.FullName),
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
// [forgeapi.RepoAffordances.MergeTrain] is [forgeapi.SupportNo] on every
// repository this family serves, and its evidence is the version body rather than
// the record: no field of the record answers it, and what does is the product the
// version identified.
func (c *Client) normalizeAffordances(r *wireRepo) forgeapi.RepoAffordances {
	body := forgeapi.Evidence{Source: forgeapi.EvidenceResponseBody, Detail: "repository record"}
	return forgeapi.RepoAffordances{
		MergeStrategies: exposedStrategies(r),
		HasIssues:       support(r.HasIssues),
		CanPush:         pushSupport(r.Permissions),
		MergeTrain:      forgeapi.SupportNo,
		Ev: map[forgeapi.Capability]forgeapi.Evidence{
			forgeapi.CapHasIssues:  body,
			forgeapi.CapCanPush:    body,
			forgeapi.CapMergeTrain: {Source: forgeapi.EvidenceVersion, Detail: c.productDetail()},
		},
		DefaultBranch: r.DefaultBranch,
	}
}

// exposedStrategies is the merge-option spellings this repository allows, in the
// record's own order: a style whose flag the record switches on.
func exposedStrategies(r *wireRepo) []string {
	var out []string
	for _, f := range strategyFlags {
		if f.read(r) {
			out = append(out, f.name)
		}
	}
	return out
}

func pushSupport(p *wirePermissions) forgeapi.Support {
	if p == nil {
		return forgeapi.SupportUnknown
	}
	return support(&p.Push)
}

// signal reads this family's budget signal. It reads the header where it is there
// rather than branching on the product marker, because reading a signal where it
// exists is cheaper and more honest than a second product branch: one of the two
// products sends a structured rate-limit header on every response and the other
// sends nothing at all. ok is false where the header states no remaining figure;
// the reset is the window the header states whatever ok reads, the zero time
// where it states none.
func signal(header http.Header) (remaining int, reset time.Time, ok bool) {
	raw := header.Get("RateLimit")
	if raw == "" {
		return 0, time.Time{}, false
	}
	var seconds int
	var haveRemaining, haveWindow bool
	for part := range strings.SplitSeq(raw, ";") {
		key, value, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		n, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil {
			continue
		}
		switch key {
		case "r":
			remaining, haveRemaining = n, true
		case "t":
			seconds, haveWindow = n, true
		}
	}
	if haveWindow {
		reset = time.Now().Add(time.Duration(seconds) * time.Second)
	}
	return remaining, reset, haveRemaining
}

// conflictCodes is the code a 409 carries per operation, empty elsewhere. The merge
// route answers it for a head that moved ("head out of date"), for a merge that
// conflicts and for a merge asked to wait while one is already scheduled (which
// stands), in human text alone, so it names no cause; a creation's 409 is the pull
// request that already exists, a request upstream rejected as invalid.
var conflictCodes = map[string]string{"MergePR": forgeapi.CodeNotMergeable, "CreatePR": forgeapi.CodeValidation}

// mapper is this family's error mapping, [statusMapped]. No cell reads the body's
// members: this product names a missing scope in message text only.
func mapper(op string, status int, header http.Header, _ transport.Member) transport.Verdict {
	kind, code := statusMapped(op, status, header)
	return transport.Verdict{Kind: kind, Code: code}
}

// statusMapped is the mapping by operation, status and the throttle header. A 409 is
// mapped per operation, by [conflictCodes]. An archived repository is a permanent
// refusal an operator lifts, never retried or reported as a conflict, because no
// rebase and no re-read reaches that state. A 405 is the bare merge refusal: this
// product answers it for a disallowed merge style and every other refusal of its
// merge route alike, a pull request not yet mergeable among them.
func statusMapped(op string, status int, header http.Header) (kind codes.Kind, code string) {
	switch status {
	case http.StatusUnauthorized:
		return codes.KindUnauthorized, ""
	case http.StatusForbidden:
		if remaining, _, ok := signal(header); ok && remaining <= 0 {
			return codes.KindRateLimited, ""
		}
		return codes.KindForbidden, ""
	case http.StatusNotFound:
		// One REST status carries no evidence separating a pull request that
		// does not exist from a repository the credential cannot see, so this
		// cell reports the UNION rather than manufacturing the difference.
		return codes.KindNotFound, forgeapi.CodeRepoOrPRNotVisible
	case http.StatusMethodNotAllowed:
		return codes.KindNotMergeable, forgeapi.CodeNotMergeable
	case http.StatusConflict:
		return codes.KindConflict, conflictCodes[op]
	case http.StatusUnprocessableEntity:
		return codes.KindNotMergeable, forgeapi.CodeValidation
	case http.StatusLocked:
		return codes.KindForbidden, forgeapi.CodeRepoArchived
	case http.StatusTooManyRequests:
		return codes.KindRateLimited, ""
	}
	return codes.KindUpstream, ""
}
