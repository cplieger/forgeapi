package forgeapi

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/gitlabwire"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// [Account.Scopes] is nil on this product and that is a cannot-supply rather
// than an omission: the identity route carries no scope list, and the route that does
// describes one token rather than the connection's grant, so a scope set read there
// would answer a different question from the one this field asks.
// gitlabAccountKind is an account's kind from the User entity's bot mark
// (lib/api/entities/user.rb:27), unknown where the record carries none.
func gitlabAccountKind(bot *bool) AccountKind {
	switch {
	case bot == nil:
		return AccountKindUnknown
	case *bot:
		return AccountKindBot
	}
	return AccountKindUser
}

func (c *gitlabClient) whoami(ctx context.Context) (Account, error) {
	const op = "Whoami"
	ctx = call(ctx, c.core, op, op)
	var user gitlabwire.RestUser
	resp, err := c.readJSON(ctx, op, "GET /user", []transport.Part{transport.Literal("/user")}, &user)
	if err != nil {
		return Account{}, err
	}
	if user.ID <= 0 {
		return Account{}, c.core.FailBody(ctx, op, transport.REST(http.MethodGet), resp, errNoAccountID)
	}
	c.core.Bind(transport.QuotaAccount, user.ID)
	c.holdAccount(user.ID)
	kind, err := c.tokenKind(ctx, op)
	if err != nil {
		return Account{}, err
	}
	account := Account{
		ID:         user.ID,
		Login:      user.Username,
		Name:       user.Name,
		Email:      user.Email,
		WebURL:     user.WebURL,
		CreatedAt:  user.CreatedAt,
		Kind:       gitlabAccountKind(user.Bot),
		Credential: kind,
	}
	if held, ok := c.heldToken(); ok && held.stated {
		account.TokenFacts = gitlabTokenFacts(&held.record)
	}
	return account, nil
}

// Without an owner scope it asks for the projects the credential is a MEMBER of, which
// is this operation's published question read against a product whose unfiltered
// project list is every project the instance makes visible. On a hosted instance that list is millions of
// rows in no order a consumer asked for, so sending no filter would answer a
// different question at a price no page bound reaches; the sibling family answers the
// same operation from the credential's own repositories for the same reason.
func (c *gitlabClient) listRepos(ctx context.Context, opts ...ListOption) (Page[Repository], error) {
	const op = "ListRepos"
	ctx = transport.Call(ctx, op)
	set, err := gitlabListing(opts)
	if err != nil {
		return Page[Repository]{}, err
	}
	if err = takesNoRunFilter(&set, op); err == nil {
		err = takesNoItemFilter(&set, op)
	}
	if err != nil {
		return Page[Repository]{}, err
	}
	ctx = choose(ctx, c.core, listVariant(&set))
	if set.OwnerSet {
		return c.ownedProjects(ctx, op, &set)
	}
	query, walk, err := c.restQuery(op, RepoRef{}, &set)
	if err != nil {
		return Page[Repository]{}, err
	}
	gitlabVisibilityQuery(query, &set)
	if bounded, ok := c.unpagedList[Repository](walk.here()); ok {
		return bounded, nil
	}
	return c.projectPage(ctx, op, "GET /projects", []transport.Part{transport.Literal("/projects")}, query, &set, walk)
}

// ownedProjects is the project listing under an owner scope: a group's projects and
// its subgroups', never the ones shared into it, or, where a one-segment owner names
// no group, the user's personal namespace. The group route answers 404 for a user, so
// only a first page spends the second request, and the continuation names the route.
func (c *gitlabClient) ownedProjects(ctx context.Context, op string, set *transport.ListSettings) (Page[Repository], error) {
	walk, err := gitlabOwnedWalkAt(c.core.PageCall(transport.CallName{Op: op, Scope: RepoRef{}.Encode()}, set), Cursor(set.After))
	if err != nil {
		return Page[Repository]{}, err
	}
	if bounded, ok := c.unpagedList[Repository](walk.here()); ok {
		return bounded, nil
	}
	owner, err := c.ownerRoutes(ctx, op, set.Owner)
	if err != nil {
		return Page[Repository]{}, err
	}
	query := url.Values{gitlabKeyPage: {strconv.Itoa(walk.page)}, gitlabKeyPerPage: {strconv.Itoa(set.PageBound)}}
	gitlabVisibilityQuery(query, set)
	if owner.group == "" && walk.page == 1 {
		walk.prefix = gitlabUserCursorPrefix
	}
	if walk.prefix == gitlabUserCursorPrefix {
		return c.userProjects(ctx, op, owner, query, set, walk)
	}
	if owner.group == "" {
		return Page[Repository]{}, c.ownerUnresolved(ctx, op, owner.lookup)
	}
	query.Set("include_subgroups", "true")
	query.Set("with_shared", "false")
	page, err := c.projectPage(ctx, op, "GET /groups/{owner}/projects", []transport.Part{transport.Literal("/groups/"), transport.ProjectPath(owner.group), transport.Literal("/projects")}, query, set, walk)
	var fe *transport.Failure
	if walk.page != 1 || owner.user == "" || !gitlabAsForgeError(err, &fe) || fe.Code != CodeOwnerUnresolved {
		return page, err
	}
	walk.prefix = gitlabUserCursorPrefix
	query = url.Values{gitlabKeyPage: {"1"}, gitlabKeyPerPage: {strconv.Itoa(set.PageBound)}}
	gitlabVisibilityQuery(query, set)
	return c.userProjects(ctx, op, owner, query, set, walk)
}

