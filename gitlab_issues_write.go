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
	StateEvent string `json:"state_event,omitempty"`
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
