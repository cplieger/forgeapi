package forgeapi

import (
	"context"
	"fmt"
	"time"
)

// MergeIntent is what the caller wants a merge to do to the history.
//
// Its zero value is a real request and not an unknown member: "merge as this
// repository is configured to" is what a caller asks most often.
type MergeIntent int

// The MergeIntent members. A family spelling beyond them travels in
// [MergeRequest.Strategy].
const (
	// IntentDefault merges as the repository is configured to: on GitLab
	// by the project's merge method and squash options, on Gitea and
	// Forgejo by the default merge style the repository record names and
	// allows, and on GitHub, which configures only allowed methods, by the
	// one method the record allows. A record that names no such style or
	// allows several methods is refused with [CodeStrategyRequired] before
	// any write, never merged by the forge's own default.
	IntentDefault MergeIntent = iota
	// IntentSquash asks for one commit.
	IntentSquash
	// IntentNoSquash asks for the branch's commits to survive.
	IntentNoSquash
)

// String returns the member's spelling: "default", "squash" or "no_squash".
func (m MergeIntent) String() string {
	return nameOf([]string{memberDefault, memberSquash, "no_squash"}, m)
}

var _ fmt.Stringer = MergeIntent(0)

// MergeRequest is one merge the person confirmed, as [Client.MergePR] sends
// it. RepoForgeID, HeadSHA and BaseRef are the values the confirmed row
// showed, never refilled from a later read: each is compared with what the
// call's own read finds before any write, and a zero or empty one is
// refused [CodeRequestInvalid] before any request.
type MergeRequest struct { //nolint:govet // fieldalignment: field order is the reading order this type documents, the confirmed facts first
	// RepoForgeID is the confirmed repository's forge id
	// ([Repository.ForgeID]). A repository at the address holding another
	// id answers [KindMoved] with [CodeRepoRefStale] and nothing written.
	RepoForgeID int64
	// HeadSHA is the head commit the person confirmed. A head that moved
	// since answers [MergeRefused] with [CodeStaleHead] before any write,
	// and the write pins it for the one round trip after the read.
	HeadSHA string
	// BaseRef is the branch the person confirmed the merge into. A pull
	// request since retargeted answers [MergeRefused] with
	// [CodeMergeTargetChanged] before any write.
	BaseRef string
	// Intent is the cross-forge intent; the zero value is [IntentDefault].
	Intent MergeIntent
	// Strategy is a family spelling from [RepoAffordances.MergeStrategies],
	// empty for Intent alone. A spelling outside the family's closed set is
	// refused [CodeStrategyNotAllowed] before any request; one the
	// repository disables comes back as the forge's own refusal.
	Strategy string
	// DeleteBranch asks the forge to delete the source branch after the
	// merge, on a forge whose merge takes it; elsewhere it is refused
	// [CodeRequestInvalid] before any request.
	DeleteBranch bool
	// AutoMerge asks the forge to merge once the pull request's
	// requirements pass, instead of now ([MergeArmed]).
	AutoMerge bool
	// ArmLatestHead says the person confirmed an arm that merges whatever
	// head passes its checks later. Where [FieldArmPinsHead] is not
	// [SupportYes], an AutoMerge request without it is refused
	// [CodeRequestInvalid] before any request, so the strict arm is never
	// sent to a scheduler that cannot keep it.
	ArmLatestHead bool
	// CommitTitle is the merge or squash commit's title, empty for the
	// forge's own. GitLab's merge takes one message, so there it is the
	// message's first line, a blank line before CommitMessage.
	CommitTitle string
	// CommitMessage is the merge or squash commit's message, empty for the
	// forge's own.
	CommitMessage string
	// CommitAuthorEmail is the email the merge commit is authored with,
	// empty for the account's own. Only GitHub's arm takes it; elsewhere it
	// is refused [CodeRequestInvalid] before any request, and on a GitHub
	// pull request that can merge now, which GitHub merges rather than arms,
	// it answers [MergeRefused] with that code before any write.
	CommitAuthorEmail string
	// ManualCommit is the commit a pull request was merged by outside the
	// forge, sent with the Gitea family's manually-merged strategy; any
	// other merge refuses it [CodeRequestInvalid] before any request.
	ManualCommit string
}

