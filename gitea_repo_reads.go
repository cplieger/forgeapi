package forgeapi

import (
	"context"
	"net/http"
	"net/url"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/giteawire"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

func (c *giteaClient) resolveRef(ctx context.Context, repo RepoRef, ref string) (Commit, error) {
	const op = "ResolveRef"
	ctx = call(ctx, c.core, op, op)
	if err := giteaCheckRepo(repo); err != nil {
		return Commit{}, err
	}
	var record giteawire.Commit
	addr := &giteaAddress{named: repo}
	query := url.Values{"stat": {memberFalse}, "verification": {memberFalse}, "files": {memberFalse}}
	if err := c.readRefAt(ctx, op, "GET /repos/{owner}/{repo}/git/commits/{ref}", addr, "/git/commits/", ref, "", query, &record); err != nil {
		return Commit{}, err
	}
	if addr.successor != nil {
		moved, err := c.listMoved(ctx, op, addr)
		if err != nil {
			return Commit{}, err
		}
		return Commit{}, c.stale(ctx, op, addr.answer, moved.To, moved.ForgeID)
	}
	if !fullCommitID(record.SHA) {
		return Commit{}, c.core.Fail(ctx, op, transport.REST(http.MethodGet), addr.answer, CodeAnswerMismatch, codes.KindUpstream,
			"the commit read answered no full commit id")
	}
	parents := make([]string, 0, len(record.Parents))
	for _, p := range record.Parents {
		parents = append(parents, p.SHA)
	}
	return Commit{
		SHA: record.SHA, Message: record.Commit.Message, Author: record.Commit.Author.Name,
		AuthoredAt: record.Commit.Author.Date, CommittedAt: record.Commit.Committer.Date, WebURL: record.WebURL, Parents: parents,
	}, nil
}
