package forgeapi

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/cplieger/forgeapi/v4/internal/codes"
	"github.com/cplieger/forgeapi/v4/internal/limits"
	"github.com/cplieger/forgeapi/v4/internal/transport"
)

// The operation names this family spells, which are the Client methods' own. They are
// constants because each of them decides an error-mapping cell or a list refusal, so
// a typo there would silently change a refusal.
const (
	githubOpMergePR    = "MergePR"
	githubOpListIssues = "ListIssues"
	githubOpListPRs    = "ListPRs"
	githubOpListMyPRs  = "ListMyPRs"
)

// The checks a decoded body can fail, each the cause its failure line names.
var (
	errGitHubFullNameEmpty      = errors.New("full_name is empty")
	errGitHubNameWithOwnerEmpty = errors.New("nameWithOwner is empty")
	errGitHubRepositoriesNull   = errors.New("repositories are null")
)

// The GraphQL wire shapes. They are declared SEPARATELY from the REST shapes below
// and no struct serves both, which is a measured rule rather than a stylistic one:
// a pull request's head commit is `headRefOid` on a document and `head.sha` over
// REST, its labels are a connection here and an array of objects there, its state
// is screaming snake here and lower snake there, and the merge-state field the
// document carries has no REST twin at all. One shared struct across the two
// transports decodes neither.
type (
	githubDocPageInfo struct {
		EndCursor   string `json:"endCursor"`
		HasNextPage bool   `json:"hasNextPage"`
	}

	githubDocRateLimit struct {
		Cost int `json:"cost"`
	}

	githubDocRefName struct {
		Name string `json:"name"`
	}

	// githubDocOwnedRepo is one node of an owner's repositories connection, which
	// carries the three merge flags the REST listing row omits.
	githubDocOwnedRepo struct { //nolint:govet // fieldalignment: the field order is the document's own selection order, so a reader compares this type against the query it decodes
		NameWithOwner      string            `json:"nameWithOwner"`
		Description        string            `json:"description"`
		URL                string            `json:"url"`
		IsPrivate          bool              `json:"isPrivate"`
		IsArchived         bool              `json:"isArchived"`
		IsFork             bool              `json:"isFork"`
		UpdatedAt          time.Time         `json:"updatedAt"`
		DefaultBranchRef   *githubDocRefName `json:"defaultBranchRef"`
		HasIssuesEnabled   *bool             `json:"hasIssuesEnabled"`
		ViewerPermission   string            `json:"viewerPermission"`
		MergeCommitAllowed *bool             `json:"mergeCommitAllowed"`
		SquashMergeAllowed *bool             `json:"squashMergeAllowed"`
		RebaseMergeAllowed *bool             `json:"rebaseMergeAllowed"`
	}

	githubDocOwnedRepos struct {
		PageInfo githubDocPageInfo    `json:"pageInfo"`
		Nodes    []githubDocOwnedRepo `json:"nodes"`
	}

	// githubDocOwnerPayload is the decoded `data` of the owner's repositories document.
	// Its owner is a pointer because the schema declares it nullable, and null is
	// the answer for a login no user or organization holds.
	githubDocOwnerPayload struct {
		RateLimit *githubDocRateLimit `json:"rateLimit"`
		Owner     *struct {
			Repositories *githubDocOwnedRepos `json:"repositories"`
		} `json:"repositoryOwner"`
	}
)

func (p *githubDocOwnerPayload) cost() int {
	return p.RateLimit.charged()
}

// charged is the cost one budget object reports, zero where the document selected
// none.
func (r *githubDocRateLimit) charged() int {
	if r == nil {
		return 0
	}
	return r.Cost
}