// MergeOutcomeState is what a merge did.
type MergeOutcomeState int

// The MergeOutcomeState members.
const (
	// MergeOutcomeUnknown is the zero value: a write may have taken effect
	// and no answer says whether, carried with [CodeOutcomeUnknown] in
	// [MergeOutcome.Refusal]. The caller reconciles by reading, never by
	// sending the merge again.
	MergeOutcomeUnknown MergeOutcomeState = iota
	// MergeMerged means the pull request is merged.
	MergeMerged
	// MergeAccepted means the forge accepted the merge and runs it in the
	// background; only github.com answers it, and [MergeOutcome.Ticket] is
	// the handle [Client.MergeResult] reads.
	MergeAccepted
	// MergeArmed means the forge set an auto-merge: it merges once the
	// requirements pass.
	MergeArmed
	// MergeRouted means the forge accepted the write and its answer showed
	// the pull request on its merge queue or train at that moment: a
	// historical observation, never current membership. The extension's
	// Status reads membership; the merge is never sent again on it.
	MergeRouted
	// MergeRefused means nothing merged, for the reason in
	// [MergeOutcome.Refusal].
	MergeRefused
)

// String returns the member's spelling: "unknown", "merged", "accepted",
// "armed", "routed" or "refused".
func (m MergeOutcomeState) String() string {
	return nameOf([]string{nameUnknown, memberMerged, "accepted", "armed", "routed", "refused"}, m)
}

var _ fmt.Stringer = MergeOutcomeState(0)

// MergeTicket is github.com's handle for one background merge. It is
// opaque and not a secret, bound to the connection's instance, the
// repository's forge id and the pull request, and it carries whether this
// call's own write minted it or it was adopted from an equivalent pending
// request, and when the library last saw the merge pending. A ticket is
// trusted only from the caller's own store: the caller keeps it with its
// pending action and polls that stored value.
type MergeTicket string

// MergeOutcome is what a merge answers. A merge answers an outcome rather
// than a bare error wherever the forge or the call's own read gave a
// verdict; the error return is a failure no verdict came from (a refused
// credential, a repository not visible, one that moved).
type MergeOutcome struct { //nolint:govet // fieldalignment: field order is the reading order this type documents, the outcome first
	// State is the outcome.
	State MergeOutcomeState
	// Refusal is set on [MergeRefused], and on [MergeOutcomeUnknown] with
	// [CodeOutcomeUnknown].
	Refusal *Error
	// Ticket is set on [MergeAccepted] where the answer named the
	// background merge's handle.
	Ticket MergeTicket
	// Attributed is true only where the forge's answer to this call's own
	// write says the merge ran or was accepted, and false on a merge found
	// already done, on an adopted ticket and on a state found by reading.
	Attributed bool
	// Followup is set where the write was accepted and its own answer
	// could not be read in full, or a read after it failed: State is what
	// the write's answer proved, and the caller reconciles by reading.
	Followup *Error
	// Observed is the pull request's state a follow-up read found, where
	// the outcome rests on one, as on a ticket whose result GitHub no
	// longer shows; [PRStateUnknown] elsewhere.
	Observed PRState
}

