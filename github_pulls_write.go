package forgeapi

import (
	"context"
	"net/http"
	"net/url"
	"strconv"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/githubwire"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// githubPullRecordStates maps a pull request record's state, which names a
// merged one closed beside its merged_at
// (https://docs.github.com/en/rest/pulls/pulls?apiVersion=2026-03-10#get-a-pull-request).
var githubPullRecordStates = map[string]PRState{stateOpenName: PRStateOpen, stateClosedName: PRStateClosed}

// githubRunPageMax is the most rows a page of the run list serves
// (https://docs.github.com/en/rest/actions/workflow-runs?apiVersion=2026-03-10#list-workflow-runs-for-a-repository).
const githubRunPageMax = 100

const githubPullEditRow = "PATCH /repos/{owner}/{repo}/pulls/{number}"

func (c *githubClient) createPR(ctx context.Context, repo RepoRef, req *NewPullRequest) (PullRequest, error) {
	const op = "CreatePR"
	ctx = call(ctx, c.core, op, createVariant(op, req.Labels))
	if err := githubCheckRepo(repo); err != nil {
		return PullRequest{}, err
	}
	if err := checkNewPR(req, prInputs{}); err != nil {
		return PullRequest{}, err
	}
	body := struct {
		Title string `json:"title"`
		Body  string `json:"body,omitempty"`
		Head  string `json:"head"`
		Base  string `json:"base"`
		Draft bool   `json:"draft,omitempty"`
	}{req.Title, req.Body, req.SourceBranch, req.TargetBranch, req.Draft}
	item, err := c.writePull(ctx, op, "POST /repos/{owner}/{repo}/pulls", http.MethodPost, repo, "/pulls", body)
	if err != nil || len(req.Labels) == 0 {
		return item, err
	}
	// The create route takes no labels, so they go on through the issue route
	// a pull request's number also addresses, which answers every label the
	// pull request then holds.
	var labels []githubwire.RestLabel
	if _, err := c.send(ctx, "POST /repos/{owner}/{repo}/issues/{number}/labels", &transport.Request{
		Op: op, Method: http.MethodPost, Path: githubRepoRoute(repo, "/issues/"+strconv.Itoa(item.Ref.Number)+"/labels"),
		Body: struct {
			Labels []string `json:"labels"`
		}{req.Labels}, Into: &labels,
	}); err != nil {
		item.Partial = &Partial{Reason: PartialLabelsNotApplied, OmittedAtLeast: len(req.Labels)}
		return item, err
	}
	item.Labels = githubLabels(labels)
	return item, nil
}

func (c *githubClient) closePR(ctx context.Context, repo RepoRef, pr PRRef) (PullRequest, error) {
	return c.setPullState(ctx, "ClosePR", repo, pr, stateClosedName)
}

func (c *githubClient) reopenPR(ctx context.Context, repo RepoRef, pr PRRef) (PullRequest, error) {
	return c.setPullState(ctx, "ReopenPR", repo, pr, stateOpenName)
}

// setPullState sends the update that moves pr to state, the record's own
// spelling of it.
func (c *githubClient) setPullState(ctx context.Context, op string, repo RepoRef, pr PRRef, state string) (PullRequest, error) {
	ctx = call(ctx, c.core, op, op)
	if err := githubCheckPull(repo, pr); err != nil {
		return PullRequest{}, err
	}
	body := struct {
		State string `json:"state"`
	}{state}
	return c.writePull(ctx, op, githubPullEditRow, http.MethodPatch, repo, githubPullRoute(pr), body)
}

// writePull sends one pull request write declared as row, method on rest
// below repo, and answers the pull request record it returns.
func (c *githubClient) writePull(ctx context.Context, op, row, method string, repo RepoRef, rest string, body any) (PullRequest, error) {
	var record githubwire.RestPull
	resp, err := c.send(ctx, row, &transport.Request{Op: op, Method: method, Path: githubRepoRoute(repo, rest), Body: body, Into: &record})
	if err != nil {
		return PullRequest{}, err
	}
	if record.Base == nil || record.Base.Repo == nil || record.Base.Repo.ID <= 0 {
		return PullRequest{}, c.core.Fail(ctx, op, transport.REST(method), resp, CodeAnswerMismatch, codes.KindUpstream,
			"the pull request record names no repository id on its base, so it cannot be held to the repository written")
	}
	return writtenPull(new(c.normalizeRESTPull(&record, repo))), nil
}

// normalizeRESTPull is the pull request record normalizer at repo. The
// record carries no check rollup and no reviews, so neither is read.
func (c *githubClient) normalizeRESTPull(r *githubwire.RestPull, repo RepoRef) PullRequest {
	author, kind := c.restAuthor(r.User)
	out := PullRequest{
		Ref: PRRef{Number: r.Number}, Repo: repo, Title: r.Title, Body: r.Body, Author: author, AuthorKind: kind,
		WebURL: r.WebURL, Labels: githubLabels(r.Labels), CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
		MergedAt: timeOf(r.MergedAt), ClosedAt: timeOf(r.ClosedAt), Draft: r.Draft, Comments: CountUnknown,
		State: githubMapped(c, "pull request state (rest)", r.State, githubPullRecordStates),
		Action: ActionState{
			Checks: CheckUnknown, AutoMergeArmed: githubSupportOf(r.AutoMerge != nil),
			Approvals: CountUnknown, ChangesRequested: CountUnknown,
		},
	}
	if r.MergedAt != nil {
		out.State = PRStateMerged
	}
	if r.Comments != nil && r.ReviewComments != nil {
		out.Comments = *r.Comments + *r.ReviewComments
	}
	if r.Head != nil {
		out.SourceBranch, out.HeadSHA = r.Head.Ref, r.Head.SHA
		if r.Head.Repo != nil && r.Head.Repo.FullName != "" {
			out.SourceRepo = githubRepoRef(r.Head.Repo.FullName)
		}
	}
	if r.Base != nil {
		out.TargetBranch = r.Base.Ref
		if r.Base.Repo != nil {
			out.RepoForgeID = r.Base.Repo.ID
		}
	}
	return out
}

// githubCheckPull refuses a repository or a pull request number no request
// may carry.
func githubCheckPull(repo RepoRef, pr PRRef) error {
	if err := githubCheckRepo(repo); err != nil {
		return err
	}
	return checkPRRef(pr)
}

// githubPullRoute is one pull request's route below its repository.
func githubPullRoute(pr PRRef) string { return "/pulls/" + strconv.Itoa(pr.Number) }

// rerunFailedChecks re-runs the failed jobs of the first workflow run on
// the head that failed or was cancelled, whatever its event or pull
// request: a fork pull request's run answers pull_requests empty
// (https://github.com/github/docs/issues/22501). It is not gated on
// [CapRerunChecks], whose verdict the connection cannot read.
func (c *githubClient) rerunFailedChecks(ctx context.Context, repo RepoRef, pr PRRef, pin string) error {
	const op = "RerunFailedChecks"
	ctx = call(ctx, c.core, op, op)
	if err := githubCheckPull(repo, pr); err != nil {
		return err
	}
	head := pin
	if pin == "" {
		pulled, err := c.pullHead(ctx, op, repo, pr)
		if err != nil {
			return err
		}
		head = pulled
	}
	read := func(page int) ([]githubwire.WorkflowRun, *transport.Response, error) {
		query := url.Values{githubKeyPerPage: {strconv.Itoa(githubRunPageMax)}, githubKeyPage: {strconv.Itoa(page)}, "head_sha": {head}}
		var runs githubwire.WorkflowRuns
		var moved githubRename
		resp, err := c.readMovedJSON(ctx, op, "GET /repos/{owner}/{repo}/actions/runs", githubRepoRoute(repo, "/actions/runs"), query, &runs, &moved)
		if err != nil {
			return nil, nil, err
		}
		if moved.read {
			return nil, nil, c.stale(ctx, op, resp, &moved)
		}
		return runs.WorkflowRuns, resp, nil
	}
	pick := func(r *githubwire.WorkflowRun) (onHead, rerunnable bool) {
		got := c.normalizeRun(r, repo)
		return r.ID > 0 && r.HeadSHA == head, got.Conclusion == CheckFailing || got.Conclusion == CheckCancelled
	}
	run, err := transport.PickRun(ctx, c.core, op, "workflow run", githubRunPageMax, pin != "", read, pick)
	if err != nil {
		return err
	}
	_, err = c.send(ctx, "POST /repos/{owner}/{repo}/actions/runs/{run}/"+githubRerunFailedJobs, &transport.Request{
		Op: op, Method: http.MethodPost, Path: githubRepoRoute(repo, githubRunPath(RunRef{ID: run.ID})+"/"+githubRerunFailedJobs),
	})
	return err
}

// pullHead is the head commit pr carries now, a pull request answering none
// refused before any write.
func (c *githubClient) pullHead(ctx context.Context, op string, repo RepoRef, pr PRRef) (string, error) {
	var record githubwire.RestPull
	var moved githubRename
	resp, err := c.readMovedJSON(ctx, op, "GET /repos/{owner}/{repo}/pulls/{number}", githubRepoRoute(repo, githubPullRoute(pr)), nil, &record, &moved)
	if err != nil {
		return "", err
	}
	if moved.read {
		return "", c.stale(ctx, op, resp, &moved)
	}
	if record.Head == nil || record.Head.SHA == "" {
		return "", c.core.Fail(ctx, op, transport.REST(http.MethodGet), resp, CodeMissingSHA, codes.KindUpstream,
			"the pull request answered no head commit")
	}
	return record.Head.SHA, nil
}

func (c *githubClient) editPR(ctx context.Context, repo RepoRef, pr PRRef, req *PREdit) (PullRequest, error) {
	const op = "EditPR"
	ctx = call(ctx, c.core, op, op)
	if err := githubCheckRepo(repo); err != nil {
		return PullRequest{}, err
	}
	if err := checkPREdit(req, prInputs{}); err != nil {
		return PullRequest{}, err
	}
	body := struct {
		Title *string `json:"title,omitempty"`
		Body  *string `json:"body,omitempty"`
	}{req.Title, req.Body}
	return c.writePull(ctx, op, githubPullEditRow, http.MethodPatch, repo, githubPullRoute(pr), body)
}

// githubReviewEvents is the review route's event for each review
// (https://docs.github.com/en/rest/pulls/reviews?apiVersion=2026-03-10#create-a-review-for-a-pull-request).
var githubReviewEvents = map[ReviewEvent]string{ReviewApprove: "APPROVE", ReviewRequestChanges: "REQUEST_CHANGES", ReviewComment: "COMMENT"}

func (c *githubClient) submitReview(ctx context.Context, repo RepoRef, pr PRRef, req *NewReview) error {
	const op = "SubmitReview"
	ctx = call(ctx, c.core, op, reviewVariant(req.Event))
	if err := githubCheckRepo(repo); err != nil {
		return err
	}
	body := struct {
		Event    string `json:"event"`
		Body     string `json:"body,omitempty"`
		CommitID string `json:"commit_id,omitempty"`
	}{githubReviewEvents[req.Event], req.Body, req.HeadSHA}
	_, err := c.send(ctx, "POST /repos/{owner}/{repo}/pulls/{number}/reviews", &transport.Request{
		Op: op, Method: http.MethodPost, Path: githubRepoRoute(repo, githubPullRoute(pr)+"/reviews"), Body: body,
	})
	return err
}

func (c *githubClient) requestReview(ctx context.Context, repo RepoRef, pr PRRef, logins []string) error {
	const op = "RequestReview"
	ctx = call(ctx, c.core, op, op)
	if err := githubCheckRepo(repo); err != nil {
		return err
	}
	_, err := c.send(ctx, "POST /repos/{owner}/{repo}/pulls/{number}/requested_reviewers", &transport.Request{
		Op: op, Method: http.MethodPost, Path: githubRepoRoute(repo, githubPullRoute(pr)+"/requested_reviewers"),
		Body: struct {
			Reviewers []string `json:"reviewers"`
		}{logins},
	})
	return err
}

// setDraft reads the pull request for its node id and draft flag, then
// sends the mutation that moves it, none where it is already as asked.
func (c *githubClient) setDraft(ctx context.Context, repo RepoRef, pr PRRef, draft bool) error {
	const op = "SetDraft"
	ctx = call(ctx, c.core, op, op)
	if err := githubCheckRepo(repo); err != nil {
		return err
	}
	record, err := c.pullRecord(ctx, op, repo, pr)
	if err != nil || record.Draft == draft {
		return err
	}
	doc := githubwire.MarkReady
	if draft {
		doc = githubwire.ConvertToDraft
	}
	return c.mutate(ctx, op, doc, map[string]any{"id": record.NodeID})
}

func (c *githubClient) updateBranch(ctx context.Context, repo RepoRef, pr PRRef, req BranchUpdate) error {
	const op = "UpdateBranch"
	ctx = call(ctx, c.core, op, branchVariant(req))
	if err := githubCheckRepo(repo); err != nil {
		return err
	}
	if !req.Rebase {
		body := struct {
			ExpectedHeadSHA string `json:"expected_head_sha,omitempty"`
		}{req.HeadSHA}
		_, err := c.send(ctx, "PUT /repos/{owner}/{repo}/pulls/{number}/update-branch", &transport.Request{
			Op: op, Method: http.MethodPut, Path: githubRepoRoute(repo, githubPullRoute(pr)+"/update-branch"), Body: body,
		})
		return err
	}
	// The REST route only merges; the rebase is the GraphQL mutation's, by
	// the pull request's node id.
	record, err := c.pullRecord(ctx, op, repo, pr)
	if err != nil {
		return err
	}
	vars := map[string]any{"id": record.NodeID, "method": "REBASE"}
	if req.HeadSHA != "" {
		vars["head"] = req.HeadSHA
	}
	return c.mutate(ctx, op, githubwire.UpdateBranch, vars)
}

// pullRecord is pr's REST record, a record naming no node id refused.
func (c *githubClient) pullRecord(ctx context.Context, op string, repo RepoRef, pr PRRef) (githubwire.RestPull, error) {
	var record githubwire.RestPull
	var moved githubRename
	resp, err := c.readMovedJSON(ctx, op, "GET /repos/{owner}/{repo}/pulls/{number}", githubRepoRoute(repo, githubPullRoute(pr)), nil, &record, &moved)
	switch {
	case err != nil:
		return record, err
	case moved.read:
		return record, c.stale(ctx, op, resp, &moved)
	case record.NodeID == "":
		return record, c.core.Fail(ctx, op, transport.REST(http.MethodGet), resp, CodeValidation, codes.KindUpstream,
			"the pull request answered no node id, which its mutations address it by")
	}
	return record, nil
}

// mutate sends one pull request mutation, an answer carrying errors beside
// its data refused as the document's own failure.
func (c *githubClient) mutate(ctx context.Context, op string, doc githubwire.Document, vars map[string]any) error {
	var out githubwire.DocMutationPayload
	result, err := c.execute(ctx, op, doc, vars, &out)
	if err != nil {
		return err
	}
	if result.Partial {
		return c.refuseDocument(ctx, op, doc, result.Answer, result.Errors)
	}
	return nil
}