// The REST wire shapes.
type (
	githubRestUser struct {
		Login  string `json:"login"`
		Name   string `json:"name"`
		Email  string `json:"email"`
		WebURL string `json:"html_url"`
		Type   string `json:"type"`
	}

	githubRestPermissions struct {
		Push bool `json:"push"`
	}

	githubRestRepo struct { //nolint:govet // fieldalignment: the field order is the wire document's own, so a reader compares this type against the response it decodes
		FullName      string                 `json:"full_name"`
		Description   string                 `json:"description"`
		WebURL        string                 `json:"html_url"`
		CloneURL      string                 `json:"clone_url"`
		UpdatedAt     time.Time              `json:"updated_at"`
		Private       bool                   `json:"private"`
		Archived      bool                   `json:"archived"`
		Fork          bool                   `json:"fork"`
		DefaultBranch string                 `json:"default_branch"`
		HasIssues     *bool                  `json:"has_issues"`
		Permissions   *githubRestPermissions `json:"permissions"`
		// The three merge-strategy flags are POINTERS because their absence is the
		// measured departure this product's listing row carries: the minimal
		// repository representation omits them, so a listed repository answers an
		// empty strategy set rather than three false flags.
		AllowMergeCommit *bool `json:"allow_merge_commit"`
		AllowSquashMerge *bool `json:"allow_squash_merge"`
		AllowRebaseMerge *bool `json:"allow_rebase_merge"`
	}

	// githubRestMeta is the metadata endpoint's answer. The version member is what an
	// APPLIANCE reports and dotcom omits, which is how the connection read tells
	// the family's two products apart.
	githubRestMeta struct {
		InstalledVersion string `json:"installed_version"`
	}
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
func githubNormalizeRepo(r *githubRestRepo) Repository {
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
//
// The merge strategies are the record's own flags, so a LISTING row answers an empty
// set: measured, this product's minimal repository representation omits all three,
// which is why they are pointers here and why the evidence for them says default
// rather than response body. The merge TRAIN has no key on either route, because a
// merge queue is a ruleset property on this product and the only read that answers it
// costs one request per ruleset the budget prices nowhere, so it is unknown with
// default evidence.
func githubNormalizeAffordances(r *githubRestRepo) RepoAffordances {
	strategies := githubExposedStrategies(r)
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
func (c *githubClient) normalizeOwnedRepo(r *githubDocOwnedRepo) Repository {
	var branch string
	if r.DefaultBranchRef != nil {
		branch = r.DefaultBranchRef.Name
	}
	strategies := githubExposedStrategies(&githubRestRepo{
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

// githubExposedStrategies is the merge strategies this repository's record exposes, in the
// spelling this product's own merge route takes, so a caller can hand one back as
// MergeRequest.Strategy.
func githubExposedStrategies(r *githubRestRepo) []string {
	var out []string
	for _, pair := range []struct {
		flag *bool
		name string
	}{
		{r.AllowMergeCommit, "merge"},
		{r.AllowSquashMerge, "squash"},
		{r.AllowRebaseMerge, "rebase"},
	} {
		if pair.flag != nil && *pair.flag {
			out = append(out, pair.name)
		}
	}
	return out
}

// githubPushSupport reads the push affordance off the permission object, unknown where the
// record carries none rather than a confident no: an anonymous read and a read by a
// credential with no permission are not the same answer.
func githubPushSupport(p *githubRestPermissions) Support {
	if p == nil {
		return SupportUnknown
	}
	return githubSupportOf(p.Push)
}

// mapper is this connection's error mapping: the mapping below, over the one fact
// about the connection that a response cannot carry, which is whether the request
// that was refused carried the version pin. A 403 whose body the decode refused
// may carry the secondary limit's message ([limits.SecondaryMessage]) as
// easily as a permission refusal, so unless a header names what the credential
// lacks it is upstream's, never a missing permission.
//
// The headers are asked directly rather than through the verdict, because the
// merge's 403 is mapped from its status before any header is read ([githubHeaderMapped]):
// a header naming a scope the classic token lacks settles that refusal too, and the
// operation's own verdict is the more precise of the two.
func (c *githubClient) mapper(op string, status int, header http.Header, member transport.Member) transport.Verdict {
	verdict := githubMapping(op, status, header, member.Class, c.sendsPin())
	if status == http.StatusForbidden && member.Unread && verdict.Code != CodeScopeInsufficient && githubLacking(header, "") == "" {
		return transport.Verdict{Kind: codes.KindUpstream, Code: CodeValidation}
	}
	return verdict
}

// githubClassResourceRefused is the class of the message GitHub answers a GitHub App or a
// fine-grained token refused for a permission with
// (https://docs.github.com/en/rest/using-the-rest-api/troubleshooting-the-rest-api,
// "Resource not accessible").
const githubClassResourceRefused = "resource_refused"

// githubMessageClasses is the refusal messages this family's mapping reads whole, by
// class.
var githubMessageClasses = map[string]string{
	"Resource not accessible by integration":           githubClassResourceRefused,
	"Resource not accessible by personal access token": githubClassResourceRefused,
}

// githubMessageClass is the class of a refusal's message member, [githubMessageClasses]'s.
func githubMessageClass(message string) string { return githubMessageClasses[message] }

// githubLimit is this family's rate-limit reading of a refusal, [limits.Read]'s,
// which the transport takes before the mapping so nobody is told to fix a token
// while the quota refills.
func githubLimit(status int, header http.Header, body []byte) (limited, secondary bool) {
	r, _ := limits.Read(limits.ProductGitHub, status, header, body)
	return r.Limited, r.Secondary
}

// githubMapping is this family's error mapping of a refusal that is no rate limit
// ([githubLimit]): the cells a header decides ([githubHeaderMapped]), then [githubStatusMapped]'s.
// class is the refusal message's class from [githubMessageClass]; pinned says the
// refused request carried the version pin, the only state in which a 400 can be
// that version's fault.
func githubMapping(op string, status int, header http.Header, class string, pinned bool) transport.Verdict {
	if mapped, ok := githubHeaderMapped(op, status, header, class, pinned); ok {
		return mapped
	}
	kind, code := githubStatusMapped(op, status)
	return transport.Verdict{Kind: kind, Code: code}
}

// githubStatusMapped is the mapping by operation and status. The merge's 400 names no
// cause: a draft, a closed pull request and a head pin naming another commit answer
// one body structure with different human text, measured. Its 409 reaches this
// mapping only where the body names no merge in flight, since one that does is the
// outcome the merge reads for itself. An unmapped combination stays upstream and is
// never guessed.
func githubStatusMapped(op string, status int) (kind codes.Kind, code string) {
	switch status {
	case http.StatusBadRequest:
		if op == githubOpMergePR {
			return codes.KindNotMergeable, CodeNotMergeable
		}
		return codes.KindUpstream, ""
	case http.StatusUnauthorized:
		return codes.KindUnauthorized, ""
	case http.StatusForbidden:
		if op == githubOpMergePR {
			return codes.KindForbidden, CodeNoMergePermission
		}
		return codes.KindForbidden, ""
	case http.StatusNotFound:
		return codes.KindNotFound, CodeRepoOrPRNotVisible
	case http.StatusMethodNotAllowed:
		return codes.KindNotMergeable, CodeNotMergeable
	case http.StatusConflict:
		return codes.KindConflict, ""
	case http.StatusGone:
		if op == githubOpListIssues {
			return codes.KindNotFound, CodeCapabilityUnsupported
		}
		return codes.KindNotFound, ""
	case http.StatusUnprocessableEntity:
		if op == githubOpMergePR {
			return codes.KindNotMergeable, CodeBranchCannotMerge
		}
		return codes.KindUpstream, CodeValidation
	}
	return codes.KindUpstream, ""
}

// githubHeaderMapped is the part of the mapping a header decides. A 403 that names what the credential lacks ([githubLacking]) is the scope
// refusal, except the merge's, whose 403 is the merge permission a role grants. A 400
// to a pinned request not answered under the pin is that version out of the
// instance's reach; an unpinned request's echo names the instance's default, so it is
// read only when pinned.
func githubHeaderMapped(op string, status int, header http.Header, class string, pinned bool) (transport.Verdict, bool) {
	switch {
	case status == http.StatusForbidden && op != githubOpMergePR:
		if needs := githubLacking(header, class); needs != "" {
			return transport.Verdict{Kind: codes.KindForbidden, Code: CodeScopeInsufficient, Needs: githubListed(needs)}, true
		}
	case status == http.StatusBadRequest && pinned && githubRetiredVersion(header):
		return transport.Verdict{Kind: codes.KindUpstream, Code: CodeAPIVersionRetired}, true
	}
	return transport.Verdict{}, false
}

// githubLacking is what a refusal says the credential lacks, as sent, empty where it
// names nothing it lacks: the permissions a fine-grained token or an app needs, where
// the message is the permission refusal's, or the scopes a route accepts where a
// classic token holds none of them
// (https://docs.github.com/en/apps/oauth-apps/building-oauth-apps/scopes-for-oauth-apps).
// The permissions header rides every answer to such an actor, 200s included, so it
// alone proves nothing lacking. The accepted list names each scope's parents too, so
// one held scope satisfies it; only X-OAuth-Scopes says what the token holds.
func githubLacking(header http.Header, class string) string {
	if permissions := strings.TrimSpace(header.Get(githubHeaderAcceptedPermissions)); permissions != "" && class == githubClassResourceRefused {
		return permissions
	}
	accepted := strings.TrimSpace(header.Get(githubHeaderAcceptedScopes))
	held, classic := header[githubHeaderScopes]
	if accepted == "" || !classic {
		return ""
	}
	granted := strings.Split(strings.Join(held, ","), ",")
	for i := range granted {
		granted[i] = strings.TrimSpace(granted[i])
	}
	for scope := range strings.SplitSeq(accepted, ",") {
		if scope = strings.TrimSpace(scope); scope != "" && slices.Contains(granted, scope) {
			return ""
		}
	}
	return accepted
}

// The headers a refusal names what a credential holds and lacks with, in their
// canonical form, which [githubLacking] indexes the header map by.
const (
	githubHeaderAcceptedPermissions = "X-Accepted-Github-Permissions"
	githubHeaderAcceptedScopes      = "X-Accepted-Oauth-Scopes"
	githubHeaderScopes              = "X-Oauth-Scopes"
)

// githubRetiredVersion reports whether a response did NOT answer under the version this
// family pins, which is what a version outside an instance's reach looks like on the
// wire on a request that carried the pin.
//
// Both readings are measured. An instance that serves the pin names it in the echo on
// every response including a refusal, a 404 and a 422 among them, so a refusal that
// carries the echo is an ordinary one. A version the instance does not serve is
// refused BEFORE one is selected, so that refusal carries no echo at all; and an
// instance that answered under a different version names that one. The absent echo
// and the other name are therefore the same fact, which is why one comparison reads
// both, and the caller is what holds this reading to the requests that carried a pin.
func githubRetiredVersion(header http.Header) bool {
	return strings.TrimSpace(header.Get(githubHeaderVersionSelected)) != githubAPIVersion
}

// githubListed is a comma-separated header value's entries, trimmed, empties dropped.
func githubListed(value string) []string {
	var out []string
	for entry := range strings.SplitSeq(value, ",") {
		if entry = strings.TrimSpace(entry); entry != "" {
			out = append(out, entry)
		}
	}
	return out
}