// gitlabVisibilityQuery sends the visibility filter as the route's own,
// GitLab's three levels being [Visibility]'s three members.
func gitlabVisibilityQuery(query url.Values, set *transport.ListSettings) {
	if set.VisibilitySet {
		query.Set("visibility", Visibility(set.Visibility).String())
	}
}

// userProjects reads one page of the owner's personal namespace. An empty
// first page that states the list ends is [PartialProfileHidden]: GitLab
// answers a private profile's projects as an empty list ("List a user's
// projects", doc/api/projects.md). Under a visibility filter it is also a
// user with no project at that level, so one unfiltered project, or an
// unfiltered page that states more follow, tells the two apart.
func (c *gitlabClient) userProjects(ctx context.Context, op string, owner gitlabOwnerRoutes, query url.Values, set *transport.ListSettings, walk gitlabRestWalk) (Page[Repository], error) {
	if owner.user == "" {
		return Page[Repository]{}, c.ownerUnresolved(ctx, op, owner.lookup)
	}
	route := []transport.Part{transport.Literal("/users/"), transport.Segment(owner.user), transport.Literal("/projects")}
	page, rows, err := c.projectRows(ctx, op, "GET /users/{owner}/projects", route, query, set, walk)
	if err != nil || walk.page != 1 || rows != 0 || page.Next != "" {
		return page, err
	}
	if set.VisibilitySet {
		var probed []gitlabwire.RestProjectID
		probe := url.Values{gitlabKeyPage: {"1"}, gitlabKeyPerPage: {"1"}}
		resp, err := c.readListed(ctx, op, "GET /users/{owner}/projects", route, probe, set, &probed)
		if err != nil {
			return Page[Repository]{}, err
		}
		more, err := c.statesNext(ctx, op, resp, 1)
		if err != nil {
			return Page[Repository]{}, err
		}
		if len(probed) != 0 || more {
			return page, nil
		}
	}
	page.Partial = c.profileHidden()
	return page, nil
}

// gitlabOwnerRoutes is where an owner-scoped list addresses its owner: the group
// route's :id, a path or a numeric id, and the user route's :user_id, each empty
// where no such namespace can hold the name.
type gitlabOwnerRoutes struct {
	// lookup is the answer the routes were resolved on, nil where the name alone
	// addressed them.
	lookup      *transport.Response
	group, user string
}

// ownerRoutes addresses an owner. A name with any letter in it is its own address on
// both routes, the user route only for one segment. A name of digits alone, which both
// routes read as a numeric id, is resolved by name first, at one request more.
func (c *gitlabClient) ownerRoutes(ctx context.Context, op, owner string) (gitlabOwnerRoutes, error) {
	if strings.Trim(owner, "0123456789") != "" {
		routes := gitlabOwnerRoutes{group: owner}
		if !strings.Contains(owner, "/") {
			routes.user = routes.group
		}
		return routes, nil
	}
	return c.ownerLookup(ctx, op, owner)
}

