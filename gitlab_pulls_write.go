package forgeapi

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/gitlabwire"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

const gitlabPullEditRow = "PUT /projects/{id}/merge_requests/{iid}"

func (c *gitlabClient) createPR(ctx context.Context, repo RepoRef, req *NewPullRequest) (PullRequest, error) {
	const op = "CreatePR"
	ctx = call(ctx, c.core, op, createVariant(op, req.Labels))
	if err := gitlabCheckRepo(repo); err != nil {
		return PullRequest{}, err
	}
	if err := checkNewPR(req, prInputs{mergeAfter: true}); err != nil {
		return PullRequest{}, err
	}
	title := req.Title
	if req.Draft {
		// The create route takes no draft flag; GitLab reads a draft by its
		// title (app/models/merge_request.rb:998-1023 at v19.6.3-ee).
		title = gitlabDraftPrefix + title
	}
	body := map[string]any{keyTitle: title, "source_branch": req.SourceBranch, "target_branch": req.TargetBranch}
	if req.Body != "" {
		body["description"] = req.Body
	}
	if len(req.Labels) > 0 {
		body["labels"] = req.Labels
	}
	if !req.MergeAfter.IsZero() {
		body["merge_after"] = req.MergeAfter.UTC().Format(time.RFC3339)
	}
	return c.writePull(ctx, op, "POST /projects/{id}/merge_requests", http.MethodPost, gitlabProjectRoute(repo, "/merge_requests"), repo, body)
}

func (c *gitlabClient) closePR(ctx context.Context, repo RepoRef, pr PRRef) (PullRequest, error) {
	return c.setPullState(ctx, "ClosePR", repo, pr, "close")
}

func (c *gitlabClient) reopenPR(ctx context.Context, repo RepoRef, pr PRRef) (PullRequest, error) {
	return c.setPullState(ctx, "ReopenPR", repo, pr, "reopen")
}

// setPullState sends the update's state event, which GitLab takes where the
// other forges take the state itself (lib/api/merge_requests.rb:866-868).
func (c *gitlabClient) setPullState(ctx context.Context, op string, repo RepoRef, pr PRRef, event string) (PullRequest, error) {
	ctx = call(ctx, c.core, op, op)
	if err := gitlabCheckPull(repo, pr); err != nil {
		return PullRequest{}, err
	}
	body := struct {
		StateEvent string `json:"state_event"`
	}{event}
	return c.writePull(ctx, op, gitlabPullEditRow, http.MethodPut, gitlabPullPath(repo, pr), repo, body)
}

// writePull sends one merge request write declared as row, method on route,
// and answers the merge request record it returns.
func (c *gitlabClient) writePull(ctx context.Context, op, row, method string, route []transport.Part, repo RepoRef, body any) (PullRequest, error) {
	path, err := transport.BuildPath(route...)
	if err != nil {
		return PullRequest{}, err
	}
	var record gitlabwire.RestPullRecord
	if _, err := c.send(ctx, row, &transport.Request{Op: op, Method: method, Built: path, Body: body, Into: &record}); err != nil {
		return PullRequest{}, err
	}
	item := writtenPull(new(c.normalizeRESTPull(&record.RestPullRow, repo)))
	item.LatestBuildStartedAt, item.LatestBuildFinishedAt = timeOf(record.LatestBuildStartedAt), timeOf(record.LatestBuildFinishedAt)
	item.FirstDeployedToProductionAt = timeOf(record.FirstDeployedToProductionAt)
	return item, nil
}

// gitlabCheckPull refuses a project or a merge request number no request
// may carry.
func gitlabCheckPull(repo RepoRef, pr PRRef) error {
	if err := gitlabCheckRepo(repo); err != nil {
		return err
	}
	return checkPRRef(pr)
}

// gitlabPullVerb is the route of verb below one merge request.
func gitlabPullVerb(repo RepoRef, pr PRRef, verb string) []transport.Part {
	return gitlabProjectRoute(repo, "/merge_requests/"+strconv.Itoa(pr.Number)+verb)
}

// gitlabPullPath is one merge request's route.
func gitlabPullPath(repo RepoRef, pr PRRef) []transport.Part {
	return gitlabProjectRoute(repo, "/merge_requests/"+strconv.Itoa(pr.Number))
}

