package gitlab

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/cplieger/forgeapi/v4"
	"github.com/cplieger/forgeapi/v4/internal/bridge"
	"github.com/cplieger/forgeapi/v4/internal/codes"
	"github.com/cplieger/forgeapi/v4/internal/transport"
)

// Whoami implements [forgeapi.Identity].
//
// [forgeapi.Account.Scopes] is nil on this product and that is a cannot-supply rather
// than an omission: the identity route carries no scope list, and the route that does
// describes one token rather than the connection's grant, so a scope set read there
// would answer a different question from the one this field asks.
func (c *Client) Whoami(ctx context.Context) (forgeapi.Account, error) {
	v, err := c.whoami(ctx)
	return v, bridge.Err(err)
}

func (c *Client) whoami(ctx context.Context) (forgeapi.Account, error) {
	const op = "Whoami"
	ctx = transport.Call(ctx, op)
	var user restUser
	if _, err := c.readJSON(ctx, op, "/user", nil, &user); err != nil {
		return forgeapi.Account{}, err
	}
	return forgeapi.Account{
		Login:  user.Username,
		Name:   user.Name,
		Email:  user.Email,
		WebURL: user.WebURL,
	}, nil
}

// ListRepos implements [forgeapi.Repos].
//
// Without an owner scope it asks for the projects the credential is a MEMBER of, which
// is this operation's published question read against a product whose unfiltered
// project list is every project the instance makes visible. On a hosted instance that list is millions of
// rows in no order a consumer asked for, so sending no filter would answer a
// different question at a price no page bound reaches; the sibling family answers the
// same operation from the credential's own repositories for the same reason.
func (c *Client) ListRepos(ctx context.Context, opts ...forgeapi.ListOption) (forgeapi.Page[forgeapi.Repository], error) {
	v, err := c.listRepos(ctx, opts...)
	return v, bridge.Err(err)
}

func (c *Client) listRepos(ctx context.Context, opts ...forgeapi.ListOption) (forgeapi.Page[forgeapi.Repository], error) {
	const op = "ListRepos"
	ctx = transport.Call(ctx, op)
	set, err := listing(opts)
	if err != nil {
		return forgeapi.Page[forgeapi.Repository]{}, err
	}
	if set.OwnerSet {
		return c.ownedProjects(ctx, op, &set)
	}
	query, walk, err := c.restQuery(op, forgeapi.RepoRef{}, &set)
	if err != nil {
		return forgeapi.Page[forgeapi.Repository]{}, err
	}
	query.Set("membership", "true")
	if bounded, ok := c.unpagedList[forgeapi.Repository](walk.here()); ok {
		return bounded, nil
	}
	return c.projectPage(ctx, op, "/projects", query, &set, walk)
}

// ownedProjects is the project listing under an owner scope: a group's projects and
// its subgroups', never the ones shared into it, or, where a one-segment owner names
// no group, the user's personal namespace. The group route answers 404 for a user, so
// only a first page spends the second request, and the continuation names the route.
func (c *Client) ownedProjects(ctx context.Context, op string, set *transport.ListSettings) (forgeapi.Page[forgeapi.Repository], error) {
	walk, err := ownedWalkAt(c.core.PageCall(op, forgeapi.RepoRef{}.Encode(), set), forgeapi.Cursor(set.After))
	if err != nil {
		return forgeapi.Page[forgeapi.Repository]{}, err
	}
	if bounded, ok := c.unpagedList[forgeapi.Repository](walk.here()); ok {
		return bounded, nil
	}
	owner, err := c.ownerRoutes(ctx, op, set.Owner)
	if err != nil {
		return forgeapi.Page[forgeapi.Repository]{}, err
	}
	query := url.Values{keyPage: {strconv.Itoa(walk.page)}, keyPerPage: {strconv.Itoa(set.PageBound)}}
	if owner.group == "" && walk.page == 1 {
		walk.prefix = userCursorPrefix
	}
	if walk.prefix == userCursorPrefix {
		return c.userProjects(ctx, op, owner, query, set, walk)
	}
	if owner.group == "" {
		return forgeapi.Page[forgeapi.Repository]{}, c.ownerUnresolved(ctx, op, owner.lookup)
	}
	query.Set("include_subgroups", "true")
	query.Set("with_shared", "false")
	page, err := c.projectPage(ctx, op, "/groups/"+owner.group+"/projects", query, set, walk)
	var fe *transport.Failure
	if walk.page != 1 || owner.user == "" || !asForgeError(err, &fe) || fe.Code != forgeapi.CodeOwnerUnresolved {
		return page, err
	}
	walk.prefix = userCursorPrefix
	return c.userProjects(ctx, op, owner, url.Values{keyPage: {"1"}, keyPerPage: {strconv.Itoa(set.PageBound)}}, set, walk)
}

