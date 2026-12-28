package forgeapi

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// CheckContext is one check reported on a commit: a commit status, or on
// GitHub a check run. A time only some forges send is zero on the others.
type CheckContext struct {
	// Name is the check's context or name as the forge reported it.
	Name string
	// Description is the forge's own description of its result.
	Description string
	// TargetURL is where a person reads the check, empty where none was
	// given.
	TargetURL string
	// State is this check's own state, [CheckUnknown] for a value outside
	// the forge's mapping table, which is counted and logged.
	State CheckState
	// CreatedAt is when the status was set. GitHub sends it on a commit
	// status, not on a check run.
	CreatedAt time.Time
	// UpdatedAt is when the status last changed. Gitea and Forgejo send it,
	// and GitHub on the status [Client.SetCommitStatus] answers.
	UpdatedAt time.Time
	// StartedAt is when the check started. GitLab sends it, and GitHub on a
	// check run.
	StartedAt time.Time
	// FinishedAt is when the check finished. GitLab sends it, and GitHub on
	// a check run.
	FinishedAt time.Time
}

// CommitChecks is the folded verdict over one commit's checks, with the
// checks it was folded from.
//
// State is computed over the checks read, never taken from a forge's own
// combined state: Gitea and Forgejo compute theirs over the page returned
// (routers/api/v1/repo/status.go), and GitHub's REST one leaves out check
// runs.
type CommitChecks struct {
	// Ref is the commit the checks belong to: the commit id the read resolved
	// the asked ref to, the ref as asked only where the answer named none.
	Ref string
	// Contexts are the checks read, in the order the forge answered them.
	Contexts []CheckContext
	// Partial is non-nil where the fold stopped short of every check:
	// [PartialPaginationCap] at [Budget.StatusPages], or a refusal of part
	// of the answer ([PartialForbidden], [PartialGraphQLPartial]), which
	// leaves State [CheckUnknown] with no count.
	Partial *Partial
	// Moved is non-nil where the repository answered from a new home, on
	// the terms of [Page.Moved].
	Moved *Move
	// State is the fold: failing where any check fails, else unknown where
	// any is unknown, else pending, passing, cancelled, neutral, then
	// skipped, and [CheckUnknown] over no check at all.
	State CheckState
	// Passing is how many checks are [CheckPassing].
	Passing int
	// Failing is how many are [CheckFailing].
	Failing int
	// Pending is how many are [CheckPending].
	Pending int
	// Neutral is how many are [CheckNeutral].
	Neutral int
	// Cancelled is how many are [CheckCancelled].
	Cancelled int
	// Skipped is how many are [CheckSkipped].
	Skipped int
	// Unknown is how many are [CheckUnknown].
	Unknown int
	// Total is how many checks the fold counted.
	Total int
}

// count adds n checks in state s.
func (cc *CommitChecks) count(s CheckState, n int) {
	switch s {
	case CheckPassing:
		cc.Passing += n
	case CheckFailing:
		cc.Failing += n
	case CheckPending:
		cc.Pending += n
	case CheckNeutral:
		cc.Neutral += n
	case CheckCancelled:
		cc.Cancelled += n
	case CheckSkipped:
		cc.Skipped += n
	case CheckUnknown:
		cc.Unknown += n
	}
	cc.Total += n
}

// fold sets State from the counts held.
func (cc *CommitChecks) fold() {
	switch {
	case cc.Failing > 0:
		cc.State = CheckFailing
	case cc.Unknown > 0:
		cc.State = CheckUnknown
	case cc.Pending > 0:
		cc.State = CheckPending
	case cc.Passing > 0:
		cc.State = CheckPassing
	case cc.Cancelled > 0:
		cc.State = CheckCancelled
	case cc.Neutral > 0:
		cc.State = CheckNeutral
	case cc.Skipped > 0:
		cc.State = CheckSkipped
	default:
		cc.State = CheckUnknown
	}
}