// MergePR merges one open pull request as req asks after reading its target in
// the call: the repository id, state, head and target branch are compared with
// req, and a queue, train or stack deciding the merge answers [MergeRefused]
// with [CodeQueueRequired] or [CodeStackRequired], naming the extension
// function, all before any write. The write takes one attempt, follows no
// redirect and pins the head, so a change after the read never merges other
// commits. Record the action before the call; reconcile by reading after it.
//
// Per forge:
//
//	GitHub   the MergeTarget document (MergeTargetEnterprise on GHES, without the stack selection no GHES schema defines): the repository's databaseId, nameWithOwner and allowed methods, the pull request's node id, state, headRefOid, baseRefName, mergeStateStatus, isMergeQueueEnabled and on github.com stackEntry; a databaseId other than RepoForgeID refused moved, repo_ref_stale, naming the confirmed id; another nameWithOwner refused moved with its new home from GET /repositories/{id} once; merged since answers merged, closed not_mergeable, a stack stack_required and a merge queue queue_required naming github/merge.Merge, a head other than HeadSHA stale_head, another base merge_target_changed, all before any write; IntentDefault sends the one method the repository allows, several or none refused strategy_required; on github.com PUT /repos/{owner}/{repo}/pulls/{number}/merge-async with sha, merge_method, merge_action default and bypass_rules false, 202 pending accepted with its ticket, 200 merged or enqueued, 409 adopted where the pending request's options match and merge_pending where they differ, 400 not_mergeable, 422 validation; on GHES PUT /repos/{owner}/{repo}/pulls/{number}/merge with sha and merge_method, sent only where mergeStateStatus is CLEAN, HAS_HOOKS or UNSTABLE, UNKNOWN refused not_mergeable and retryable, BLOCKED, BEHIND, DIRTY and DRAFT not_mergeable; under AutoMerge, where the pull request cannot merge now, the EnableAutoMerge document, enablePullRequestAutoMerge by pullRequestId with expectedHeadOid the head read; a write never follows a redirect; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 3 requests
//	GitLab   on self-managed GitLab GET /api/v4/metadata first, sent fresh before any other request whatever version is held, its version choosing the request, a refused or failed read answered before any write and held 10 minutes, during which the call sends nothing; gitlab.com sends none; GET /api/v4/projects/{project_id} by the confirmed RepoForgeID, a project at another path refused moved, repo_ref_stale, with its new home, then GET /api/v4/projects/{project_id}/merge_requests/{iid}; merge_trains_enabled true refused queue_required naming gitlab/merge.Merge, merged answers merged, another state not_mergeable, a sha other than HeadSHA stale_head, another target_branch merge_target_changed, a squash the merge request's flags would not apply strategy_not_allowed, all before any write; a merge now from 19.2 sent only where detailed_merge_status is mergeable, ci_still_running or ci_must_pass refused checks_pending, or already_armed where merge_when_pipeline_succeeds is set, and every other status not_mergeable; PUT /api/v4/projects/{project_id}/merge_requests/{iid}/merge with sha, should_remove_source_branch where DeleteBranch is set, merge_commit_message and squash_commit_message from CommitTitle, a blank line and CommitMessage, and auto_merge=true on a merge now from 19.2 and on an arm from 17.11, merge_when_pipeline_succeeds=true on an arm below 17.11; the merge request merged answers merged, open and set to merge armed, where the project read carried merge_trains_enabled on Enterprise Edition after GET /api/v4/projects/{project_id}/merge_trains/merge_requests/{iid}, a car answering routed; 405 and 422 not_mergeable, 409 stale_head (lib/api/merge_requests.rb:906-951 at v19.6.3-ee), 3 to 5 requests
//	Gitea    GET /api/v1/repos/{owner}/{repo}/pulls/{index}, its base.repo_id other than the confirmed RepoForgeID refused moved, repo_ref_stale, a repository answering from another address refused moved with its new home from GET /api/v1/repos/{owner}/{repo} once; merged answers merged, closed not_mergeable, a head.sha other than HeadSHA stale_head and another base.ref merge_target_changed, all before any write; at the default intent GET /api/v1/repos/{owner}/{repo} for its default_merge_style, one the repository does not allow refused strategy_required; POST /api/v1/repos/{owner}/{repo}/pulls/{index}/merge with Do, head_commit_id, MergeTitleField, MergeMessageField, MergeCommitID under manually-merged and delete_branch_after_merge, never force_merge, 200 merged, 409 head out of date stale_head, every other 405 and 409 not_mergeable with its message; under AutoMerge, which needs ArmLatestHead since the scheduled merge stores no head, only after that merge's 405 whose message is exactly "Not all required status checks successful", the pull request read once more and compared again, then the same route with merge_when_checks_succeed, 201 armed, and 409 armed with Attributed false only where its message is exactly "pull request is already scheduled to auto merge when checks succeed [pull_id: N]", a schedule standing that keeps the options it was set with, which may not be this call's, any other 409 not_mergeable (routers/api/v1/repo/pull.go MergePullRequest and models/pull/automerge.go at the pinned release); a 403 or 404 to a merge sent with delete_branch_after_merge outcome_unknown, since the handler answers them after its merge, 2 to 6 requests
//	Forgejo  GET /api/v1/repos/{owner}/{repo}/pulls/{index}, its base.repo_id other than the confirmed RepoForgeID refused moved, repo_ref_stale, a repository answering from another address refused moved with its new home from GET /api/v1/repos/{owner}/{repo} once; merged answers merged, closed not_mergeable, a head.sha other than HeadSHA stale_head and another base.ref merge_target_changed, all before any write; at the default intent GET /api/v1/repos/{owner}/{repo} for its default_merge_style, one the repository does not allow refused strategy_required; POST /api/v1/repos/{owner}/{repo}/pulls/{index}/merge with Do, head_commit_id, MergeTitleField, MergeMessageField, MergeCommitID under manually-merged and delete_branch_after_merge, never force_merge, 200 merged, 409 head out of date stale_head, every other 405 and 409 not_mergeable with its message; under AutoMerge, which needs ArmLatestHead since the scheduled merge stores no head, only after that merge's 405 whose message is exactly "not allowed to merge [reason: Not all required status checks successful]", the pull request read once more and compared again, then the same route with merge_when_checks_succeed, 201 armed, and 409 armed with Attributed false only where its message is exactly "pull request is already scheduled to auto merge when checks succeed [pull_id: N]", a schedule standing that keeps the options it was set with, which may not be this call's, any other 409 not_mergeable (routers/api/v1/repo/pull.go MergePullRequest and models/pull/automerge.go at the pinned release); a 403 or 404 to a merge sent with delete_branch_after_merge outcome_unknown, since the handler answers them after its merge, 2 to 6 requests
//
// Pools and prices, by the variant [Attempt.Variant] names:
//
//	MergePR  GitHub graphql, estimate 1, 1 point; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1
func (c *Client) MergePR(ctx context.Context, repo RepoRef, pr PRRef, req MergeRequest) (MergeOutcome, error) { //nolint:gocritic // hugeParam: the request by value is the published signature's own, as CreatePR takes its NewPullRequest
	if err := checkPRRef(pr); err != nil {
		return MergeOutcome{}, c.errOf(err)
	}
	if err := checkMergeRequest(&req); err != nil {
		return MergeOutcome{}, c.errOf(err)
	}
	v, err := c.d.mergePR(ctx, repo, pr, &req)
	return c.outcome(v), c.errOf(err)
}

