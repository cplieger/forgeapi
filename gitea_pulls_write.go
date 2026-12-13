package forgeapi

import (
	"cmp"
	"context"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/giteawire"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

const giteaPullEditRow = "PATCH /repos/{owner}/{repo}/pulls/{index}"

func (c *giteaClient) createPR(ctx context.Context, repo RepoRef, req *NewPullRequest) (PullRequest, error) {
	const op = "CreatePR"
	ctx = call(ctx, c.core, op, createVariant(op, req.Labels))
	if err := giteaCheckRepo(repo); err != nil {
		return PullRequest{}, err
	}
	if err := checkNewPR(req, prInputs{dueDate: true}); err != nil {
		return PullRequest{}, err
	}
	ids, err := c.labelIDs(ctx, op, &giteaAddress{named: repo}, req.Labels)
	if err != nil {
		return PullRequest{}, err
	}
	title := req.Title
	if req.Draft {
		// The create route takes no draft flag; both products read a draft by
		// a work-in-progress title prefix, "WIP:" and "[WIP]" by default
		// (modules/setting/repository.go:229 at Gitea v1.27.3).
		title = giteaDraftPrefix + title
	}
	body := struct {
		DueDate *time.Time `json:"due_date,omitempty"`
		Head    string     `json:"head"`
		Base    string     `json:"base"`
		Title   string     `json:"title"`
		Body    string     `json:"body,omitempty"`
		Labels  []int64    `json:"labels,omitempty"`
	}{Head: req.SourceBranch, Base: req.TargetBranch, Title: title, Body: req.Body, Labels: ids}
	if !req.DueDate.IsZero() {
		body.DueDate = &req.DueDate
	}
	return c.writePull(ctx, op, "POST /repos/{owner}/{repo}/pulls", http.MethodPost, repo, "/pulls", body)
}

func (c *giteaClient) closePR(ctx context.Context, repo RepoRef, pr PRRef) (PullRequest, error) {
	return c.setPullState(ctx, "ClosePR", repo, pr, stateClosedName)
}

func (c *giteaClient) reopenPR(ctx context.Context, repo RepoRef, pr PRRef) (PullRequest, error) {
	return c.setPullState(ctx, "ReopenPR", repo, pr, stateOpenName)
}

// setPullState sends the edit that moves pr to state.
func (c *giteaClient) setPullState(ctx context.Context, op string, repo RepoRef, pr PRRef, state string) (PullRequest, error) {
	ctx = call(ctx, c.core, op, op)
	if err := giteaCheckPull(repo, pr); err != nil {
		return PullRequest{}, err
	}
	body := struct {
		State string `json:"state"`
	}{state}
	return c.writePull(ctx, op, giteaPullEditRow, http.MethodPatch, repo, giteaPullPath(pr), body)
}

// writePull sends one pull request write declared as row, method on rest
// below repo, and answers the pull record it returns.
func (c *giteaClient) writePull(ctx context.Context, op, row, method string, repo RepoRef, rest string, body any) (PullRequest, error) {
	var record giteawire.Pull
	resp, err := c.send(ctx, row, &transport.Request{Op: op, Method: method, Path: "/repos/" + repo.Selector + rest, Body: body, Into: &record})
	if err != nil {
		return PullRequest{}, err
	}
	if record.Base == nil || record.Base.RepoID <= 0 {
		return PullRequest{}, c.core.Fail(ctx, op, transport.REST(method), resp, CodeAnswerMismatch, codes.KindUpstream,
			"the pull request record names no base repository, so it cannot be held to the repository written")
	}
	return writtenPull(new(c.normalizePull(&record, repo))), nil
}

// giteaCheckPull refuses a repository or a pull request number no request
// may carry.
func giteaCheckPull(repo RepoRef, pr PRRef) error {
	if err := giteaCheckRepo(repo); err != nil {
		return err
	}
	return checkPRRef(pr)
}

// giteaPullPath is one pull request's route below its repository.
func giteaPullPath(pr PRRef) string { return "/pulls/" + strconv.Itoa(pr.Number) }

// rerunFailedChecks re-runs the first run on the head that failed or was
// cancelled, whatever its event, through the re-run verb the instance's API
// document declares. The run route declares no order, so among several the
// one re-run is the first the instance answers.
func (c *giteaClient) rerunFailedChecks(ctx context.Context, repo RepoRef, pr PRRef, pin string) error {
	const op = "RerunFailedChecks"
	ctx = call(ctx, c.core, op, op)
	if err := giteaCheckPull(repo, pr); err != nil {
		return err
	}
	verb, err := c.rerunVerb(ctx, op)
	if err != nil {
		return err
	}
	limit, err := c.statedMaximum(ctx, op)
	if err != nil {
		return err
	}
	addr := &giteaAddress{named: repo}
	head := pin
	if pin == "" {
		if head, err = c.pullHead(ctx, op, addr, pr); err != nil {
			return err
		}
	}
	read := func(page int) ([]giteawire.Run, *transport.Response, error) {
		query := url.Values{giteaKeyPage: {strconv.Itoa(page)}, giteaKeyLimit: {strconv.Itoa(limit)}, "head_sha": {head}}
		var runs giteawire.Runs
		if failed := c.readAt(ctx, op, "GET /repos/{owner}/{repo}/actions/runs", addr, "/actions/runs", query, &runs); failed != nil {
			return nil, nil, failed
		}
		if moved := c.movedAt(ctx, op, addr); moved != nil {
			return nil, nil, moved
		}
		return runs.WorkflowRuns, addr.answer, nil
	}
	pick := func(r *giteawire.Run) (onHead, rerunnable bool) {
		got := c.normalizeRun(r, repo)
		return r.ID > 0 && cmp.Or(r.HeadSHA, r.CommitSHA) == head, got.Conclusion == CheckFailing || got.Conclusion == CheckCancelled
	}
	run, err := transport.PickRun(ctx, c.core, op, "workflow run", limit, pin != "", read, pick)
	if err != nil {
		return err
	}
	_, err = c.send(ctx, "POST /repos/{owner}/{repo}/actions/runs/{run}/"+verb, &transport.Request{
		Op: op, Method: http.MethodPost, Path: giteaRunPath(repo, RunRef{ID: run.ID}) + "/" + verb,
	})
	return err
}

// movedAt is the stale refusal of a repository whose read through addr
// followed a move, with its new home, nil where none moved.
func (c *giteaClient) movedAt(ctx context.Context, op string, addr *giteaAddress) error {
	moved, err := c.listMoved(ctx, op, addr)
	switch {
	case err != nil:
		return err
	case moved != nil:
		return c.stale(ctx, op, addr.answer, moved.To, moved.ForgeID)
	}
	return nil
}

// pullHead is the head commit pr carries now, a pull request answering none
// refused before any write.
func (c *giteaClient) pullHead(ctx context.Context, op string, addr *giteaAddress, pr PRRef) (string, error) {
	var record giteawire.Pull
	if err := c.readAt(ctx, op, "GET /repos/{owner}/{repo}/pulls/{index}", addr, giteaPullPath(pr), nil, &record); err != nil {
		return "", err
	}
	if err := c.movedAt(ctx, op, addr); err != nil {
		return "", err
	}
	if record.Head == nil || record.Head.SHA == "" {
		return "", c.core.Fail(ctx, op, transport.REST(http.MethodGet), addr.answer, CodeMissingSHA, codes.KindUpstream,
			"the pull request answered no head commit")
	}
	return record.Head.SHA, nil
}
