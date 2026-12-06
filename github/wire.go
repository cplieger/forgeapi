package github

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/cplieger/forgeapi/v4"
	"github.com/cplieger/forgeapi/v4/internal/codes"
	"github.com/cplieger/forgeapi/v4/internal/limits"
	"github.com/cplieger/forgeapi/v4/internal/transport"
)

// The operation names this family spells, which are the role methods' own. They are
// constants because each of them decides an error-mapping cell or a list refusal, so
// a typo there would silently change a refusal.
const (
	opMergePR    = "MergePR"
	opListIssues = "ListIssues"
	opListPRs    = "ListPRs"
	opListMyPRs  = "ListMyPRs"
)

// The checks a decoded body can fail, each the cause its failure line names.
var (
	errFullNameEmpty      = errors.New("full_name is empty")
	errNameWithOwnerEmpty = errors.New("nameWithOwner is empty")
	errRepositoriesNull   = errors.New("repositories are null")
)

// The GraphQL wire shapes. They are declared SEPARATELY from the REST shapes below
// and no struct serves both, which is a measured rule rather than a stylistic one:
// a pull request's head commit is `headRefOid` on a document and `head.sha` over
// REST, its labels are a connection here and an array of objects there, its state
// is screaming snake here and lower snake there, and the merge-state field the
// document carries has no REST twin at all. One shared struct across the two
// transports decodes neither.
type (
	docPageInfo struct {
		EndCursor   string `json:"endCursor"`
		HasNextPage bool   `json:"hasNextPage"`
	}

	docRateLimit struct {
		Cost int `json:"cost"`
	}

	docRefName struct {
		Name string `json:"name"`
	}

	// docOwnedRepo is one node of an owner's repositories connection, which
	// carries the three merge flags the REST listing row omits.
	docOwnedRepo struct { //nolint:govet // fieldalignment: the field order is the document's own selection order, so a reader compares this type against the query it decodes
		NameWithOwner      string      `json:"nameWithOwner"`
		Description        string      `json:"description"`
		URL                string      `json:"url"`
		IsPrivate          bool        `json:"isPrivate"`
		IsArchived         bool        `json:"isArchived"`
		IsFork             bool        `json:"isFork"`
		UpdatedAt          time.Time   `json:"updatedAt"`
		DefaultBranchRef   *docRefName `json:"defaultBranchRef"`
		HasIssuesEnabled   *bool       `json:"hasIssuesEnabled"`
		ViewerPermission   string      `json:"viewerPermission"`
		MergeCommitAllowed *bool       `json:"mergeCommitAllowed"`
		SquashMergeAllowed *bool       `json:"squashMergeAllowed"`
		RebaseMergeAllowed *bool       `json:"rebaseMergeAllowed"`
	}

	docOwnedRepos struct {
		PageInfo docPageInfo    `json:"pageInfo"`
		Nodes    []docOwnedRepo `json:"nodes"`
	}

	// docOwnerPayload is the decoded `data` of the owner's repositories document.
	// Its owner is a pointer because the schema declares it nullable, and null is
	// the answer for a login no user or organization holds.
	docOwnerPayload struct {
		RateLimit *docRateLimit `json:"rateLimit"`
		Owner     *struct {
			Repositories *docOwnedRepos `json:"repositories"`
		} `json:"repositoryOwner"`
	}
)

func (p *docOwnerPayload) cost() int {
	return p.RateLimit.charged()
}

// charged is the cost one budget object reports, zero where the document selected
// none.
func (r *docRateLimit) charged() int {
	if r == nil {
		return 0
	}
	return r.Cost
}