// countContexts counts and folds the contexts cc holds.
func (cc *CommitChecks) countContexts() {
	for i := range cc.Contexts {
		cc.count(cc.Contexts[i].State, 1)
	}
	cc.fold()
}

// unfolded is cc marked partial for reason with no verdict and no count,
// its contexts kept.
func (cc *CommitChecks) unfolded(p *Partial) {
	cc.State, cc.Partial = CheckUnknown, p
	cc.Passing, cc.Failing, cc.Pending, cc.Neutral, cc.Cancelled, cc.Skipped, cc.Unknown, cc.Total = 0, 0, 0, 0, 0, 0, 0, 0
}

// StatusState is the state [Client.SetCommitStatus] sets. Each forge takes
// its own set of them, and one it does not take is refused before any
// request.
type StatusState int

// The StatusState members.
const (
	// StatusUnknown is the zero value, which no forge takes.
	StatusUnknown StatusState = iota
	// StatusPending is a check that has not finished. Every forge takes it.
	StatusPending
	// StatusRunning is a check that has started. Only GitLab takes it.
	StatusRunning
	// StatusSuccess is a check that passed. Every forge takes it.
	StatusSuccess
	// StatusFailure is a check that failed. Every forge takes it.
	StatusFailure
	// StatusError is a check that could not run. GitHub, Gitea and Forgejo
	// take it.
	StatusError
	// StatusWarning is a check that passed with a warning. Gitea and Forgejo
	// take it.
	StatusWarning
	// StatusCanceled is a check that was cancelled. Only GitLab takes it.
	StatusCanceled
	// StatusSkipped is a check that did not run. GitLab, Gitea and Forgejo
	// take it.
	StatusSkipped
)

// String returns the member's spelling: "unknown", "pending", "running",
// "success", "failure", "error", "warning", "canceled" or "skipped".
func (s StatusState) String() string {
	return nameOf([]string{nameUnknown, memberPending, memberRunning, memberSuccess, memberFailure, memberError, memberWarning, memberCanceled, memberSkipped}, s)
}

var _ fmt.Stringer = StatusState(0)

// NewCommitStatus is the status [Client.SetCommitStatus] sets on a commit.
type NewCommitStatus struct {
	// Context names the check; the forge's own default where empty, which is
	// "default" on GitHub and GitLab.
	Context string
	// Description is a short description of the result.
	Description string
	// TargetURL is where a person reads the check.
	TargetURL string
	// State is the state to set.
	State StatusState
}

// statusSpelling is the spelling each forge takes for each state it takes,
// keyed by state, from each forge's create route at its pin.
type statusSpelling map[StatusState]string

// spell is s as the forge takes it, or the refusal of a state it does not
// take with [CodeRequestInvalid], before any request.
func (t statusSpelling) spell(s StatusState) (string, error) {
	if raw, ok := t[s]; ok {
		return raw, nil
	}
	return "", localError(CodeRequestInvalid, "this forge sets no commit status in state "+s.String())
}

// checkStatusTarget refuses a repository, a commit or a status no forge
// sends, before any request.
func checkStatusTarget(repo RepoRef, sha string, check func(RepoRef) error) error {
	if err := check(repo); err != nil {
		return err
	}
	return ValidateRef(sha)
}