// ownerLookup resolves owner by name through the OwnerLookup document to the
// numeric ids of the group whose full path, and the user whose username, it
// is. GitLab answers it for any group or user the token can see, where GET
// /namespaces/{id} answers 404 to a token that neither owns the namespace
// nor is a member (lib/api/helpers.rb:290-294). A lookup answered only in
// part chooses no route: a resolver error nulls its member.
func (c *gitlabClient) ownerLookup(ctx context.Context, op, owner string) (gitlabOwnerRoutes, error) {
	var payload gitlabwire.OwnerPayload
	result, err := c.execute(ctx, op, gitlabwire.OwnerLookup, map[string]any{gitlabwire.VarFullPath: owner, "username": owner}, &payload)
	if err != nil {
		return gitlabOwnerRoutes{}, err
	}
	if result.Partial {
		return gitlabOwnerRoutes{}, c.core.Fail(ctx, op, transport.Document(http.MethodPost),
			result.Answer, "", codes.KindUpstream, "the OwnerLookup document answered in part")
	}
	group, groupRead := gitlabGlobalID(payload.Group)
	user, userRead := gitlabGlobalID(payload.User)
	if !groupRead || !userRead {
		return gitlabOwnerRoutes{}, c.core.FailBody(ctx, op, transport.Document(http.MethodPost), result.Answer, errGitLabGlobalIDUnreadable)
	}
	if group == "" && user == "" {
		return gitlabOwnerRoutes{}, c.ownerUnresolved(ctx, op, result.Answer)
	}
	return gitlabOwnerRoutes{lookup: result.Answer, group: group, user: user}, nil
}

// gitlabGlobalID is the numeric id a node's global id ends in ("gid://gitlab/Group/42"),
// empty for a null node, and false for one that ends in no positive id.
func gitlabGlobalID(n *gitlabwire.DocOwner) (string, bool) {
	if n == nil {
		return "", true
	}
	id, ok := gitlabGidNumber(n.ID)
	if !ok {
		return "", false
	}
	return strconv.FormatInt(id, 10), true
}

// gitlabGidNumber is the positive id a global id ends in, false for any other string.
func gitlabGidNumber(gid string) (int64, bool) {
	id, err := strconv.ParseInt(gid[strings.LastIndexByte(gid, '/')+1:], 10, 64)
	if !strings.HasPrefix(gid, "gid://gitlab/") || err != nil || id <= 0 {
		return 0, false
	}
	return id, true
}

// ownerUnresolved is the answer for an owner no namespace the route needs holds,
// reached on lookup, the owner lookup's answer, or on no exchange where it is nil.
func (c *gitlabClient) ownerUnresolved(ctx context.Context, op string, lookup *transport.Response) error {
	var ex transport.Exchange
	if lookup != nil {
		ex = transport.Document(http.MethodPost)
	}
	return c.core.Fail(ctx, op, ex, lookup, CodeOwnerUnresolved, codes.KindNotFound, "no namespace the route reads holds that owner")
}

// projectPage reads one page of a project listing route.
func (c *gitlabClient) projectPage(ctx context.Context, op, row string, route []transport.Part, query url.Values, set *transport.ListSettings, walk gitlabRestWalk) (Page[Repository], error) {
	page, _, err := c.projectRows(ctx, op, row, route, query, set, walk)
	return page, err
}

// projectRows is [gitlabClient.projectPage] answering the rows the route
// served, before the visibility filter dropped any.
func (c *gitlabClient) projectRows(ctx context.Context, op, row string, route []transport.Part, query url.Values, set *transport.ListSettings, walk gitlabRestWalk) (Page[Repository], int, error) {
	var rows []gitlabwire.RestProject
	resp, err := c.readListed(ctx, op, row, route, query, set, &rows)
	if err != nil {
		return Page[Repository]{}, 0, err
	}
	items := make([]Repository, 0, len(rows))
	for i := range rows {
		repo := gitlabNormalizeRepo(c.core, &rows[i])
		if !repoRowOK(&repo) {
			return Page[Repository]{}, 0, c.core.FailBody(ctx, op, transport.REST(http.MethodGet), resp, errRepoRowIncomplete)
		}
		if !visible(set, &repo) {
			continue
		}
		err = c.narrowPush(ctx, op, &repo.Affordances)
		if err != nil {
			return Page[Repository]{}, 0, err
		}
		items = append(items, repo)
	}
	more, err := c.statesNext(ctx, op, resp, walk.page)
	if err != nil {
		return Page[Repository]{}, 0, err
	}
	next := walk.next(more)
	page := Page[Repository]{
		Items:   items,
		Next:    next,
		Partial: c.pagePartial(len(items), next, walk.page),
	}
	total, ok := statedTotal(resp.Header, "X-Total")
	if !ok {
		return Page[Repository]{}, 0, c.core.Fail(ctx, op, transport.REST(http.MethodGet), resp, CodeValidation,
			codes.KindUpstream, "the project list answered an X-Total that is not a count")
	}
	page.Total = total
	return page, len(rows), nil
}

// gitlabOwnerKinds is the owner kind each namespace kind names.
var gitlabOwnerKinds = map[string]OwnerKind{memberUser: OwnerUser, "group": OwnerOrg}

