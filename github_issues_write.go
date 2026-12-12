package forgeapi

import (
	"context"
	"net/http"
	"strconv"

	"github.com/cplieger/forgeapi/v3/internal/githubwire"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// githubCloseReasonsSent is the issue update's state_reason for each reason
// a close sends
// (https://docs.github.com/en/rest/issues/issues?apiVersion=2026-03-10#update-an-issue).
var githubCloseReasonsSent = map[CloseReason]string{
	CloseCompleted: memberCompleted, CloseNotPlanned: memberNotPlan, CloseDuplicate: memberDuplicate,
}

// githubIssueUpdate is the issue update's body
// (https://docs.github.com/en/rest/issues/issues?apiVersion=2026-03-10#update-an-issue).
type githubIssueUpdate struct {
	State            string `json:"state,omitempty"`
	StateReason      string `json:"state_reason,omitempty"`
	DuplicateIssueID int64  `json:"duplicate_issue_id,omitempty"`
}

const githubIssueRow = "PATCH /repos/{owner}/{repo}/issues/{number}"

func (c *githubClient) createIssue(ctx context.Context, repo RepoRef, req *NewIssue) (Issue, error) {
	const op = "CreateIssue"
	ctx = call(ctx, c.core, op, createVariant(op, req.Labels))
	if err := githubCheckRepo(repo); err != nil {
		return Issue{}, err
	}
	if err := checkNewIssue(req); err != nil {
		return Issue{}, err
	}
	body := struct {
		Title  string   `json:"title"`
		Body   string   `json:"body,omitempty"`
		Labels []string `json:"labels,omitempty"`
	}{req.Title, req.Body, req.Labels}
	return c.writeIssue(ctx, op, "POST /repos/{owner}/{repo}/issues", http.MethodPost, repo, "/issues", body)
}

func (c *githubClient) closeIssue(ctx context.Context, repo RepoRef, issue IssueRef, req IssueClose) (Issue, error) {
	const op = "CloseIssue"
	ctx = call(ctx, c.core, op, op)
	if err := githubCheckIssue(repo, issue); err != nil {
		return Issue{}, err
	}
	if err := checkClose(req, true); err != nil {
		return Issue{}, err
	}
	body := githubIssueUpdate{State: stateClosedName, StateReason: githubCloseReasonsSent[req.Reason], DuplicateIssueID: req.DuplicateOf}
	return c.writeIssue(ctx, op, githubIssueRow, http.MethodPatch, repo, githubIssuePath(issue), body)
}

func (c *githubClient) reopenIssue(ctx context.Context, repo RepoRef, issue IssueRef) (Issue, error) {
	const op = "ReopenIssue"
	ctx = call(ctx, c.core, op, op)
	if err := githubCheckIssue(repo, issue); err != nil {
		return Issue{}, err
	}
	return c.writeIssue(ctx, op, githubIssueRow, http.MethodPatch, repo, githubIssuePath(issue), githubIssueUpdate{State: stateOpenName})
}

// writeIssue sends one issue write declared as row, method on rest below
// repo, and answers the issue record it returns.
func (c *githubClient) writeIssue(ctx context.Context, op, row, method string, repo RepoRef, rest string, body any) (Issue, error) {
	var record githubwire.RestIssue
	if _, err := c.send(ctx, row, &transport.Request{Op: op, Method: method, Path: githubRepoRoute(repo, rest), Body: body, Into: &record}); err != nil {
		return Issue{}, err
	}
	return c.normalizeIssue(&record, repo), nil
}

// githubCheckIssue refuses a repository or an issue number no request may
// carry.
func githubCheckIssue(repo RepoRef, issue IssueRef) error {
	if err := githubCheckRepo(repo); err != nil {
		return err
	}
	return checkIssueRef(issue)
}

// githubIssuePath is one issue's route below its repository.
func githubIssuePath(issue IssueRef) string { return "/issues/" + strconv.Itoa(issue.Number) }

// githubLockReasonsSent is the lock route's lock_reason for each reason
// (https://docs.github.com/en/rest/issues/issues?apiVersion=2026-03-10#lock-an-issue).
var githubLockReasonsSent = map[LockReason]string{
	LockOffTopic: "off-topic", LockTooHeated: "too heated", LockResolved: memberResolved, LockSpam: memberSpam,
}

func (c *githubClient) editIssue(ctx context.Context, repo RepoRef, issue IssueRef, req *IssueEdit) (Issue, error) {
	const op = "EditIssue"
	ctx = call(ctx, c.core, op, op)
	if err := githubCheckIssue(repo, issue); err != nil {
		return Issue{}, err
	}
	if err := checkEdit(req, false); err != nil {
		return Issue{}, err
	}
	body := struct {
		Title *string `json:"title,omitempty"`
		Body  *string `json:"body,omitempty"`
	}{req.Title, req.Body}
	return c.writeIssue(ctx, op, githubIssueRow, http.MethodPatch, repo, githubIssuePath(issue), body)
}

func (c *githubClient) lockIssue(ctx context.Context, repo RepoRef, issue IssueRef, req IssueLock) error {
	const op = "LockIssue"
	ctx = call(ctx, c.core, op, op)
	if err := githubCheckIssue(repo, issue); err != nil {
		return err
	}
	if err := checkLock(req, true, false); err != nil {
		return err
	}
	body := struct {
		LockReason string `json:"lock_reason,omitempty"`
	}{githubLockReasonsSent[req.Reason]}
	_, err := c.send(ctx, "PUT /repos/{owner}/{repo}/issues/{number}/lock", &transport.Request{
		Op: op, Method: http.MethodPut, Path: githubRepoRoute(repo, githubIssuePath(issue)+"/lock"), Body: body,
	})
	return err
}

func (c *githubClient) unlockIssue(ctx context.Context, repo RepoRef, issue IssueRef) error {
	const op = "UnlockIssue"
	ctx = call(ctx, c.core, op, op)
	if err := githubCheckIssue(repo, issue); err != nil {
		return err
	}
	_, err := c.send(ctx, "DELETE /repos/{owner}/{repo}/issues/{number}/lock", &transport.Request{
		Op: op, Method: http.MethodDelete, Path: githubRepoRoute(repo, githubIssuePath(issue)+"/lock"),
	})
	return err
}

func (c *githubClient) addComment(ctx context.Context, repo RepoRef, issue IssueRef, req NewComment) (Comment, error) {
	const op = "AddComment"
	ctx = call(ctx, c.core, op, op)
	if err := githubCheckIssue(repo, issue); err != nil {
		return Comment{}, err
	}
	if err := checkComment(req); err != nil {
		return Comment{}, err
	}
	var record githubwire.RestComment
	if _, err := c.send(ctx, "POST /repos/{owner}/{repo}/issues/{number}/comments", &transport.Request{
		Op: op, Method: http.MethodPost, Path: githubRepoRoute(repo, githubIssuePath(issue)+"/comments"),
		Body: struct {
			Body string `json:"body"`
		}{req.Body}, Into: &record,
	}); err != nil {
		return Comment{}, err
	}
	author, kind := c.restAuthor(record.User)
	return Comment{
		ForgeID: record.ID, Body: record.Body, Author: author, AuthorKind: kind, WebURL: record.WebURL,
		CreatedAt: record.CreatedAt, UpdatedAt: record.UpdatedAt,
	}, nil
}
