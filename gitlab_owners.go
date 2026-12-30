package forgeapi

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/gitlabwire"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// errGitLabNoCurrentUser is a namespace read answering no user, or a user
// with no personal namespace.
var errGitLabNoCurrentUser = errors.New("the namespace read answered no current user with a namespace")

// listOwners reads GET /groups with the request defaults the spec table
// states, all_available=false and no min_access_level: the account's authorized groups, Minimal Access
// memberships among them (app/finders/groups_finder.rb), and never a public
// group it does not belong to. The API defaults all_available to whether the
// user can read every group (lib/api/groups.rb), so an administrator would
// otherwise answer the instance's every group.
func (c *gitlabClient) listOwners(ctx context.Context, opts ...ListOption) (Page[Owner], error) {
	const op = "ListOwners"
	ctx = call(ctx, c.core, op, op)
	set, err := ownerListing(opts)
	if err != nil {
		return Page[Owner]{}, err
	}
	walk, err := gitlabRestWalkAt(c.core.PageCall(transport.CallName{Op: op, Scope: RepoRef{}.Encode()}, &set), Cursor(set.After))
	if err != nil {
		return Page[Owner]{}, err
	}
	if bounded, ok := c.unpagedList[Owner](Cursor(set.After)); ok {
		return bounded, nil
	}
	var items []Owner
	if set.After == "" {
		own, ownErr := c.ownNamespace(ctx, op)
		if ownErr != nil {
			return Page[Owner]{}, ownErr
		}
		items = []Owner{own}
		if set.PageBound == 1 {
			return Page[Owner]{Items: items, Next: walk.here()}, nil
		}
	}
	query := url.Values{
		gitlabKeyPage:    {strconv.Itoa(walk.page)},
		gitlabKeyPerPage: {strconv.Itoa(ownersPerPage(set.PageBound))},
	}
	var rows []gitlabwire.RestNamespace
	resp, err := c.readListed(ctx, op, "GET /groups", []transport.Part{transport.Literal("/groups")}, query, nil, &rows)
	if lacksScope(err) && len(items) > 0 {
		return ownAlone(items, c.partial)
	}
	if err != nil {
		return ownersAfterFailure(items, walk.here(), err, c.partial)
	}
	for i := range rows {
		o := Owner{ForgeID: rows[i].ID, Login: rows[i].FullPath, Kind: OwnerOrg, WebURL: rows[i].WebURL}
		if !ownerRowOK(&o) {
			return Page[Owner]{}, c.core.FailBody(ctx, op, transport.REST(http.MethodGet), resp, errOwnerRowIncomplete)
		}
		items = append(items, o)
	}
	more, err := c.statesNext(ctx, op, resp, walk.page)
	if err != nil {
		return Page[Owner]{}, err
	}
	next := walk.next(more)
	return Page[Owner]{Items: items, Next: next, Partial: c.pagePartial(len(items), next, walk.page)}, nil
}

// ownNamespace is the authenticated user's personal namespace as the owner
// it is.
func (c *gitlabClient) ownNamespace(ctx context.Context, op string) (Owner, error) {
	var payload gitlabwire.CurrentPayload
	result, err := c.execute(ctx, op, gitlabwire.CurrentNamespace, map[string]any{}, &payload)
	if err != nil {
		return Owner{}, err
	}
	ex := transport.Document(http.MethodPost)
	if result.Partial {
		return Owner{}, c.core.Fail(ctx, op, ex, result.Answer, "", codes.KindUpstream,
			"the CurrentNamespace document answered in part")
	}
	user := payload.CurrentUser
	if user == nil || user.Namespace == nil {
		return Owner{}, c.core.FailBody(ctx, op, ex, result.Answer, errGitLabNoCurrentUser)
	}
	_, id, ok := gitlabwire.GlobalID(user.Namespace.ID)
	if !ok {
		return Owner{}, c.core.FailBody(ctx, op, ex, result.Answer, errGitLabGlobalIDUnreadable)
	}
	o := Owner{ForgeID: id, Login: user.Namespace.FullPath, Kind: OwnerUser, WebURL: user.WebURL}
	if !ownerRowOK(&o) {
		return Owner{}, c.core.FailBody(ctx, op, ex, result.Answer, errGitLabNoCurrentUser)
	}
	return o, nil
}
