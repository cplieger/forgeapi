package forgeapi

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/cplieger/forgeapi/v4/internal/codes"
	"github.com/cplieger/forgeapi/v4/internal/transport"
)

// The operation names this family spells, which are the role methods' own. They are
// constants because each of them decides an error-mapping cell or a list refusal, so
// a typo there would silently change a refusal.
const (
	gitlabOpMergePR    = "MergePR"
	gitlabOpListIssues = "ListIssues"
	gitlabOpListPRs    = "ListPRs"
	gitlabOpListMyPRs  = "ListMyPRs"
)

// The checks a decoded body can fail, each the cause its failure line names.
var (
	errGitLabGlobalIDUnreadable = errors.New("group or user id is not a gid://gitlab/ id")
)

// gitlabDeveloperAccess is the project role integer at which a credential may push, which
// is what the push affordance reports. This product answers a role INTEGER rather
// than a boolean, so no permission and no visibility are not the same answer.
const gitlabDeveloperAccess = 30

// The GraphQL wire shapes. They are declared SEPARATELY from the REST shapes below
// and no struct serves both, which is a measured rule rather than a stylistic one:
// a merge request's own number is an integer over REST and a digit-only STRING over
// GraphQL, its labels are a connection here and an array of names there, and its
// enumeration members are screaming snake here and lower snake there. One shared
// struct across the two transports decodes neither.
type (
	gitlabDocComplexity struct {
		Score int `json:"score"`
	}

	// gitlabOwnerPayload is the owner lookup's answer: the global id of the group and of
	// the user the name resolves to, each null where none holds it.
	gitlabOwnerPayload struct {
		Group           *gitlabDocGlobalID   `json:"group"`
		User            *gitlabDocGlobalID   `json:"user"`
		QueryComplexity *gitlabDocComplexity `json:"queryComplexity"`
	}

	// gitlabDocGlobalID is a node selected for its global id alone.
	gitlabDocGlobalID struct {
		ID string `json:"id"`
	}
)

// complexity is what the endpoint charged for the owner lookup.
func (p *gitlabOwnerPayload) complexity() int {
	if p.QueryComplexity == nil {
		return 0
	}
	return p.QueryComplexity.Score
}

