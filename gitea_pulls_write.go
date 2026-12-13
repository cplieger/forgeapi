package forgeapi

import (
	"cmp"
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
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

func (c *giteaClient) editPR(ctx context.Context, repo RepoRef, pr PRRef, req *PREdit) (PullRequest, error) {
	const op = "EditPR"
	ctx = call(ctx, c.core, op, op)
	if err := giteaCheckRepo(repo); err != nil {
		return PullRequest{}, err
	}
	if err := checkPREdit(req, prInputs{dueDate: true}); err != nil {
		return PullRequest{}, err
	}
	body := map[string]any{}
	if req.Title != nil {
		body[keyTitle] = *req.Title
	}
	if req.Body != nil {
		body["body"] = *req.Body
	}
	switch {
	case req.DueDate == nil:
	case req.DueDate.IsZero():
		body["unset_due_date"] = true
	default:
		body["due_date"] = req.DueDate.UTC().Format(time.RFC3339)
	}
	return c.writePull(ctx, op, giteaPullEditRow, http.MethodPatch, repo, giteaPullPath(pr), body)
}

// giteaWIPPrefixes are the work-in-progress title prefixes both products
// read a draft by unless the instance configures others
// (modules/setting/repository.go:229 at Gitea v1.27.3), compared ignoring
// ASCII case (models/issues/pull.go:663-669).
var giteaWIPPrefixes = []string{"WIP:", "[WIP]"}

// giteaDraftless is title without its work-in-progress prefix and the
// space after it, false where it carries none of the defaults.
func giteaDraftless(title string) (string, bool) {
	for _, prefix := range giteaWIPPrefixes {
		if len(title) >= len(prefix) && asciiFoldEqual(title[:len(prefix)], prefix) {
			return strings.TrimLeft(title[len(prefix):], " "), true
		}
	}
	return title, false
}

// asciiFoldEqual reports whether a and b are equal under ASCII case
// folding alone.
func asciiFoldEqual(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range len(a) {
		x, y := a[i], b[i]
		if 'A' <= x && x <= 'Z' {
			x += 'a' - 'A'
		}
		if 'A' <= y && y <= 'Z' {
			y += 'a' - 'A'
		}
		if x != y {
			return false
		}
	}
	return true
}

// setDraft edits the title's work-in-progress prefix, the products' only
// draft mark, after one read; an answer still in the other state names a
// prefix the instance configures beyond the defaults, and is refused.
func (c *giteaClient) setDraft(ctx context.Context, repo RepoRef, pr PRRef, draft bool) error {
	const op = "SetDraft"
	ctx = call(ctx, c.core, op, op)
	if err := giteaCheckRepo(repo); err != nil {
		return err
	}
	addr := &giteaAddress{named: repo}
	var record giteawire.Pull
	if err := c.readAt(ctx, op, "GET /repos/{owner}/{repo}/pulls/{index}", addr, giteaPullPath(pr), nil, &record); err != nil {
		return err
	}
	if err := c.movedAt(ctx, op, addr); err != nil || record.Draft == draft {
		return err
	}
	title, prefixed := giteaDraftless(record.Title)
	switch {
	case draft:
		title = giteaDraftPrefix + record.Title
	case !prefixed:
		return c.core.Fail(ctx, op, transport.REST(http.MethodGet), addr.answer, CodeAnswerMismatch, codes.KindUpstream,
			"the pull request reads as a draft under a title prefix this instance configures beyond the defaults WIP: and [WIP]")
	}
	got, err := c.writePull(ctx, op, giteaPullEditRow, http.MethodPatch, repo, giteaPullPath(pr), map[string]any{keyTitle: title})
	if err == nil && got.Draft != draft {
		return c.core.Fail(ctx, op, transport.REST(http.MethodPatch), nil, CodeAnswerMismatch, codes.KindUpstream,
			"the edited title did not move the pull request's draft state")
	}
	return err
}

// giteaReviewEvents is the review route's event for each review
// (modules/structs/pull_review.go:16-25 at v1.27.3).
var giteaReviewEvents = map[ReviewEvent]string{ReviewApprove: "APPROVED", ReviewRequestChanges: "REQUEST_CHANGES", ReviewComment: "COMMENT"}

func (c *giteaClient) submitReview(ctx context.Context, repo RepoRef, pr PRRef, req *NewReview) error {
	const op = "SubmitReview"
	ctx = call(ctx, c.core, op, reviewVariant(req.Event))
	if err := giteaCheckRepo(repo); err != nil {
		return err
	}
	body := struct {
		Event    string `json:"event"`
		Body     string `json:"body,omitempty"`
		CommitID string `json:"commit_id,omitempty"`
	}{giteaReviewEvents[req.Event], req.Body, req.HeadSHA}
	_, err := c.send(ctx, "POST /repos/{owner}/{repo}/pulls/{index}/reviews", &transport.Request{
		Op: op, Method: http.MethodPost, Path: "/repos/" + repo.Selector + giteaPullPath(pr) + "/reviews", Body: body,
	})
	return err
}

func (c *giteaClient) requestReview(ctx context.Context, repo RepoRef, pr PRRef, logins []string) error {
	const op = "RequestReview"
	ctx = call(ctx, c.core, op, op)
	if err := giteaCheckRepo(repo); err != nil {
		return err
	}
	_, err := c.send(ctx, "POST /repos/{owner}/{repo}/pulls/{index}/requested_reviewers", &transport.Request{
		Op: op, Method: http.MethodPost, Path: "/repos/" + repo.Selector + giteaPullPath(pr) + "/requested_reviewers",
		Body: struct {
			Reviewers []string `json:"reviewers"`
		}{logins},
	})
	return err
}

// updateBranch merges the target in, or rebases, by the update route's
// style. The route takes no head pin, so a pinned head is compared to the
// pull request's head first, which leaves a push between the two unseen.
func (c *giteaClient) updateBranch(ctx context.Context, repo RepoRef, pr PRRef, req BranchUpdate) error {
	const op = "UpdateBranch"
	ctx = call(ctx, c.core, op, branchVariant(req))
	if err := giteaCheckRepo(repo); err != nil {
		return err
	}
	if req.HeadSHA != "" {
		addr := &giteaAddress{named: repo}
		head, err := c.pullHead(ctx, op, addr, pr)
		if err != nil {
			return err
		}
		if head != req.HeadSHA {
			return c.core.Fail(ctx, op, transport.REST(http.MethodGet), addr.answer, CodeStaleHead, codes.KindConflict,
				"the pull request's head is no longer the one this caller pinned")
		}
	}
	style := "merge"
	if req.Rebase {
		style = "rebase"
	}
	_, err := c.send(ctx, "POST /repos/{owner}/{repo}/pulls/{index}/update", &transport.Request{
		Op: op, Method: http.MethodPost, Path: "/repos/" + repo.Selector + giteaPullPath(pr) + "/update", Query: url.Values{"style": {style}},
	})
	return err
}
