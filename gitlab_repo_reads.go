package forgeapi

import (
	"context"
	"net/url"

	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// The tree route's query keys a read sets: the commit it lists at, and a
// keyset page's position as the next link names it
// (lib/gitlab/pagination/gitaly_keyset_pager.rb).
const (
	gitlabKeyPageToken = "page_token"
)

// readCommit reads the commit ref names into out. The route computes diff
// statistics by default (lib/api/commits.rb), so the read sends stats=false.
func (c *gitlabClient) readCommit(ctx context.Context, op string, repo RepoRef, ref string, out any) (*transport.Response, error) {
	return c.readListed(ctx, op, "GET /projects/{id}/repository/commits/{sha}",
		append(gitlabProjectRoute(repo, "/repository/commits/"), transport.Ref(ref)), url.Values{"stats": {memberFalse}}, nil, out)
}
