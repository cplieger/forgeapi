package forgeapi

import (
	"context"
	"net/http"

	"github.com/cplieger/forgeapi/v3/internal/gitlabwire"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

func (c *gitlabClient) editRepo(ctx context.Context, repo RepoRef, req *RepoEdit) (Repository, error) {
	const op = "EditRepo"
	ctx = call(ctx, c.core, op, op)
	if err := gitlabCheckRepo(repo); err != nil {
		return Repository{}, err
	}
	if err := checkRepoEdit(req, true); err != nil {
		return Repository{}, err
	}
	body := struct {
		Description   *string   `json:"description,omitempty"`
		Topics        *[]string `json:"topics,omitempty"`
		DefaultBranch *string   `json:"default_branch,omitempty"`
		Visibility    string    `json:"visibility,omitempty"`
	}{Description: req.Description, DefaultBranch: req.DefaultBranch}
	if req.Visibility != nil {
		body.Visibility = req.Visibility.String()
	}
	if req.Topics != nil {
		topics := req.topicsSent()
		body.Topics = &topics
	}
	return c.writeRepo(ctx, op, "PUT /projects/{id}", http.MethodPut, gitlabProjectRoute(repo, ""), body)
}

func (c *gitlabClient) archiveRepo(ctx context.Context, repo RepoRef, archived bool) (Repository, error) {
	op := archiveOp(archived)
	ctx = call(ctx, c.core, op, op)
	if err := gitlabCheckRepo(repo); err != nil {
		return Repository{}, err
	}
	verb := "/unarchive"
	if archived {
		verb = "/archive"
	}
	return c.writeRepo(ctx, op, "POST /projects/{id}"+verb, http.MethodPost, gitlabProjectRoute(repo, verb), nil)
}

// writeRepo sends one project write declared as row, method on route, and
// answers the project record it returns.
func (c *gitlabClient) writeRepo(ctx context.Context, op, row, method string, route []transport.Part, body any) (Repository, error) {
	path, err := transport.BuildPath(route...)
	if err != nil {
		return Repository{}, err
	}
	var record gitlabwire.RestProject
	if _, err := c.send(ctx, row, &transport.Request{Op: op, Method: method, Built: path, Body: body, Into: &record}); err != nil {
		return Repository{}, err
	}
	return gitlabNormalizeRepo(c.core, &record), nil
}