// outcome is o with its errors stamped as [Client.errOf] stamps one.
func (c *Client) outcome(o MergeOutcome) MergeOutcome {
	anonymous := c.d.wire().Anonymous()
	if o.Refusal != nil {
		o.Refusal = o.Refusal.of(anonymous)
	}
	if o.Followup != nil {
		o.Followup = o.Followup.of(anonymous)
	}
	return o
}

// checkMergeRequest refuses a request missing what the person confirmed,
// or naming a head no path may carry.
func checkMergeRequest(req *MergeRequest) error {
	switch {
	case req.RepoForgeID <= 0:
		return localError(CodeRequestInvalid, "a merge names no confirmed repository id (MergeRequest.RepoForgeID)")
	case req.HeadSHA == "":
		return localError(CodeRequestInvalid, "a merge names no confirmed head commit (MergeRequest.HeadSHA)")
	case req.BaseRef == "":
		return localError(CodeRequestInvalid, "a merge names no confirmed target branch (MergeRequest.BaseRef)")
	case req.Intent < IntentDefault || req.Intent > IntentNoSquash:
		return localError(CodeRequestInvalid, "a merge names an intent outside MergeIntent")
	}
	return ValidateRef(req.HeadSHA)
}

// mergeInputs is which of a merge's optional inputs a product's merge
// takes.
type mergeInputs struct {
	deleteBranch, authorEmail, manualCommit bool
}

// refuseMergeInputs refuses an optional input the product's merge cannot
// take, and the strict arm on a product whose arm cannot keep a head pin.
func refuseMergeInputs(req *MergeRequest, takes mergeInputs, pins Support) error {
	switch {
	case req.DeleteBranch && !takes.deleteBranch:
		return localError(CodeRequestInvalid, "this forge's merge takes no branch deletion; its repository setting decides")
	case req.CommitAuthorEmail != "" && (!takes.authorEmail || !req.AutoMerge):
		return localError(CodeRequestInvalid, "only GitHub's auto-merge takes a commit author email")
	case req.ManualCommit != "" && !takes.manualCommit:
		return localError(CodeRequestInvalid, "a manual merge commit is taken only by the Gitea family's manually-merged strategy")
	case req.AutoMerge && !req.ArmLatestHead && pins != SupportYes:
		return localError(CodeRequestInvalid, "this forge's arm merges the latest commit once checks pass; confirm that and send ArmLatestHead")
	}
	return nil
}

