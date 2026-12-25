package forgeapi

import (
	"context"
	"strings"
	"time"
)

// NewPullRequest is the pull request [Client.CreatePR] opens.
type NewPullRequest struct { //nolint:govet // fieldalignment: field order is the reading order this type documents, the branches first
	// SourceBranch is the branch it merges, in the repository it is opened
	// in.
	SourceBranch string
	// TargetBranch is the branch it merges into.
	TargetBranch string
	// Title is its title, which every forge requires.
	Title string
	// Body is its description.
	Body string
	// Labels are the names of the labels it is opened with, on the terms of
	// [NewIssue.Labels].
	Labels []string
	// Draft opens it as a draft: GitHub's draft flag, the "Draft: " title
	// prefix GitLab reads a draft by, and the "WIP: " prefix of Gitea's and
	// Forgejo's default work-in-progress prefixes.
	Draft bool
	// DueDate is when it is due, zero for none. Only Gitea and Forgejo take
	// it, keeping the end of that day in the instance's time zone.
	DueDate time.Time
	// MergeAfter is the time before which it may not merge, zero for none.
	// Only GitLab takes it.
	MergeAfter time.Time
}

// The title prefixes a draft is opened with where the forge marks a draft
// by its title.
const (
	gitlabDraftPrefix = "Draft: "
	giteaDraftPrefix  = "WIP: "
)

// The spellings the pull request reads and writes share: a title key, the
// draft member and variable, and GitLab's iid variable.
const (
	keyTitle    = "title"
	memberDraft = "draft"
	varIID      = "iid"
	// varProjectPath is GitLab's merge request mutations' project argument.
	varProjectPath = "projectPath"
)

// prInputs is which of the pull request inputs only some forges take one
// forge takes.
type prInputs struct {
	dueDate, mergeAfter bool
}

// checkNewPR refuses a pull request no forge opens: an empty title or
// branch, a label name [checkNewIssue] refuses, and an input takes leaves
// out.
func checkNewPR(req *NewPullRequest, takes prInputs) error {
	switch {
	case strings.TrimSpace(req.SourceBranch) == "" || strings.TrimSpace(req.TargetBranch) == "":
		return localError(CodeRequestInvalid, "the pull request names no source or no target branch, which every forge requires")
	case !req.DueDate.IsZero() && !takes.dueDate:
		return localError(CodeRequestInvalid, "this forge's pull requests carry no due date")
	case !req.MergeAfter.IsZero() && !takes.mergeAfter:
		return localError(CodeRequestInvalid, "this forge's pull requests carry no merge-after time")
	}
	if err := ValidateRef(req.SourceBranch); err != nil {
		return err
	}
	if err := ValidateRef(req.TargetBranch); err != nil {
		return err
	}
	return checkNewIssue(&NewIssue{Title: req.Title, Labels: req.Labels})
}

// writtenPull is the pull request a write's own answer carries: the forge's
// mergeability check is asynchronous and a write re-queues it, so whatever
// the record states of it is the check's instant and answers unknown.
func writtenPull(item *PullRequest) PullRequest {
	item.Action.Mergeable, item.Action.MergeBlocked = SupportUnknown, MergeBlockUnknown
	return *item
}