func (c *gitlabClient) resolveOwner(ctx context.Context, login string) (Owner, error) {
	const op = "ResolveOwner"
	ctx = call(ctx, c.core, op, ownerVariant(login))
	if err := ValidateOwner(FamilyGitLab, login); err != nil {
		return Owner{}, err
	}
	if strings.Trim(login, "0123456789") == "" {
		return c.ownerByName(ctx, op, login)
	}
	path, err := transport.BuildPath(transport.Literal("/namespaces/"), transport.ProjectPath(login))
	if err != nil {
		return Owner{}, err
	}
	var ns gitlabwire.RestNamespace
	resp, err := c.do(ctx, declare(c.core, "GET /namespaces/{owner}", &transport.Request{
		Op: op, Method: http.MethodGet, Built: path, Page: 1, OwnerStatus: http.StatusNotFound, Into: &ns,
	}))
	if err != nil {
		return Owner{}, err
	}
	kind, ok := gitlabOwnerKinds[ns.Kind]
	if !ok {
		return Owner{}, c.core.Fail(ctx, op, transport.REST(http.MethodGet), resp, CodeAnswerMismatch, codes.KindUpstream,
			"the namespace record is neither a user nor a group")
	}
	return checkedOwner(ctx, c.core, op, transport.REST(http.MethodGet), resp, login,
		Owner{ForgeID: ns.ID, Login: ns.FullPath, Kind: kind, WebURL: ns.WebURL})
}

// ownerByName resolves a login of digits alone through the OwnerLookup
// document: the group whose full path, or the user whose username, it is.
func (c *gitlabClient) ownerByName(ctx context.Context, op, login string) (Owner, error) {
	var payload gitlabwire.OwnerPayload
	result, err := c.execute(ctx, op, gitlabwire.OwnerLookup, map[string]any{gitlabwire.VarFullPath: login, "username": login}, &payload)
	if err != nil {
		return Owner{}, err
	}
	ex := transport.Document(http.MethodPost)
	if result.Partial {
		return Owner{}, c.core.Fail(ctx, op, ex, result.Answer, "", codes.KindUpstream,
			"the OwnerLookup document answered in part")
	}
	var o Owner
	var node *gitlabwire.DocOwner
	switch {
	case payload.Group != nil && payload.User != nil:
		return Owner{}, c.core.Fail(ctx, op, ex, result.Answer, CodeAnswerMismatch, codes.KindUpstream,
			"the OwnerLookup document answered a group and a user for one path")
	case payload.Group != nil:
		node, o = payload.Group, Owner{Login: payload.Group.FullPath, Kind: OwnerOrg}
	case payload.User != nil:
		if payload.User.Namespace == nil {
			return Owner{}, c.core.FailBody(ctx, op, ex, result.Answer, errGitLabGlobalIDUnreadable)
		}
		// A user's forge id is its namespace's, the id the login route answers.
		node = &gitlabwire.DocOwner{ID: payload.User.Namespace.ID, WebURL: payload.User.WebURL}
		o = Owner{Login: payload.User.Username, Kind: OwnerUser}
	default:
		return Owner{}, c.ownerUnresolved(ctx, op, result.Answer)
	}
	id, ok := gitlabGidNumber(node.ID)
	if !ok {
		return Owner{}, c.core.FailBody(ctx, op, ex, result.Answer, errGitLabGlobalIDUnreadable)
	}
	o.ForgeID, o.WebURL = id, node.WebURL
	return checkedOwner(ctx, c.core, op, ex, result.Answer, login, o)
}

func (c *gitlabClient) readRepo(ctx context.Context, sel RepoSelector) (Repository, error) {
	const op = "ReadRepo"
	ctx = call(ctx, c.core, op, sel.variant())
	route := []transport.Part{transport.Literal("/projects/"), transport.Segment(strconv.FormatInt(sel.forgeID, 10))}
	if !sel.byID {
		if err := gitlabCheckRepo(sel.ref); err != nil {
			return Repository{}, err
		}
		route = gitlabProjectRoute(sel.ref, "")
	}
	var record gitlabwire.RestProject
	resp, err := c.readJSON(ctx, op, "GET /projects/{id}", route, &record)
	if err != nil {
		return Repository{}, err
	}
	if err := checkedRepo(ctx, c.core, op, resp, sel, record.ID); err != nil {
		return Repository{}, err
	}
	repo := gitlabNormalizeRepo(c.core, &record)
	if err := c.narrowPush(ctx, op, &repo.Affordances); err != nil {
		return Repository{}, err
	}
	return repo, nil
}
