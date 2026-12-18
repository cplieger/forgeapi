package forgeapi

import (
	"context"
	"net/http"
	"net/url"

	"github.com/cplieger/forgeapi/v3/internal/gitlabwire"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

func (c *gitlabClient) resolveRef(ctx context.Context, repo RepoRef, ref string) (Commit, error) {
	const op = "ResolveRef"
	ctx = call(ctx, c.core, op, op)
	if err := gitlabCheckRepo(repo); err != nil {
		return Commit{}, err
	}
	var record gitlabwire.Commit
	resp, err := c.readCommit(ctx, op, repo, ref, &record)
	if err != nil {
		return Commit{}, err
	}
	moved, err := c.listMoved(ctx, op, resp)
	if err != nil {
		return Commit{}, err
	}
	if moved != nil {
		return Commit{}, c.movedRead(ctx, op, resp, moved)
	}
	commit := Commit{
		SHA: record.ID, Message: record.Message, Author: record.AuthorName,
		AuthoredAt: record.AuthoredDate, CommittedAt: record.CommittedDate, WebURL: record.WebURL, Parents: record.ParentIDs,
	}
	if !fullCommit(&commit, ref) {
		return Commit{}, commitMismatch(ctx, c.core, op, transport.REST(http.MethodGet), resp)
	}
	return commit, nil
}

// readCommit reads the commit ref names into out. The route computes diff
// statistics by default (lib/api/commits.rb), so the read sends stats=false.
func (c *gitlabClient) readCommit(ctx context.Context, op string, repo RepoRef, ref string, out any) (*transport.Response, error) {
	return c.readListed(ctx, op, "GET /projects/{id}/repository/commits/{sha}",
		append(gitlabProjectRoute(repo, "/repository/commits/"), transport.Ref(ref)), url.Values{"stats": {memberFalse}}, nil, out)
}