// CancelRequest is the auto-merge cancel the person confirmed, as
// [Client.CancelAutoMerge] sends it. Each field is the value the confirmed
// row showed, compared with what the call's own read finds before any
// write, and a zero or empty one is refused [CodeRequestInvalid] before any
// request.
type CancelRequest struct {
	// HeadSHA is the head the row showed armed.
	HeadSHA string
	// BaseRef is the branch the row showed it merging into.
	BaseRef string
	// RepoForgeID is the confirmed repository's forge id.
	RepoForgeID int64
}

// checkCancelRequest refuses a cancel missing what the person confirmed.
func checkCancelRequest(req *CancelRequest) error {
	switch {
	case req.RepoForgeID <= 0:
		return localError(CodeRequestInvalid, "a cancel names no confirmed repository id (CancelRequest.RepoForgeID)")
	case req.HeadSHA == "":
		return localError(CodeRequestInvalid, "a cancel names no confirmed head commit (CancelRequest.HeadSHA)")
	case req.BaseRef == "":
		return localError(CodeRequestInvalid, "a cancel names no confirmed target branch (CancelRequest.BaseRef)")
	}
	return ValidateRef(req.HeadSHA)
}

// AutoMergeRequest is an armed auto-merge as the forge states it. Only
// GitHub states every field; a field another forge does not send is zero.
type AutoMergeRequest struct {
	// EnabledAt is when it was armed.
	EnabledAt time.Time
	// EnabledBy is the login of the account that armed it.
	EnabledBy string
	// Method is the merge method it will use, in the family's spelling.
	Method string
	// CommitTitle and CommitMessage are the merge commit's title and
	// message, empty for the forge's own.
	CommitTitle   string
	CommitMessage string
	// CommitAuthorEmail is the email the merge commit will be authored
	// with, empty for the arming account's own.
	CommitAuthorEmail string
}

// MergeStatus is one pull request's merge state, as [Client.MergeStatus]
// reads it to reconcile a merge, an arm or a cancel.
type MergeStatus struct { //nolint:govet // fieldalignment: field order is the reading order this type documents, the state first
	// State is open, closed or merged.
	State PRState
	// MergeCommit is the commit the merge made, empty before a merge.
	MergeCommit string
	// MergedBy is the login of the account that merged it, and
	// MergedByKind its kind; empty before a merge or where the forge names
	// none.
	MergedBy     string
	MergedByKind AccountKind
	// AutoMergeArmed is whether an auto-merge is armed, [SupportUnknown]
	// where the read cannot tell.
	AutoMergeArmed Support
	// AutoMerge is the armed auto-merge, nil where none is or the forge
	// states none.
	AutoMerge *AutoMergeRequest
	// WebURL is the pull request's page.
	WebURL string
	// Moved is set where the repository answered under another name, the
	// same repository by its forge id moved there.
	Moved *Move
}

