package forgeapi

import (
	"context"
	"net/http"
	"strconv"

	"github.com/cplieger/forgeapi/v3/internal/gitlabwire"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// gitlabIssueUpdate is the issue update's body (lib/api/issues.rb:413-421,
// issue_params at :118-136).
type gitlabIssueUpdate struct {
	DiscussionLocked *bool  `json:"discussion_locked,omitempty"`
	StateEvent       string `json:"state_event,omitempty"`
}

const gitlabIssueRow = "PUT /projects/{id}/issues/{iid}"

func (c *gitlabClient) createIssue(ctx context.Context, repo RepoRef, req *NewIssue) (Issue, error) {
	const op = "CreateIssue"
	ctx = call(ctx, c.core, op, createVariant(op, req.Labels))
	if err := gitlabCheckRepo(repo); err != nil {
		return Issue{}, err
	}
	if err := checkNewIssue(req); err != nil {
		return Issue{}, err
	}
	body := struct {
		Title       string   `json:"title"`
		Description string   `json:"description,omitempty"`
		Labels      []string `json:"labels,omitempty"`
	}{req.Title, req.Body, req.Labels}
	return c.writeIssue(ctx, op, "POST /projects/{id}/issues", http.MethodPost, gitlabProjectRoute(repo, "/issues"), repo, body)
}

func (c *gitlabClient) closeIssue(ctx context.Context, repo RepoRef, issue IssueRef, req IssueClose) (Issue, error) {
	const op = "CloseIssue"
	ctx = call(ctx, c.core, op, op)
	if err := gitlabCheckIssue(repo, issue); err != nil {
		return Issue{}, err
	}
	if err := checkClose(req, false); err != nil {
		return Issue{}, err
	}
	return c.writeIssue(ctx, op, gitlabIssueRow, http.MethodPut, gitlabIssuePath(repo, issue), repo, gitlabIssueUpdate{StateEvent: "close"})
}

func (c *gitlabClient) reopenIssue(ctx context.Context, repo RepoRef, issue IssueRef) (Issue, error) {
	const op = "ReopenIssue"
	ctx = call(ctx, c.core, op, op)
	if err := gitlabCheckIssue(repo, issue); err != nil {
		return Issue{}, err
	}
	return c.writeIssue(ctx, op, gitlabIssueRow, http.MethodPut, gitlabIssuePath(repo, issue), repo, gitlabIssueUpdate{StateEvent: "reopen"})
}

// writeIssue sends one issue write declared as row, method on route, and
// answers the issue record it returns.
func (c *gitlabClient) writeIssue(ctx context.Context, op, row, method string, route []transport.Part, repo RepoRef, body any) (Issue, error) {
	path, err := transport.BuildPath(route...)
	if err != nil {
		return Issue{}, err
	}
	var record gitlabwire.RestIssue
	if _, err := c.send(ctx, row, &transport.Request{Op: op, Method: method, Built: path, Body: body, Into: &record}); err != nil {
		return Issue{}, err
	}
	return c.normalizeIssue(&record, repo), nil
}

// gitlabCheckIssue refuses a project or an issue number no request may
// carry.
func gitlabCheckIssue(repo RepoRef, issue IssueRef) error {
	if err := gitlabCheckRepo(repo); err != nil {
		return err
	}
	return checkIssueRef(issue)
}

// gitlabIssuePath is one issue's route.
func gitlabIssuePath(repo RepoRef, issue IssueRef) []transport.Part {
	return gitlabProjectRoute(repo, "/issues/"+strconv.Itoa(issue.Number))
}

func (c *gitlabClient) editIssue(ctx context.Context, repo RepoRef, issue IssueRef, req *IssueEdit) (Issue, error) {
	const op = "EditIssue"
	ctx = call(ctx, c.core, op, op)
	if err := gitlabCheckIssue(repo, issue); err != nil {
		return Issue{}, err
	}
	if err := checkEdit(req, true); err != nil {
		return Issue{}, err
	}
	body := map[string]any{}
	if req.Title != nil {
		body["title"] = *req.Title
	}
	if req.Body != nil {
		body["description"] = *req.Body
	}
	if req.DueDate != nil {
		body["due_date"] = nil
		if !req.DueDate.IsZero() {
			body["due_date"] = req.DueDate.UTC().Format(gitlabDateLayout)
		}
	}
	return c.writeIssue(ctx, op, gitlabIssueRow, http.MethodPut, gitlabIssuePath(repo, issue), repo, body)
}

func (c *gitlabClient) lockIssue(ctx context.Context, repo RepoRef, issue IssueRef, req IssueLock) error {
	const op = "LockIssue"
	ctx = call(ctx, c.core, op, op)
	if err := gitlabCheckIssue(repo, issue); err != nil {
		return err
	}
	if err := checkLock(req, false, false); err != nil {
		return err
	}
	locked := true
	_, err := c.writeIssue(ctx, op, gitlabIssueRow, http.MethodPut, gitlabIssuePath(repo, issue), repo, gitlabIssueUpdate{DiscussionLocked: &locked})
	return err
}

func (c *gitlabClient) unlockIssue(ctx context.Context, repo RepoRef, issue IssueRef) error {
	const op = "UnlockIssue"
	ctx = call(ctx, c.core, op, op)
	if err := gitlabCheckIssue(repo, issue); err != nil {
		return err
	}
	locked := false
	_, err := c.writeIssue(ctx, op, gitlabIssueRow, http.MethodPut, gitlabIssuePath(repo, issue), repo, gitlabIssueUpdate{DiscussionLocked: &locked})
	return err
}

func (c *gitlabClient) addComment(ctx context.Context, repo RepoRef, issue IssueRef, req NewComment) (Comment, error) {
	const op = "AddComment"
	ctx = call(ctx, c.core, op, op)
	if err := gitlabCheckIssue(repo, issue); err != nil {
		return Comment{}, err
	}
	if err := checkComment(req); err != nil {
		return Comment{}, err
	}
	path, err := transport.BuildPath(gitlabProjectRoute(repo, "/issues/"+strconv.Itoa(issue.Number)+"/notes")...)
	if err != nil {
		return Comment{}, err
	}
	var record gitlabwire.RestNote
	if _, err := c.send(ctx, "POST /projects/{id}/issues/{iid}/notes", &transport.Request{
		Op: op, Method: http.MethodPost, Built: path, Into: &record,
		Body: struct {
			Body string `json:"body"`
		}{req.Body},
	}); err != nil {
		return Comment{}, err
	}
	out := Comment{ForgeID: record.ID, Body: record.Body, CreatedAt: record.CreatedAt, UpdatedAt: record.UpdatedAt}
	if record.Author != nil {
		out.Author = record.Author.Username
	}
	return out, nil
}