// CommitStatus folds the checks reported on ref, a commit id, a branch or a
// tag, refused [CodeRefInvalid] where [ValidateRef] refuses it or it names
// no commit. The fold reads every page up to [Budget.StatusPages]; past it
// [CommitChecks.Partial] carries [PartialPaginationCap], and the verdict and
// counts stay exact only where the forge counts the whole collection, as
// GitHub does; elsewhere State is [CheckUnknown].
//
// Per forge:
//
//	GitHub   the CommitRollup document, repository(owner, name).object(expression: ref) as a Commit with its statusCheckRollup contexts, 100 a page, status contexts and check runs both, whose per-state count arrays describe the whole collection, so the verdict and counts stay exact past the page bound; every later page at the commit id the first answered, held to that commit's node id and oid, and refused answer_mismatch where it answers no contexts; each page's repository checked for its name and id first, a repository answered without them refused validation and a later page's other than the first page's answer_mismatch; then its commit: one an error naming no path, the repository or the commit left null fails a first page upstream rather than ref_invalid and ends the fold on a later page, the contexts read so far kept; else a later page answering no commit or another than the first is refused answer_mismatch, a first page's object that is no commit ref_invalid, and a commit whose oid is no full commit id answer_mismatch; then a page whose answer carries an error that can reach the fold (one naming no path, the repository, the commit or a field at or under its rollup) ends it with no verdict and no count, the earlier pages' contexts kept, forbidden where each such error is a FORBIDDEN, else graphql_partial, and an error beside the fold, at rateLimit, leaves it whole; a page's contexts and pageInfo are read only after these; where the answer names the repository under another nameWithOwner, a rename the document resolved, GET /repositories/{id} once reads its new home after every page validated; on the connection's first REST request, GET /versions first, which decides the API version pin, 0 to 5 requests
//	GitLab   GET /api/v4/projects/{id}/repository/commits/{ref} with stats=false, sent only where ref is not a full commit id, since the statuses route matches pipelines on their sha and answers a branch, a tag or a short id no row (lib/api/commit_statuses.rb:64), an answer naming no full commit id refused answer_mismatch; then GET /api/v4/projects/{id}/repository/commits/{sha}/statuses, 100 a page, the next page while the answer names the page after it, in x-next-page or the link field's next relation, an answer naming another page, naming one twice, naming two pages in its two fields or stating neither a next page nor the end refused answer_mismatch, every attempt of each pipeline's jobs by all=true, since the route without it leaves out a job run again and moves the later ones up a place between two pages, kept once per name, the last attempt in the newest pipeline; where the project moved, the 301 its old path answers, followed, then GET /api/v4/projects/{id} once to read its new home, 0 to 5 requests
//	Gitea    GET /api/v1/repos/{owner}/{repo}/commits/{ref}/status, the latest status per context, each page at the instance's max_response_items until X-Total-Count is read, every later page at the sha the first answered and refused answer_mismatch where it states another, its combined state never read since it is computed over the page; each context kept once, and the first page read again within the same page bound while fewer are read than X-Total-Count states and no page is left, since the route lists the context that changed last first and a change between two pages moves it to the page read; a page with no sha, no status and a total_count of 0, and no X-Total-Count or Link, which Forgejo and Gitea before 1.25 answer for a page holding no status (routers/api/v1/repo/status.go at Forgejo v17.0.1 and Gitea v1.24.0), folds nothing, leaving Ref as asked on the first page and ending the fold on a later one; any other page stating no sha, one that is no full commit id, or another than a full commit id ref asks for, or than the first page's, refused answer_mismatch; GET /api/v1/settings/api first where the client read no max_response_items within the last minute; where the repository moved, the 301 its read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once to read its new home, 0 to 5 requests
//	Forgejo  GET /api/v1/repos/{owner}/{repo}/commits/{ref}/status, the latest status per context, each page at the instance's max_response_items until X-Total-Count is read, every later page at the sha the first answered and refused answer_mismatch where it states another, its combined state never read since it is computed over the page; each context kept once, and the first page read again within the same page bound while fewer are read than X-Total-Count states and no page is left, since the route lists the context that changed last first and a change between two pages moves it to the page read; a page with no sha, no status and a total_count of 0, and no X-Total-Count or Link, which Forgejo and Gitea before 1.25 answer for a page holding no status (routers/api/v1/repo/status.go at Forgejo v17.0.1 and Gitea v1.24.0), folds nothing, leaving Ref as asked on the first page and ending the fold on a later one; any other page stating no sha, one that is no full commit id, or another than a full commit id ref asks for, or than the first page's, refused answer_mismatch; GET /api/v1/settings/api first where the client read no max_response_items within the last minute; where the repository moved, the 301 its read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once to read its new home, 0 to 5 requests
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	CommitStatus  GitHub graphql, estimate 1, 1 point; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1
//
// GitHub departs from the normalized contract:
//
//	Contexts[].StartedAt   cannot supply     zero on a commit status, which carries no start; a check run carries startedAt
//	Contexts[].FinishedAt  cannot supply     zero on a commit status, which carries no finish; a check run carries completedAt
//	Contexts[].UpdatedAt   cannot supply     zero: StatusContext.updatedAt is served only from Enterprise Server 3.22, so the document selects none
//	Partial                differs in shape  forbidden with State unknown and no count where a fine-grained token holds no Checks permission: the document answers the rollup's contexts null beside a FORBIDDEN error
//
// GitLab departs from the normalized contract:
//
//	Contexts[].UpdatedAt  cannot supply  zero: the status record carries no updated_at (lib/api/entities/commit_status.rb)
//
// Gitea and Forgejo depart from the normalized contract:
//
//	Contexts[].StartedAt   cannot supply  zero: the status record carries no start (modules/structs/status.go)
//	Contexts[].FinishedAt  cannot supply  zero: the status record carries no finish (modules/structs/status.go)
func (c *Client) CommitStatus(ctx context.Context, repo RepoRef, ref string) (CommitChecks, error) {
	v, err := c.d.commitStatus(ctx, repo, ref)
	return v, c.errOf(err)
}