// MergeResult reads a [MergeAccepted] merge's result by its ticket. A pending
// answer carries the ticket re-minted, which replaces the stored one; a ticket
// ends only at a terminal answer (merged, refused, routed or [CodeTicketExpired])
// and every error keeps it. Poll the ticket your own store holds for the
// action, never one a client handed back. An empty ticket is
// [CodeRequestInvalid], and one minted for another connection, repository or
// pull request [CodeCursorInvalid], before any request.
//
// Per forge:
//
//	GitHub   on github.com GET /repos/{owner}/{repo}/pulls/{number}/merge-async/{uuid}, whose pending answers accepted with the ticket re-minted, merged merged, failed refused merge_refused with GitHub's message, enqueued routed or, where the pull request has merged since, merged; a 404 reads the MergeState document: the repository's databaseId and nameWithOwner, the pull request's state, url, mergeCommit, mergedBy and autoMergeRequest with when, by whom, the method, headline, body and author email; a databaseId other than the confirmed one refused moved, repo_ref_stale, with no state; another nameWithOwner answers Moved with the new home from GET /repositories/{id} once, and answers merged where it merged, ticket_not_visible as Followup on accepted with the same ticket up to 24 hours after the ticket's last pending answer, ticket_expired past them; on GHES, which runs no merge in the background, any ticket refused cursor_invalid before any request, as is one minted for another connection, repository or pull request; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 4 requests
//	GitLab   no route: this product carries no such verb, so the call is refused; needs background_merge
//	Gitea    no route: this product carries no such verb, so the call is refused; needs background_merge
//	Forgejo  no route: this product carries no such verb, so the call is refused; needs background_merge
//
// Pools and prices, by the variant [Attempt.Variant] names:
//
//	MergeResult  GitHub core, estimate 1, 1 point
func (c *Client) MergeResult(ctx context.Context, repo RepoRef, pr PRRef, t MergeTicket) (MergeOutcome, error) {
	if err := checkPRRef(pr); err != nil {
		return MergeOutcome{}, c.errOf(err)
	}
	v, err := c.d.mergeResult(ctx, repo, pr, t)
	return c.outcome(v), c.errOf(err)
}

// MergeStatus reads one pull request's merge state, compared in the same
// read with repoForgeID, the repository the caller confirmed or recorded:
// another repository at the address answers [KindMoved] with
// [CodeRepoRefStale] and no state. A zero repoForgeID is refused
// [CodeRequestInvalid] before any request.
//
// Per forge:
//
//	GitHub   the MergeState document: the repository's databaseId and nameWithOwner, the pull request's state, url, mergeCommit, mergedBy and autoMergeRequest with when, by whom, the method, headline, body and author email; a databaseId other than the confirmed one refused moved, repo_ref_stale, with no state; another nameWithOwner answers Moved with the new home from GET /repositories/{id} once; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 3 requests
//	GitLab   GET /api/v4/projects/{project_id}/merge_requests/{iid} by the recorded project id, so a project now at the address is never read: its state, merge or squash commit, merge_user and merge_when_pipeline_succeeds; where the reference names another path, Moved with the project from GET /api/v4/projects/{project_id} once, 1 to 2 requests
//	Gitea    GET /api/v1/repos/{owner}/{repo}/pulls/{index}, whose merged, merge_commit_sha and merged_by it answers; base.repo_id other than the recorded id refused moved, repo_ref_stale, with no state; a repository answering from another address answers Moved with its new home from GET /api/v1/repos/{owner}/{repo} once, 1 to 2 requests
//	Forgejo  GET /api/v1/repos/{owner}/{repo}/pulls/{index}, whose merged, merge_commit_sha and merged_by it answers; base.repo_id other than the recorded id refused moved, repo_ref_stale, with no state; a repository answering from another address answers Moved with its new home from GET /api/v1/repos/{owner}/{repo} once, 1 to 2 requests
//
// Pools and prices, by the variant [Attempt.Variant] names:
//
//	MergeStatus  GitHub graphql, estimate 1, 1 point; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1
//
// GitLab departs from the normalized contract:
//
//	MergedByKind         cannot supply  AccountKindUnknown: merge_user is a UserBasic, which carries no bot flag (lib/api/entities/user_basic.rb)
//	AutoMerge.EnabledAt  cannot supply  zero: the record states who set the auto-merge (merge_user) and not when
//	AutoMerge.Method     cannot supply  empty: the project's merge method decides
//
// Gitea and Forgejo depart from the normalized contract:
//
//	AutoMergeArmed  cannot supply  SupportUnknown: no pull read answers a scheduled merge (routers/api/v1/repo/pull.go)
func (c *Client) MergeStatus(ctx context.Context, repo RepoRef, pr PRRef, repoForgeID int64) (MergeStatus, error) {
	if err := checkPRRef(pr); err != nil {
		return MergeStatus{}, c.errOf(err)
	}
	if repoForgeID <= 0 {
		return MergeStatus{}, c.errOf(localError(CodeRequestInvalid, "a merge status read names no confirmed repository id"))
	}
	v, err := c.d.mergeStatus(ctx, repo, pr, repoForgeID)
	return v, c.errOf(err)
}