// rerunFailedChecks retries the pipeline GitLab matches to the merge
// request's head, in the project holding it: a merged-results pipeline runs
// on a merge commit and a fork's in the fork, so a pipeline list filtered by
// the head finds neither. It is refused where the metadata read this
// connection made answered a re-run verdict short of yes, as
// [gitlabClient.rerunFailedRun] is.
func (c *gitlabClient) rerunFailedChecks(ctx context.Context, repo RepoRef, pr PRRef, pin string) error {
	const op = "RerunFailedChecks"
	ctx = call(ctx, c.core, op, op)
	if err := gitlabCheckPull(repo, pr); err != nil {
		return err
	}
	if caps := c.cachedCaps(); caps != nil {
		if refused := capRefused(ctx, c.core, op, caps, CapRerunChecks); refused != nil {
			return refused
		}
	}
	project, pipeline, err := c.rerunTarget(ctx, op, repo, pr, pin)
	if err != nil {
		return err
	}
	path, err := transport.BuildPath(transport.Literal("/projects/"), transport.Segment(strconv.FormatInt(project, 10)),
		transport.Literal("/pipelines/"+strconv.FormatInt(pipeline, 10)+"/retry"))
	if err != nil {
		return err
	}
	_, err = c.send(ctx, "POST /projects/{id}/pipelines/{run}/retry", &transport.Request{Op: op, Method: http.MethodPost, Built: path})
	return err
}

// rerunTarget is the project and the pipeline the RerunHead document names
// for pr, or the refusal of a head that moved past pin, a pipeline absent or
// not failed, and an id of another form, each before any write.
func (c *gitlabClient) rerunTarget(ctx context.Context, op string, repo RepoRef, pr PRRef, pin string) (project, pipeline int64, err error) {
	var payload gitlabwire.RerunHeadPayload
	result, err := c.execute(ctx, op, gitlabwire.RerunHead, map[string]any{gitlabwire.VarFullPath: repo.Selector, varIID: strconv.Itoa(pr.Number)}, &payload)
	if err != nil {
		return 0, 0, err
	}
	ex := transport.Document(http.MethodPost)
	refuse := func(code string, kind codes.Kind, message string) error {
		return c.core.Fail(ctx, op, ex, result.Answer, code, kind, message)
	}
	p := payload.Project
	switch {
	case p == nil:
		return 0, 0, refuse(CodeRepoOrPRNotVisible, codes.KindNotFound, "the document resolved no project of this path the credential can read")
	case result.Partial:
		return 0, 0, refuse(CodeValidation, codes.KindUpstream, "the RerunHead document answered errors beside its data")
	case p.Pull == nil:
		return 0, 0, refuse(CodePRNotFound, codes.KindNotFound, "the project resolved and holds no merge request of that iid")
	}
	project, err = c.pullsProject(ctx, op, &result, p.ID, p.FullPath, repo, false)
	if err != nil {
		return 0, 0, err
	}
	head, run := p.Pull.DiffHeadSHA, p.Pull.HeadPipeline
	switch {
	case head == "":
		return 0, 0, refuse(CodeMissingSHA, codes.KindUpstream, "the merge request answered no head commit")
	case pin != "" && pin != head:
		return 0, 0, refuse(CodeStaleHead, codes.KindConflict, "the merge request's head is no longer the one this caller pinned")
	case run == nil:
		return 0, 0, refuse(CodeRunNotFailed, codes.KindConflict,
			"the merge request answered no pipeline of its head, which it omits where none ran on the head yet or this caller cannot view the project's pipelines")
	case !transport.EqualASCIIFold(run.Status, "failed") && !transport.EqualASCIIFold(run.Status, "canceled"):
		return 0, 0, refuse(CodeRunNotFailed, codes.KindConflict, "the merge request's head pipeline did not fail and was not canceled")
	}
	_, pipeline, ok := gitlabwire.GlobalID(run.ID)
	if run.Project != nil {
		var held bool
		_, project, held = gitlabwire.GlobalID(run.Project.ID)
		ok = ok && held
	}
	if !ok {
		return 0, 0, refuse(CodeValidation, codes.KindUpstream, "the document answered a pipeline or project id that is not a gid://gitlab/ id")
	}
	return project, pipeline, nil
}

func (c *gitlabClient) editPR(ctx context.Context, repo RepoRef, pr PRRef, req *PREdit) (PullRequest, error) {
	const op = "EditPR"
	ctx = call(ctx, c.core, op, op)
	if err := gitlabCheckRepo(repo); err != nil {
		return PullRequest{}, err
	}
	if err := checkPREdit(req, prInputs{mergeAfter: true}); err != nil {
		return PullRequest{}, err
	}
	body := map[string]any{}
	if req.Title != nil {
		body[keyTitle] = *req.Title
	}
	if req.Body != nil {
		body["description"] = *req.Body
	}
	if req.MergeAfter != nil {
		body["merge_after"] = nil
		if !req.MergeAfter.IsZero() {
			body["merge_after"] = req.MergeAfter.UTC().Format(time.RFC3339)
		}
	}
	return c.writePull(ctx, op, gitlabPullEditRow, http.MethodPut, gitlabPullPath(repo, pr), repo, body)
}

