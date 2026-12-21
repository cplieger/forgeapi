package forgeapi

import (
	"context"
	"net/http"
	"slices"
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

// githubRollupPath is where a commit's check rollup sits in the document's
// answer, which an envelope error's path names.
var githubRollupPath = []any{githubwire.RepositoryRoot, "object", "statusCheckRollup"}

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
	bound := c.core.Budget().StatusPages
	if bound <= 0 {
		return CommitChecks{Ref: ref, Partial: c.partial(PartialPaginationCap, 0)}, nil
	}
	out, exact, err := c.readRollup(ctx, op, repo, ref, bound)
	switch {
	case err != nil:
		return CommitChecks{}, err
	case exact:
		out.fold()
	case out.Partial != nil:
		out.unfolded(out.Partial)
	default:
		out.countContexts()
	}
	return out, nil
}

// readRollup reads ref's rollup up to bound pages: its contexts, and
// counted from the count arrays where exact reports them.
func (c *githubClient) readRollup(ctx context.Context, op string, repo RepoRef, ref string, bound int) (out CommitChecks, exact bool, err error) {
	owner, name, _ := strings.Cut(repo.Selector, "/")
	vars := map[string]any{githubVarOwner: owner, paramName: name, "ref": ref, githubVarFirst: githubwire.CommitRollupPageSize, githubVarAfter: nil}
	var forgeID int64
	var sent []string
	for page := 1; ; page++ {
		r, answer, refused, err := c.rollupPage(ctx, op, vars, forgeID)
		if err != nil {
			return CommitChecks{}, false, err
		}
		if page == 1 {
			forgeID = c.anchorRollup(ctx, op, repo, r, &out)
		}
		if refused != nil {
			out.Partial = refused
			return out, false, nil
		}
		ctxs := githubRollupContexts(r.Object.Rollup)
		if ctxs == nil {
			return out, exact, nil
		}
		next, err := readPageInfo(ctx, c.core, op, answer, ctxs.PageInfo, sent...)
		if err != nil {
			return CommitChecks{}, false, err
		}
		c.addContexts(&out, ctxs.Nodes)
		exact = exact || (page == 1 && c.countArrays(&out, ctxs))
		switch {
		case next == "":
			return out, exact, nil
		case page >= bound:
			out.Partial = c.partial(PartialPaginationCap, len(out.Contexts))
			return out, exact, nil
		}
		sent = append(sent, next)
		vars[githubVarAfter] = next
	}
}

// anchorRollup sets out's commit and move from the first page's answer r,
// and answers the repository's forge id every later page must name.
func (c *githubClient) anchorRollup(ctx context.Context, op string, repo RepoRef, r *githubwire.DocCommitRepo, out *CommitChecks) int64 {
	out.Ref = r.Object.OID
	if !transport.EqualASCIIFold(r.NameWithOwner, repo.Selector) {
		out.Moved = &Move{ForgeID: r.DatabaseID, To: c.newHomeOf(ctx, op, r.DatabaseID)}
	}
	return r.DatabaseID
}

// rollupPage is one page of the rollup document, its answer, and the
// marker of an answer that carried errors beside its data.
func (c *githubClient) rollupPage(ctx context.Context, op string, vars map[string]any, forgeID int64) (*githubwire.DocCommitRepo, *transport.Response, *Partial, error) {
	var payload githubwire.DocCommitPayload
	result, err := c.execute(ctx, op, githubwire.CommitRollup, vars, &payload)
	if err != nil {
		return nil, nil, nil, err
	}
	r, err := c.rollupCommit(ctx, op, &result, payload.Repository, forgeID)
	if err != nil || !result.Partial {
		return r, result.Answer, nil, err
	}
	return r, result.Answer, c.partial(githubRollupRefusal(result.Errors), 0), nil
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

// rollupCommit is the commit the rollup document answered, or the refusal
// of an answer naming no repository, no commit at the ref, or on a later
// page another repository than the first page's forgeID.
func (c *githubClient) rollupCommit(ctx context.Context, op string, result *githubDocResult, r *githubwire.DocCommitRepo, forgeID int64) (*githubwire.DocCommitRepo, error) {
	ex := transport.Document(http.MethodPost)
	switch {
	case r == nil && result.RootFailed:
		return nil, c.core.Fail(ctx, op, ex, result.Answer, "", codes.KindUpstream, "the CommitRollup document could not resolve the repository")
	case r == nil:
		return nil, c.core.Fail(ctx, op, ex, result.Answer, CodeRepoOrPRNotVisible, codes.KindNotFound,
			"the instance resolves no repository of this name the credential can read")
	case r.Object == nil:
		return nil, c.core.Fail(ctx, op, ex, result.Answer, CodeRefInvalid, codes.KindNotFound,
			"the repository holds no commit at that reference")
	case r.Object.Typename != "Commit":
		return nil, c.core.Fail(ctx, op, ex, result.Answer, CodeRefInvalid, codes.KindNotFound,
			"the reference names an object that is not a commit")
	case !fullCommitID(r.Object.OID):
		return nil, commitMismatch(ctx, c.core, op, ex, result.Answer)
	case forgeID != 0 && r.DatabaseID != forgeID:
		return nil, c.core.Fail(ctx, op, ex, result.Answer, CodeAnswerMismatch, codes.KindUpstream,
			"a later page of the checks answered another repository than the first")
	}
	return r, nil
}

// githubRollupRefusal is the reason a partial rollup answer carries:
// forbidden where every error is a FORBIDDEN inside the rollup, which GitHub
// answers a fine-grained token with no Checks permission, else partial.
func githubRollupRefusal(errs []githubwire.DocError) PartialReason {
	for i := range errs {
		path := errs[i].ErrorPath()
		if errs[i].Type != githubwire.ForbiddenType || len(path) <= len(githubRollupPath) || !slices.Equal(path[:len(githubRollupPath)], githubRollupPath) {
			return PartialGraphQLPartial
		}
	}
	return PartialForbidden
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