// CancelAutoMerge cancels one pull request's armed auto-merge after reading its
// target as [Client.MergePR] does, refusing before any write a replaced
// repository, a moved head, a retarget, and a target a queue, train or stack
// decides, naming the extension function that cancels there. No armed
// auto-merge, or a pull request no longer open, answers nil with no write. The
// arm could be set again or the pull request retargeted between the read and
// the write, which no cancel route can guard.
//
// Per forge:
//
//	GitHub   the MergeTarget document (MergeTargetEnterprise on GHES), with the merge's compares: another repository id refused moved, a stack stack_required and a merge queue queue_required naming github/merge.CancelAutoMerge, a head other than HeadSHA stale_head, another base merge_target_changed, all before any write; a pull request merged, closed or with no autoMergeRequest answers nil with no write; else the DisableAutoMerge document, disablePullRequestAutoMerge by pullRequestId; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 3 requests
//	GitLab   on gitlab.com refused request_invalid before any request, as auto-merge on a project that can run a merge train is cancelled on GitLab's page; on self-managed GitLab GET /api/v4/metadata first, sent fresh before any other request whatever version is held, its version choosing the request, a refused or failed read answered before any write and held 10 minutes, during which the call sends nothing; gitlab.com sends none, an answer naming Enterprise Edition or no edition refused request_invalid; GET /api/v4/projects/{project_id} by the confirmed RepoForgeID, a project at another path refused moved, repo_ref_stale, with its new home, then GET /api/v4/projects/{project_id}/merge_requests/{iid}, a project read carrying merge_trains_enabled refused request_invalid, a merge request merged, closed or not set to merge answered nil, a sha other than HeadSHA stale_head and another target_branch merge_target_changed, all before any write; then POST /api/v4/projects/{project_id}/merge_requests/{iid}/cancel_auto_merge from 19.5, POST .../cancel_merge_when_pipeline_succeeds below it, a 409 answered nil (lib/api/merge_requests.rb:980-1030 at v19.6.3-ee), 0 to 4 requests
//	Gitea    GET /api/v1/repos/{owner}/{repo}/pulls/{index}, its base.repo_id other than the confirmed RepoForgeID refused moved, repo_ref_stale, a repository answering from another address refused moved with its new home from GET /api/v1/repos/{owner}/{repo} once; a pull request merged or closed answered nil, a head.sha other than HeadSHA stale_head and another base.ref merge_target_changed, all before any write; then DELETE /api/v1/repos/{owner}/{repo}/pulls/{index}/merge, an empty 204 answered nil, any other success outcome_unknown; a 404, which answers nothing scheduled and no such pull request alike, followed by the read once more, the confirmed repository answering nil and another or none moved, repo_ref_stale (routers/api/v1/repo/pull.go CancelScheduledAutoMerge at the pinned release), 2 to 4 requests
//	Forgejo  GET /api/v1/repos/{owner}/{repo}/pulls/{index}, its base.repo_id other than the confirmed RepoForgeID refused moved, repo_ref_stale, a repository answering from another address refused moved with its new home from GET /api/v1/repos/{owner}/{repo} once; a pull request merged or closed answered nil, a head.sha other than HeadSHA stale_head and another base.ref merge_target_changed, all before any write; then DELETE /api/v1/repos/{owner}/{repo}/pulls/{index}/merge, an empty 204 answered nil, any other success outcome_unknown; a 404, which answers nothing scheduled and no such pull request alike, followed by the read once more, the confirmed repository answering nil and another or none moved, repo_ref_stale (routers/api/v1/repo/pull.go CancelScheduledAutoMerge at the pinned release), 2 to 4 requests
//
// Pools and prices, by the variant [Attempt.Variant] names:
//
//	CancelAutoMerge  GitHub graphql, estimate 1, 1 point; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1
func (c *Client) CancelAutoMerge(ctx context.Context, repo RepoRef, pr PRRef, req CancelRequest) error {
	if err := checkPRRef(pr); err != nil {
		return c.errOf(err)
	}
	if err := checkCancelRequest(&req); err != nil {
		return c.errOf(err)
	}
	return c.errOf(c.d.cancelAutoMerge(ctx, repo, pr, &req))
}
