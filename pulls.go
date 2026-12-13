package forgeapi

import (
	"context"
	"fmt"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// PRState is the state of one pull request.
type PRState int

// The PRState members.
const (
	// PRStateUnknown is the zero value: the forge sent a state outside its
	// mapping table, which is counted and logged.
	PRStateUnknown PRState = iota
	// PRStateOpen is open.
	PRStateOpen
	// PRStateClosed is closed without a merge.
	PRStateClosed
	// PRStateMerged is merged.
	PRStateMerged
)

// String returns the member's spelling: "unknown", "open", "closed" or
// "merged".
func (s PRState) String() string {
	return nameOf([]string{nameUnknown, stateOpenName, stateClosedName, memberMerged}, s)
}

var _ fmt.Stringer = PRState(0)

// The variables both forges' pull request documents take for what a read
// selects.
const (
	varMergeState = "mergeState"
	varReviews    = "reviews"
)

// memberMerged is the spelling of a merged pull request and of the merged
// list filter.
const memberMerged = "merged"

// MergeBlockReason is why a forge refuses to merge one pull request, which a
// three-valued [Support] cannot tell apart.
type MergeBlockReason int

// The MergeBlockReason members.
const (
	// MergeBlockUnknown is the zero value: the cause was not read, or the
	// forge sent one outside its mapping table, which is counted and logged.
	MergeBlockUnknown MergeBlockReason = iota
	// MergeBlockNone means nothing blocks the merge.
	MergeBlockNone
	// MergeBlockDraft means the pull request is a draft.
	MergeBlockDraft
	// MergeBlockConflicts means its branches conflict.
	MergeBlockConflicts
	// MergeBlockChecksFailing means a required check failed.
	MergeBlockChecksFailing
	// MergeBlockChecksRunning means a required check has not finished.
	MergeBlockChecksRunning
	// MergeBlockBehind means its branch is behind the target and the
	// repository requires it to be current.
	MergeBlockBehind
	// MergeBlockBlocked means a rule other than the above refuses the merge,
	// a missing review among them.
	MergeBlockBlocked
)

// String returns the member's spelling: "unknown", "none", "draft",
// "conflicts", "checks_failing", "checks_running", "behind" or "blocked".
func (m MergeBlockReason) String() string {
	return nameOf([]string{nameUnknown, "none", "draft", "conflicts", "checks_failing", "checks_running", "behind", memberBlocked}, m)
}

var _ fmt.Stringer = MergeBlockReason(0)

// ActionState is what one pull request's own controls need: whether it can
// merge, what its checks say and what is in the way. Its check counts are
// the fold [CommitChecks] states over the head commit's checks.
type ActionState struct {
	// Mergeable reports whether the forge would merge it as it stands,
	// [SupportUnknown] where the read left it out or the forge has not
	// computed it.
	Mergeable Support
	// Checks is the folded verdict over the head commit's checks, on the
	// terms of [CommitChecks.State]; [CheckUnknown] with no count where the
	// fold was not read.
	Checks CheckState
	// ChecksPassing is how many checks are [CheckPassing].
	ChecksPassing int
	// ChecksFailing is how many are [CheckFailing].
	ChecksFailing int
	// ChecksPending is how many are [CheckPending].
	ChecksPending int
	// ChecksNeutral is how many are [CheckNeutral].
	ChecksNeutral int
	// ChecksCancelled is how many are [CheckCancelled].
	ChecksCancelled int
	// ChecksSkipped is how many are [CheckSkipped].
	ChecksSkipped int
	// ChecksUnknown is how many are [CheckUnknown].
	ChecksUnknown int
	// ChecksTotal is how many checks the fold counted.
	ChecksTotal int
	// AutoMergeArmed reports that the forge will merge it itself once its
	// requirements are met, [SupportUnknown] where the read cannot tell,
	// which is never disarmed.
	AutoMergeArmed Support
	// MergeBlocked is why a merge is refused, or [MergeBlockNone].
	MergeBlocked MergeBlockReason
	// Approvals is how many reviewers' latest opinionated review, one that
	// approves or requests changes, approves; [CountUnknown] where the read
	// does not carry it or [WithReviews] left it unread. Whether the forge
	// lets the merge through is MergeBlocked's.
	Approvals int
	// ChangesRequested is how many reviewers' latest opinionated review
	// requests changes, on the terms of Approvals.
	ChangesRequested int
}

// setChecks puts the fold cc states on a.
func (a *ActionState) setChecks(cc *CommitChecks) {
	a.Checks, a.ChecksTotal = cc.State, cc.Total
	a.ChecksPassing, a.ChecksFailing, a.ChecksPending, a.ChecksNeutral = cc.Passing, cc.Failing, cc.Pending, cc.Neutral
	a.ChecksCancelled, a.ChecksSkipped, a.ChecksUnknown = cc.Cancelled, cc.Skipped, cc.Unknown
}

// PullRequest is one pull request, which GitLab calls a merge request. A
// field only some forges send is zero on the others, its godoc naming the
// ones that send it.
type PullRequest struct { //nolint:govet // fieldalignment: field order is the reading order this type documents, addressing first
	// Ref addresses it.
	Ref PRRef
	// Repo is the repository it belongs to, as the answer named it.
	Repo RepoRef
	// RepoForgeID is the forge id of the repository the answer read it
	// from, taken from the answer and never from the request: a caller
	// joining it to a repository it holds by id compares the two.
	RepoForgeID int64
	// Title is its title.
	Title string
	// Body is its description.
	Body string
	// Author is the login of the account that opened it, empty where the
	// forge names none, as for a deleted account.
	Author string
	// AuthorKind is the kind of account Author is.
	AuthorKind AccountKind
	// SourceBranch is the branch it merges.
	SourceBranch string
	// SourceRepo is the repository SourceBranch lives in: Repo for one
	// opened inside its repository, the fork for one opened from a fork, and
	// zero where the answer names no head repository the credential can
	// read, as for a deleted fork.
	SourceRepo RepoRef
	// TargetBranch is the branch it merges into.
	TargetBranch string
	// WebURL is its page on the instance.
	WebURL string
	// HeadSHA is the head commit of SourceBranch, which a merge and a re-run
	// pin to.
	HeadSHA string
	// Labels are the labels on it.
	Labels []Label
	// Comments is the number of comments people wrote on it, system notes
	// excluded, or [CountUnknown] where the read does not carry it.
	Comments int
	// CreatedAt is when it was opened.
	CreatedAt time.Time
	// UpdatedAt is its last update.
	UpdatedAt time.Time
	// State is open, closed or merged.
	State PRState
	// Draft reports a draft.
	Draft bool
	// Action is what its own controls need.
	Action ActionState
	// Partial is nil on a complete row, else what stopped short:
	// [PartialPaginationCap] where the fold or the reviews ran past what was
	// read, [PartialBudget] or [PartialRateLimited] where a read was held,
	// [PartialForbidden] where the forge refused the checks to the
	// credential, [PartialGraphQLPartial] where a document answered errors
	// beside the row.
	Partial *Partial
}

// ReadOption configures one single read. Like [Option] it cannot be
// implemented outside this package, and last one wins.
type ReadOption interface {
	applyReadOption(*readSettings)
}

// readSettings is one single read's options, resolved.
type readSettings struct {
	skipReviews bool
}

// resolveRead applies every read option in order.
func resolveRead(opts []ReadOption) readSettings {
	var s readSettings
	for _, o := range opts {
		if o != nil {
			o.applyReadOption(&s)
		}
	}
	return s
}

// ReviewsOption is an option a pull request list and [Client.ReadPR] both
// take: [WithReviews].
type ReviewsOption interface {
	ListOption
	ReadOption
}

// reviewsOption is [WithReviews]'s value.
type reviewsOption bool

func (r reviewsOption) applyListOption(s *transport.ListSettings) {
	s.SkipReviews, s.ReviewsSet = !bool(r), true
}

func (r reviewsOption) applyReadOption(s *readSettings) { s.skipReviews = !bool(r) }

// WithReviews sets whether [Client.ListPRs] and [Client.ReadPR] read
// [ActionState.Approvals] and [ActionState.ChangesRequested]. False sends no
// review selection or review read and answers both [CountUnknown]: one
// request less per row on Gitea and Forgejo, a smaller document on GitHub
// and GitLab. Another list refuses it at either value with
// [CodeListReviewsInvalid] before any request.
//
// Default: true.
func WithReviews(read bool) ReviewsOption {
	return reviewsOption(read)
}

// WithMergeState sets whether [Client.ListPRs] answers each row's
// [ActionState.Mergeable] and [ActionState.MergeBlocked]. False answers
// [SupportUnknown] and [MergeBlockUnknown] on every row, and the GitHub and
// GitLab documents leave both fields out. Another list refuses it at either
// value with [CodeListMergeStateInvalid] before any request.
//
// Default: true.
func WithMergeState(read bool) ListOption {
	return listOptionFunc(func(ls *transport.ListSettings) {
		ls.SkipMergeState, ls.MergeStateSet = !read, true
	})
}

// takesNoPullFilter refuses a merge-state or review choice on list, a list
// of something other than pull requests.
func takesNoPullFilter(set *transport.ListSettings, list string) error {
	switch {
	case set.MergeStateSet:
		return localError(CodeListMergeStateInvalid, list+" lists no pull requests and takes no WithMergeState")
	case set.ReviewsSet:
		return localError(CodeListReviewsInvalid, list+" lists no pull requests and takes no WithReviews")
	}
	return nil
}

// prListing resolves one repository's pull request list options: an owner
// scope, a visibility, labels, a run filter and a tag prefix refused, and
// the state defaulted to open, so a continuation minted without [WithState]
// resumes under WithState(ListStateOpen).
func prListing(set *transport.ListSettings, list string) error {
	switch {
	case set.OwnerSet:
		return localError(CodeRequestInvalid, list+" lists one repository's pull requests and takes no WithOwner")
	case set.VisibilitySet:
		return localError(CodeRequestInvalid, list+" takes no WithVisibility")
	case set.LabelsSet:
		return localError(CodeRequestInvalid, list+" takes no WithLabels")
	}
	if err := takesNoRunFilter(set, list); err != nil {
		return err
	}
	if err := takesNoTagFilter(set, list); err != nil {
		return err
	}
	if !set.StateSet {
		set.State, set.StateSet = transport.ListStateOpen, true
	}
	return nil
}

// checkPRRef refuses a pull request number no forge assigns.
func checkPRRef(pr PRRef) error {
	if pr.Number <= 0 {
		return localError(CodeRepoRefInvalid, "the pull request number is not positive")
	}
	return nil
}

// unread answers unknown on item what the list was asked not to read: its
// merge state, its review counts.
func unread(item *PullRequest, set *transport.ListSettings) {
	if set.SkipMergeState {
		item.Action.Mergeable, item.Action.MergeBlocked = SupportUnknown, MergeBlockUnknown
	}
	if set.SkipReviews {
		item.Action.Approvals, item.Action.ChangesRequested = CountUnknown, CountUnknown
	}
}

// ListPRs lists one page of repo's pull requests, newest update first where
// the forge orders them so. It takes [WithState], [WithPageBound],
// [WithAfter], [WithMergeState] and [WithReviews]. Each row folds its head
// commit's checks on one page ([ActionState.Checks]); [Page.RepoForgeID]
// names the repository that answered, and where repo moved [Page.Moved]
// names its new home.
//
// Per forge:
//
//	GitHub   the PRList document, repository(owner, name).pullRequests by state, newest update first, at most 30 rows a page, each row's head commit rollup with one context beside the per-state count arrays, which keep the verdict and counts exact while the names stop at one, marked pagination_cap; Page.RepoForgeID from repository.databaseId; where the answer names the repository under another nameWithOwner, GET /repositories/{id} once reads its new home, and before it, on the connection's first REST request, GET /versions, which decides the API version pin, 0 to 3 requests per page
//	GitLab   the PRList document, project(fullPath).mergeRequests by state, sort UPDATED_DESC, at most 100 rows a page, each row's head pipeline status, approvals, reviewers' review states and labels; Page.RepoForgeID from project.id, a gid://gitlab/Project/ id, any other form refused validation, and each row's projectId held to it; a project whose fullPath differs from the path sent answers answer_mismatch, 0 to 1 request per page
//	Gitea    GET /api/v1/repos/{owner}/{repo}/pulls with state open, closed or all and sort=recentupdate, merged read as closed with the unmerged rows dropped; GET /api/v1/settings/api first where the client holds no max_response_items; then each row's head statuses, GET /api/v1/repos/{owner}/{repo}/commits/{sha}/status, one page, and its reviews, GET /api/v1/repos/{owner}/{repo}/pulls/{index}/reviews, one page, unless WithReviews(false), read in rotation order from the row after the client's RotationCursor; a row past StatusReadsPerInterval or StatusTimePerInterval is marked budget, and one the governor holds, a throttle answers or the deadline cuts, with every row not reached, reserve_held, rate_limited or budget; Page.RepoForgeID from the rows' base.repo_id, rows naming two answer_mismatch, and on a page with no row from GET /api/v1/repos/{owner}/{repo}; where the repository moved, the 301 its old path answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once to read its new home; X-Total-Count states the page's Total, 1 to 3 requests per page plus up to 2 per row
//	Forgejo  GET /api/v1/repos/{owner}/{repo}/pulls with state open, closed or all and sort=recentupdate, merged read as closed with the unmerged rows dropped; GET /api/v1/settings/api first where the client holds no max_response_items; then each row's head statuses, GET /api/v1/repos/{owner}/{repo}/commits/{sha}/status, one page, and its reviews, GET /api/v1/repos/{owner}/{repo}/pulls/{index}/reviews, one page, unless WithReviews(false), read in rotation order from the row after the client's RotationCursor; a row past StatusReadsPerInterval or StatusTimePerInterval is marked budget, and one the governor holds, a throttle answers or the deadline cuts, with every row not reached, reserve_held, rate_limited or budget; Page.RepoForgeID from the rows' base.repo_id, rows naming two answer_mismatch, and on a page with no row from GET /api/v1/repos/{owner}/{repo}; where the repository moved, the 301 its old path answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once to read its new home; X-Total-Count states the page's Total, 1 to 3 requests per page plus up to 2 per row
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	ListPRs  GitHub graphql, estimate 5, 1 point; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1
//
// GitHub departs from the normalized contract:
//
//	Items[].Partial  differs in shape  forbidden with no verdict and no count on a row whose rollup GitHub refused a fine-grained token holding no Checks permission
//
// GitLab departs from the normalized contract:
//
//	Items[].Action.ChecksPassing, Items[].Action.ChecksTotal  cannot supply     0: the head pipeline's status is one value with no check under it, so no count is read
//	Items[].Action.Approvals                                  differs in shape  approvedBy's count, every approval standing on the merge request, which a later request for changes does not withdraw
//	Total                                                     cannot supply     nil: the document selects no count
//
// Gitea departs from the normalized contract:
//
//	Items[].AuthorKind                       cannot supply  AccountKindUnknown before 28, whose user record carries no type (modules/structs/user.go at v1.27.3); from 28 its type
//	Items[].Action.AutoMergeArmed            cannot supply  SupportUnknown: no pull read answers a scheduled merge (routers/api/v1/repo/pull.go)
//	Items[].Action.MergeBlocked              cannot supply  MergeBlockUnknown: the pull record carries mergeable alone
//	Total, under WithState(ListStateMerged)  cannot supply  nil: X-Total-Count counts the closed pull requests the route answered, merged or not
//
// Forgejo departs from the normalized contract:
//
//	Items[].AuthorKind                       cannot supply  AccountKindUnknown: Forgejo 17's user record carries no type and no is_bot (modules/structs/user.go at v17.0.3); its bot mark where a later release sends one
//	Items[].Action.AutoMergeArmed            cannot supply  SupportUnknown: no pull read answers a scheduled merge (routers/api/v1/repo/pull.go)
//	Items[].Action.MergeBlocked              cannot supply  MergeBlockUnknown: the pull record carries mergeable alone
//	Total, under WithState(ListStateMerged)  cannot supply  nil: X-Total-Count counts the closed pull requests the route answered, merged or not
func (c *Client) ListPRs(ctx context.Context, repo RepoRef, opts ...ListOption) (Page[PullRequest], error) {
	v, err := c.d.listPRs(ctx, repo, opts...)
	return v, errOf(err)
}

// ReadPR reads one pull request by its number, its checks folded up to
// [Budget.StatusPages] pages. It takes [WithReviews]. A number naming no pull
// request in a repository the answer resolves answers [CodePRNotFound]
// where the forge tells the two apart, else [CodeRepoOrPRNotVisible]; a
// repository that moved answers [CodeRepoRefStale] with [Error.Moved].
//
// Per forge:
//
//	GitHub   the PRRead document, repository(owner, name).pullRequest(number), its head commit rollup 100 contexts a page up to StatusPages pages, each later page held to the first page's repository id; a resolved repository with no such number answers pr_not_found; where the answer names the repository under another nameWithOwner, GET /repositories/{id} once reads the new home the stale refusal carries, and before it, on the connection's first REST request, GET /versions, which decides the API version pin, 1 to 5 requests
//	GitLab   the PRRead document, project(fullPath).mergeRequest(iid); a resolved project with no such iid answers pr_not_found, 1 request
//	Gitea    GET /api/v1/repos/{owner}/{repo}/pulls/{index}, a number naming no pull request in a repository the credential reads answering repo_or_pr_not_visible as the 404 cannot tell them apart; then its head's statuses up to StatusPages pages and one page of its reviews unless WithReviews(false), a full page marking the read pagination_cap with both counts unknown; where the repository moved, the 301 its old path answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once to read the new home the stale refusal carries, 1 to 6 requests
//	Forgejo  GET /api/v1/repos/{owner}/{repo}/pulls/{index}, a number naming no pull request in a repository the credential reads answering repo_or_pr_not_visible as the 404 cannot tell them apart; then its head's statuses up to StatusPages pages and one page of its reviews unless WithReviews(false), a full page marking the read pagination_cap with both counts unknown; where the repository moved, the 301 its old path answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once to read the new home the stale refusal carries, 1 to 6 requests
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	ReadPR  GitHub graphql, estimate 1, 1 point; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1
//
// GitHub departs from the normalized contract:
//
//	Partial  differs in shape  forbidden with no verdict and no count where GitHub refused the rollup to a fine-grained token holding no Checks permission
//
// GitLab departs from the normalized contract:
//
//	Action.ChecksPassing, Action.ChecksTotal  cannot supply     0: the head pipeline's status is one value with no check under it, so no count is read
//	Action.Approvals                          differs in shape  approvedBy's count, every approval standing on the merge request, which a later request for changes does not withdraw
//
// Gitea departs from the normalized contract:
//
//	AuthorKind             cannot supply  AccountKindUnknown before 28, whose user record carries no type (modules/structs/user.go at v1.27.3); from 28 its type
//	Action.AutoMergeArmed  cannot supply  SupportUnknown: no pull read answers a scheduled merge (routers/api/v1/repo/pull.go)
//	Action.MergeBlocked    cannot supply  MergeBlockUnknown: the pull record carries mergeable alone
//
// Forgejo departs from the normalized contract:
//
//	AuthorKind             cannot supply  AccountKindUnknown: Forgejo 17's user record carries no type and no is_bot (modules/structs/user.go at v17.0.3); its bot mark where a later release sends one
//	Action.AutoMergeArmed  cannot supply  SupportUnknown: no pull read answers a scheduled merge (routers/api/v1/repo/pull.go)
//	Action.MergeBlocked    cannot supply  MergeBlockUnknown: the pull record carries mergeable alone
func (c *Client) ReadPR(ctx context.Context, repo RepoRef, pr PRRef, opts ...ReadOption) (PullRequest, error) {
	v, err := c.d.readPR(ctx, repo, pr, opts...)
	return v, errOf(err)
}