// The REST wire shapes.
type (
	restUser struct {
		Login  string `json:"login"`
		Name   string `json:"name"`
		Email  string `json:"email"`
		WebURL string `json:"html_url"`
		Type   string `json:"type"`
	}

	restPermissions struct {
		Push bool `json:"push"`
	}

	restRepo struct { //nolint:govet // fieldalignment: the field order is the wire document's own, so a reader compares this type against the response it decodes
		FullName      string           `json:"full_name"`
		Description   string           `json:"description"`
		WebURL        string           `json:"html_url"`
		CloneURL      string           `json:"clone_url"`
		UpdatedAt     time.Time        `json:"updated_at"`
		Private       bool             `json:"private"`
		Archived      bool             `json:"archived"`
		Fork          bool             `json:"fork"`
		DefaultBranch string           `json:"default_branch"`
		HasIssues     *bool            `json:"has_issues"`
		Permissions   *restPermissions `json:"permissions"`
		// The three merge-strategy flags are POINTERS because their absence is the
		// measured departure this product's listing row carries: the minimal
		// repository representation omits them, so a listed repository answers an
		// empty strategy set rather than three false flags.
		AllowMergeCommit *bool `json:"allow_merge_commit"`
		AllowSquashMerge *bool `json:"allow_squash_merge"`
		AllowRebaseMerge *bool `json:"allow_rebase_merge"`
	}

	// restMeta is the metadata endpoint's answer. The version member is what an
	// APPLIANCE reports and dotcom omits, which is how the connection read tells
	// the family's two products apart.
	restMeta struct {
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
func (c *Client) unmapped(field, value string) {
	if counters := c.core.Counters(); counters.UnknownEnumValue != nil {
		counters.UnknownEnumValue(transport.ProductGitHub, transport.Own(field))
	}
	c.core.Logger().Warn("forgeapi unmapped enumeration value",
		"family", forgeapi.FamilyGitHub.String(), "field", field, "value", c.core.Quote(value))
}

// member folds an enumeration value onto the spelling the tables are keyed on, which
// is the lower-snake one both transports share.
func member(raw string) string { return strings.ToLower(strings.TrimSpace(raw)) }

// supportOf turns a boolean this product did send into a three-valued answer.
func supportOf(b bool) forgeapi.Support {
	if b {
		return forgeapi.SupportYes
	}
	return forgeapi.SupportNo
}

// supportOfPointer turns a flag the record may not carry into a three-valued answer,
// which is why those fields are pointers: an absent flag is unknown rather than
// false.
func supportOfPointer(flag *bool) forgeapi.Support {
	if flag == nil {
		return forgeapi.SupportUnknown
	}
	return supportOf(*flag)
}

// repoRef derives the reference for one owner-and-repository selector. The
// identifier is derived from the selector rather than allocated, so it is the same
// value a consumer mints from a git remote with no round trip.
func repoRef(selector string) forgeapi.RepoRef {
	ref := forgeapi.RepoRef{Family: forgeapi.FamilyGitHub, Selector: selector, DisplayPath: selector}
	ref.ID = ref.Encode()
	return ref
}

// normalizeRepo is the repository normalizer.
func normalizeRepo(r *restRepo) forgeapi.Repository {
	return forgeapi.Repository{
		Ref:         repoRef(r.FullName),
		Description: r.Description,
		WebURL:      r.WebURL,
		CloneURL:    r.CloneURL,
		UpdatedAt:   r.UpdatedAt,
		Affordances: normalizeAffordances(r),
		Private:     r.Private,
		Archived:    r.Archived,
		Fork:        r.Fork,
	}
}

// normalizeAffordances reads one repository's affordances off its own record.
//
// The merge strategies are the record's own flags, so a LISTING row answers an empty
// set: measured, this product's minimal repository representation omits all three,
// which is why they are pointers here and why the evidence for them says default
// rather than response body. The merge TRAIN has no key on either route, because a
// merge queue is a ruleset property on this product and the only read that answers it
// costs one request per ruleset the budget prices nowhere, so it is unknown with
// default evidence.
func normalizeAffordances(r *restRepo) forgeapi.RepoAffordances {
	strategies := exposedStrategies(r)
	ev := map[forgeapi.Capability]forgeapi.Evidence{
		forgeapi.CapHasIssues:  affordanceEvidence(r.HasIssues != nil, "has_issues"),
		forgeapi.CapCanPush:    affordanceEvidence(r.Permissions != nil, "permissions.push"),
		forgeapi.CapMergeTrain: {Source: forgeapi.EvidenceDefault, Detail: "a merge queue is a ruleset property on this product, so no repository record carries a key for it on either route"},
	}
	return forgeapi.RepoAffordances{
		MergeStrategies: strategies,
		HasIssues:       supportOfPointer(r.HasIssues),
		CanPush:         pushSupport(r.Permissions),
		MergeTrain:      forgeapi.SupportUnknown,
		Ev:              ev,
		DefaultBranch:   r.DefaultBranch,
	}
}

// normalizeOwnedRepo is the owner-scoped listing's row. The document carries no HTTPS
// clone field, so the clone URL is the repository URL with .git appended, the form
// REST's clone_url takes.
func (c *Client) normalizeOwnedRepo(r *docOwnedRepo) forgeapi.Repository {
	var branch string
	if r.DefaultBranchRef != nil {
		branch = r.DefaultBranchRef.Name
	}
	strategies := exposedStrategies(&restRepo{
		AllowMergeCommit: r.MergeCommitAllowed, AllowSquashMerge: r.SquashMergeAllowed, AllowRebaseMerge: r.RebaseMergeAllowed,
	})
	return forgeapi.Repository{
		Ref:         repoRef(r.NameWithOwner),
		Description: r.Description,
		WebURL:      r.URL,
		CloneURL:    r.URL + ".git",
		UpdatedAt:   r.UpdatedAt,
		Affordances: forgeapi.RepoAffordances{
			MergeStrategies: strategies,
			HasIssues:       supportOfPointer(r.HasIssuesEnabled),
			CanPush:         c.viewerPush(r.ViewerPermission),
			MergeTrain:      forgeapi.SupportUnknown,
			Ev: map[forgeapi.Capability]forgeapi.Evidence{
				forgeapi.CapHasIssues:  affordanceEvidence(r.HasIssuesEnabled != nil, "hasIssuesEnabled"),
				forgeapi.CapCanPush:    affordanceEvidence(r.ViewerPermission != "", "viewerPermission"),
				forgeapi.CapMergeTrain: {Source: forgeapi.EvidenceDefault, Detail: "a merge queue is a ruleset property on this product, so no repository record carries a key for it on either route"},
			},
			DefaultBranch: branch,
		},
		Private:  r.IsPrivate,
		Archived: r.IsArchived,
		Fork:     r.IsFork,
	}
}

// viewerPermissions maps the schema's RepositoryPermission onto the push affordance,
// totally; a null permission is unknown.
var viewerPermissions = map[string]forgeapi.Support{
	"admin":       forgeapi.SupportYes,
	"maintain":    forgeapi.SupportYes,
	"write":       forgeapi.SupportYes,
	"triage":      forgeapi.SupportNo,
	"triage_plus": forgeapi.SupportNo,
	"read":        forgeapi.SupportNo,
	"":            forgeapi.SupportUnknown,
}

func (c *Client) viewerPush(raw string) forgeapi.Support {
	support, ok := viewerPermissions[member(raw)]
	if ok {
		return support
	}
	c.unmapped("viewer permission (document)", raw)
	return forgeapi.SupportUnknown
}

// affordanceEvidence names where one affordance was read, which is the record's own
// body where the record carried the key and the default where it did not: this
// product's listing row omits keys its full record carries, so the source is per
// field rather than per call.
func affordanceEvidence(present bool, key string) forgeapi.Evidence {
	if present {
		return forgeapi.Evidence{Source: forgeapi.EvidenceResponseBody, Detail: "the repository record's own " + key}
	}
	return forgeapi.Evidence{Source: forgeapi.EvidenceDefault, Detail: "the repository record this call read carries no " + key + " key"}
}

// exposedStrategies is the merge strategies this repository's record exposes, in the
// spelling this product's own merge route takes, so a caller can hand one back as
// MergeRequest.Strategy.
func exposedStrategies(r *restRepo) []string {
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

// pushSupport reads the push affordance off the permission object, unknown where the
// record carries none rather than a confident no: an anonymous read and a read by a
// credential with no permission are not the same answer.
func pushSupport(p *restPermissions) forgeapi.Support {
	if p == nil {
		return forgeapi.SupportUnknown
	}
	return supportOf(p.Push)
}

// mapper is this connection's error mapping: the mapping below, over the one fact
// about the connection that a response cannot carry, which is whether the request
// that was refused carried the version pin. A 403 whose body the decode refused
// may carry the secondary limit's message ([limits.SecondaryMessage]) as
// easily as a permission refusal, so unless a header names what the credential
// lacks it is upstream's, never a missing permission.
//
// The headers are asked directly rather than through the verdict, because the
// merge's 403 is mapped from its status before any header is read ([headerMapped]):
// a header naming a scope the classic token lacks settles that refusal too, and the
// operation's own verdict is the more precise of the two.
func (c *Client) mapper(op string, status int, header http.Header, member transport.Member) transport.Verdict {
	verdict := mapping(op, status, header, member.Class, c.sendsPin())
	if status == http.StatusForbidden && member.Unread && verdict.Code != forgeapi.CodeScopeInsufficient && lacking(header, "") == "" {
		return transport.Verdict{Kind: codes.KindUpstream, Code: forgeapi.CodeValidation}
	}
	return verdict
}

// classResourceRefused is the class of the message GitHub answers a GitHub App or a
// fine-grained token refused for a permission with
// (https://docs.github.com/en/rest/using-the-rest-api/troubleshooting-the-rest-api,
// "Resource not accessible").
const classResourceRefused = "resource_refused"

// messageClasses is the refusal messages this family's mapping reads whole, by
// class.
var messageClasses = map[string]string{
	"Resource not accessible by integration":           classResourceRefused,
	"Resource not accessible by personal access token": classResourceRefused,
}

// messageClass is the class of a refusal's message member, [messageClasses]'s.
func messageClass(message string) string { return messageClasses[message] }

// limit is this family's rate-limit reading of a refusal, [limits.Read]'s,
// which the transport takes before the mapping so nobody is told to fix a token
// while the quota refills.
func limit(status int, header http.Header, body []byte) (limited, secondary bool) {
	r, _ := limits.Read(limits.ProductGitHub, status, header, body)
	return r.Limited, r.Secondary
}

// mapping is this family's error mapping of a refusal that is no rate limit
// ([limit]): the cells a header decides ([headerMapped]), then [statusMapped]'s.
// class is the refusal message's class from [messageClass]; pinned says the
// refused request carried the version pin, the only state in which a 400 can be
// that version's fault.
func mapping(op string, status int, header http.Header, class string, pinned bool) transport.Verdict {
	if mapped, ok := headerMapped(op, status, header, class, pinned); ok {
		return mapped
	}
	kind, code := statusMapped(op, status)
	return transport.Verdict{Kind: kind, Code: code}
}

// statusMapped is the mapping by operation and status. The merge's 400 names no
// cause: a draft, a closed pull request and a head pin naming another commit answer
// one body structure with different human text, measured. Its 409 reaches this
// mapping only where the body names no merge in flight, since one that does is the
// outcome the merge reads for itself. An unmapped combination stays upstream and is
// never guessed.
func statusMapped(op string, status int) (kind codes.Kind, code string) {
	switch status {
	case http.StatusBadRequest:
		if op == opMergePR {
			return codes.KindNotMergeable, forgeapi.CodeNotMergeable
		}
		return codes.KindUpstream, ""
	case http.StatusUnauthorized:
		return codes.KindUnauthorized, ""
	case http.StatusForbidden:
		if op == opMergePR {
			return codes.KindForbidden, forgeapi.CodeNoMergePermission
		}
		return codes.KindForbidden, ""
	case http.StatusNotFound:
		return codes.KindNotFound, forgeapi.CodeRepoOrPRNotVisible
	case http.StatusMethodNotAllowed:
		return codes.KindNotMergeable, forgeapi.CodeNotMergeable
	case http.StatusConflict:
		return codes.KindConflict, ""
	case http.StatusGone:
		if op == opListIssues {
			return codes.KindNotFound, forgeapi.CodeCapabilityUnsupported
		}
		return codes.KindNotFound, ""
	case http.StatusUnprocessableEntity:
		if op == opMergePR {
			return codes.KindNotMergeable, forgeapi.CodeBranchCannotMerge
		}
		return codes.KindUpstream, forgeapi.CodeValidation
	}
	return codes.KindUpstream, ""
}

// headerMapped is the part of the mapping a header decides. A 403 that names what the credential lacks ([lacking]) is the scope
// refusal, except the merge's, whose 403 is the merge permission a role grants. A 400
// to a pinned request not answered under the pin is that version out of the
// instance's reach; an unpinned request's echo names the instance's default, so it is
// read only when pinned.
func headerMapped(op string, status int, header http.Header, class string, pinned bool) (transport.Verdict, bool) {
	switch {
	case status == http.StatusForbidden && op != opMergePR:
		if needs := lacking(header, class); needs != "" {
			return transport.Verdict{Kind: codes.KindForbidden, Code: forgeapi.CodeScopeInsufficient, Needs: listed(needs)}, true
		}
	case status == http.StatusBadRequest && pinned && retiredVersion(header):
		return transport.Verdict{Kind: codes.KindUpstream, Code: forgeapi.CodeAPIVersionRetired}, true
	}
	return transport.Verdict{}, false
}

// lacking is what a refusal says the credential lacks, as sent, empty where it
// names nothing it lacks: the permissions a fine-grained token or an app needs, where
// the message is the permission refusal's, or the scopes a route accepts where a
// classic token holds none of them
// (https://docs.github.com/en/apps/oauth-apps/building-oauth-apps/scopes-for-oauth-apps).
// The permissions header rides every answer to such an actor, 200s included, so it
// alone proves nothing lacking. The accepted list names each scope's parents too, so
// one held scope satisfies it; only X-OAuth-Scopes says what the token holds.
func lacking(header http.Header, class string) string {
	if permissions := strings.TrimSpace(header.Get(headerAcceptedPermissions)); permissions != "" && class == classResourceRefused {
		return permissions
	}
	accepted := strings.TrimSpace(header.Get(headerAcceptedScopes))
	held, classic := header[headerScopes]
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
// canonical form, which [lacking] indexes the header map by.
const (
	headerAcceptedPermissions = "X-Accepted-Github-Permissions"
	headerAcceptedScopes      = "X-Accepted-Oauth-Scopes"
	headerScopes              = "X-Oauth-Scopes"
)

// retiredVersion reports whether a response did NOT answer under the version this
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
func retiredVersion(header http.Header) bool {
	return strings.TrimSpace(header.Get(headerVersionSelected)) != APIVersion
}

// listed is a comma-separated header value's entries, trimmed, empties dropped.
func listed(value string) []string {
	var out []string
	for entry := range strings.SplitSeq(value, ",") {
		if entry = strings.TrimSpace(entry); entry != "" {
			out = append(out, entry)
		}
	}
	return out
}
