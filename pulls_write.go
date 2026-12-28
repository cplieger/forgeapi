package forgeapi

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// NewPullRequest is the pull request [Client.CreatePR] opens.
type NewPullRequest struct {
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
//	Gitea    POST /api/v1/repos/{owner}/{repo}/pulls with head, base, title, body, due_date and labels by id, a draft opened under the WIP: title prefix, Gitea's and Forgejo's default work-in-progress marker (modules/setting/repository.go:229 at v1.27.3), since the route takes no draft flag; for labels, first one page of GET /api/v1/repos/{owner}/{repo}/labels at the instance's max_response_items and, for a name it lacks, the same page of GET /api/v1/orgs/{org}/labels, each name resolved to its id, a name neither holds refused validation, or label_page_truncated where a page came back full; GET /api/v1/settings/api first where the client read no max_response_items within the last minute; where the repository moved, the 301 its labels read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once, refused repo_ref_stale with its new home and nothing written; a merge-after time refused before any request; the answer's base names the repository's id, a record naming none refused answer_mismatch, 1 to 5 requests
//	Forgejo  POST /api/v1/repos/{owner}/{repo}/pulls with head, base, title, body, due_date and labels by id, a draft opened under the WIP: title prefix, Gitea's and Forgejo's default work-in-progress marker (modules/setting/repository.go:229 at v1.27.3), since the route takes no draft flag; for labels, first one page of GET /api/v1/repos/{owner}/{repo}/labels at the instance's max_response_items and, for a name it lacks, the same page of GET /api/v1/orgs/{org}/labels, each name resolved to its id, a name neither holds refused validation, or label_page_truncated where a page came back full; GET /api/v1/settings/api first where the client read no max_response_items within the last minute; where the repository moved, the 301 its labels read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once, refused repo_ref_stale with its new home and nothing written; a merge-after time refused before any request; the answer's base names the repository's id, a record naming none refused answer_mismatch, 1 to 5 requests
//
// Pools and prices, by the variant [Client.PoolOf] takes:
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
//	Action.ChangesAtHead                                     cannot supply  SupportUnknown: the record carries no reviews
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
//	Action.ChangesAtHead                                     cannot supply     SupportUnknown: the record carries no reviews
//	Action.Checks, Action.ChecksPassing, Action.ChecksTotal  cannot supply     CheckUnknown with no count: the write answers no head pipeline on a merge request it just changed, and its status is no fold
//	Action.DirectMerge, Action.DirectCancel                  cannot supply     SupportUnknown: the merge request carries no merge train setting, which the project read holds
//	BodyEditedAt                                             cannot supply     zero: the pull request record carries no edit time
//	PublishedAt                                              cannot supply     zero: the pull request record carries no publish time
//	DueDate                                                  cannot supply     zero: pull requests carry no due date
//	ClosedAt                                                 differs in shape  zero on a merged merge request: GitLab sets closed_at on a close alone (app/services/merge_request_metrics_service.rb:16-22)
//	Labels[].Color                                           cannot supply     empty: the write answers its labels as names (lib/api/entities/merge_request_basic.rb)
//	Labels[].Description                                     cannot supply     empty: the write answers its labels as names
//
// Gitea departs from the normalized contract:
//
//	AuthorKind, before 28                                    cannot supply  AccountKindUnknown before 28, whose user record carries no type (modules/structs/user.go at v1.27.3); from 28 its type
//	Action.Mergeable                                         cannot supply  SupportUnknown: the forge checks mergeability apart from the write, which queues the check again, so the record states the check's instant
//	Action.MergeBlocked                                      cannot supply  MergeBlockUnknown: the forge checks mergeability apart from the write, which queues the check again
//	ReviewRequested                                          cannot supply  false: a write's answer is not read for the account's review request; ReadPR reads it
//	Action.Approvals, Action.ChangesRequested                cannot supply  CountUnknown: the record carries no reviews
//	Action.ChangesAtHead                                     cannot supply  SupportUnknown: the record carries no reviews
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
//	Action.ChangesAtHead                                     cannot supply  SupportUnknown: the record carries no reviews
//	Action.Checks, Action.ChecksPassing, Action.ChecksTotal  cannot supply  CheckUnknown with no count: the pull record carries no status
//	BodyEditedAt                                             cannot supply  zero: the pull request record carries no edit time
//	PublishedAt                                              cannot supply  zero: the pull request record carries no publish time
//	PreparedAt                                               cannot supply  zero: the pull request record carries no prepared time
//	MergeAfter                                               cannot supply  zero: the pull request record carries no merge-after time
//	LatestBuildStartedAt, LatestBuildFinishedAt              cannot supply  zero: the pull request record carries no build time
//	FirstDeployedToProductionAt                              cannot supply  zero: the pull request record carries no deployment time
//	Action.AutoMergeArmed                                    cannot supply  SupportUnknown: no pull record answers a scheduled merge (routers/api/v1/repo/pull.go)
func (c *Client) CreatePR(ctx context.Context, repo RepoRef, req NewPullRequest) (PullRequest, error) {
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
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	ClosePR  GitHub core, estimate 1, 5 points; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1
//
// GitHub departs from the normalized contract:
//
//	Action.Mergeable                                         cannot supply  SupportUnknown: the forge checks mergeability apart from the write, which queues the check again, so the record states the check's instant
//	Action.MergeBlocked                                      cannot supply  MergeBlockUnknown: the forge checks mergeability apart from the write, which queues the check again
//	ReviewRequested                                          cannot supply  false: a write's answer is not read for the account's review request; ReadPR reads it
//	Action.Approvals, Action.ChangesRequested                cannot supply  CountUnknown: the record carries no reviews
//	Action.ChangesAtHead                                     cannot supply  SupportUnknown: the record carries no reviews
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
//	Action.ChangesAtHead                                     cannot supply     SupportUnknown: the record carries no reviews
//	Action.Checks, Action.ChecksPassing, Action.ChecksTotal  cannot supply     CheckUnknown with no count: the write answers no head pipeline on a merge request it just changed, and its status is no fold
//	Action.DirectMerge, Action.DirectCancel                  cannot supply     SupportUnknown: the merge request carries no merge train setting, which the project read holds
//	BodyEditedAt                                             cannot supply     zero: the pull request record carries no edit time
//	PublishedAt                                              cannot supply     zero: the pull request record carries no publish time
//	DueDate                                                  cannot supply     zero: pull requests carry no due date
//	ClosedAt                                                 differs in shape  zero on a merged merge request: GitLab sets closed_at on a close alone (app/services/merge_request_metrics_service.rb:16-22)
//	Labels[].Color                                           cannot supply     empty: the write answers its labels as names (lib/api/entities/merge_request_basic.rb)
//	Labels[].Description                                     cannot supply     empty: the write answers its labels as names
//
// Gitea departs from the normalized contract:
//
//	AuthorKind, before 28                                    cannot supply  AccountKindUnknown before 28, whose user record carries no type (modules/structs/user.go at v1.27.3); from 28 its type
//	Action.Mergeable                                         cannot supply  SupportUnknown: the forge checks mergeability apart from the write, which queues the check again, so the record states the check's instant
//	Action.MergeBlocked                                      cannot supply  MergeBlockUnknown: the forge checks mergeability apart from the write, which queues the check again
//	ReviewRequested                                          cannot supply  false: a write's answer is not read for the account's review request; ReadPR reads it
//	Action.Approvals, Action.ChangesRequested                cannot supply  CountUnknown: the record carries no reviews
//	Action.ChangesAtHead                                     cannot supply  SupportUnknown: the record carries no reviews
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
//	Action.ChangesAtHead                                     cannot supply  SupportUnknown: the record carries no reviews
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
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	ReopenPR  GitHub core, estimate 1, 5 points; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1
//
// GitHub departs from the normalized contract:
//
//	Action.Mergeable                                         cannot supply  SupportUnknown: the forge checks mergeability apart from the write, which queues the check again, so the record states the check's instant
//	Action.MergeBlocked                                      cannot supply  MergeBlockUnknown: the forge checks mergeability apart from the write, which queues the check again
//	ReviewRequested                                          cannot supply  false: a write's answer is not read for the account's review request; ReadPR reads it
//	Action.Approvals, Action.ChangesRequested                cannot supply  CountUnknown: the record carries no reviews
//	Action.ChangesAtHead                                     cannot supply  SupportUnknown: the record carries no reviews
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
//	Action.ChangesAtHead                                     cannot supply     SupportUnknown: the record carries no reviews
//	Action.Checks, Action.ChecksPassing, Action.ChecksTotal  cannot supply     CheckUnknown with no count: the write answers no head pipeline on a merge request it just changed, and its status is no fold
//	Action.DirectMerge, Action.DirectCancel                  cannot supply     SupportUnknown: the merge request carries no merge train setting, which the project read holds
//	BodyEditedAt                                             cannot supply     zero: the pull request record carries no edit time
//	PublishedAt                                              cannot supply     zero: the pull request record carries no publish time
//	DueDate                                                  cannot supply     zero: pull requests carry no due date
//	ClosedAt                                                 differs in shape  zero on a merged merge request: GitLab sets closed_at on a close alone (app/services/merge_request_metrics_service.rb:16-22)
//	Labels[].Color                                           cannot supply     empty: the write answers its labels as names (lib/api/entities/merge_request_basic.rb)
//	Labels[].Description                                     cannot supply     empty: the write answers its labels as names
//
// Gitea departs from the normalized contract:
//
//	AuthorKind, before 28                                    cannot supply  AccountKindUnknown before 28, whose user record carries no type (modules/structs/user.go at v1.27.3); from 28 its type
//	Action.Mergeable                                         cannot supply  SupportUnknown: the forge checks mergeability apart from the write, which queues the check again, so the record states the check's instant
//	Action.MergeBlocked                                      cannot supply  MergeBlockUnknown: the forge checks mergeability apart from the write, which queues the check again
//	ReviewRequested                                          cannot supply  false: a write's answer is not read for the account's review request; ReadPR reads it
//	Action.Approvals, Action.ChangesRequested                cannot supply  CountUnknown: the record carries no reviews
//	Action.ChangesAtHead                                     cannot supply  SupportUnknown: the record carries no reviews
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
//	Action.ChangesAtHead                                     cannot supply  SupportUnknown: the record carries no reviews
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
//	Gitea    the re-run verb the version serves, settled before any other request; GET /api/v1/settings/api where the client read no max_response_items within the last minute; without a pinned head, GET /api/v1/repos/{owner}/{repo}/pulls/{index} for the head it carries now, a record carrying none refused missing_sha; then GET /api/v1/repos/{owner}/{repo}/actions/runs with head_sha at the instance's max_response_items, the first run on the head that failed or was cancelled, whatever its event or pull request, at most 3 pages, a full last page with none refused run_page_truncated, a pinned head no run carries stale_head and a head with no such run run_not_failed, each before any write; then POST /api/v1/repos/{owner}/{repo}/actions/runs/{run}/rerun-failed-jobs, served from 1.26 as the version answers, a recognized build past a release's tag checked against that release; refused before any request where the connection holds no version or one it cannot place, such as an unreleased build of that release; GET /api/v1/version is read first where the connection holds no version answer or its answer has lapsed, a version after a day and a refusal or failure after 10 minutes; where the repository moved, the 301 a read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once, refused repo_ref_stale with its new home and nothing written, 1 to 8 requests; needs rerun_checks
//	Forgejo  the re-run verb the version serves, settled before any other request; GET /api/v1/settings/api where the client read no max_response_items within the last minute; without a pinned head, GET /api/v1/repos/{owner}/{repo}/pulls/{index} for the head it carries now, a record carrying none refused missing_sha; then GET /api/v1/repos/{owner}/{repo}/actions/runs with head_sha at the instance's max_response_items, the first run on the head that failed or was cancelled, whatever its event or pull request, at most 3 pages, a full last page with none refused run_page_truncated, a pinned head no run carries stale_head and a head with no such run run_not_failed, each before any write; then POST /api/v1/repos/{owner}/{repo}/actions/runs/{run}/rerun, served from 17 as the version answers, a recognized build past a release's tag checked against that release; refused before any request where the connection holds no version or one it cannot place, such as an unreleased build of that release; GET /api/v1/version is read first where the connection holds no version answer or its answer has lapsed, a version after a day and a refusal or failure after 10 minutes; where the repository moved, the 301 a read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once, refused repo_ref_stale with its new home and nothing written, 1 to 8 requests; needs rerun_checks
//
// Pools and prices, by the variant [Client.PoolOf] takes:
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

// PREdit is what [Client.EditPR] changes on a pull request; a nil field is
// left as it is.
type PREdit struct {
	// Title is its new title, which may not be empty. GitLab, Gitea and
	// Forgejo read a draft by its title's prefix, so a title changes it.
	Title *string
	// Body is its new description.
	Body *string
	// DueDate is its new due date, or the zero time to clear it. Only Gitea
	// and Forgejo take it.
	DueDate *time.Time
	// MergeAfter is the new time before which it may not merge, or the zero
	// time to clear it. Only GitLab takes it.
	MergeAfter *time.Time
}

// checkPREdit refuses an edit no forge sends: one changing nothing, an
// empty title, and an input takes leaves out.
func checkPREdit(req *PREdit, takes prInputs) error {
	switch {
	case req.Title == nil && req.Body == nil && req.DueDate == nil && req.MergeAfter == nil:
		return localError(CodeRequestInvalid, "the edit changes nothing")
	case req.Title != nil && strings.TrimSpace(*req.Title) == "":
		return localError(CodeRequestInvalid, "the pull request's new title is empty, which every forge refuses")
	case req.DueDate != nil && !takes.dueDate:
		return localError(CodeRequestInvalid, "this forge's pull requests carry no due date")
	case req.MergeAfter != nil && !takes.mergeAfter:
		return localError(CodeRequestInvalid, "this forge's pull requests carry no merge-after time")
	}
	return nil
}

// EditPR changes one pull request's title, description, due date or
// merge-after time, the fields req sets, and answers it as the forge holds
// it after. An edit changing nothing, or an input the forge does not take,
// is refused [CodeRequestInvalid] before any request.
//
// Per forge:
//
//	GitHub   PATCH /repos/{owner}/{repo}/pulls/{number} with title and body where the edit sets them; a due date or a merge-after time refused before any request; the answer's base names the repository's id, a record naming none refused answer_mismatch; a repository that moved answers its redirect, which a write never follows, so nothing is written; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   PUT /api/v4/projects/{id}/merge_requests/{iid} with title, description and merge_after where the edit sets them, merge_after null to clear it, which the update service takes as the GraphQL update documents (app/graphql/mutations/merge_requests/update.rb:37-40); a due date refused before any request; a title changes the draft state, which GitLab reads by its Draft: prefix; a project that moved answers its old path 405, refused repo_ref_stale with nothing written, 1 request
//	Gitea    PATCH /api/v1/repos/{owner}/{repo}/pulls/{index} with title and body where the edit sets them, and due_date, or unset_due_date=true to clear it (modules/structs/pull.go:150-175 at v1.27.3); a merge-after time refused before any request; the answer's base names the repository's id, a record naming none refused answer_mismatch; a title changes the draft state, which the products read by its prefix; a repository that moved answers its 301, which a write never follows, so nothing is written, 1 request
//	Forgejo  PATCH /api/v1/repos/{owner}/{repo}/pulls/{index} with title and body where the edit sets them, and due_date, or unset_due_date=true to clear it (modules/structs/pull.go:150-175 at v1.27.3); a merge-after time refused before any request; the answer's base names the repository's id, a record naming none refused answer_mismatch; a title changes the draft state, which the products read by its prefix; a repository that moved answers its 301, which a write never follows, so nothing is written, 1 request
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	EditPR  GitHub core, estimate 1, 5 points; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1
//
// GitHub departs from the normalized contract:
//
//	Action.Mergeable                                         cannot supply  SupportUnknown: the forge checks mergeability apart from the write, which queues the check again, so the record states the check's instant
//	Action.MergeBlocked                                      cannot supply  MergeBlockUnknown: the forge checks mergeability apart from the write, which queues the check again
//	ReviewRequested                                          cannot supply  false: a write's answer is not read for the account's review request; ReadPR reads it
//	Action.Approvals, Action.ChangesRequested                cannot supply  CountUnknown: the record carries no reviews
//	Action.ChangesAtHead                                     cannot supply  SupportUnknown: the record carries no reviews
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
//	Action.ChangesAtHead                                     cannot supply     SupportUnknown: the record carries no reviews
//	Action.Checks, Action.ChecksPassing, Action.ChecksTotal  cannot supply     CheckUnknown with no count: the write answers no head pipeline on a merge request it just changed, and its status is no fold
//	Action.DirectMerge, Action.DirectCancel                  cannot supply     SupportUnknown: the merge request carries no merge train setting, which the project read holds
//	BodyEditedAt                                             cannot supply     zero: the pull request record carries no edit time
//	PublishedAt                                              cannot supply     zero: the pull request record carries no publish time
//	DueDate                                                  cannot supply     zero: pull requests carry no due date
//	ClosedAt                                                 differs in shape  zero on a merged merge request: GitLab sets closed_at on a close alone (app/services/merge_request_metrics_service.rb:16-22)
//	Labels[].Color                                           cannot supply     empty: the write answers its labels as names (lib/api/entities/merge_request_basic.rb)
//	Labels[].Description                                     cannot supply     empty: the write answers its labels as names
//
// Gitea departs from the normalized contract:
//
//	AuthorKind, before 28                                    cannot supply  AccountKindUnknown before 28, whose user record carries no type (modules/structs/user.go at v1.27.3); from 28 its type
//	Action.Mergeable                                         cannot supply  SupportUnknown: the forge checks mergeability apart from the write, which queues the check again, so the record states the check's instant
//	Action.MergeBlocked                                      cannot supply  MergeBlockUnknown: the forge checks mergeability apart from the write, which queues the check again
//	ReviewRequested                                          cannot supply  false: a write's answer is not read for the account's review request; ReadPR reads it
//	Action.Approvals, Action.ChangesRequested                cannot supply  CountUnknown: the record carries no reviews
//	Action.ChangesAtHead                                     cannot supply  SupportUnknown: the record carries no reviews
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
//	Action.ChangesAtHead                                     cannot supply  SupportUnknown: the record carries no reviews
//	Action.Checks, Action.ChecksPassing, Action.ChecksTotal  cannot supply  CheckUnknown with no count: the pull record carries no status
//	BodyEditedAt                                             cannot supply  zero: the pull request record carries no edit time
//	PublishedAt                                              cannot supply  zero: the pull request record carries no publish time
//	PreparedAt                                               cannot supply  zero: the pull request record carries no prepared time
//	MergeAfter                                               cannot supply  zero: the pull request record carries no merge-after time
//	LatestBuildStartedAt, LatestBuildFinishedAt              cannot supply  zero: the pull request record carries no build time
//	FirstDeployedToProductionAt                              cannot supply  zero: the pull request record carries no deployment time
//	Action.AutoMergeArmed                                    cannot supply  SupportUnknown: no pull record answers a scheduled merge (routers/api/v1/repo/pull.go)
func (c *Client) EditPR(ctx context.Context, repo RepoRef, pr PRRef, req PREdit) (PullRequest, error) {
	if err := checkPRRef(pr); err != nil {
		return PullRequest{}, c.errOf(err)
	}
	v, err := c.d.editPR(ctx, repo, pr, &req)
	return v, c.errOf(err)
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
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	SetDraft  GitHub core, estimate 1, 1 point; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1
func (c *Client) SetDraft(ctx context.Context, repo RepoRef, pr PRRef, draft bool) error {
	if err := checkPRRef(pr); err != nil {
		return c.errOf(err)
	}
	return c.errOf(c.d.setDraft(ctx, repo, pr, draft))
}

// ReviewEvent is the opinion a review gives.
type ReviewEvent int

// The ReviewEvent members.
const (
	// ReviewEventUnknown is the zero value, which no review sends: it is
	// refused [CodeRequestInvalid].
	ReviewEventUnknown ReviewEvent = iota
	// ReviewApprove approves the pull request.
	ReviewApprove
	// ReviewRequestChanges asks for changes.
	ReviewRequestChanges
	// ReviewComment comments with no opinion, which needs a body.
	ReviewComment
)

// String returns the member's spelling: "unknown", "approve",
// "request_changes" or "comment".
func (e ReviewEvent) String() string {
	return nameOf([]string{nameUnknown, "approve", "request_changes", "comment"}, e)
}

var _ fmt.Stringer = ReviewEvent(0)

// NewReview is the review [Client.SubmitReview] submits.
type NewReview struct {
	// Body is its text, which a [ReviewComment] needs. GitLab's approval
	// and request for changes take none.
	Body string
	// HeadSHA pins the head the review is of, empty for whatever head the
	// pull request carries. GitLab takes it on an approval alone.
	HeadSHA string
	// Event is its opinion.
	Event ReviewEvent
}

// checkReview refuses a review no forge submits.
func checkReview(req *NewReview) error {
	switch {
	case req.Event <= ReviewEventUnknown || req.Event > ReviewComment:
		return localError(CodeRequestInvalid, "the review event is none of approve, request changes or comment")
	case req.Event == ReviewComment && strings.TrimSpace(req.Body) == "":
		return localError(CodeRequestInvalid, "a comment review's body is empty, which every forge refuses")
	case req.HeadSHA != "":
		return ValidateRef(req.HeadSHA)
	}
	return nil
}

// SubmitReview submits one review of a pull request as the connection's
// account. A review event outside the set, a comment with no body, or an
// input the forge does not take, is refused [CodeRequestInvalid] before any
// request; a HeadSHA the pull request's head has moved past is the forge's
// refusal.
//
// Per forge:
//
//	GitHub   POST /repos/{owner}/{repo}/pulls/{number}/reviews with event APPROVE, REQUEST_CHANGES or COMMENT, body and commit_id where the review pins a head; a repository that moved answers its redirect, which a write never follows, so nothing is written; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   an approval by POST /api/v4/projects/{id}/merge_requests/{iid}/approve with sha where the review pins a head, a head it no longer carries answering 409 (lib/api/merge_request_approvals.rb:59-90 at v19.6.3-ee); a request for changes by the RequestChanges document, mergeRequestRequestChanges (app/graphql/mutations/merge_requests/request_changes.rb), a payload carrying errors refused validation; a comment by POST /api/v4/projects/{id}/merge_requests/{iid}/notes with body; an approval or a request for changes with a body, or a comment or a request for changes with a head pin, refused request_invalid before any request, GitLab taking neither; a project that moved answers its old path 405, refused repo_ref_stale with nothing written, 1 request
//	Gitea    POST /api/v1/repos/{owner}/{repo}/pulls/{index}/reviews with event APPROVED, REQUEST_CHANGES or COMMENT, body and commit_id where the review pins a head (modules/structs/pull_review.go:79-84 at v1.27.3); a repository that moved answers its 301, which a write never follows, so nothing is written, 1 request
//	Forgejo  POST /api/v1/repos/{owner}/{repo}/pulls/{index}/reviews with event APPROVED, REQUEST_CHANGES or COMMENT, body and commit_id where the review pins a head (modules/structs/pull_review.go:79-84 at v1.27.3); a repository that moved answers its 301, which a write never follows, so nothing is written, 1 request
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	SubmitReview:approve  GitHub core, estimate 1, 5 points; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1 (with ReviewApprove)
//	SubmitReview:request_changes  GitHub core, estimate 1, 5 points; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1 (with ReviewRequestChanges)
//	SubmitReview:comment  GitHub core, estimate 1, 5 points; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1 (with ReviewComment)
func (c *Client) SubmitReview(ctx context.Context, repo RepoRef, pr PRRef, req NewReview) error {
	if err := checkPRRef(pr); err != nil {
		return c.errOf(err)
	}
	if err := checkReview(&req); err != nil {
		return c.errOf(err)
	}
	return c.errOf(c.d.submitReview(ctx, repo, pr, &req))
}

// RequestReview asks the accounts logins name to review one pull request,
// beside any already asked. No login, or one empty or holding a comma, is
// refused [CodeRequestInvalid] before any request.
//
// Per forge:
//
//	GitHub   POST /repos/{owner}/{repo}/pulls/{number}/requested_reviewers with reviewers by login; a repository that moved answers its redirect, which a write never follows, so nothing is written; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   the AddReviewers document, mergeRequestSetReviewers with operationMode APPEND and reviewerUsernames, a login matching no user the token sees reported in its errors and refused validation (app/graphql/mutations/merge_requests/set_reviewers.rb:15-25 at v19.6.3-ee), 1 request
//	Gitea    POST /api/v1/repos/{owner}/{repo}/pulls/{index}/requested_reviewers with reviewers by login; a repository that moved answers its 301, which a write never follows, so nothing is written, 1 request
//	Forgejo  POST /api/v1/repos/{owner}/{repo}/pulls/{index}/requested_reviewers with reviewers by login; a repository that moved answers its 301, which a write never follows, so nothing is written, 1 request
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	RequestReview  GitHub core, estimate 1, 5 points; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1
func (c *Client) RequestReview(ctx context.Context, repo RepoRef, pr PRRef, logins []string) error {
	if err := checkPRRef(pr); err != nil {
		return c.errOf(err)
	}
	if len(logins) == 0 {
		return c.errOf(localError(CodeRequestInvalid, "the review request names no account"))
	}
	for _, login := range logins {
		if login == "" || strings.ContainsAny(login, ", /") {
			return c.errOf(localError(CodeRequestInvalid, "a reviewer login is empty or holds a comma, a space or a slash, which no account's login carries"))
		}
	}
	return c.errOf(c.d.requestReview(ctx, repo, pr, logins))
}

// BranchUpdate is how [Client.UpdateBranch] brings a pull request's branch
// up to its target.
type BranchUpdate struct {
	// HeadSHA is the head the caller read, empty for none: a pull request
	// whose head moved past it is refused [CodeStaleHead].
	HeadSHA string
	// Rebase replays the branch's commits on the target in place of merging
	// the target in. GitLab only rebases, so there Rebase false is refused
	// [CodeRequestInvalid] before any request.
	Rebase bool
}

// UpdateBranch brings one open pull request's source branch up to its
// target branch, as a merge of the target into it or under req.Rebase a
// rebase on it. GitHub and GitLab answer before the update finishes; a
// later read of the pull request shows it done.
//
// Per forge:
//
//	GitHub   PUT /repos/{owner}/{repo}/pulls/{number}/update-branch with expected_head_sha under HeadSHA, which merges the target in and answers 202; under Rebase GET /repos/{owner}/{repo}/pulls/{number} for its node id, then the UpdateBranch document, updatePullRequestBranch with updateMethod REBASE and expectedHeadOid under HeadSHA, the REST route taking no method; a repository that moved answers its redirect, which a write never follows, so nothing is written; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 4 requests
//	GitLab   PUT /api/v4/projects/{id}/merge_requests/{iid}/rebase, which answers 202 and rebases in the background, GitLab's only branch update (lib/api/merge_requests.rb:1034-1065 at v19.6.3-ee); Rebase false refused request_invalid before any request; the route takes no head pin, so under HeadSHA GET /api/v4/projects/{id}/merge_requests/{iid} first, a sha other than the pinned one refused stale_head, a push between the two unseen; a project that moved answers its old path 405, refused repo_ref_stale with nothing written, 1 to 2 requests
//	Gitea    POST /api/v1/repos/{owner}/{repo}/pulls/{index}/update with style=merge, or style=rebase under Rebase; the route takes no head pin, so under HeadSHA GET /api/v1/repos/{owner}/{repo}/pulls/{index} first, a head other than the pinned one refused stale_head, a push between the two unseen; where the repository moved, the 301 the read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once, refused repo_ref_stale with its new home and nothing written, 1 to 3 requests
//	Forgejo  POST /api/v1/repos/{owner}/{repo}/pulls/{index}/update with style=merge, or style=rebase under Rebase; the route takes no head pin, so under HeadSHA GET /api/v1/repos/{owner}/{repo}/pulls/{index} first, a head other than the pinned one refused stale_head, a push between the two unseen; where the repository moved, the 301 the read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once, refused repo_ref_stale with its new home and nothing written, 1 to 3 requests
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	UpdateBranch:merge  GitHub core, estimate 1, 5 points; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1 (with Rebase false)
//	UpdateBranch:rebase  GitHub core, estimate 1, 1 point; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1 (with Rebase)
func (c *Client) UpdateBranch(ctx context.Context, repo RepoRef, pr PRRef, req BranchUpdate) error {
	if err := checkPRRef(pr); err != nil {
		return c.errOf(err)
	}
	if req.HeadSHA != "" {
		if err := ValidateRef(req.HeadSHA); err != nil {
			return c.errOf(err)
		}
	}
	return c.errOf(c.d.updateBranch(ctx, repo, pr, req))
}

// branchVariant is the variant an update sends.
func branchVariant(req BranchUpdate) string {
	if req.Rebase {
		return "UpdateBranch:rebase"
	}
	return "UpdateBranch:merge"
}

// reviewVariant is the variant a review sends: GitLab's three events ride
// three routes.
func reviewVariant(e ReviewEvent) string {
	return "SubmitReview:" + e.String()
}