// userProjects reads one page of the owner's personal namespace.
func (c *Client) userProjects(ctx context.Context, op string, owner ownerRoutes, query url.Values, set *transport.ListSettings, walk restWalk) (forgeapi.Page[forgeapi.Repository], error) {
	if owner.user == "" {
		return forgeapi.Page[forgeapi.Repository]{}, c.ownerUnresolved(ctx, op, owner.lookup)
	}
	return c.projectPage(ctx, op, "/users/"+owner.user+"/projects", query, set, walk)
}

// ownerRoutes is where an owner-scoped list addresses its owner: the group route's
// escaped :id and the user route's :user_id, each empty where no such namespace can
// hold the name.
type ownerRoutes struct {
	// lookup is the answer the routes were resolved on, nil where the name alone
	// addressed them.
	lookup      *transport.Response
	group, user string
}

// ownerRoutes addresses an owner. A name with any letter in it is its own address on
// both routes, the user route only for one segment. A name of digits alone, which both
// routes read as a numeric id, is resolved by name first, at one request more, and a
// lookup answered only in part chooses no route: a resolver error nulls its member.
func (c *Client) ownerRoutes(ctx context.Context, op, owner string) (ownerRoutes, error) {
	if strings.Trim(owner, "0123456789") != "" {
		routes := ownerRoutes{group: url.PathEscape(owner)}
		if !strings.Contains(owner, "/") {
			routes.user = routes.group
		}
		return routes, nil
	}
	var payload ownerPayload
	result, err := c.execute(ctx, op, ownerLookup, map[string]any{varFullPath: owner, "username": owner}, &payload)
	if err != nil {
		return ownerRoutes{}, err
	}
	if result.Partial {
		return ownerRoutes{}, c.core.Fail(ctx, op, transport.Document(http.MethodPost),
			result.Answer, "", codes.KindUpstream, "the OwnerLookup document answered in part: "+result.Refusal)
	}
	group, groupRead := globalID(payload.Group)
	user, userRead := globalID(payload.User)
	if !groupRead || !userRead {
		return ownerRoutes{}, c.core.FailBody(ctx, op, transport.Document(http.MethodPost), result.Answer, errGlobalIDUnreadable)
	}
	if group == "" && user == "" {
		return ownerRoutes{}, c.ownerUnresolved(ctx, op, result.Answer)
	}
	return ownerRoutes{lookup: result.Answer, group: group, user: user}, nil
}

// globalID is the numeric id a node's global id ends in ("gid://gitlab/Group/42"),
// empty for a null node, and false for one that ends in no positive id.
func globalID(n *docGlobalID) (string, bool) {
	if n == nil {
		return "", true
	}
	id, ok := gidNumber(n.ID)
	if !ok {
		return "", false
	}
	return strconv.FormatInt(id, 10), true
}

// gidNumber is the positive id a global id ends in, false for any other string.
func gidNumber(gid string) (int64, bool) {
	id, err := strconv.ParseInt(gid[strings.LastIndexByte(gid, '/')+1:], 10, 64)
	if !strings.HasPrefix(gid, "gid://gitlab/") || err != nil || id <= 0 {
		return 0, false
	}
	return id, true
}

// ownerUnresolved is the answer for an owner no namespace the route needs holds,
// reached on lookup, the owner lookup's answer, or on no exchange where it is nil.
func (c *Client) ownerUnresolved(ctx context.Context, op string, lookup *transport.Response) error {
	var ex transport.Exchange
	if lookup != nil {
		ex = transport.Document(http.MethodPost)
	}
	return c.core.Fail(ctx, op, ex, lookup, forgeapi.CodeOwnerUnresolved, codes.KindNotFound, "no namespace this list reads holds that owner")
}

// projectPage reads one page of a project listing route.
func (c *Client) projectPage(ctx context.Context, op, route string, query url.Values, set *transport.ListSettings, walk restWalk) (forgeapi.Page[forgeapi.Repository], error) {
	var rows []restProject
	resp, err := c.readListed(ctx, op, route, query, set, &rows)
	if err != nil {
		if page, ok := c.deferredPage[forgeapi.Repository](err); ok {
			return page, nil
		}
		return forgeapi.Page[forgeapi.Repository]{}, err
	}
	items := make([]forgeapi.Repository, 0, len(rows))
	for i := range rows {
		items = append(items, normalizeRepo(&rows[i]))
	}
	next := walk.next(headerOf(resp))
	return forgeapi.Page[forgeapi.Repository]{
		Items:   items,
		Next:    next,
		Partial: c.pagePartial(len(rows), next, walk.page),
	}, nil
}
