package forgeapi

import (
	"context"
	"errors"
	"net/http"
	"net/url"

	"github.com/cplieger/forgeapi/v3/internal/giteawire"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// listOwners reads GET /user/orgs, the organizations the account belongs
// to. An organization record carries no page URL, so a row's is the
// instance's page of its name.
func (c *giteaClient) listOwners(ctx context.Context, opts ...ListOption) (Page[Owner], error) {
	const op = "ListOwners"
	ctx = call(ctx, c.core, op, op)
	set, err := ownerListing(opts)
	if err != nil {
		return Page[Owner]{}, err
	}
	walk, err := giteaPageWalkAt(c.core.PageCall(transport.CallName{Op: op, Scope: RepoRef{}.Encode()}, &set), Cursor(set.After))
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
	var rows []giteawire.Org
	query := url.Values{}
	err = c.pageQuery(ctx, op, query, &walk, ownersPerPage(set.PageBound))
	if err != nil {
		return ownersAfterFailure(items, walk.here(), err, c.partial)
	}
	resp, err := c.get(ctx, op, "GET /user/orgs", "/user/orgs", query, 0, &rows)
	// The Gitea family names no scope a program could read: its 403 here says it
	// in words alone, and has no other cause for an account that may be read.
	if fe, ok := errors.AsType[*transport.Failure](err); ok && !fe.Source && fe.Status == http.StatusForbidden && len(items) > 0 {
		return ownAlone(items, c.partial)
	}
	if err != nil {
		return ownersAfterFailure(items, walk.here(), err, c.partial)
	}
	for i := range rows {
		o := Owner{ForgeID: rows[i].ID, Login: rows[i].Name, Kind: OwnerOrg}
		if !ownerRowOK(&o) {
			return Page[Owner]{}, c.core.FailBody(ctx, op, transport.REST(http.MethodGet), resp, errOwnerRowIncomplete)
		}
		o.WebURL = c.core.WebBase().JoinPath(o.Login).String()
		items = append(items, o)
	}
	next := walk.next(len(rows))
	return Page[Owner]{Items: items, Next: next, Partial: c.pagePartial(len(items), next, walk.page)}, nil
}

// ownNamespace is the account read's answer as the owner it is.
func (c *giteaClient) ownNamespace(ctx context.Context, op string) (Owner, error) {
	var user giteawire.User
	resp, err := c.get(ctx, op, "GET /user", "/user", nil, 0, &user)
	if err != nil {
		return Owner{}, err
	}
	o := Owner{ForgeID: user.ID, Login: user.Login, Kind: OwnerUser, WebURL: user.WebURL}
	if !ownerRowOK(&o) {
		return Owner{}, c.core.FailBody(ctx, op, transport.REST(http.MethodGet), resp, errNoAccountID)
	}
	return o, nil
}