// CreatePR opens a pull request from req.SourceBranch into req.TargetBranch
// and answers it as created. An empty title or branch, or an input the forge
// does not take, is refused [CodeRequestInvalid] before any request. One
// created without a label named carries [PullRequest.Partial] marked
// [PartialLabelsNotApplied], also answered beside the error where a separate
// label write failed; it exists, and a retry opens a second one.
//
// Per forge:
//
//	GitHub   POST /repos/{owner}/{repo}/pulls with title, body, head, base and draft; for labels, which that route takes none of, then POST /repos/{owner}/{repo}/issues/{number}/labels by name on the created number, which creates a label the repository lacks and answers every label the pull request then holds, a failure of it answered beside the created pull request; a due date or a merge-after time refused before any request; the answer's base names the repository's id, a record naming none refused answer_mismatch; a repository that moved answers its redirect, which a write never follows, so nothing is written; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 3 requests
//	GitLab   POST /api/v4/projects/{id}/merge_requests with title, description, source_branch, target_branch, labels by name, which creates a project label for a name the project lacks, and merge_after, a draft opened under the Draft: title prefix GitLab reads a draft by (app/models/merge_request.rb:998-1023), since the route takes no draft flag; a due date refused before any request; a project that moved answers its old path 405, refused repo_ref_stale with nothing written, 1 request
//	Gitea    POST /api/v1/repos/{owner}/{repo}/pulls with head, base, title, body, due_date and labels by id, a draft opened under the WIP: title prefix, Gitea's and Forgejo's default work-in-progress marker (modules/setting/repository.go:229 at v1.27.3), since the route takes no draft flag; for labels, first one page of GET /api/v1/repos/{owner}/{repo}/labels at the instance's max_response_items and, for a name it lacks, the same page of GET /api/v1/orgs/{org}/labels, each name resolved to its id, a name neither holds refused validation, or label_page_truncated where a page came back full; GET /api/v1/settings/api first where the client holds no max_response_items; where the repository moved, the 301 its labels read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once, refused repo_ref_stale with its new home and nothing written; a merge-after time refused before any request; the answer's base names the repository's id, a record naming none refused answer_mismatch, 1 to 5 requests
//	Forgejo  POST /api/v1/repos/{owner}/{repo}/pulls with head, base, title, body, due_date and labels by id, a draft opened under the WIP: title prefix, Gitea's and Forgejo's default work-in-progress marker (modules/setting/repository.go:229 at v1.27.3), since the route takes no draft flag; for labels, first one page of GET /api/v1/repos/{owner}/{repo}/labels at the instance's max_response_items and, for a name it lacks, the same page of GET /api/v1/orgs/{org}/labels, each name resolved to its id, a name neither holds refused validation, or label_page_truncated where a page came back full; GET /api/v1/settings/api first where the client holds no max_response_items; where the repository moved, the 301 its labels read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once, refused repo_ref_stale with its new home and nothing written; a merge-after time refused before any request; the answer's base names the repository's id, a record naming none refused answer_mismatch, 1 to 5 requests
//
// Pools and prices, by the variant [Attempt.Variant] names:
//
//	CreatePR:nolabels  GitHub core, estimate 1, 5 points; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1 (with no Labels)
//	CreatePR:labels  GitHub core, estimate 1, 5 points; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1 (with Labels)
//
// GitHub departs from the normalized contract:
//
//	Action.Mergeable                                         cannot supply  SupportUnknown: the forge checks mergeability apart from the write, which queues the check again, so the record states the check's instant
//	Action.MergeBlocked                                      cannot supply  MergeBlockUnknown: the forge checks mergeability apart from the write, which queues the check again
//	ReviewRequested                                          cannot supply  false: a write's answer is not read for the account's review request; ReadPR reads it
//	Action.Approvals, Action.ChangesRequested                cannot supply  CountUnknown: the record carries no reviews
//	Action.Checks, Action.ChecksPassing, Action.ChecksTotal  cannot supply  CheckUnknown with no count: the pull request record carries no check rollup
//	Action.DirectMerge, Action.DirectCancel                  cannot supply  SupportUnknown: the pull request record carries no merge queue or stack
//	PreparedAt                                               cannot supply  zero: the pull request record carries no prepared time
//	MergeAfter                                               cannot supply  zero: the pull request record carries no merge-after time
//	LatestBuildStartedAt, LatestBuildFinishedAt              cannot supply  zero: the pull request record carries no build time
//	FirstDeployedToProductionAt                              cannot supply  zero: the pull request record carries no deployment time
//	DueDate                                                  cannot supply  zero: pull requests carry no due date
//	BodyEditedAt                                             cannot supply  zero: the pull request record carries no edit time, which the GraphQL PullRequest's lastEditedAt holds
//	PublishedAt                                              cannot supply  zero: the pull request record carries no publish time, which the GraphQL PullRequest's publishedAt holds
//
// GitLab departs from the normalized contract:
//
//	Action.Mergeable                                         cannot supply     SupportUnknown: the forge checks mergeability apart from the write, which queues the check again, so the record states the check's instant
//	Action.MergeBlocked                                      cannot supply     MergeBlockUnknown: the forge checks mergeability apart from the write, which queues the check again
//	ReviewRequested                                          cannot supply     false: a write's answer is not read for the account's review request; ReadPR reads it
//	Action.Approvals, Action.ChangesRequested                cannot supply     CountUnknown: the record carries no reviews
//	Action.Checks, Action.ChecksPassing, Action.ChecksTotal  cannot supply     CheckUnknown with no count: the write answers no head pipeline on a merge request it just changed, and its status is no fold
//	Action.DirectMerge, Action.DirectCancel                  cannot supply     SupportUnknown: the merge request carries no merge train setting, which the project read holds
//	BodyEditedAt                                             cannot supply     zero: the pull request record carries no edit time
//	PublishedAt                                              cannot supply     zero: the pull request record carries no publish time
//	DueDate                                                  cannot supply     zero: pull requests carry no due date
//	ClosedAt                                                 differs in shape  zero on a merged merge request: GitLab sets closed_at on a close alone (app/services/merge_request_metrics_service.rb:16-22)
//	Labels[].Color                                           cannot supply     empty: the write answers its labels as names (lib/api/entities/merge_request_basic.rb)
//	Labels[].Description                                     cannot supply     empty: the write answers its labels as names
//	Reviewers                                                cannot supply     empty: the record names its reviewers with no review state, so who still has to review is not told; ReadPR reads it
//
// Gitea departs from the normalized contract:
//
//	AuthorKind, before 28                                    cannot supply  AccountKindUnknown before 28, whose user record carries no type (modules/structs/user.go at v1.27.3); from 28 its type
//	Action.Mergeable                                         cannot supply  SupportUnknown: the forge checks mergeability apart from the write, which queues the check again, so the record states the check's instant
//	Action.MergeBlocked                                      cannot supply  MergeBlockUnknown: the forge checks mergeability apart from the write, which queues the check again
//	ReviewRequested                                          cannot supply  false: a write's answer is not read for the account's review request; ReadPR reads it
//	Action.Approvals, Action.ChangesRequested                cannot supply  CountUnknown: the record carries no reviews
//	Action.Checks, Action.ChecksPassing, Action.ChecksTotal  cannot supply  CheckUnknown with no count: the pull record carries no status
//	BodyEditedAt                                             cannot supply  zero: the pull request record carries no edit time
//	PublishedAt                                              cannot supply  zero: the pull request record carries no publish time
//	PreparedAt                                               cannot supply  zero: the pull request record carries no prepared time
//	MergeAfter                                               cannot supply  zero: the pull request record carries no merge-after time
//	LatestBuildStartedAt, LatestBuildFinishedAt              cannot supply  zero: the pull request record carries no build time
//	FirstDeployedToProductionAt                              cannot supply  zero: the pull request record carries no deployment time
//	Action.AutoMergeArmed                                    cannot supply  SupportUnknown: no pull record answers a scheduled merge (routers/api/v1/repo/pull.go)
//
// Forgejo departs from the normalized contract:
//
//	AuthorKind                                               cannot supply  AccountKindUnknown: Forgejo 17's user record carries no type and no is_bot (modules/structs/user.go at v17.0.3); its bot mark where a later release sends one
//	Action.Mergeable                                         cannot supply  SupportUnknown: the forge checks mergeability apart from the write, which queues the check again, so the record states the check's instant
//	Action.MergeBlocked                                      cannot supply  MergeBlockUnknown: the forge checks mergeability apart from the write, which queues the check again
//	ReviewRequested                                          cannot supply  false: a write's answer is not read for the account's review request; ReadPR reads it
//	Action.Approvals, Action.ChangesRequested                cannot supply  CountUnknown: the record carries no reviews
//	Action.Checks, Action.ChecksPassing, Action.ChecksTotal  cannot supply  CheckUnknown with no count: the pull record carries no status
//	BodyEditedAt                                             cannot supply  zero: the pull request record carries no edit time
//	PublishedAt                                              cannot supply  zero: the pull request record carries no publish time
//	PreparedAt                                               cannot supply  zero: the pull request record carries no prepared time
//	MergeAfter                                               cannot supply  zero: the pull request record carries no merge-after time
//	LatestBuildStartedAt, LatestBuildFinishedAt              cannot supply  zero: the pull request record carries no build time
//	FirstDeployedToProductionAt                              cannot supply  zero: the pull request record carries no deployment time
//	Action.AutoMergeArmed                                    cannot supply  SupportUnknown: no pull record answers a scheduled merge (routers/api/v1/repo/pull.go)
func (c *Client) CreatePR(ctx context.Context, repo RepoRef, req NewPullRequest) (PullRequest, error) { //nolint:gocritic // hugeParam: the request by value is the published signature's own, as CreateIssue takes its NewIssue
	v, err := c.d.createPR(ctx, repo, &req)
	if err != nil {
		return v, c.errOf(err)
	}
	v.Partial = labelsNotApplied(req.Labels, v.Labels)
	return v, nil
}

