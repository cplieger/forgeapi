package forgeapi

import (
	"context"
	"net/http"
	"net/url"
	"strings"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/giteawire"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// giteaAddress is the repository one call addresses. Both products answer a moved
// repository's old path with a 301 to its new path, so a followed hop names the
// successor at no further request, and every later request of the call addresses it:
// a move costs a call one request however many reads it makes.
type giteaAddress struct {
	// successor is the repository a followed hop named, nil while none has.
	successor *RepoRef
	// answer is the last answer a read through this address got, which each
	// reader judges its own read by.
	answer *transport.Response
	// hop is the answer that named the successor, nil while none has: the
	// move a stale refusal reports.
	hop *transport.Response
	// named is the repository the caller passed, the zero reference on a list whose
	// rows each name their own.
	named RepoRef
}

// current is the repository the call's next request addresses.
func (a *giteaAddress) current() RepoRef {
	if a.successor != nil {
		return *a.successor
	}
	return a.named
}

// route is the path of one route under the repository the next request addresses.
func (a *giteaAddress) route(rest string) string {
	return "/repos/" + a.current().Selector + rest
}

// readAt is [giteaClient.get] for a route under the call's repository. A followed hop
// naming no repository this family addresses is the moved refusal naming no new home,
// since rows from an address the caller did not name are not an ordinary answer, and
// so is a new home that refused the read or answered a body that did not decode; an
// answer cut before its body arrived leaves no response to read the hop from, so it
// is the transport failure, and a retry names the move.
func (c *giteaClient) readAt(ctx context.Context, op, row string, a *giteaAddress, rest string, query url.Values, out any) error {
	resp, err := c.get(ctx, op, row, a.route(rest), query, 0, out)
	return c.followAt(ctx, op, a, resp, err)
}

// readRefAt is [giteaClient.readAt] for a route carrying ref, a branch, tag
// or commit, as one argument with its "/" encoded: Forgejo routes it as one
// {ref} segment (routers/api/v1/api.go:1069 at v17.0.3).
func (c *giteaClient) readRefAt(ctx context.Context, op, row string, a *giteaAddress, under, ref, rest string, query url.Values, out any) error {
	path, err := transport.BuildPath(transport.Literal(a.route(under)), transport.Ref(ref), transport.Literal(rest))
	if err != nil {
		return err
	}
	resp, err := c.core.Do(ctx, declare(c.core, row, &transport.Request{
		Op: op, Method: http.MethodGet, Built: path, Query: query, Page: giteaPageIn(query), Into: out,
	}))
	return c.followAt(ctx, op, a, resp, err)
}

// followAt is the verdict on one read of a's repository: the answer kept,
// and a followed hop the successor or the moved refusal.
func (c *giteaClient) followAt(ctx context.Context, op string, a *giteaAddress, resp *transport.Response, err error) error {
	a.answer = resp
	if resp == nil || !resp.Redirected || transport.ContextSentinel(err) != nil {
		return err
	}
	to := c.repoAt(resp)
	switch {
	case to == nil:
		return c.stale(ctx, op, resp, nil, 0)
	case to.ID == a.current().Encode():
		return err
	case err != nil:
		return c.stale(ctx, op, resp, nil, 0)
	}
	a.successor, a.hop = to, resp
	return nil
}

// moved is the refusal of a call whose answer has no move carrier once its
// repository moved, nil while it has not: a silent answer would be a stale bookmark.
// record is the followed read's answer, the new home itself.
func (c *giteaClient) moved(ctx context.Context, op string, a *giteaAddress, record *giteawire.Repo) error {
	if a.successor == nil {
		return nil
	}
	if record.FullName == "" {
		return c.stale(ctx, op, a.hop, nil, record.ID)
	}
	home := c.normalizeRepo(record)
	return c.stale(ctx, op, a.hop, &home, record.ID)
}

// repoAt is the repository where resp's exchange ended on this connection, nil where it
// names none the family's selector rule admits: a redirect's location is upstream
// input on its way into a request path.
func (c *giteaClient) repoAt(resp *transport.Response) *RepoRef {
	rest, ok := c.core.EndedUnderAPI(resp)
	if !ok {
		return nil
	}
	tail, ok := strings.CutPrefix(rest, "/repos/")
	if !ok {
		return nil
	}
	owner, tail, _ := strings.Cut(tail, "/")
	name, _, _ := strings.Cut(tail, "/")
	owner, ownerErr := url.PathUnescape(owner)
	name, nameErr := url.PathUnescape(name)
	if ownerErr != nil || nameErr != nil {
		return nil
	}
	selector := owner + "/" + name
	if ValidateSelector(FamilyGitea, selector) != nil {
		return nil
	}
	ref := giteaRepoRef(selector)
	return &ref
}

// listMoved is the move one call's address followed, nil where it followed
// none: the hop names the new home's path, which one read there turns into
// the repository; a home that read cannot answer is the moved refusal.
func (c *giteaClient) listMoved(ctx context.Context, op string, a *giteaAddress) (*Move, error) {
	if a.successor == nil {
		return nil, nil
	}
	var record giteawire.Repo
	if _, err := c.get(ctx, op, "GET /repos/{owner}/{repo}", "/repos/"+a.successor.Selector, nil, 0, &record); err != nil || record.FullName == "" {
		return nil, c.stale(ctx, op, a.hop, nil, 0)
	}
	home := c.normalizeRepo(&record)
	return &Move{ForgeID: record.ID, To: &home}, nil
}

// movedAt is the stale refusal of a repository whose read through addr
// followed a move, with its new home, nil where none moved.
func (c *giteaClient) movedAt(ctx context.Context, op string, addr *giteaAddress) error {
	moved, err := c.listMoved(ctx, op, addr)
	switch {
	case err != nil:
		return err
	case moved != nil:
		return c.stale(ctx, op, addr.hop, moved.To, moved.ForgeID)
	}
	return nil
}

// stale is the refusal of a read whose repository moved, naming the new home where the
// followed read answered it; without one the remedy is relisting.
func (c *giteaClient) stale(ctx context.Context, op string, answer *transport.Response, to *Repository, forgeID int64) error {
	reason := "this repository answered from another address, which on this family is a rename or a transfer, and no readable repository answered there, so re-point by listing the repositories again"
	if to != nil {
		reason = "this repository answered from another address, which on this family is a rename or a transfer; its new home is named here, so re-point the reference that was stored"
	}
	fe := c.core.Fail(ctx, op, transport.REST(http.MethodGet), answer, CodeRepoRefStale, codes.KindMoved, reason)
	return movedError(fe, forgeID, to)
}
