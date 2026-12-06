package gitea

import (
	"context"
	"net/http"
	"strconv"

	"github.com/cplieger/forgeapi/v4"
	"github.com/cplieger/forgeapi/v4/internal/bridge"
	"github.com/cplieger/forgeapi/v4/internal/codes"
	"github.com/cplieger/forgeapi/v4/internal/transport"
)

// Whoami implements [forgeapi.Identity].
func (c *Client) Whoami(ctx context.Context) (forgeapi.Account, error) {
	v, err := c.whoami(ctx)
	return v, bridge.Err(err)
}

func (c *Client) whoami(ctx context.Context) (forgeapi.Account, error) {
	const op = "Whoami"
	ctx = transport.Call(ctx, op)
	var user wireUser
	if err := c.readJSON(ctx, op, "/user", nil, &user); err != nil {
		return forgeapi.Account{}, err
	}
	return forgeapi.Account{
		Login:  user.Login,
		Name:   user.FullName,
		Email:  user.Email,
		WebURL: user.WebURL,
		Scopes: user.Scopes,
	}, nil
}

// ListRepos implements [forgeapi.Repos].
//
// Under an owner it reads the owner's own route, which both products resolve for a
// user and an organization alike and which pages in SQL before dropping the rows the
// caller has no unit access to, so its walk continues from the stated total. Its 404
// is an owner the instance does not hold (services/context/user.go), so it carries
// [forgeapi.CodeOwnerUnresolved].
func (c *Client) ListRepos(ctx context.Context, opts ...forgeapi.ListOption) (forgeapi.Page[forgeapi.Repository], error) {
	v, err := c.listRepos(ctx, opts...)
	return v, bridge.Err(err)
}

func (c *Client) listRepos(ctx context.Context, opts ...forgeapi.ListOption) (forgeapi.Page[forgeapi.Repository], error) {
	const op = "ListRepos"
	ctx = transport.Call(ctx, op)
	set, query, walk, err := c.listing(op, forgeapi.RepoRef{}, opts)
	if err != nil {
		return forgeapi.Page[forgeapi.Repository]{}, err
	}
	if page, ok := c.unpagedList[forgeapi.Repository](walk.here()); ok {
		return page, nil
	}
	route := "/user/repos"
	if set.OwnerSet {
		route = "/users/" + set.Owner + "/repos"
	}
	var rows []wireRepo
	resp, err := c.readPageResponse(ctx, op, route, query, ownerStatus(&set, http.StatusNotFound), &walk, set.PageBound, &rows)
	if err != nil {
		if page, ok := c.deferredPage[forgeapi.Repository](err); ok {
			return page, nil
		}
		return forgeapi.Page[forgeapi.Repository]{}, err
	}
	items := make([]forgeapi.Repository, 0, len(rows))
	for i := range rows {
		if rows[i].FullName == "" {
			return forgeapi.Page[forgeapi.Repository]{}, c.core.FailBody(ctx, op, transport.REST(http.MethodGet), resp, errFullNameEmpty)
		}
		items = append(items, c.normalizeRepo(&rows[i]))
	}
	next := walk.next(len(rows))
	if set.OwnerSet {
		total, err := strconv.Atoi(resp.Header.Get("X-Total-Count"))
		if err != nil || total < 0 {
			return forgeapi.Page[forgeapi.Repository]{}, c.core.Fail(ctx, op, transport.REST(http.MethodGet), resp, forgeapi.CodeValidation,
				codes.KindUpstream, "the owner's repositories answered no X-Total-Count it can count by, which is what says whether a further page exists")
		}
		next = walk.nextOfTotal(total)
	}
	return forgeapi.Page[forgeapi.Repository]{
		Items:   items,
		Next:    next,
		Partial: c.pagePartial(len(rows), next, walk.page),
	}, nil
}