// ClosePR closes one pull request without merging it and answers it closed.
// Closing a closed pull request is no error.
//
// Per forge:
//
//	GitHub   PATCH /repos/{owner}/{repo}/pulls/{number} with state=closed; the answer's base names the repository's id, a record naming none refused answer_mismatch; a repository that moved answers its redirect, which a write never follows, so nothing is written; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   PUT /api/v4/projects/{id}/merge_requests/{iid} with state_event=close; a project that moved answers its old path 405, refused repo_ref_stale with nothing written, 1 request
//	Gitea    PATCH /api/v1/repos/{owner}/{repo}/pulls/{index} with state=closed; the answer's base names the repository's id, a record naming none refused answer_mismatch; a repository that moved answers its 301, which a write never follows, so nothing is written, 1 request
//	Forgejo  PATCH /api/v1/repos/{owner}/{repo}/pulls/{index} with state=closed; the answer's base names the repository's id, a record naming none refused answer_mismatch; a repository that moved answers its 301, which a write never follows, so nothing is written, 1 request
//
// Pools and prices, by the variant [Attempt.Variant] names:
//
//	ClosePR  GitHub core, estimate 1, 5 points; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1
//
// GitHub departs from the normalized contract:
//
//	Action.Mergeable                                         cannot supply  SupportUnknown: the forge checks mergeability apart from the write, which queues the check again, so the record states the check's instant
//	Action.MergeBlocked                                      cannot supply  MergeBlockUnknown: the forge checks mergeability apart from the write, which queues the check again
//	ReviewRequested                                          cannot supply  false: a write's answer is not read for the account's review request; ReadPR reads it
//	Action.Approvals, Action.ChangesRequested                cannot supply  CountUnknown: the record carries no reviews
//	Action.Checks, Action.ChecksPassing, Action.ChecksTotal  cannot supply  CheckUnknown with no count: the pull request record carries no check rollup
//	Action.DirectMerge, Action.DirectCancel                  cannot supply  SupportUnknown: the pull request record carries no merge queue or stack
//	PreparedAt                                               cannot supply  zero: the pull request record carries no prepared time
//	MergeAfter                                               cannot supply  zero: the pull request record carries no merge-after time
//	LatestBuildStartedAt, LatestBuildFinishedAt              cannot supply  zero: the pull request record carries no build time
//	FirstDeployedToProductionAt                              cannot supply  zero: the pull request record carries no deployment time
//	DueDate                                                  cannot supply  zero: pull requests carry no due date
//	BodyEditedAt                                             cannot supply  zero: the pull request record carries no edit time, which the GraphQL PullRequest's lastEditedAt holds
//	PublishedAt                                              cannot supply  zero: the pull request record carries no publish time, which the GraphQL PullRequest's publishedAt holds
//
// GitLab departs from the normalized contract:
//
//	Action.Mergeable                                         cannot supply     SupportUnknown: the forge checks mergeability apart from the write, which queues the check again, so the record states the check's instant
//	Action.MergeBlocked                                      cannot supply     MergeBlockUnknown: the forge checks mergeability apart from the write, which queues the check again
//	ReviewRequested                                          cannot supply     false: a write's answer is not read for the account's review request; ReadPR reads it
//	Action.Approvals, Action.ChangesRequested                cannot supply     CountUnknown: the record carries no reviews
//	Action.Checks, Action.ChecksPassing, Action.ChecksTotal  cannot supply     CheckUnknown with no count: the write answers no head pipeline on a merge request it just changed, and its status is no fold
//	Action.DirectMerge, Action.DirectCancel                  cannot supply     SupportUnknown: the merge request carries no merge train setting, which the project read holds
//	BodyEditedAt                                             cannot supply     zero: the pull request record carries no edit time
//	PublishedAt                                              cannot supply     zero: the pull request record carries no publish time
//	DueDate                                                  cannot supply     zero: pull requests carry no due date
//	ClosedAt                                                 differs in shape  zero on a merged merge request: GitLab sets closed_at on a close alone (app/services/merge_request_metrics_service.rb:16-22)
//	Labels[].Color                                           cannot supply     empty: the write answers its labels as names (lib/api/entities/merge_request_basic.rb)
//	Labels[].Description                                     cannot supply     empty: the write answers its labels as names
//	Reviewers                                                cannot supply     empty: the record names its reviewers with no review state, so who still has to review is not told; ReadPR reads it
//
// Gitea departs from the normalized contract:
//
//	AuthorKind, before 28                                    cannot supply  AccountKindUnknown before 28, whose user record carries no type (modules/structs/user.go at v1.27.3); from 28 its type
//	Action.Mergeable                                         cannot supply  SupportUnknown: the forge checks mergeability apart from the write, which queues the check again, so the record states the check's instant
//	Action.MergeBlocked                                      cannot supply  MergeBlockUnknown: the forge checks mergeability apart from the write, which queues the check again
//	ReviewRequested                                          cannot supply  false: a write's answer is not read for the account's review request; ReadPR reads it
//	Action.Approvals, Action.ChangesRequested                cannot supply  CountUnknown: the record carries no reviews
//	Action.Checks, Action.ChecksPassing, Action.ChecksTotal  cannot supply  CheckUnknown with no count: the pull record carries no status
//	BodyEditedAt                                             cannot supply  zero: the pull request record carries no edit time
//	PublishedAt                                              cannot supply  zero: the pull request record carries no publish time
//	PreparedAt                                               cannot supply  zero: the pull request record carries no prepared time
//	MergeAfter                                               cannot supply  zero: the pull request record carries no merge-after time
//	LatestBuildStartedAt, LatestBuildFinishedAt              cannot supply  zero: the pull request record carries no build time
//	FirstDeployedToProductionAt                              cannot supply  zero: the pull request record carries no deployment time
//	Action.AutoMergeArmed                                    cannot supply  SupportUnknown: no pull record answers a scheduled merge (routers/api/v1/repo/pull.go)
//
// Forgejo departs from the normalized contract:
//
//	AuthorKind                                               cannot supply  AccountKindUnknown: Forgejo 17's user record carries no type and no is_bot (modules/structs/user.go at v17.0.3); its bot mark where a later release sends one
//	Action.Mergeable                                         cannot supply  SupportUnknown: the forge checks mergeability apart from the write, which queues the check again, so the record states the check's instant
//	Action.MergeBlocked                                      cannot supply  MergeBlockUnknown: the forge checks mergeability apart from the write, which queues the check again
//	ReviewRequested                                          cannot supply  false: a write's answer is not read for the account's review request; ReadPR reads it
//	Action.Approvals, Action.ChangesRequested                cannot supply  CountUnknown: the record carries no reviews
//	Action.Checks, Action.ChecksPassing, Action.ChecksTotal  cannot supply  CheckUnknown with no count: the pull record carries no status
//	BodyEditedAt                                             cannot supply  zero: the pull request record carries no edit time
//	PublishedAt                                              cannot supply  zero: the pull request record carries no publish time
//	PreparedAt                                               cannot supply  zero: the pull request record carries no prepared time
//	MergeAfter                                               cannot supply  zero: the pull request record carries no merge-after time
//	LatestBuildStartedAt, LatestBuildFinishedAt              cannot supply  zero: the pull request record carries no build time
//	FirstDeployedToProductionAt                              cannot supply  zero: the pull request record carries no deployment time
//	Action.AutoMergeArmed                                    cannot supply  SupportUnknown: no pull record answers a scheduled merge (routers/api/v1/repo/pull.go)
func (c *Client) ClosePR(ctx context.Context, repo RepoRef, pr PRRef) (PullRequest, error) {
	v, err := c.d.closePR(ctx, repo, pr)
	return v, c.errOf(err)
}

