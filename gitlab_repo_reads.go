package forgeapi

import (
	"context"
	"net/http"
	"net/url"

	"github.com/cplieger/forgeapi/v3/internal/codes"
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
	resp, err := c.readListed(ctx, op, "GET /projects/{id}/repository/commits/{sha}",
		append(gitlabProjectRoute(repo, "/repository/commits/"), transport.Ref(ref)), url.Values{"stats": {memberFalse}}, nil, &record)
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
	if !fullCommitID(record.ID) {
		return Commit{}, c.core.Fail(ctx, op, transport.REST(http.MethodGet), resp, CodeAnswerMismatch, codes.KindUpstream,
			"the commit read answered no full commit id")
	}
	return Commit{
		SHA: record.ID, Message: record.Message, Author: record.AuthorName,
		AuthoredAt: record.AuthoredDate, CommittedAt: record.CommittedDate, WebURL: record.WebURL, Parents: record.ParentIDs,
	}, nil
}