// The REST wire shapes.
type (
	gitlabRestUser struct {
		// Bot is absent on an issue row's author, measured on gitlab.com
		// 2026-10-11, and present on a merge request row's.
		Bot      *bool  `json:"bot"`
		Username string `json:"username"`
		Name     string `json:"name"`
		Email    string `json:"email"`
		WebURL   string `json:"web_url"`
	}

	gitlabRestAccess struct {
		AccessLevel int `json:"access_level"`
	}

	gitlabRestPermissions struct {
		ProjectAccess *gitlabRestAccess `json:"project_access"`
		GroupAccess   *gitlabRestAccess `json:"group_access"`
	}

	gitlabRestProject struct { //nolint:govet // fieldalignment: the field order is the wire document's own, so a reader compares this type against the response it decodes
		PathWithNamespace string                 `json:"path_with_namespace"`
		Description       string                 `json:"description"`
		WebURL            string                 `json:"web_url"`
		CloneURL          string                 `json:"http_url_to_repo"`
		LastActivityAt    time.Time              `json:"last_activity_at"`
		Visibility        string                 `json:"visibility"`
		DefaultBranch     string                 `json:"default_branch"`
		IssuesEnabled     *bool                  `json:"issues_enabled"`
		IssuesAccessLevel string                 `json:"issues_access_level"`
		Permissions       *gitlabRestPermissions `json:"permissions"`
		MergeMethod       string                 `json:"merge_method"`
		SquashOption      string                 `json:"squash_option"`
		MergeTrains       *bool                  `json:"merge_trains_enabled"`
		Archived          bool                   `json:"archived"`
		ForkedFrom        *gitlabRestProjectRef  `json:"forked_from_project"`
	}

	gitlabRestProjectRef struct{}

	gitlabRestMetadata struct {
		Version string `json:"version"`
	}
)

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
func gitlabNormalizeRepo(r *gitlabRestProject) Repository {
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
//
// Two of the three three-valued answers are three-valued FOR THIS PRODUCT: whether
// issues are enabled varies with the caller's permission, so an absent flag is
// unknown rather than disabled, and push is reported as a role INTEGER, from which no
// permission and no visibility are not the same answer.
//
// The evidence map is EMPTY here, and that is the expectation table's own row rather
// than an omission: measured anonymously, this product's project record carries none
// of the permission, issue-access, merge-method or train keys the three capabilities
// would name a source for, so a map keyed by those capabilities would state a source
// for values the record did not supply.
func gitlabNormalizeAffordances(r *gitlabRestProject) RepoAffordances {
	return RepoAffordances{
		MergeStrategies: gitlabExposedStrategies(r),
		HasIssues:       gitlabIssuesSupport(r),
		CanPush:         gitlabPushSupport(r.Permissions),
		MergeTrain:      gitlabSupportOfPointer(r.MergeTrains),
		DefaultBranch:   r.DefaultBranch,
	}
}

// gitlabExposedStrategies is the merge strategies this project's record exposes, which on
// this product is DISPLAY TEXT rather than a selector: its merge endpoint takes a
// squash flag and an auto-merge flag and no strategy at all, so a caller naming one is
// refused locally. The set is the project's own merge method, plus squash where the
// project's squash option admits it.
func gitlabExposedStrategies(r *gitlabRestProject) []string {
	var out []string
	if r.MergeMethod != "" {
		out = append(out, r.MergeMethod)
	}
	if squash := strings.ToLower(r.SquashOption); squash != "" && squash != "never" {
		out = append(out, "squash")
	}
	return out
}

// gitlabIssuesSupport reads whether issues are enabled from either of the two keys this
// product answers it with, the boolean and the access level, and reports unknown
// where the record carries neither, which is what an anonymous read gets.
func gitlabIssuesSupport(r *gitlabRestProject) Support {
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
func gitlabPushSupport(p *gitlabRestPermissions) Support {
	if p == nil {
		return SupportUnknown
	}
	level := 0
	seen := false
	for _, access := range []*gitlabRestAccess{p.ProjectAccess, p.GroupAccess} {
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

// apiThrottleApart is the authenticated API throttle and the throttles
// throttle_authenticated_api? excludes from it
// (https://gitlab.com/gitlab-org/gitlab/-/blob/master/lib/gitlab/rack_attack/request.rb).
// Every other limit an API request answers under, a protected-path throttle,
// a gitlab.com burst limit or a name added later, also counted against it.
var gitlabAPIThrottleApart = map[string]bool{
	"throttle_authenticated_api":            true,
	"throttle_authenticated_packages_api":   true,
	"throttle_authenticated_files_api":      true,
	"throttle_authenticated_deprecated_api": true,
}

// gitlabParentPool is the throttle a request answered under name also counted
// against, empty for none.
func gitlabParentPool(name string) string {
	if gitlabAPIThrottleApart[name] {
		return ""
	}
	return "throttle_authenticated_api"
}

// gitlabConflictCodes is the code a 409 carries per operation, empty elsewhere: on the merge
// it is the documented SHA mismatch, optimistic concurrency rather than a content
// conflict; on a creation it is the merge request that already exists for the source
// branch, a request upstream rejected as invalid.
var gitlabConflictCodes = map[string]string{gitlabOpMergePR: CodeStaleHead, "CreatePR": CodeValidation}

// gitlabMapper is this family's error mapping: the 403 reads the body's machine-readable
// members ([gitlabForbidden]), and every other cell is [gitlabStatusMapped]'s.
func gitlabMapper(op string, status int, _ http.Header, member transport.Member) transport.Verdict {
	if status == http.StatusForbidden {
		return gitlabForbidden(member)
	}
	kind, code := gitlabStatusMapped(op, status)
	return transport.Verdict{Kind: kind, Code: code}
}

// gitlabStatusMapped is the mapping by operation and status. Two cells are the MERGE's:
// this product answers 400 to a merge sent without the head commit its own setting
// can make compulsory, and 401 to a merge by a credential that may read the merge
// request and not merge it; on every other operation those statuses mean what they
// ordinarily mean. A 409 is mapped per operation, by [gitlabConflictCodes]. An unmapped
// combination stays upstream and is never guessed.
func gitlabStatusMapped(op string, status int) (kind codes.Kind, code string) {
	switch status {
	case http.StatusBadRequest:
		if op == gitlabOpMergePR {
			return codes.KindNotMergeable, CodeMissingSHA
		}
		return codes.KindUpstream, ""
	case http.StatusUnauthorized:
		if op == gitlabOpMergePR {
			return codes.KindForbidden, CodeNoMergePermission
		}
		return codes.KindUnauthorized, ""
	case http.StatusNotFound:
		return codes.KindNotFound, CodeRepoOrPRNotVisible
	case http.StatusMethodNotAllowed:
		return codes.KindNotMergeable, CodeNotMergeable
	case http.StatusConflict:
		return codes.KindConflict, gitlabConflictCodes[op]
	case http.StatusUnprocessableEntity:
		return codes.KindNotMergeable, CodeBranchCannotMerge
	case http.StatusTooManyRequests:
		return codes.KindRateLimited, ""
	}
	return codes.KindUpstream, ""
}

// The two error members a 403 of this product names a missing scope with: its own,
// for a fine-grained token without the resource permission and for a legacy token on a
// group that requires fine-grained ones, and RFC 6750's, for a legacy token without
// the scope.
const (
	gitlabErrorGranularScope = "insufficient_granular_scope"
	gitlabErrorScope         = "insufficient_scope"
)

// gitlabForbidden is the 403 cell. A refusal naming a scope the credential lacks is the
// scope refusal rather than the plain forbidden a role refusal answers, because its
// remedy is the credential's permission set and never a project role. What it needs
// is the body's scope member, which RFC 6750's refusal names and the granular one
// leaves out (lib/api/api_guard.rb, InsufficientScopeForbidden). The members are
// codes the instance states; the description beside them is the message and is never
// mapped on.
func gitlabForbidden(member transport.Member) transport.Verdict {
	if member.Error == gitlabErrorGranularScope || member.Error == gitlabErrorScope {
		return transport.Verdict{Kind: codes.KindForbidden, Code: CodeScopeInsufficient, Needs: gitlabNeedsOf(member.Scope)}
	}
	return transport.Verdict{Kind: codes.KindForbidden}
}

// gitlabNeedsOf is a refusal's scope member split into its scopes, which RFC 6750
// section 3 delimits by spaces; nil where the refusal names none.
func gitlabNeedsOf(scope string) []string { return strings.Fields(scope) }