// ReopenPR opens one closed pull request again and answers it open.
// Reopening an open pull request is no error; a merged one cannot reopen.
//
// Per forge:
//
//	GitHub   PATCH /repos/{owner}/{repo}/pulls/{number} with state=open; the answer's base names the repository's id, a record naming none refused answer_mismatch; a repository that moved answers its redirect, which a write never follows, so nothing is written; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   PUT /api/v4/projects/{id}/merge_requests/{iid} with state_event=reopen; a project that moved answers its old path 405, refused repo_ref_stale with nothing written, 1 request
//	Gitea    PATCH /api/v1/repos/{owner}/{repo}/pulls/{index} with state=open; the answer's base names the repository's id, a record naming none refused answer_mismatch; a repository that moved answers its 301, which a write never follows, so nothing is written, 1 request
//	Forgejo  PATCH /api/v1/repos/{owner}/{repo}/pulls/{index} with state=open; the answer's base names the repository's id, a record naming none refused answer_mismatch; a repository that moved answers its 301, which a write never follows, so nothing is written, 1 request
//
// Pools and prices, by the variant [Attempt.Variant] names:
//
//	ReopenPR  GitHub core, estimate 1, 5 points; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1
//
// GitHub departs from the normalized contract:
//
//	Action.Mergeable                                         cannot supply  SupportUnknown: the forge checks mergeability apart from the write, which queues the check again, so the record states the check's instant
//	Action.MergeBlocked                                      cannot supply  MergeBlockUnknown: the forge checks mergeability apart from the write, which queues the check again
//	ReviewRequested                                          cannot supply  false: a write's answer is not read for the account's review request; ReadPR reads it
//	Action.Approvals, Action.ChangesRequested                cannot supply  CountUnknown: the record carries no reviews
//	Action.Checks, Action.ChecksPassing, Action.ChecksTotal  cannot supply  CheckUnknown with no count: the pull request record carries no check rollup
//	Action.DirectMerge, Action.DirectCancel                  cannot supply  SupportUnknown: the pull request record carries no merge queue or stack
//	PreparedAt                                               cannot supply  zero: the pull request record carries no prepared time
//	MergeAfter                                               cannot supply  zero: the pull request record carries no merge-after time
//	LatestBuildStartedAt, LatestBuildFinishedAt              cannot supply  zero: the pull request record carries no build time
//	FirstDeployedToProductionAt                              cannot supply  zero: the pull request record carries no deployment time
//	DueDate                                                  cannot supply  zero: pull requests carry no due date
//	BodyEditedAt                                             cannot supply  zero: the pull request record carries no edit time, which the GraphQL PullRequest's lastEditedAt holds
//	PublishedAt                                              cannot supply  zero: the pull request record carries no publish time, which the GraphQL PullRequest's publishedAt holds
//
// GitLab departs from the normalized contract:
//
//	Action.Mergeable                                         cannot supply     SupportUnknown: the forge checks mergeability apart from the write, which queues the check again, so the record states the check's instant
//	Action.MergeBlocked                                      cannot supply     MergeBlockUnknown: the forge checks mergeability apart from the write, which queues the check again
//	ReviewRequested                                          cannot supply     false: a write's answer is not read for the account's review request; ReadPR reads it
//	Action.Approvals, Action.ChangesRequested                cannot supply     CountUnknown: the record carries no reviews
//	Action.Checks, Action.ChecksPassing, Action.ChecksTotal  cannot supply     CheckUnknown with no count: the write answers no head pipeline on a merge request it just changed, and its status is no fold
//	Action.DirectMerge, Action.DirectCancel                  cannot supply     SupportUnknown: the merge request carries no merge train setting, which the project read holds
//	BodyEditedAt                                             cannot supply     zero: the pull request record carries no edit time
//	PublishedAt                                              cannot supply     zero: the pull request record carries no publish time
//	DueDate                                                  cannot supply     zero: pull requests carry no due date
//	ClosedAt                                                 differs in shape  zero on a merged merge request: GitLab sets closed_at on a close alone (app/services/merge_request_metrics_service.rb:16-22)
//	Labels[].Color                                           cannot supply     empty: the write answers its labels as names (lib/api/entities/merge_request_basic.rb)
//	Labels[].Description                                     cannot supply     empty: the write answers its labels as names
//	Reviewers                                                cannot supply     empty: the record names its reviewers with no review state, so who still has to review is not told; ReadPR reads it
//
// Gitea departs from the normalized contract:
//
//	AuthorKind, before 28                                    cannot supply  AccountKindUnknown before 28, whose user record carries no type (modules/structs/user.go at v1.27.3); from 28 its type
//	Action.Mergeable                                         cannot supply  SupportUnknown: the forge checks mergeability apart from the write, which queues the check again, so the record states the check's instant
//	Action.MergeBlocked                                      cannot supply  MergeBlockUnknown: the forge checks mergeability apart from the write, which queues the check again
//	ReviewRequested                                          cannot supply  false: a write's answer is not read for the account's review request; ReadPR reads it
//	Action.Approvals, Action.ChangesRequested                cannot supply  CountUnknown: the record carries no reviews
//	Action.Checks, Action.ChecksPassing, Action.ChecksTotal  cannot supply  CheckUnknown with no count: the pull record carries no status
//	BodyEditedAt                                             cannot supply  zero: the pull request record carries no edit time
//	PublishedAt                                              cannot supply  zero: the pull request record carries no publish time
//	PreparedAt                                               cannot supply  zero: the pull request record carries no prepared time
//	MergeAfter                                               cannot supply  zero: the pull request record carries no merge-after time
//	LatestBuildStartedAt, LatestBuildFinishedAt              cannot supply  zero: the pull request record carries no build time
//	FirstDeployedToProductionAt                              cannot supply  zero: the pull request record carries no deployment time
//	Action.AutoMergeArmed                                    cannot supply  SupportUnknown: no pull record answers a scheduled merge (routers/api/v1/repo/pull.go)
//
// Forgejo departs from the normalized contract:
//
//	AuthorKind                                               cannot supply  AccountKindUnknown: Forgejo 17's user record carries no type and no is_bot (modules/structs/user.go at v17.0.3); its bot mark where a later release sends one
//	Action.Mergeable                                         cannot supply  SupportUnknown: the forge checks mergeability apart from the write, which queues the check again, so the record states the check's instant
//	Action.MergeBlocked                                      cannot supply  MergeBlockUnknown: the forge checks mergeability apart from the write, which queues the check again
//	ReviewRequested                                          cannot supply  false: a write's answer is not read for the account's review request; ReadPR reads it
//	Action.Approvals, Action.ChangesRequested                cannot supply  CountUnknown: the record carries no reviews
//	Action.Checks, Action.ChecksPassing, Action.ChecksTotal  cannot supply  CheckUnknown with no count: the pull record carries no status
//	BodyEditedAt                                             cannot supply  zero: the pull request record carries no edit time
//	PublishedAt                                              cannot supply  zero: the pull request record carries no publish time
//	PreparedAt                                               cannot supply  zero: the pull request record carries no prepared time
//	MergeAfter                                               cannot supply  zero: the pull request record carries no merge-after time
//	LatestBuildStartedAt, LatestBuildFinishedAt              cannot supply  zero: the pull request record carries no build time
//	FirstDeployedToProductionAt                              cannot supply  zero: the pull request record carries no deployment time
//	Action.AutoMergeArmed                                    cannot supply  SupportUnknown: no pull record answers a scheduled merge (routers/api/v1/repo/pull.go)
func (c *Client) ReopenPR(ctx context.Context, repo RepoRef, pr PRRef) (PullRequest, error) {
	v, err := c.d.reopenPR(ctx, repo, pr)
	return v, c.errOf(err)
}

