package forgeapi

import (
	"context"
	"net/http"

	"github.com/cplieger/forgeapi/v3/internal/giteawire"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// The repository write rows.
const (
	giteaRepoRead   = "GET /repos/{owner}/{repo}"
	giteaRepoEdit   = "PATCH /repos/{owner}/{repo}"
	giteaRepoTopics = "PUT /repos/{owner}/{repo}/topics"
)

// The topics are written first, so the record's write, or for an edit of the
// topics alone the read after it, answers the topics as the instance saved
// them, which it lowercases and trims.
func (c *giteaClient) editRepo(ctx context.Context, repo RepoRef, req *RepoEdit) (Repository, error) {
	const op = "EditRepo"
	ctx = call(ctx, c.core, op, op)
	if err := giteaCheckRepo(repo); err != nil {
		return Repository{}, err
	}
	if err := checkRepoEdit(req, false); err != nil {
		return Repository{}, err
	}
	if req.Topics != nil {
		if _, err := c.send(ctx, giteaRepoTopics, &transport.Request{
			Op: op, Method: http.MethodPut, Path: "/repos/" + repo.Selector + "/topics",
			Body: struct {
				Topics []string `json:"topics"`
			}{req.topicsSent()},
		}); err != nil {
			return Repository{}, err
		}
	}
	if !req.editsRecord() {
		var record giteawire.Repo
		if _, err := c.get(ctx, op, giteaRepoRead, "/repos/"+repo.Selector, nil, 0, &record); err != nil {
			return Repository{}, err
		}
		return c.writtenRepo(&record), nil
	}
	body := struct {
		Description   *string `json:"description,omitempty"`
		Private       *bool   `json:"private,omitempty"`
		DefaultBranch *string `json:"default_branch,omitempty"`
	}{Description: req.Description, DefaultBranch: req.DefaultBranch}
	if req.Visibility != nil {
		private := *req.Visibility == VisibilityPrivate
		body.Private = &private
	}
	return c.writeRepo(ctx, op, repo, body)
}

func (c *giteaClient) archiveRepo(ctx context.Context, repo RepoRef, archived bool) (Repository, error) {
	op := archiveOp(archived)
	ctx = call(ctx, c.core, op, op)
	if err := giteaCheckRepo(repo); err != nil {
		return Repository{}, err
	}
	return c.writeRepo(ctx, op, repo, struct {
		Archived bool `json:"archived"`
	}{archived})
}

// writeRepo sends one repository record write and answers the record it
// returns.
func (c *giteaClient) writeRepo(ctx context.Context, op string, repo RepoRef, body any) (Repository, error) {
	var record giteawire.Repo
	if _, err := c.send(ctx, giteaRepoEdit, &transport.Request{
		Op: op, Method: http.MethodPatch, Path: "/repos/" + repo.Selector, Body: body, Into: &record,
	}); err != nil {
		return Repository{}, err
	}
	return c.writtenRepo(&record), nil
}

// writtenRepo is a write's repository record, its owner's kind the record's
// own where the release states one: unlike [giteaClient.readRepo], a write
// reads no owner after it.
func (c *giteaClient) writtenRepo(record *giteawire.Repo) Repository {
	repo := c.normalizeRepo(record)
	if c.typedUsers() {
		repo.Owner.Kind = ownerKindOf(record.Owner.Type)
	}
	return repo
}