// SetCommitStatus sets a status on the commit sha and answers it as the
// forge recorded it. A state the forge does not take ([StatusState]) is
// refused [CodeRequestInvalid] before any request.
//
// Per forge:
//
//	GitHub   POST /repos/{owner}/{repo}/statuses/{sha} with state error, failure, pending or success, context, description and target_url; a repository that moved answers its redirect, which a write never follows, so nothing is written; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   POST /api/v4/projects/{id}/statuses/{sha} with state pending, running, success, failed, canceled or skipped (lib/api/commit_statuses.rb:98-100), name, description and target_url; a project that moved answers its old path 405, refused repo_ref_stale with nothing written, 1 request
//	Gitea    POST /api/v1/repos/{owner}/{repo}/statuses/{sha} with state pending, success, error, failure, warning or skipped, context, description and target_url; a repository that moved answers its 301, which a write never follows, so nothing is written, 1 request
//	Forgejo  POST /api/v1/repos/{owner}/{repo}/statuses/{sha} with state pending, success, error, failure, warning or skipped, context, description and target_url; a repository that moved answers its 301, which a write never follows, so nothing is written, 1 request
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	SetCommitStatus  GitHub core, estimate 1, 5 points; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1
//
// GitHub departs from the normalized contract:
//
//	StartedAt   cannot supply  zero on a commit status, which carries no start; a check run carries startedAt
//	FinishedAt  cannot supply  zero on a commit status, which carries no finish; a check run carries completedAt
//
// GitLab departs from the normalized contract:
//
//	UpdatedAt  cannot supply  zero: the status record carries no updated_at (lib/api/entities/commit_status.rb)
//
// Gitea and Forgejo depart from the normalized contract:
//
//	StartedAt   cannot supply  zero: the status record carries no start (modules/structs/status.go)
//	FinishedAt  cannot supply  zero: the status record carries no finish (modules/structs/status.go)
func (c *Client) SetCommitStatus(ctx context.Context, repo RepoRef, sha string, req NewCommitStatus) (CheckContext, error) {
	v, err := c.d.setCommitStatus(ctx, repo, sha, &req)
	return v, c.errOf(err)
}

// stateOn maps raw, trimmed and its ASCII letters lowercased, through table, counting a value
// outside it on conn; an absent value is unknown with nothing to count.
func stateOn(conn *transport.Conn, table map[string]CheckState, field, raw string) CheckState {
	key := transport.FoldASCII(strings.TrimSpace(raw))
	if state, ok := table[key]; ok {
		return state
	}
	if key != "" {
		unmappedOn(conn, field, raw)
	}
	return CheckUnknown
}