// RerunFailedChecks starts again the first run on a pull request's head,
// headSHA or its current head where empty, that failed or was cancelled,
// whatever its event. Refused before any write: a headSHA no run carries, or
// past on GitLab, [CodeStaleHead]; nothing failed [CodeRunNotFailed]; runs
// filling every page read [CodeRunPageTruncated]; and where the forge's block
// needs it, a [CapRerunChecks] verdict short of yes [CodeCapabilityUnsupported].
//
// Per forge:
//
//	GitHub   without a pinned head, GET /repos/{owner}/{repo}/pulls/{number} for the head it carries now, a record carrying none refused missing_sha; then GET /repos/{owner}/{repo}/actions/runs with head_sha and per_page=100, the first run on the head that failed or was cancelled, whatever its event or pull request, at most 3 pages, a full last page with none refused run_page_truncated, a pinned head no run carries stale_head and a head with no such run run_not_failed, each before any write; then POST /repos/{owner}/{repo}/actions/runs/{run}/rerun-failed-jobs; where the repository moved, the redirect a read answers, followed, then GET /repositories/{id} once, refused repo_ref_stale with its new home and nothing written; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 6 requests
//	GitLab   the RerunHead document, project(fullPath).mergeRequest(iid) with its diffHeadSha and the headPipeline GitLab matches to it, a merged-results pipeline or a fork's included, which a pipeline list filtered by the head finds neither of; a head other than the pinned one refused stale_head, and no head pipeline, or one that did not fail and was not canceled, run_not_failed, each before any write; then POST /api/v4/projects/{id}/pipelines/{run}/retry in the project holding the pipeline, 1 to 2 requests; needs rerun_checks
//	Gitea    the re-run verb the version serves, settled before any other request; GET /api/v1/settings/api where the client holds no max_response_items; without a pinned head, GET /api/v1/repos/{owner}/{repo}/pulls/{index} for the head it carries now, a record carrying none refused missing_sha; then GET /api/v1/repos/{owner}/{repo}/actions/runs with head_sha at the instance's max_response_items, the first run on the head that failed or was cancelled, whatever its event or pull request, at most 3 pages, a full last page with none refused run_page_truncated, a pinned head no run carries stale_head and a head with no such run run_not_failed, each before any write; then POST /api/v1/repos/{owner}/{repo}/actions/runs/{run}/rerun-failed-jobs, served from 1.26 as the version answers, a recognized build past a release's tag checked against that release; refused before any request where the connection holds no version or one it cannot place, such as an unreleased build of that release; GET /api/v1/version is read first where the connection holds no version answer or its answer has lapsed, a version after a day and a refusal or failure after 10 minutes; where the repository moved, the 301 a read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once, refused repo_ref_stale with its new home and nothing written, 1 to 8 requests; needs rerun_checks
//	Forgejo  the re-run verb the version serves, settled before any other request; GET /api/v1/settings/api where the client holds no max_response_items; without a pinned head, GET /api/v1/repos/{owner}/{repo}/pulls/{index} for the head it carries now, a record carrying none refused missing_sha; then GET /api/v1/repos/{owner}/{repo}/actions/runs with head_sha at the instance's max_response_items, the first run on the head that failed or was cancelled, whatever its event or pull request, at most 3 pages, a full last page with none refused run_page_truncated, a pinned head no run carries stale_head and a head with no such run run_not_failed, each before any write; then POST /api/v1/repos/{owner}/{repo}/actions/runs/{run}/rerun, served from 17 as the version answers, a recognized build past a release's tag checked against that release; refused before any request where the connection holds no version or one it cannot place, such as an unreleased build of that release; GET /api/v1/version is read first where the connection holds no version answer or its answer has lapsed, a version after a day and a refusal or failure after 10 minutes; where the repository moved, the 301 a read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once, refused repo_ref_stale with its new home and nothing written, 1 to 8 requests; needs rerun_checks
//
// Pools and prices, by the variant [Attempt.Variant] names:
//
//	RerunFailedChecks  GitHub core, estimate 1, 1 point; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1
//
// GitHub departs from the normalized contract:
//
//	jobs re-run  differs in shape  the failed jobs and their dependent jobs, as the route documents (https://docs.github.com/en/rest/actions/workflow-runs#re-run-failed-jobs-from-a-workflow-run)
//
// GitLab departs from the normalized contract:
//
//	jobs re-run  differs in shape  failed or canceled jobs, as the route documents; a retry of a pipeline whose retry is in flight answers 409, read as KindConflict, from 19.6 (doc/api/pipelines.md:602-619)
//
// Forgejo departs from the normalized contract:
//
//	jobs re-run                    differs in shape  the whole finished run starts again, its passed jobs included: this product has no failed-jobs route
//	error, verb absent, before 17  cannot supply     no re-run verb before Forgejo 17, which its version settles
func (c *Client) RerunFailedChecks(ctx context.Context, repo RepoRef, pr PRRef, headSHA string) error {
	if err := checkPRRef(pr); err != nil {
		return c.errOf(err)
	}
	if headSHA != "" {
		if err := ValidateRef(headSHA); err != nil {
			return c.errOf(err)
		}
	}
	return c.errOf(c.d.rerunFailedChecks(ctx, repo, pr, headSHA))
}

