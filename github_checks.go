package forgeapi

import (
	"context"
	"net/http"
	"strings"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/githubwire"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// githubStatusStates maps a commit status's state, totally over GitHub's
// StatusState (fpt schema: ERROR, EXPECTED, FAILURE, PENDING, SUCCESS).
var githubStatusStates = map[string]CheckState{
	memberSuccess: CheckPassing,
	memberFailure: CheckFailing,
	memberError:   CheckFailing,
	memberPending: CheckPending,
	"expected":    CheckPending,
}

// githubCheckRunStates maps a check run's conclusion or, unfinished, its
// status, totally over GitHub's CheckRunState and CheckStatusState (fpt
// schema). completed names no result. action_required is failing: GitHub
// groups it with failure and timed_out as needing review
// (https://docs.github.com/en/pull-requests/collaborating-with-pull-requests/collaborating-on-repositories-with-code-quality-features/about-status-checks#check-statuses-and-conclusions).
var githubCheckRunStates = map[string]CheckState{
	memberSuccess:     CheckPassing,
	memberFailure:     CheckFailing,
	"timed_out":       CheckFailing,
	"startup_failure": CheckFailing,
	"action_required": CheckFailing,
	memberNeutral:     CheckNeutral,
	memberSkipped:     CheckSkipped,
	memberCancelled:   CheckCancelled,
	"stale":           CheckNeutral,
	memberQueued:      CheckPending,
	memberRequested:   CheckPending,
	memberPending:     CheckPending,
	memberWaiting:     CheckPending,
	memberInProgress:  CheckPending,
	memberCompleted:   CheckUnknown,
}

// githubStatusSent is each state GitHub's status create takes
// (https://docs.github.com/en/rest/commits/statuses?apiVersion=2026-03-10#create-a-commit-status).
var githubStatusSent = statusSpelling{
	StatusError: memberError, StatusFailure: memberFailure, StatusPending: memberPending, StatusSuccess: memberSuccess,
}

// githubRollupRoot is the node the CommitRollup document answers its commit
// at, which an envelope error's path names.
var githubRollupRoot = []string{githubwire.RepositoryRoot, "object"}

// checkState maps one raw state through table, counting a value outside it.
func (c *githubClient) checkState(table map[string]CheckState, field, raw string) CheckState {
	if state, ok := table[githubMember(raw)]; ok {
		return state
	}
	if githubMember(raw) != "" {
		c.unmapped(field, raw)
	}
	return CheckUnknown
}

// runCheck is one check run's state, from its conclusion where it finished.
func (c *githubClient) runCheck(field, status, conclusion string) CheckState {
	if conclusion != "" {
		return c.checkState(githubCheckRunStates, field+" conclusion", conclusion)
	}
	return c.checkState(githubCheckRunStates, field+" status", status)
}

// docContext is one node of the contexts union as a check.
func (c *githubClient) docContext(n *githubwire.DocContext) CheckContext {
	const field = "check (document)"
	if n.Typename == "CheckRun" {
		return CheckContext{
			Name: n.Name, TargetURL: n.DetailsURL, State: c.runCheck(field+" check run", n.Status, n.Conclusion),
			StartedAt: timeOf(n.StartedAt), FinishedAt: timeOf(n.CompletedAt),
		}
	}
	return CheckContext{
		Name: n.Context, Description: n.Description, TargetURL: n.TargetURL,
		State: c.checkState(githubStatusStates, field+" status context", n.State), CreatedAt: n.CreatedAt,
	}
}

func (c *githubClient) commitStatus(ctx context.Context, repo RepoRef, ref string) (CommitChecks, error) {
	const op = "CommitStatus"
	ctx = call(ctx, c.core, op, op)
	if err := checkStatusTarget(repo, ref, githubCheckRepo); err != nil {
		return CommitChecks{}, err
	}
	if c.core.Budget().StatusPages <= 0 {
		return CommitChecks{Ref: ref, Partial: c.partial(PartialPaginationCap, 0)}, nil
	}
	owner, name, _ := strings.Cut(repo.Selector, "/")
	vars := map[string]any{githubVarOwner: owner, paramName: name, githubVarRef: ref, githubVarFirst: githubwire.CommitRollupPageSize, githubVarAfter: nil}
	r, answer, stop, err := c.rollupPage(ctx, op, vars, nil, 0)
	if err != nil {
		return CommitChecks{}, err
	}
	var fold githubCheckFold
	if stop == PartialUnknown {
		if err = c.add(ctx, op, answer, &fold, r.Object.Rollup); err == nil {
			stop, err = c.rollupAfter(ctx, op, repo, r.Object, r.DatabaseID, answer, &fold)
		}
		if err != nil {
			return CommitChecks{}, err
		}
	}
	out := settled(&fold, stop)
	out.Partial = c.counted(out.Partial)
	out.Ref = r.Object.OID
	if !transport.EqualASCIIFold(r.NameWithOwner, repo.Selector) {
		out.Moved = &Move{ForgeID: r.DatabaseID, To: c.newHomeOf(ctx, op, r.DatabaseID)}
	}
	return out, nil
}

// rollupAfter reads the rollup pages after the first onto fold, up to the
// StatusPages bound, each at head, the commit the first page answered in the
// repository forgeID, so that a push between two pages cannot change the
// commit the fold reads. It answers the reason an error that can reach the
// fold ends the read at, PartialUnknown where none did.
func (c *githubClient) rollupAfter(ctx context.Context, op string, repo RepoRef, head *githubwire.DocCommitObject, forgeID int64, first *transport.Response, fold *githubCheckFold) (PartialReason, error) {
	if fold.next == "" {
		return PartialUnknown, nil
	}
	if head.ID == "" || !fullCommitID(head.OID) {
		return PartialUnknown, c.core.Fail(ctx, op, transport.Document(http.MethodPost), first, CodeAnswerMismatch, codes.KindUpstream,
			"the first page of the checks named no commit to read the next page at")
	}
	owner, name, _ := strings.Cut(repo.Selector, "/")
	vars := map[string]any{githubVarOwner: owner, paramName: name, githubVarRef: head.OID, githubVarFirst: githubwire.CommitRollupPageSize}
	for page := 2; fold.next != "" && page <= c.core.Budget().StatusPages; page++ {
		fold.sent = append(fold.sent, fold.next)
		vars[githubVarAfter] = fold.next
		r, answer, stop, err := c.rollupPage(ctx, op, vars, head, forgeID)
		if err != nil || stop != PartialUnknown {
			return stop, err
		}
		if err := c.add(ctx, op, answer, fold, r.Object.Rollup); err != nil {
			return PartialUnknown, err
		}
	}
	return PartialUnknown, nil
}

// rollupPage is one page of the rollup document, its answer, and the
// reason an error that can reach the fold stops it at, PartialUnknown where
// none can; head is the commit a later page must answer in the repository
// forgeID, nil on the first. A later page whose commit such an error left
// null stops the fold, the contexts read so far kept. An error beside the
// fold, at rateLimit, leaves it whole: the document answers nothing else
// than the commit, whose identity is checked.
func (c *githubClient) rollupPage(ctx context.Context, op string, vars map[string]any, head *githubwire.DocCommitObject, forgeID int64) (*githubwire.DocCommitRepo, *transport.Response, PartialReason, error) {
	var payload githubwire.DocCommitPayload
	result, err := c.execute(ctx, op, githubwire.CommitRollup, vars, &payload)
	if err != nil {
		return nil, nil, PartialUnknown, err
	}
	var at githubPlacement
	if result.Partial {
		at = githubPlace(result.Errors, githubRollupRoot, false)
	}
	r, lost, err := c.rollupCommit(ctx, op, &result, payload.Repository, head, forgeID, at.every != PartialUnknown)
	switch {
	case lost:
		return r, result.Answer, at.every, nil
	case err != nil:
		return r, result.Answer, PartialUnknown, err
	}
	return r, result.Answer, at.stop(0), nil
}

// addContexts appends each node to out's contexts.
func (c *githubClient) addContexts(out *CommitChecks, nodes []githubwire.DocContext) {
	for i := range nodes {
		out.Contexts = append(out.Contexts, c.docContext(&nodes[i]))
	}
}

// githubRollupContexts is a rollup's contexts, nil for a commit with no
// checks.
func githubRollupContexts(r *githubwire.DocRollup) *githubwire.DocContexts {
	if r == nil {
		return nil
	}
	return r.Contexts
}

// countArrays counts out from the connection's whole-collection count
// arrays, reporting false where it carries none.
func (c *githubClient) countArrays(out *CommitChecks, ctxs *githubwire.DocContexts) bool {
	const field = "check (document)"
	for _, row := range ctxs.CheckRunCounts {
		out.count(c.checkState(githubCheckRunStates, field+" check-run count", row.State), row.Count)
	}
	for _, row := range ctxs.StatusContextCounts {
		out.count(c.checkState(githubStatusStates, field+" status count", row.State), row.Count)
	}
	return out.Total > 0
}

// rollupCommit is the commit the rollup document answered, and on a later
// page whether its commit came back null beside an error that can reach it
// (reached); or the refusal of an answer whose repository [githubClient.rollupRepo]
// refuses, on a later page another commit than head or a null one no such
// error explains, or no commit at the ref: an upstream failure where reached.
func (c *githubClient) rollupCommit(ctx context.Context, op string, result *githubDocResult, r *githubwire.DocCommitRepo, head *githubwire.DocCommitObject, forgeID int64, reached bool) (*githubwire.DocCommitRepo, bool, error) {
	if err := c.rollupRepo(ctx, op, result, r, head != nil, forgeID); err != nil {
		return nil, false, err
	}
	ex := transport.Document(http.MethodPost)
	switch {
	case head != nil && r.Object == nil && reached:
		return r, true, nil
	case head != nil && (r.Object == nil || r.Object.Typename != "Commit" || r.Object.ID != head.ID || r.Object.OID != head.OID):
		return nil, false, c.core.Fail(ctx, op, ex, result.Answer, CodeAnswerMismatch, codes.KindUpstream,
			"a later page of the checks answered no commit, or another than the first")
	case r.Object == nil && reached:
		return nil, false, c.core.Fail(ctx, op, ex, result.Answer, "", codes.KindUpstream, "the CommitRollup document could not resolve the commit at the reference")
	case r.Object == nil:
		return nil, false, c.core.Fail(ctx, op, ex, result.Answer, CodeRefInvalid, codes.KindNotFound,
			"the repository holds no commit at that reference")
	case r.Object.Typename != "Commit":
		return nil, false, c.core.Fail(ctx, op, ex, result.Answer, CodeRefInvalid, codes.KindNotFound,
			"the reference names an object that is not a commit")
	case !fullCommitID(r.Object.OID):
		return nil, false, commitMismatch(ctx, c.core, op, ex, result.Answer)
	}
	return r, false, nil
}

// rollupRepo refuses a rollup answer naming no repository, one without its
// name or its id, or on a later page another repository than forgeID.
func (c *githubClient) rollupRepo(ctx context.Context, op string, result *githubDocResult, r *githubwire.DocCommitRepo, later bool, forgeID int64) error {
	ex := transport.Document(http.MethodPost)
	switch {
	case r == nil && result.RootFailed:
		return c.core.Fail(ctx, op, ex, result.Answer, "", codes.KindUpstream, "the CommitRollup document could not resolve the repository")
	case r == nil:
		return c.core.Fail(ctx, op, ex, result.Answer, CodeRepoOrPRNotVisible, codes.KindNotFound,
			"the instance resolves no repository of this name the credential can read")
	case r.NameWithOwner == "" || r.DatabaseID <= 0:
		return c.core.Fail(ctx, op, ex, result.Answer, CodeValidation, codes.KindUpstream,
			"the CommitRollup document answered a repository without its name or its id")
	case later && r.DatabaseID != forgeID:
		return c.core.Fail(ctx, op, ex, result.Answer, CodeAnswerMismatch, codes.KindUpstream,
			"a later page of the checks answered another repository than the first")
	}
	return nil
}

func (c *githubClient) setCommitStatus(ctx context.Context, repo RepoRef, sha string, req *NewCommitStatus) (CheckContext, error) {
	const op = "SetCommitStatus"
	ctx = call(ctx, c.core, op, op)
	if err := checkStatusTarget(repo, sha, githubCheckRepo); err != nil {
		return CheckContext{}, err
	}
	state, err := githubStatusSent.spell(req.State)
	if err != nil {
		return CheckContext{}, err
	}
	body := struct {
		State       string `json:"state"`
		TargetURL   string `json:"target_url,omitempty"`
		Description string `json:"description,omitempty"`
		Context     string `json:"context,omitempty"`
	}{state, req.TargetURL, req.Description, req.Context}
	path, err := transport.BuildPath(transport.Literal(githubRepoRoute(repo, "/statuses/")), transport.Ref(sha))
	if err != nil {
		return CheckContext{}, err
	}
	var record githubwire.RestStatus
	if _, err := c.send(ctx, "POST /repos/{owner}/{repo}/statuses/{sha}", &transport.Request{
		Op: op, Method: http.MethodPost, Built: path, Body: body, Into: &record,
	}); err != nil {
		return CheckContext{}, err
	}
	return CheckContext{
		Name: record.Context, Description: record.Description, TargetURL: record.TargetURL,
		State:     c.checkState(githubStatusStates, "commit status state (rest)", record.State),
		CreatedAt: record.CreatedAt, UpdatedAt: record.UpdatedAt,
	}, nil
}
