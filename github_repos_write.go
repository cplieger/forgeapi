package forgeapi

import (
	"context"
	"net/http"

	"github.com/cplieger/forgeapi/v3/internal/githubwire"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// The repository write rows.
const (
	githubRepoRead   = "GET /repos/{owner}/{repo}"
	githubRepoEdit   = "PATCH /repos/{owner}/{repo}"
	githubRepoTopics = "PUT /repos/{owner}/{repo}/topics"
)

// The topics are written first, so the record's write, or for an edit of the
// topics alone the read after it, answers the topics as GitHub saved them.
func (c *githubClient) editRepo(ctx context.Context, repo RepoRef, req *RepoEdit) (Repository, error) {
	const op = "EditRepo"
	ctx = call(ctx, c.core, op, op)
	if err := githubCheckRepo(repo); err != nil {
		return Repository{}, err
	}
	if err := checkRepoEdit(req, true); err != nil {
		return Repository{}, err
	}
	if req.Topics != nil {
		if _, err := c.send(ctx, githubRepoTopics, &transport.Request{
			Op: op, Method: http.MethodPut, Path: githubRepoRoute(repo, "/topics"),
			Body: struct {
				Names []string `json:"names"`
			}{req.topicsSent()},
		}); err != nil {
			return Repository{}, err
		}
	}
	if !req.editsRecord() {
		var record githubwire.RestRepo
		if err := c.readRepoJSON(ctx, op, githubRepoRead, githubRepoRoute(repo, ""), nil, &record); err != nil {
			return Repository{}, err
		}
		return githubNormalizeRepo(c.core, &record), nil
	}
	body := struct {
		Description   *string `json:"description,omitempty"`
		DefaultBranch *string `json:"default_branch,omitempty"`
		Visibility    string  `json:"visibility,omitempty"`
	}{Description: req.Description, DefaultBranch: req.DefaultBranch}
	if req.Visibility != nil {
		body.Visibility = req.Visibility.String()
	}
	return c.writeRepo(ctx, op, repo, body)
}

func (c *githubClient) archiveRepo(ctx context.Context, repo RepoRef, archived bool) (Repository, error) {
	op := archiveOp(archived)
	ctx = call(ctx, c.core, op, op)
	if err := githubCheckRepo(repo); err != nil {
		return Repository{}, err
	}
	return c.writeRepo(ctx, op, repo, struct {
		Archived bool `json:"archived"`
	}{archived})
}

// writeRepo sends one repository record write and answers the record it
// returns.
func (c *githubClient) writeRepo(ctx context.Context, op string, repo RepoRef, body any) (Repository, error) {
	var record githubwire.RestRepo
	if _, err := c.send(ctx, githubRepoEdit, &transport.Request{
		Op: op, Method: http.MethodPatch, Path: githubRepoRoute(repo, ""), Body: body, Into: &record,
	}); err != nil {
		return Repository{}, err
	}
	return githubNormalizeRepo(c.core, &record), nil
}