// SetDraft marks one open pull request a draft, or ready for review where
// draft is false. A pull request already in the state asked is left as it
// is, with no write.
//
// Per forge:
//
//	GitHub   GET /repos/{owner}/{repo}/pulls/{number} for its node id and draft flag, and where the flag is not the state asked, the ConvertToDraft or MarkReady document, convertPullRequestToDraft or markPullRequestReadyForReview by pullRequestId; where the repository moved, the redirect the read answers, followed, then GET /repositories/{id} once, refused repo_ref_stale with its new home and nothing written; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 4 requests
//	GitLab   the SetDraft document, mergeRequestSetDraft by projectPath and iid, whose draft event GitLab applies to the title (app/graphql/mutations/merge_requests/set_draft.rb at v19.6.3-ee); a payload carrying errors refused validation, 1 request
//	Gitea    GET /api/v1/repos/{owner}/{repo}/pulls/{index}, and where its draft flag is not the state asked, PATCH /api/v1/repos/{owner}/{repo}/pulls/{index} with the title under the WIP: prefix, or without the default WIP: or [WIP] prefix it carries, the products' only draft mark (models/issues/pull.go:648-692 at v1.27.3); a draft under a prefix the instance configures beyond the defaults, or an edit leaving the state unmoved, refused answer_mismatch; where the repository moved, the 301 the read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once, refused repo_ref_stale with its new home and nothing written, 1 to 3 requests
//	Forgejo  GET /api/v1/repos/{owner}/{repo}/pulls/{index}, and where its draft flag is not the state asked, PATCH /api/v1/repos/{owner}/{repo}/pulls/{index} with the title under the WIP: prefix, or without the default WIP: or [WIP] prefix it carries, the products' only draft mark (models/issues/pull.go:648-692 at v1.27.3); a draft under a prefix the instance configures beyond the defaults, or an edit leaving the state unmoved, refused answer_mismatch; where the repository moved, the 301 the read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once, refused repo_ref_stale with its new home and nothing written, 1 to 3 requests
//
// Pools and prices, by the variant [Attempt.Variant] names:
//
//	SetDraft  GitHub core, estimate 1, 1 point; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1
func (c *Client) SetDraft(ctx context.Context, repo RepoRef, pr PRRef, draft bool) error {
	if err := checkPRRef(pr); err != nil {
		return c.errOf(err)
	}
	return c.errOf(c.d.setDraft(ctx, repo, pr, draft))
}
