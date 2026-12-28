package forgeapi

import (
	"context"
	"fmt"
	"slices"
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
	varLastWords  = "lastWords"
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
	// MergeBlockBlocked means a rule the forge does not name refuses the
	// merge, as GitHub's BLOCKED does.
	MergeBlockBlocked
	// MergeBlockApprovals means it lacks the approvals the target requires.
	MergeBlockApprovals
	// MergeBlockChangesRequested means a reviewer requested changes.
	MergeBlockChangesRequested
	// MergeBlockDiscussions means a discussion on it is unresolved.
	MergeBlockDiscussions
	// MergeBlockDependencies means a pull request it depends on is not
	// merged.
	MergeBlockDependencies
	// MergeBlockExternalChecks means an external status check has not
	// passed. Only GitLab sends it.
	MergeBlockExternalChecks
	// MergeBlockSourceBranch means its source branch is missing or holds no
	// commit.
	MergeBlockSourceBranch
	// MergeBlockNotOpen means it is closed or merged.
	MergeBlockNotOpen
	// MergeBlockJiraIssue means its title or description must name a Jira
	// issue. Only GitLab sends it.
	MergeBlockJiraIssue
	// MergeBlockLockedPaths means it changes a path another user locked.
	// Only GitLab sends it.
	MergeBlockLockedPaths
	// MergeBlockLockedFiles means it changes a Git LFS file another user
	// locked. Only GitLab sends it.
	MergeBlockLockedFiles
	// MergeBlockMergeTime means it may not merge before its merge-after
	// time. Only GitLab sends it.
	MergeBlockMergeTime
	// MergeBlockPolicyViolations means a security policy's rules are not
	// met. Only GitLab sends it.
	MergeBlockPolicyViolations
	// MergeBlockPolicyPipelines means a security policy's pipelines have not
	// succeeded. Only GitLab sends it.
	MergeBlockPolicyPipelines
	// MergeBlockTitle means its title does not match the pattern the
	// project requires. Only GitLab sends it.
	MergeBlockTitle
)

// String returns the member's spelling: "unknown", "none", "draft",
// "conflicts", "checks_failing", "checks_running", "behind", "blocked",
// "approvals", "changes_requested", "discussions", "dependencies",
// "external_checks", "source_branch", "not_open", "jira_issue",
// "locked_paths", "locked_files", "merge_time", "policy_violations",
// "policy_pipelines" or "title".
func (m MergeBlockReason) String() string {
	return nameOf([]string{
		nameUnknown, "none", memberDraft, "conflicts", "checks_failing", "checks_running", memberBehind, memberBlocked,
		"approvals", "changes_requested", "discussions", "dependencies", "external_checks", "source_branch", "not_open",
		"jira_issue", "locked_paths", "locked_files", "merge_time", "policy_violations", "policy_pipelines", keyTitle,
	}, m)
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
	// DirectMerge is whether [Client.MergePR] can merge it: [SupportNo]
	// where a merge queue, train or stack decides its merge, with the code
	// the base would answer in DirectMergeRefusal, and [SupportUnknown]
	// where the row cannot tell, in which case the call reads and decides.
	DirectMerge Support
	// DirectMergeRefusal is [CodeQueueRequired] or [CodeStackRequired]
	// where DirectMerge is [SupportNo], else empty.
	DirectMergeRefusal string
	// DirectCancel is whether the base's cancel of an auto-merge sends its
	// cancel, on the terms of DirectMerge.
	DirectCancel Support
	// DirectCancelRefusal is the code the base's cancel would answer where
	// DirectCancel is [SupportNo], else empty.
	DirectCancelRefusal string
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
	// ChangesAtHead is whether one of those requests for changes was given
	// for the head commit: [SupportNo] where each was given for another or
	// nobody requests any, [SupportUnknown] where Approvals is unknown or the
	// forge names no commit for a request ([FieldChangesAtHead]).
	ChangesAtHead Support
}

// noReviews leaves a's review fields unknown.
func (a *ActionState) noReviews() {
	a.Approvals, a.ChangesRequested, a.ChangesAtHead = CountUnknown, CountUnknown, SupportUnknown
}

