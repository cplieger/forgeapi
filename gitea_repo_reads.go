package forgeapi

import (
	"context"
	"net/http"
	"net/url"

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
	if err := c.movedAt(ctx, op, addr); err != nil {
		return Commit{}, err
	}
	parents := make([]string, 0, len(record.Parents))
	for _, p := range record.Parents {
		parents = append(parents, p.SHA)
	}
	commit := Commit{
		SHA: record.SHA, Message: record.Commit.Message, Author: record.Commit.Author.Name,
		AuthoredAt: record.Commit.Author.Date, CommittedAt: record.Commit.Committer.Date, WebURL: record.WebURL, Parents: parents,
	}
	if !fullCommit(&commit, ref) {
		return Commit{}, commitMismatch(ctx, c.core, op, transport.REST(http.MethodGet), addr.answer)
	}
	return commit, nil
}
