package github

import (
	"context"
	"net/http"

	"github.com/cplieger/forgeapi/v4"
	"github.com/cplieger/forgeapi/v4/internal/bridge"
	"github.com/cplieger/forgeapi/v4/internal/codes"
	"github.com/cplieger/forgeapi/v4/internal/transport"
)

// The request-body fields several mutations share, and the two document variables every
// repository-addressed document of this product takes.
const (
	keyState  = "state"
	keyTitle  = "title"
	keyBody   = "body"
	keyLabels = "labels"
	keyDraft  = "draft"
	varOwner  = "owner"
	varName   = "name"
	varFirst  = "first"
	varAfter  = "after"
)

// Whoami implements [forgeapi.Identity]. This product reports the credential's
// granted scopes in a response HEADER rather than in the account body, which
// was measured on a classic OAuth token, so a grant capability rests on
// evidence rather than on inference. A fine-grained token is documented to report
// an empty set there and was not measured, so on that credential kind the same
// capability degrades to unknown rather than to none. The account body's own
// email is the PUBLIC profile one and is null where the profile carries none.
func (c *Client) Whoami(ctx context.Context) (forgeapi.Account, error) {
	v, err := c.whoami(ctx)
	return v, bridge.Err(err)
}

func (c *Client) whoami(ctx context.Context) (forgeapi.Account, error) {
	const op = "Whoami"
	ctx = transport.Call(ctx, op)
	user, resp, err := c.readUser(ctx, op)
	if err != nil {
		return forgeapi.Account{}, err
	}
	scopes := scopesOf(resp.Header)
	// The scope header this read already carried is what the grant capability
	// answers from, so recording it here is what prices that accessor at nothing
	// on a connection whose identity has been read.
	c.heldGrant(resp, scopes)
	return forgeapi.Account{
		Login:  user.Login,
		Name:   user.Name,
		Email:  user.Email,
		WebURL: user.WebURL,
		Scopes: scopes,
	}, nil
}

// ListRepos implements [forgeapi.Repos].
//
// Without an owner scope it asks the identity-scoped route for the repositories the
// CREDENTIAL can reach, with no affiliation or visibility filter. Each row carries its
// own affordances but the merge strategies: this product's minimal repository
// representation omits all three flags, measured, so a row answers an empty set with
// evidence saying why and a caller that needs them pays [Client.RepoAffordances].
func (c *Client) ListRepos(ctx context.Context, opts ...forgeapi.ListOption) (forgeapi.Page[forgeapi.Repository], error) {
	v, err := c.listRepos(ctx, opts...)
	return v, bridge.Err(err)
}

func (c *Client) listRepos(ctx context.Context, opts ...forgeapi.ListOption) (forgeapi.Page[forgeapi.Repository], error) {
	const op = "ListRepos"
	ctx = transport.Call(ctx, op)
	set, err := listOptions(opts)
	if err != nil {
		return forgeapi.Page[forgeapi.Repository]{}, err
	}
	if set.OwnerSet {
		return c.ownedRepos(ctx, op, &set)
	}
	query, walk, err := c.listQuery(op, forgeapi.RepoRef{}, &set)
	if err != nil {
		return forgeapi.Page[forgeapi.Repository]{}, err
	}
	if bounded, ok := c.unpagedList[forgeapi.Repository](walk.here()); ok {
		return bounded, nil
	}
	var rows []restRepo
	resp, err := c.readJSON(ctx, op, "/user/repos", query, &rows)
	if err != nil {
		if deferred, ok := c.deferredPage[forgeapi.Repository](err); ok {
			return deferred, nil
		}
		return forgeapi.Page[forgeapi.Repository]{}, err
	}
	items := make([]forgeapi.Repository, 0, len(rows))
	for i := range rows {
		if rows[i].FullName == "" {
			return forgeapi.Page[forgeapi.Repository]{}, c.core.FailBody(ctx, op, transport.REST(http.MethodGet), resp, errFullNameEmpty)
		}
		items = append(items, normalizeRepo(&rows[i]))
	}
	next := walk.nextAfter(resp, len(rows))
	return forgeapi.Page[forgeapi.Repository]{
		Items:   items,
		Next:    next,
		Partial: c.pagePartial(len(rows), next, walk.page),
	}, nil
}

// ownedRepos is the repository listing under an owner scope: one owner's repositories
// through the document, because no REST route lists a user's private repositories and
// an organization's alike in one request a page. A null owner is the schema's answer
// for a login no user or organization holds, unless an error other than NOT_FOUND
// nulled it.
func (c *Client) ownedRepos(ctx context.Context, op string, set *transport.ListSettings) (forgeapi.Page[forgeapi.Repository], error) {
	call := c.core.PageCall(op, forgeapi.RepoRef{}.Encode(), set)
	after, err := decodeAfter(call, forgeapi.Cursor(set.After))
	if err != nil {
		return forgeapi.Page[forgeapi.Repository]{}, err
	}
	if bounded, ok := c.unpagedList[forgeapi.Repository](forgeapi.Cursor(set.After)); ok {
		return bounded, nil
	}
	var payload docOwnerPayload
	result, err := c.execute(ctx, op, repoOwned, map[string]any{
		varOwner: set.Owner,
		varFirst: min(set.PageBound, repoOwnedPageCeiling),
		varAfter: nullableString(after),
	}, &payload)
	if err != nil {
		if deferred, ok := c.deferredPage[forgeapi.Repository](err); ok {
			return deferred, nil
		}
		return forgeapi.Page[forgeapi.Repository]{}, err
	}
	if payload.Owner == nil {
		if result.RootFailure != "" {
			return forgeapi.Page[forgeapi.Repository]{}, c.core.Fail(ctx, op, transport.Document(http.MethodPost), result.Answer,
				"", codes.KindUpstream,
				"the RepoOwned document could not resolve the owner: "+result.RootFailure)
		}
		return forgeapi.Page[forgeapi.Repository]{}, c.core.Fail(ctx, op, transport.Document(http.MethodPost), result.Answer,
			forgeapi.CodeOwnerUnresolved, codes.KindNotFound,
			"the instance resolves no user or organization for this owner")
	}
	rows := payload.Owner.Repositories
	if rows == nil {
		return forgeapi.Page[forgeapi.Repository]{}, c.core.FailBody(ctx, op, transport.Document(http.MethodPost), result.Answer, errRepositoriesNull)
	}
	items := make([]forgeapi.Repository, 0, len(rows.Nodes))
	for i := range rows.Nodes {
		if rows.Nodes[i].NameWithOwner == "" {
			return forgeapi.Page[forgeapi.Repository]{}, c.core.FailBody(ctx, op, transport.Document(http.MethodPost), result.Answer, errNameWithOwnerEmpty)
		}
		items = append(items, c.normalizeOwnedRepo(&rows.Nodes[i]))
	}
	page := forgeapi.Page[forgeapi.Repository]{Items: items, Next: documentNext(call, rows.PageInfo)}
	if result.Partial {
		page.Partial = c.partial(forgeapi.PartialGraphQLPartial, len(items))
	}
	return page, nil
}

// documentNext is the continuation one page of a document connection mints for call,
// empty on its last page.
func documentNext(call transport.PageCall, info docPageInfo) forgeapi.Cursor {
	if !info.HasNextPage {
		return ""
	}
	return encodeAfter(call, info.EndCursor)
}