// changesAtHead is [ActionState.ChangesAtHead] where the standing requests for
// changes were given for commits, an empty one where the forge names none.
func changesAtHead(commits []string, head string) Support {
	switch {
	case head != "" && slices.Contains(commits, head):
		return SupportYes
	case len(commits) > 0 && (head == "" || slices.Contains(commits, "")):
		return SupportUnknown
	}
	return SupportNo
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
type PullRequest struct {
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
	// Assignees are the logins of the accounts it is assigned to: empty for
	// nobody, nil where the answer left them out. AssigneesCut reports that
	// the forge sent only the first of them.
	Assignees []string
	// Comments is the number of comments people wrote on it, system notes
	// excluded, or [CountUnknown] where the read does not carry it.
	Comments int
	// CreatedAt is when it was opened.
	CreatedAt time.Time
	// UpdatedAt is its last update.
	UpdatedAt time.Time
	// MergedAt is when it merged, zero where it has not.
	MergedAt time.Time
	// ClosedAt is when it was last closed, zero on an open one; GitHub,
	// Gitea and Forgejo set it on a merge too, GitLab only on a close.
	ClosedAt time.Time
	// BodyEditedAt is when its description was last edited, zero where it
	// never was. Only GitHub sends it.
	BodyEditedAt time.Time
	// PublishedAt is when it was published. Only GitHub sends it.
	PublishedAt time.Time
	// DueDate is when it is due, zero where none is set. Only Gitea and
	// Forgejo send it.
	DueDate time.Time
	// PreparedAt is when the forge finished preparing it after it was
	// opened. Only GitLab sends it.
	PreparedAt time.Time
	// MergeAfter is the time before which it may not merge, zero where none
	// is set. Only GitLab sends it.
	MergeAfter time.Time
	// LatestBuildStartedAt and LatestBuildFinishedAt are when its latest
	// pipeline started and finished, and FirstDeployedToProductionAt when
	// its first deployment to production finished, each zero where none
	// did. Only GitLab sends them, on [Client.ReadPR].
	LatestBuildStartedAt        time.Time
	LatestBuildFinishedAt       time.Time
	FirstDeployedToProductionAt time.Time
	// State is open, closed or merged.
	State PRState
	// Draft reports a draft.
	Draft bool
	// ReviewRequested reports that the connection's account is a requested
	// reviewer by name, a request to a team it belongs to not read; false on
	// an anonymous connection ([FieldReviewRequested]).
	ReviewRequested bool
	// AssigneesCut reports that Assignees is not the whole list.
	AssigneesCut bool
	// Action is what its own controls need.
	Action ActionState
	// LastWords is who wrote the newest comments and reviews on it and when,
	// the newest first and at most ten: empty for nobody, nil unless
	// [WithLastWords] asked, and where a list was refused this item's or the
	// forge did not count its comments.
	LastWords []Word
	// LastWordsCut reports that a review of it lies past those LastWords was
	// read from, so an answer there can be missing. Only Gitea and Forgejo set
	// it, which list the comments on lines of code by review.
	LastWordsCut bool
	// Partial is nil on a complete row, else what stopped short:
	// [PartialPaginationCap] where the fold or the reviews ran past what was
	// read, [PartialBudget] or [PartialRateLimited] where a read was held,
	// [PartialForbidden] where the forge refused the checks to the
	// credential, [PartialGraphQLPartial] where a document answered errors
	// beside the row.
	Partial *Partial
}

// ReadOption configures one single read: [WithReviews] for [Client.ReadPR],
// [WithLastWords] for it and [Client.ReadIssue], [WithMaxBytes] for
// [Client.ReadFile]. A read refuses the other's option
// with [CodeRequestInvalid] before any request. Like [Option] it cannot be
// implemented outside this package, and last one wins.
type ReadOption interface {
	applyReadOption(*readSettings)
}

// readSettings is one single read's options, each with whether it was
// given, so a read refuses one it does not honour.
type readSettings struct {
	maxBytes     int64
	skipReviews  bool
	reviewsSet   bool
	lastWords    bool
	lastWordsSet bool
	maxBytesSet  bool
}

// applyRead applies every read option in order.
func applyRead(opts []ReadOption) readSettings {
	var s readSettings
	for _, o := range opts {
		if o != nil {
			o.applyReadOption(&s)
		}
	}
	return s
}

func prReadOptions(opts []ReadOption) (readSettings, error) {
	s := applyRead(opts)
	if s.maxBytesSet {
		return readSettings{}, localError(CodeRequestInvalid, "ReadPR reads no file and takes no WithMaxBytes")
	}
	return s, nil
}

// ReviewsOption is an option a list and a single read both take:
// [WithReviews] and [WithLastWords].
type ReviewsOption interface {
	ListOption
	ReadOption
}

// reviewsOption is [WithReviews]'s value.
type reviewsOption bool

func (r reviewsOption) applyListOption(s *transport.ListSettings) {
	s.SkipReviews, s.ReviewsSet = !bool(r), true
}

func (r reviewsOption) applyReadOption(s *readSettings) {
	s.skipReviews, s.reviewsSet = !bool(r), true
}

// lastWordsOption is [WithLastWords]'s value.
type lastWordsOption bool

func (o lastWordsOption) applyListOption(s *transport.ListSettings) {
	s.LastWords, s.LastWordsSet = bool(o), true
}

func (o lastWordsOption) applyReadOption(s *readSettings) {
	s.lastWords, s.lastWordsSet = bool(o), true
}

// WithLastWords sets whether [Client.ListPRs], [Client.ListMyPRs],
// [Client.ListIssues], [Client.ListMyIssues], [Client.ReadPR] and
// [Client.ReadIssue] read who commented last on each item, its LastWords. They
// are part of the answer where GitHub is read by a document; everywhere else
// they cost one more request for each item with a comment, and on Gitea and
// Forgejo one to three for each pull request's reviews and one for each of
// its ten newest with comments on code. Another list or read
// refuses it at either value with [CodeRequestInvalid] before any request.
//
// Default: false.
func WithLastWords(read bool) ReviewsOption { return lastWordsOption(read) }

// WithReviews sets whether [Client.ListPRs], [Client.ListMyPRs] and
// [Client.ReadPR] read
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

// WithMergeState sets whether [Client.ListPRs] and [Client.ListMyPRs] answer
// each row's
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

// WithReviewRequested sets whether [Client.ListMyPRs] lists the open pull
// requests that ask for the account's review in place of the ones it
// opened. Another list refuses it at either value with [CodeRequestInvalid]
// before any request.
//
// Default: false.
func WithReviewRequested(asked bool) ListOption {
	return listOptionFunc(func(ls *transport.ListSettings) {
		ls.ReviewRequested, ls.ReviewRequestedSet = asked, true
	})
}

// WithAssigned sets whether [Client.ListMyPRs] and [Client.ListMyIssues] list
// the open items the account is assigned to in place of the ones it opened.
// Another list refuses it at either value with [CodeRequestInvalid] before
// any request, and so does ListMyPRs beside WithReviewRequested(true).
//
// Default: false.
func WithAssigned(assigned bool) ListOption {
	return listOptionFunc(func(ls *transport.ListSettings) {
		ls.Assigned, ls.AssignedSet = assigned, true
	})
}

// takesNoAssigned refuses an assignment choice on list, which is not one of
// the account's cross-repository item lists.
func takesNoAssigned(set *transport.ListSettings, list string) error {
	if set.AssignedSet {
		return localError(CodeRequestInvalid, list+" takes no WithAssigned")
	}
	return nil
}

// takesNoPullFilter refuses a merge-state, review or review-request choice
// on list, a list of something other than pull requests.
func takesNoPullFilter(set *transport.ListSettings, list string) error {
	switch {
	case set.MergeStateSet:
		return localError(CodeListMergeStateInvalid, list+" lists no pull requests and takes no WithMergeState")
	case set.ReviewsSet:
		return localError(CodeListReviewsInvalid, list+" lists no pull requests and takes no WithReviews")
	}
	return takesNoReviewRequest(set, list)
}

// takesNoReviewRequest refuses a review-request choice on list, which is not
// the account's cross-repository pull request list.
func takesNoReviewRequest(set *transport.ListSettings, list string) error {
	if set.ReviewRequestedSet {
		return localError(CodeRequestInvalid, list+" takes no WithReviewRequested")
	}
	return nil
}

// myPRsListing resolves the account's cross-repository pull request list
// options: an owner scope, the merge-state and review choices and one of a
// review request and an assignment filter taken, the rest refused.
func myPRsListing(set *transport.ListSettings, list string) error {
	switch {
	case set.VisibilitySet:
		return localError(CodeRequestInvalid, list+" takes no WithVisibility")
	case set.ReviewRequested && set.Assigned:
		return localError(CodeRequestInvalid, list+" takes one of WithReviewRequested and WithAssigned at a time")
	case set.LabelsSet:
		return localError(CodeRequestInvalid, list+" takes no WithLabels")
	}
	if err := takesNoTagFilter(set, list); err != nil {
		return err
	}
	otherThanOpen(set)
	return takesNoRunFilter(set, list)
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
	if err := takesNoReviewRequest(set, list); err != nil {
		return err
	}
	if err := takesNoAssigned(set, list); err != nil {
		return err
	}
	orOpen(set)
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
		item.Action.noReviews()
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
//	GitHub   the PRList document (PRListEnterprise on GHES, without the stack selection no GHES schema defines), repository(owner, name).pullRequests by state, newest update first, ending at the first row older than WithUpdatedSince's time, at most 30 rows a page, or 50 with neither merge state, reviews nor last words, each row's head commit rollup with one context beside the per-state count arrays, which keep the verdict and counts exact while the names stop at one, marked pagination_cap, a row whose last commit is not its head refused answer_mismatch, a row whose fold an error can reach (one naming no path, the repository, its pull requests, the row, its commits, its head commit or a field at or under its rollup) marked on the row on the terms of CommitStatus with no verdict and no count, the page marked graphql_partial where an error reaches every row or falls beside every fold, and its first 10 review requests, a row whose requests continue with none naming the credential's account marked pagination_cap; the continuation records no page bound, so a walk resumes under any; Page.RepoForgeID from repository.databaseId; where the answer names the repository under another nameWithOwner, GET /repositories/{id} once reads its new home, and before it, on the connection's first REST request, GET /versions, which decides the API version pin; under WithLastWords the document's last ten comments and last ten submitted reviews, 0 to 3 requests per page
//	GitLab   the PRList document, project(fullPath).mergeRequests by state and, under WithUpdatedSince, updatedAfter, sort UPDATED_DESC, at most 100 rows a page, each row's head pipeline status, approvals, reviewers with their review states, the requested ones those not yet reviewed, beside the query's currentUser, and labels; Page.RepoForgeID from project.id, a gid://gitlab/Project/ id, any other form refused validation, and each row's projectId held to it; a project whose fullPath differs from the path sent answers answer_mismatch; the continuation records no page bound, so a walk resumes under any; then GET /api/v4/projects/{project_id} once, whose merge_trains_enabled true makes each row's DirectMerge no with queue_required; a read that fails leaves each row's DirectMerge and DirectCancel unknown; under WithLastWords GET /api/v4/projects/{id}/merge_requests/{iid}/notes with activity_filter=only_comments, newest first and per_page=10, for each merge request with a note, which leaves out an approval without one, 0 to 2 requests per page plus up to one per row
//	Gitea    GET /api/v1/repos/{owner}/{repo}/pulls with state open, closed or all and sort=recentupdate, merged read as closed with the unmerged rows dropped; GET /api/v1/settings/api first where the client read no max_response_items within the last minute; then each row's head statuses, GET /api/v1/repos/{owner}/{repo}/commits/{sha}/status, one page, read as no check where it answers no sha, no status and a total_count of 0, and no X-Total-Count or Link, as Forgejo and Gitea before 1.25 answer a commit with no status, else refused answer_mismatch where it states no sha or another than the head's, and its reviews, GET /api/v1/repos/{owner}/{repo}/pulls/{index}/reviews, one page, unless WithReviews(false), read in rotation order from the row after the client's RotationCursor; a row past StatusReadsPerInterval or StatusTimePerInterval is marked budget, and one the governor holds, a throttle answers or the deadline cuts, with every row not reached, reserve_held, rate_limited or budget; Page.RepoForgeID from the rows' base.repo_id, rows naming two answer_mismatch, and on a page with no row from GET /api/v1/repos/{owner}/{repo}; where the repository moved, the 301 its old path answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once to read its new home; X-Total-Count states the page's Total; unless WithMergeState(false), each open row's merge block from GET /api/v1/repos/{owner}/{repo}/branches/{branch}, once per distinct target branch; GET /api/v1/user once per connection where a row names requested reviewers, to tell the credential's own account among them; under WithLastWords GET /api/v1/repos/{owner}/{repo}/issues/{index}/comments for each pull request with a comment, and the first page of GET /api/v1/repos/{owner}/{repo}/pulls/{index}/reviews, past it the last two, and /{id}/comments of each of the ten newest submitted ones with comments on code, whose replies stand nowhere else, 1 to 4 requests per page plus up to 17 per row
//	Forgejo  GET /api/v1/repos/{owner}/{repo}/pulls with state open, closed or all and sort=recentupdate, merged read as closed with the unmerged rows dropped; GET /api/v1/settings/api first where the client read no max_response_items within the last minute; then each row's head statuses, GET /api/v1/repos/{owner}/{repo}/commits/{sha}/status, one page, read as no check where it answers no sha, no status and a total_count of 0, and no X-Total-Count or Link, as Forgejo and Gitea before 1.25 answer a commit with no status, else refused answer_mismatch where it states no sha or another than the head's, and its reviews, GET /api/v1/repos/{owner}/{repo}/pulls/{index}/reviews, one page, unless WithReviews(false), read in rotation order from the row after the client's RotationCursor; a row past StatusReadsPerInterval or StatusTimePerInterval is marked budget, and one the governor holds, a throttle answers or the deadline cuts, with every row not reached, reserve_held, rate_limited or budget; Page.RepoForgeID from the rows' base.repo_id, rows naming two answer_mismatch, and on a page with no row from GET /api/v1/repos/{owner}/{repo}; where the repository moved, the 301 its old path answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once to read its new home; X-Total-Count states the page's Total; unless WithMergeState(false), each open row's merge block from GET /api/v1/repos/{owner}/{repo}/branches/{branch}, once per distinct target branch; GET /api/v1/user once per connection where a row names requested reviewers, to tell the credential's own account among them; under WithLastWords GET /api/v1/repos/{owner}/{repo}/issues/{index}/comments for each pull request with a comment, and the first page of GET /api/v1/repos/{owner}/{repo}/pulls/{index}/reviews, past it the last two, and /{id}/comments of each of the ten newest submitted ones with comments on code, whose replies stand nowhere else, 1 to 4 requests per page plus up to 17 per row
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	ListPRs  GitHub graphql, estimate 9, 1 point; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1
//
// GitHub departs from the normalized contract:
//
//	Items[].Partial                                              differs in shape  forbidden with no verdict and no count on a row whose fold only FORBIDDEN errors reached, which GitHub answers a fine-grained token holding no Checks permission
//	Items[].PreparedAt                                           cannot supply     zero: the pull request record carries no prepared time
//	Items[].MergeAfter                                           cannot supply     zero: the pull request record carries no merge-after time
//	Items[].LatestBuildStartedAt, Items[].LatestBuildFinishedAt  cannot supply     zero: the pull request record carries no build time
//	Items[].FirstDeployedToProductionAt                          cannot supply     zero: the pull request record carries no deployment time
//	Items[].DueDate                                              cannot supply     zero: pull requests carry no due date
//
// GitLab departs from the normalized contract:
//
//	Items[].ClosedAt                                             differs in shape  zero on a merged merge request: GitLab sets latest_closed_at on a close alone (app/services/merge_request_metrics_service.rb:16-22)
//	Items[].Action.ChecksPassing, Items[].Action.ChecksTotal     cannot supply     0: the head pipeline's status is one value with no check under it, so no count is read
//	Items[].Action.Approvals                                     differs in shape  approvedBy's count, every approval standing on the merge request, which a later request for changes does not withdraw
//	Items[].Action.ChangesAtHead                                 differs in shape  SupportNo where no reviewer requests changes, else SupportUnknown: a reviewer's state names no commit
//	Items[].Action.DirectCancel                                  differs in shape  SupportUnknown on a self-managed project whose read carries no merge_trains_enabled, where only the cancel's own version read can tell Community Edition; SupportNo with request_invalid where the read carries it, trains on or off, and on gitlab.com
//	Total                                                        cannot supply     nil: the document selects no count
//	Items[].BodyEditedAt                                         cannot supply     zero: the pull request record carries no edit time
//	Items[].PublishedAt                                          cannot supply     zero: the pull request record carries no publish time
//	Items[].DueDate                                              cannot supply     zero: pull requests carry no due date
//	Items[].LatestBuildStartedAt, Items[].LatestBuildFinishedAt  cannot supply     zero: the document's MergeRequest carries no build time, which ReadPR reads from the merge requests API
//	Items[].FirstDeployedToProductionAt                          cannot supply     zero: the document's MergeRequest carries no deployment time, which ReadPR reads from the merge requests API
//
// Gitea departs from the normalized contract:
//
//	Items[].AuthorKind, before 28                                cannot supply     AccountKindUnknown before 28, whose user record carries no type (modules/structs/user.go at v1.27.3); from 28 its type
//	Items[].Action.AutoMergeArmed                                cannot supply     SupportUnknown: no pull read answers a scheduled merge (routers/api/v1/repo/pull.go)
//	Items[].Action.MergeBlocked                                  differs in shape  read from the target branch's record, the head's statuses and the official reviews: none where every rule they show clears, unknown where mergeable is false, the branch is unreadable, the statuses or reviews were not read whole, a required context is a glob pattern, or an official request for changes, an official review request or a head behind its base stands, whose blocking rule only an administrator reads; a protected-file, signed-commit or instance-required workflow rule is not seen (services/pull/merge.go:580-624 at v1.27.3)
//	Items[].BodyEditedAt                                         cannot supply     zero: the pull request record carries no edit time
//	Items[].PublishedAt                                          cannot supply     zero: the pull request record carries no publish time
//	Items[].PreparedAt                                           cannot supply     zero: the pull request record carries no prepared time
//	Items[].MergeAfter                                           cannot supply     zero: the pull request record carries no merge-after time
//	Items[].LatestBuildStartedAt, Items[].LatestBuildFinishedAt  cannot supply     zero: the pull request record carries no build time
//	Items[].FirstDeployedToProductionAt                          cannot supply     zero: the pull request record carries no deployment time
//	Total, under WithState(ListStateMerged)                      cannot supply     nil: X-Total-Count counts the closed pull requests the route answered, merged or not
//
// Forgejo departs from the normalized contract:
//
//	Items[].AuthorKind                                           cannot supply     AccountKindUnknown: Forgejo 17's user record carries no type and no is_bot (modules/structs/user.go at v17.0.3); its bot mark where a later release sends one
//	Items[].Action.AutoMergeArmed                                cannot supply     SupportUnknown: no pull read answers a scheduled merge (routers/api/v1/repo/pull.go)
//	Items[].Action.MergeBlocked                                  differs in shape  read from the target branch's record, the head's statuses and the official reviews: none where every rule they show clears, unknown where mergeable is false, the branch is unreadable, the statuses or reviews were not read whole, a required context is a glob pattern, or an official request for changes, an official review request or a head behind its base stands, whose blocking rule only an administrator reads; a protected-file, signed-commit or instance-required workflow rule is not seen (services/pull/merge.go:580-624 at v1.27.3)
//	Items[].BodyEditedAt                                         cannot supply     zero: the pull request record carries no edit time
//	Items[].PublishedAt                                          cannot supply     zero: the pull request record carries no publish time
//	Items[].PreparedAt                                           cannot supply     zero: the pull request record carries no prepared time
//	Items[].MergeAfter                                           cannot supply     zero: the pull request record carries no merge-after time
//	Items[].LatestBuildStartedAt, Items[].LatestBuildFinishedAt  cannot supply     zero: the pull request record carries no build time
//	Items[].FirstDeployedToProductionAt                          cannot supply     zero: the pull request record carries no deployment time
//	Total, under WithState(ListStateMerged)                      cannot supply     nil: X-Total-Count counts the closed pull requests the route answered, merged or not
func (c *Client) ListPRs(ctx context.Context, repo RepoRef, opts ...ListOption) (Page[PullRequest], error) {
	v, err := c.d.listPRs(ctx, repo, opts...)
	return v, c.errOf(err)
}

// ReadPR reads one pull request by its number, its checks folded up to
// [Budget.StatusPages] pages. It takes [WithReviews]. A number naming no pull
// request in a repository the answer resolves answers [CodePRNotFound]
// where the forge tells the two apart, else [CodeRepoOrPRNotVisible]; a
// repository that moved answers [CodeRepoRefStale] with [Error.Moved].
//
// Per forge:
//
//	GitHub   the PRRead document (PRReadEnterprise on GHES, without the stack selection no GHES schema defines), repository(owner, name).pullRequest(number), its first 10 review requests, its head commit's first 100 rollup contexts, a last commit that is not its head refused answer_mismatch, the rest read by the CommitRollup document at that commit, 100 a page up to StatusPages pages, each later page held to the first page's commit node id and oid, and refused answer_mismatch where it answers no contexts; an error that can reach the fold (one naming no path, the repository, the pull request, its commits, its head commit or a field at or under its rollup) ends it on the terms of CommitStatus, an error beside the fold on the PRRead page marks the pull request graphql_partial and one on a CommitRollup page, at rateLimit, nothing; a resolved repository with no such number answers pr_not_found; where the answer names the repository under another nameWithOwner, GET /repositories/{id} once reads the new home the stale refusal carries, and before it, on the connection's first REST request, GET /versions, which decides the API version pin; under WithLastWords the document's last ten comments and last ten submitted reviews, 1 to 3 requests
//	GitLab   the PRRead document, project(fullPath).mergeRequest(iid); a resolved project with no such iid answers pr_not_found; then GET /api/v4/projects/{id}/merge_requests/{iid} by the project id the document answered, for the build and deployment times only that answer carries, which a token unable to read builds reads null; then GET /api/v4/projects/{project_id} once, whose merge_trains_enabled true makes each row's DirectMerge no with queue_required; a read that fails leaves each row's DirectMerge and DirectCancel unknown; under WithLastWords GET /api/v4/projects/{id}/merge_requests/{iid}/notes with activity_filter=only_comments, newest first and per_page=10, for each merge request with a note, which leaves out an approval without one, 1 to 4 requests
//	Gitea    GET /api/v1/repos/{owner}/{repo}/pulls/{index}, a number naming no pull request in a repository the credential reads answering repo_or_pr_not_visible as the 404 cannot tell them apart; then its head's statuses up to StatusPages pages, a page answering no sha, no status and a total_count of 0, and no X-Total-Count or Link, as Forgejo and Gitea before 1.25 answer one, ending the fold, each other page refused answer_mismatch where it states no sha or another than the head's, and one page of its reviews unless WithReviews(false), a full page marking the read pagination_cap with both counts unknown; where the repository moved, the 301 its old path answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once to read the new home the stale refusal carries; its merge block from GET /api/v1/repos/{owner}/{repo}/branches/{branch}; GET /api/v1/user once per connection where it names requested reviewers, to tell the credential's own account among them; under WithLastWords GET /api/v1/repos/{owner}/{repo}/issues/{index}/comments for each pull request with a comment, and the first page of GET /api/v1/repos/{owner}/{repo}/pulls/{index}/reviews, past it the last two, and /{id}/comments of each of the ten newest submitted ones with comments on code, whose replies stand nowhere else, 1 to 22 requests
//	Forgejo  GET /api/v1/repos/{owner}/{repo}/pulls/{index}, a number naming no pull request in a repository the credential reads answering repo_or_pr_not_visible as the 404 cannot tell them apart; then its head's statuses up to StatusPages pages, a page answering no sha, no status and a total_count of 0, and no X-Total-Count or Link, as Forgejo and Gitea before 1.25 answer one, ending the fold, each other page refused answer_mismatch where it states no sha or another than the head's, and one page of its reviews unless WithReviews(false), a full page marking the read pagination_cap with both counts unknown; where the repository moved, the 301 its old path answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once to read the new home the stale refusal carries; its merge block from GET /api/v1/repos/{owner}/{repo}/branches/{branch}; GET /api/v1/user once per connection where it names requested reviewers, to tell the credential's own account among them; under WithLastWords GET /api/v1/repos/{owner}/{repo}/issues/{index}/comments for each pull request with a comment, and the first page of GET /api/v1/repos/{owner}/{repo}/pulls/{index}/reviews, past it the last two, and /{id}/comments of each of the ten newest submitted ones with comments on code, whose replies stand nowhere else, 1 to 22 requests
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	ReadPR  GitHub graphql, estimate 1, 1 point; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1
//
// GitHub departs from the normalized contract:
//
//	Partial                                      differs in shape  forbidden with no verdict and no count where only FORBIDDEN errors reached the fold and none fell beside it, which GitHub answers a fine-grained token holding no Checks permission
//	PreparedAt                                   cannot supply     zero: the pull request record carries no prepared time
//	MergeAfter                                   cannot supply     zero: the pull request record carries no merge-after time
//	LatestBuildStartedAt, LatestBuildFinishedAt  cannot supply     zero: the pull request record carries no build time
//	FirstDeployedToProductionAt                  cannot supply     zero: the pull request record carries no deployment time
//	DueDate                                      cannot supply     zero: pull requests carry no due date
//
// GitLab departs from the normalized contract:
//
//	ClosedAt                                  differs in shape  zero on a merged merge request: GitLab sets latest_closed_at on a close alone (app/services/merge_request_metrics_service.rb:16-22)
//	Action.ChecksPassing, Action.ChecksTotal  cannot supply     0: the head pipeline's status is one value with no check under it, so no count is read
//	Action.Approvals                          differs in shape  approvedBy's count, every approval standing on the merge request, which a later request for changes does not withdraw
//	Action.ChangesAtHead                      differs in shape  SupportNo where no reviewer requests changes, else SupportUnknown: a reviewer's state names no commit
//	Action.DirectCancel                       differs in shape  SupportUnknown on a self-managed project whose read carries no merge_trains_enabled, where only the cancel's own version read can tell Community Edition; SupportNo with request_invalid where the read carries it, trains on or off, and on gitlab.com
//	BodyEditedAt                              cannot supply     zero: the pull request record carries no edit time
//	PublishedAt                               cannot supply     zero: the pull request record carries no publish time
//	DueDate                                   cannot supply     zero: pull requests carry no due date
//
// Gitea departs from the normalized contract:
//
//	AuthorKind, before 28                        cannot supply     AccountKindUnknown before 28, whose user record carries no type (modules/structs/user.go at v1.27.3); from 28 its type
//	Action.AutoMergeArmed                        cannot supply     SupportUnknown: no pull read answers a scheduled merge (routers/api/v1/repo/pull.go)
//	Action.MergeBlocked                          differs in shape  read from the target branch's record, the head's statuses and the official reviews: none where every rule they show clears, unknown where mergeable is false, the branch is unreadable, the statuses or reviews were not read whole, a required context is a glob pattern, or an official request for changes, an official review request or a head behind its base stands, whose blocking rule only an administrator reads; a protected-file, signed-commit or instance-required workflow rule is not seen (services/pull/merge.go:580-624 at v1.27.3)
//	BodyEditedAt                                 cannot supply     zero: the pull request record carries no edit time
//	PublishedAt                                  cannot supply     zero: the pull request record carries no publish time
//	PreparedAt                                   cannot supply     zero: the pull request record carries no prepared time
//	MergeAfter                                   cannot supply     zero: the pull request record carries no merge-after time
//	LatestBuildStartedAt, LatestBuildFinishedAt  cannot supply     zero: the pull request record carries no build time
//	FirstDeployedToProductionAt                  cannot supply     zero: the pull request record carries no deployment time
//
// Forgejo departs from the normalized contract:
//
//	AuthorKind                                   cannot supply     AccountKindUnknown: Forgejo 17's user record carries no type and no is_bot (modules/structs/user.go at v17.0.3); its bot mark where a later release sends one
//	Action.AutoMergeArmed                        cannot supply     SupportUnknown: no pull read answers a scheduled merge (routers/api/v1/repo/pull.go)
//	Action.MergeBlocked                          differs in shape  read from the target branch's record, the head's statuses and the official reviews: none where every rule they show clears, unknown where mergeable is false, the branch is unreadable, the statuses or reviews were not read whole, a required context is a glob pattern, or an official request for changes, an official review request or a head behind its base stands, whose blocking rule only an administrator reads; a protected-file, signed-commit or instance-required workflow rule is not seen (services/pull/merge.go:580-624 at v1.27.3)
//	BodyEditedAt                                 cannot supply     zero: the pull request record carries no edit time
//	PublishedAt                                  cannot supply     zero: the pull request record carries no publish time
//	PreparedAt                                   cannot supply     zero: the pull request record carries no prepared time
//	MergeAfter                                   cannot supply     zero: the pull request record carries no merge-after time
//	LatestBuildStartedAt, LatestBuildFinishedAt  cannot supply     zero: the pull request record carries no build time
//	FirstDeployedToProductionAt                  cannot supply     zero: the pull request record carries no deployment time
func (c *Client) ReadPR(ctx context.Context, repo RepoRef, pr PRRef, opts ...ReadOption) (PullRequest, error) {
	v, err := c.d.readPR(ctx, repo, pr, opts...)
	return v, c.errOf(err)
}

// ListMyPRs lists one page of the open pull requests the account opened in
// every repository it reads, under [WithOwner] every one in that owner's
// repositories, under [WithReviewRequested] those asking for its review. It
// also takes [WithMergeState], [WithReviews], [WithPageBound] and
// [WithAfter]. Each row names its repository in [PullRequest.Repo] and
// [PullRequest.RepoForgeID]; [FieldMyPRsHead] says whether it carries its
// head commit and [ActionState].
//
// Per forge:
//
//	GitHub   the PRMine search document (PRMineEnterprise on GHES, without the stack selection no GHES schema defines), search(type: ISSUE) for type:pr author:@me state:open or WithState's, is:unmerged beside a closed one, updated:>= under WithUpdatedSince, or user:{owner} in the author keyword's place under an owner scope, every open pull request in that owner's repositories, or user-review-requested:@me under WithReviewRequested, which drops a request once its reviewer reviews, or assignee:@me under WithAssigned; at most 15 rows a page, or 50 with neither merge state, reviews nor last words, each with PRList's selection and its repository's databaseId, which is RepoForgeID; every page is Indexed; a row the search answered as no pull request of a named repository dropped beside an error and refused validation with none, each row's fold marked on the terms of ListPRs, and the page marked graphql_partial where it dropped a row or carries an error no published row carries; a walk past the search's 1,000th result ends with result_window, read where every error lies on a published row; the continuation records no page bound, so a walk resumes under any; under WithLastWords the document's last ten comments and last ten submitted reviews, 0 to 1 request per page
//	GitLab   GET /api/v4/merge_requests with scope=created_by_me and state=opened or WithState's, updated_after under WithUpdatedSince, or scope=reviews_for_me under WithReviewRequested or assigned_to_me under WithAssigned; under an owner scope the owner's kind first, by name through the OwnerLookup document, a group before a user, a continuation recording another kind of owner than the lookup now finds refused cursor_invalid and one whose owner the lookup now resolves to neither answered owner_unresolved, both under a positive page budget, since a zero one sends no lookup; a group's open merge requests by GET /api/v4/groups/{id}/merge_requests with state=opened; a user's by one page of its projects, GET /api/v4/users/{owner}/projects with simple=true, with_merge_requests_enabled=true, which leaves out a project whose merge requests are switched off or hidden from the token, order_by=id, sort=desc and per_page=20, from the project the walk stands at by id_before, so a project created or removed between two pages moves no other, an answer out of that order or past that project refused answer_mismatch, then each project's GET /api/v4/projects/{id}/merge_requests with state=opened and per_page=100, the page ending at a project whose merge requests continue, its continuation recording the page bound though these sizes are fixed; an empty first page of a user's projects that states the list ends is read once more without that filter, and marked profile_hidden where that one is empty too; every route with with_labels_details=true; each row names its project by its full reference and its project_id, which is RepoForgeID; a fork row's source project by one GET /api/v4/projects/{id} per distinct fork, the zero reference where the token cannot read it; GET /api/v4/user once per connection where a row names reviewers, to tell the token's own user among them; under WithLastWords GET /api/v4/projects/{id}/merge_requests/{iid}/notes with activity_filter=only_comments, newest first and per_page=10, for each merge request with a note, which leaves out an approval without one, 1 to 23 requests per page plus up to 2 per row
//	Gitea    GET /api/v1/repos/issues/search with type=pulls and state=open or WithState's, closed for the merged ones with the others dropped, under WithUpdatedSince since, and created=true, the account's own, or owner={owner} under an owner scope, every open pull request in that owner's repositories, or review_requested=true under WithReviewRequested, whose condition drops a request the reviewer answered, or assigned=true under WithAssigned; before the first page, GET /api/v1/settings/api where the client read no max_response_items within the last minute; the route reads the issue indexer (routers/api/v1/repo/issue.go SearchIssues), so every page is Indexed; each row names its repository, whose id is RepoForgeID; X-Total-Count states the page's Total; under WithLastWords GET /api/v1/repos/{owner}/{repo}/issues/{index}/comments for each pull request with a comment, and the first page of GET /api/v1/repos/{owner}/{repo}/pulls/{index}/reviews, past it the last two, and /{id}/comments of each of the ten newest submitted ones with comments on code, whose replies stand nowhere else, 1 to 2 requests per page plus up to 14 per row
//	Forgejo  GET /api/v1/repos/issues/search with type=pulls and state=open or WithState's, closed for the merged ones with the others dropped, under WithUpdatedSince since, and created=true, the account's own, or owner={owner} under an owner scope, every open pull request in that owner's repositories, or review_requested=true under WithReviewRequested, whose condition drops a request the reviewer answered, or assigned=true under WithAssigned; before the first page, GET /api/v1/settings/api where the client read no max_response_items within the last minute; the route reads the issue indexer (routers/api/v1/repo/issue.go SearchIssues), so every page is Indexed; each row names its repository, whose id is RepoForgeID; X-Total-Count states the page's Total; under WithLastWords GET /api/v1/repos/{owner}/{repo}/issues/{index}/comments for each pull request with a comment, and the first page of GET /api/v1/repos/{owner}/{repo}/pulls/{index}/reviews, past it the last two, and /{id}/comments of each of the ten newest submitted ones with comments on code, whose replies stand nowhere else, 1 to 2 requests per page plus up to 14 per row
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	ListMyPRs:credential  GitHub graphql, estimate 9, 1 point; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1 (without WithOwner)
//	ListMyPRs:owner  GitHub graphql, estimate 9, 1 point; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1 (WithOwner naming a login with a character other than a digit)
//	ListMyPRs:digitowner  GitHub graphql, estimate 9, 1 point; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1 (WithOwner naming a login of digits alone)
//
// GitHub departs from the normalized contract:
//
//	Items[].Partial                                              differs in shape  forbidden with no verdict and no count on a row whose fold only FORBIDDEN errors reached, which GitHub answers a fine-grained token holding no Checks permission
//	Items[].PreparedAt                                           cannot supply     zero: the pull request record carries no prepared time
//	Items[].MergeAfter                                           cannot supply     zero: the pull request record carries no merge-after time
//	Items[].LatestBuildStartedAt, Items[].LatestBuildFinishedAt  cannot supply     zero: the pull request record carries no build time
//	Items[].FirstDeployedToProductionAt                          cannot supply     zero: the pull request record carries no deployment time
//	Items[].DueDate                                              cannot supply     zero: pull requests carry no due date
//	Total                                                        cannot supply     nil: the issueCount counts results the search's window does not serve past the 1,000th
//	error, owner unresolved                                      cannot supply     empty: an owner the search index holds no account for answers issueCount 0 and no error
//
// GitLab departs from the normalized contract:
//
//	Items[].ClosedAt                                             differs in shape  zero on a merged merge request: GitLab sets latest_closed_at on a close alone (app/services/merge_request_metrics_service.rb:16-22)
//	Items[].Action.ChecksPassing, Items[].Action.ChecksTotal     cannot supply     0: the head pipeline's status is one value with no check under it, so no count is read
//	Items[].Action.DirectMerge                                   cannot supply     SupportUnknown: the rows come from many projects, so the merge reads its own project and decides
//	Items[].Action.DirectCancel                                  cannot supply     SupportUnknown: the rows are read without their projects; the cancel sends nothing on gitlab.com, and elsewhere its own version and merge request reads decide
//	Total, under a user's owner scope                            cannot supply     nil: the walk reads one route per project and none states the user's total
//	Items[].BodyEditedAt                                         cannot supply     zero: the pull request record carries no edit time
//	Items[].PublishedAt                                          cannot supply     zero: the pull request record carries no publish time
//	Items[].LatestBuildStartedAt, Items[].LatestBuildFinishedAt  cannot supply     zero: the pull request record carries no build time
//	Items[].FirstDeployedToProductionAt                          cannot supply     zero: the pull request record carries no deployment time
//	Items[].DueDate                                              cannot supply     zero: pull requests carry no due date
//	Items[].Action.Checks                                        cannot supply     CheckUnknown: the list row carries no head pipeline
//	Items[].Action.Mergeable                                     cannot supply     SupportUnknown: the list row carries no mergeable
//	Items[].Action.Approvals, Items[].Action.ChangesRequested    cannot supply     CountUnknown: the row carries no reviews
//	Items[].Action.ChangesAtHead                                 cannot supply     SupportUnknown: the row carries no reviews
//	Items[].Action.MergeBlocked                                  differs in shape  the detailed_merge_status the merge request last stored, which a list read does not recheck (doc/api/merge_requests.md, single merge request response notes)
//	Items[].ReviewRequested                                      differs in shape  the token's user among the row's reviewers, which a list row names with no review state, so a reviewer who already reviewed still reads asked
//
// Gitea departs from the normalized contract:
//
//	Items[].AuthorKind, before 28                                                         cannot supply  AccountKindUnknown before 28, whose user record carries no type (modules/structs/user.go at v1.27.3); from 28 its type
//	Items[].BodyEditedAt                                                                  cannot supply  zero: the pull request record carries no edit time
//	Items[].PublishedAt                                                                   cannot supply  zero: the pull request record carries no publish time
//	Items[].PreparedAt                                                                    cannot supply  zero: the pull request record carries no prepared time
//	Items[].MergeAfter                                                                    cannot supply  zero: the pull request record carries no merge-after time
//	Items[].LatestBuildStartedAt, Items[].LatestBuildFinishedAt                           cannot supply  zero: the pull request record carries no build time
//	Items[].FirstDeployedToProductionAt                                                   cannot supply  zero: the pull request record carries no deployment time
//	Items[].HeadSHA, Items[].SourceBranch, Items[].SourceRepo, Items[].TargetBranch       cannot supply  empty: the issue search's row names no branch or head
//	Items[].Action.Checks, Items[].Action.ChecksPassing, Items[].Action.ChecksTotal       cannot supply  CheckUnknown with no count: the issue search's row names no head to fold
//	Items[].Action.Mergeable, Items[].Action.AutoMergeArmed, Items[].Action.MergeBlocked  cannot supply  unknown: the issue search's row carries no merge state
//	Items[].Action.Approvals, Items[].Action.ChangesRequested                             cannot supply  CountUnknown: the row carries no reviews
//	Items[].Action.ChangesAtHead                                                          cannot supply  SupportUnknown: the row carries no reviews
//	Items[].ReviewRequested                                                               cannot supply  false: the issue search's row names no requested reviewer, so only WithReviewRequested's rows read true
//
// Forgejo departs from the normalized contract:
//
//	Items[].AuthorKind                                                                    cannot supply  AccountKindUnknown: Forgejo 17's user record carries no type and no is_bot (modules/structs/user.go at v17.0.3); its bot mark where a later release sends one
//	Items[].BodyEditedAt                                                                  cannot supply  zero: the pull request record carries no edit time
//	Items[].PublishedAt                                                                   cannot supply  zero: the pull request record carries no publish time
//	Items[].PreparedAt                                                                    cannot supply  zero: the pull request record carries no prepared time
//	Items[].MergeAfter                                                                    cannot supply  zero: the pull request record carries no merge-after time
//	Items[].LatestBuildStartedAt, Items[].LatestBuildFinishedAt                           cannot supply  zero: the pull request record carries no build time
//	Items[].FirstDeployedToProductionAt                                                   cannot supply  zero: the pull request record carries no deployment time
//	Items[].HeadSHA, Items[].SourceBranch, Items[].SourceRepo, Items[].TargetBranch       cannot supply  empty: the issue search's row names no branch or head
//	Items[].Action.Checks, Items[].Action.ChecksPassing, Items[].Action.ChecksTotal       cannot supply  CheckUnknown with no count: the issue search's row names no head to fold
//	Items[].Action.Mergeable, Items[].Action.AutoMergeArmed, Items[].Action.MergeBlocked  cannot supply  unknown: the issue search's row carries no merge state
//	Items[].Action.Approvals, Items[].Action.ChangesRequested                             cannot supply  CountUnknown: the row carries no reviews
//	Items[].Action.ChangesAtHead                                                          cannot supply  SupportUnknown: the row carries no reviews
//	Items[].ReviewRequested                                                               cannot supply  false: the issue search's row names no requested reviewer, so only WithReviewRequested's rows read true
func (c *Client) ListMyPRs(ctx context.Context, opts ...ListOption) (Page[PullRequest], error) {
	v, err := c.d.listMyPRs(ctx, opts...)
	return v, c.errOf(err)
}