func (c *gitlabClient) setDraft(ctx context.Context, repo RepoRef, pr PRRef, draft bool) error {
	const op = "SetDraft"
	ctx = call(ctx, c.core, op, op)
	if err := gitlabCheckRepo(repo); err != nil {
		return err
	}
	return c.mutate(ctx, op, gitlabwire.SetDraft, map[string]any{varProjectPath: repo.Selector, varIID: strconv.Itoa(pr.Number), memberDraft: draft})
}

func (c *gitlabClient) submitReview(ctx context.Context, repo RepoRef, pr PRRef, req *NewReview) error {
	const op = "SubmitReview"
	ctx = call(ctx, c.core, op, reviewVariant(req.Event))
	if err := gitlabCheckRepo(repo); err != nil {
		return err
	}
	switch {
	case req.Event != ReviewComment && req.Body != "":
		return localError(CodeRequestInvalid, "GitLab's approval and request for changes take no comment; submit the comment as its own review")
	case req.Event != ReviewApprove && req.HeadSHA != "":
		return localError(CodeRequestInvalid, "GitLab pins a head on an approval alone")
	}
	switch req.Event {
	case ReviewApprove:
		path, err := transport.BuildPath(gitlabPullVerb(repo, pr, "/approve")...)
		if err != nil {
			return err
		}
		body := struct {
			SHA string `json:"sha,omitempty"`
		}{req.HeadSHA}
		_, err = c.send(ctx, "POST /projects/{id}/merge_requests/{iid}/approve", &transport.Request{
			Op: op, Method: http.MethodPost, Built: path, Body: body,
		})
		return err
	case ReviewRequestChanges:
		return c.mutate(ctx, op, gitlabwire.RequestChanges, map[string]any{varProjectPath: repo.Selector, varIID: strconv.Itoa(pr.Number)})
	default:
		path, err := transport.BuildPath(gitlabPullVerb(repo, pr, "/notes")...)
		if err != nil {
			return err
		}
		_, err = c.send(ctx, "POST /projects/{id}/merge_requests/{iid}/notes", &transport.Request{
			Op: op, Method: http.MethodPost, Built: path,
			Body: struct {
				Body string `json:"body"`
			}{req.Body},
		})
		return err
	}
}

func (c *gitlabClient) requestReview(ctx context.Context, repo RepoRef, pr PRRef, logins []string) error {
	const op = "RequestReview"
	ctx = call(ctx, c.core, op, op)
	if err := gitlabCheckRepo(repo); err != nil {
		return err
	}
	return c.mutate(ctx, op, gitlabwire.AddReviewers, map[string]any{varProjectPath: repo.Selector, varIID: strconv.Itoa(pr.Number), "reviewers": logins})
}

// updateBranch rebases: GitLab's only branch update. Its route takes no head
// pin, so a pinned head is compared to the merge request's sha first, which
// leaves a push between the two reads unseen.
func (c *gitlabClient) updateBranch(ctx context.Context, repo RepoRef, pr PRRef, req BranchUpdate) error {
	const op = "UpdateBranch"
	ctx = call(ctx, c.core, op, branchVariant(req))
	if err := gitlabCheckRepo(repo); err != nil {
		return err
	}
	if !req.Rebase {
		return localError(CodeRequestInvalid, "GitLab updates a merge request's branch by rebasing alone (PUT /projects/:id/merge_requests/:iid/rebase)")
	}
	path, err := transport.BuildPath(gitlabPullVerb(repo, pr, "/rebase")...)
	if err != nil {
		return err
	}
	if req.HeadSHA != "" {
		var record gitlabwire.RestPullRow
		resp, readErr := c.readJSON(ctx, op, "GET /projects/{id}/merge_requests/{iid}", gitlabPullPath(repo, pr), &record)
		switch {
		case readErr != nil:
			return readErr
		case record.SHA != req.HeadSHA:
			return c.core.Fail(ctx, op, transport.REST(http.MethodGet), resp, CodeStaleHead, codes.KindConflict,
				"the merge request's head is no longer the one this caller pinned")
		}
	}
	_, err = c.send(ctx, "PUT /projects/{id}/merge_requests/{iid}/rebase", &transport.Request{Op: op, Method: http.MethodPut, Built: path})
	return err
}

// mutate sends one merge request mutation, refusing an answer whose
// payload is null or carries errors.
func (c *gitlabClient) mutate(ctx context.Context, op string, doc gitlabwire.Document, vars map[string]any) error {
	var out gitlabwire.MutationPayload
	result, err := c.execute(ctx, op, doc, vars, &out)
	if err != nil {
		return err
	}
	for _, payload := range out {
		if payload != nil && len(payload.Errors) == 0 && !result.Partial {
			return nil
		}
	}
	return c.core.Fail(ctx, op, transport.Document(http.MethodPost), result.Answer, CodeValidation, codes.KindUpstream,
		"the "+doc.Name+" mutation answered errors or resolved no merge request")
}
