package forgeapi

import (
	"context"
	"net/http"
	"strconv"

	"github.com/cplieger/forgeapi/v4/internal/codes"
	"github.com/cplieger/forgeapi/v4/internal/giteawire"
	"github.com/cplieger/forgeapi/v4/internal/transport"
)

func (c *giteaClient) whoami(ctx context.Context) (Account, error) {
	const op = "Whoami"
	ctx = call(ctx, c.core, op, op)
	var user giteawire.User
	resp, err := c.get(ctx, op, "GET /user", "/user", nil, 0, &user)
	if err != nil {
		return Account{}, err
	}
	if user.ID <= 0 {
		return Account{}, c.core.FailDecode(ctx, op, transport.REST(http.MethodGet), resp, errNoAccountID)
	}
	c.core.Bind(transport.QuotaAccount, user.ID)
	return Account{
		ID:     user.ID,
		Login:  user.Login,
		Name:   user.FullName,
		Email:  user.Email,
		WebURL: user.WebURL,
		Scopes: user.Scopes,
	}, nil
}

// Under an owner it reads the owner's own route, which both products resolve for a
// user and an organization alike and which pages in SQL before dropping the rows the
// caller has no unit access to, so its walk continues from the stated total. Its 404
// is an owner the instance does not hold (services/context/user.go), so it carries
// [CodeOwnerUnresolved].
func (c *giteaClient) listRepos(ctx context.Context, opts ...ListOption) (Page[Repository], error) {
	const op = "ListRepos"
	ctx = transport.Call(ctx, op)
	set, query, walk, err := c.listing(op, RepoRef{}, opts)
	if err != nil {
		return Page[Repository]{}, err
	}
	ctx = choose(ctx, c.core, listVariant(&set))
	if page, ok := c.unpagedList[Repository](walk.here()); ok {
		return page, nil
	}
	row, route := "GET /user/repos", "/user/repos"
	if set.OwnerSet {
		row, route = "GET /users/{owner}/repos", "/users/"+set.Owner+"/repos"
	}
	var rows []giteawire.Repo
	resp, err := c.readPageResponse(ctx, op, row, route, query, giteaOwnerStatus(&set, http.StatusNotFound), &walk, set.PageBound, &rows)
	if err != nil {
		if page, ok := c.deferredPage[Repository](err); ok {
			return page, nil
		}
		return Page[Repository]{}, err
	}
	items := make([]Repository, 0, len(rows))
	for i := range rows {
		if rows[i].FullName == "" {
			return Page[Repository]{}, c.core.FailBody(ctx, op, transport.REST(http.MethodGet), resp, errGiteaFullNameEmpty)
		}
		items = append(items, c.normalizeRepo(&rows[i]))
	}
	next := walk.next(len(rows))
	if set.OwnerSet {
		total, err := strconv.Atoi(resp.Header.Get("X-Total-Count"))
		if err != nil || total < 0 {
			return Page[Repository]{}, c.core.Fail(ctx, op, transport.REST(http.MethodGet), resp, CodeValidation,
				codes.KindUpstream, "the owner's repositories answered no X-Total-Count it can count by, which is what says whether a further page exists")
		}
		next = walk.nextOfTotal(total)
	}
	return Page[Repository]{
		Items:   items,
		Next:    next,
		Partial: c.pagePartial(len(rows), next, walk.page),
	}, nil
}

// giteaTypedUsersRelease is the first Gitea major whose users route answers
// an organization too with the record's type naming it; Forgejo's user
// record carries no type.
const giteaTypedUsersRelease = 28

// On Forgejo and Gitea before 28 the organization route is read first, and
// the users route only where it answers 404, so a user costs two requests.
func (c *giteaClient) resolveOwner(ctx context.Context, login string) (Owner, error) {
	const op = "ResolveOwner"
	ctx = call(ctx, c.core, op, ownerVariant(login))
	if err := ValidateOwner(FamilyGitea, login); err != nil {
		return Owner{}, err
	}
	c.mu.Lock()
	typed := !c.forgejo && giteaMajor(c.version) >= giteaTypedUsersRelease
	c.mu.Unlock()
	if !typed {
		var org giteawire.Org
		resp, err := c.get(ctx, op, "GET /orgs/{owner}", "/orgs/"+login, nil, http.StatusNotFound, &org)
		var fe *transport.Failure
		if !giteaAsForgeError(err, &fe) || fe.Code != CodeOwnerUnresolved {
			if err != nil {
				return Owner{}, err
			}
			return checkedOwner(ctx, c.core, op, transport.REST(http.MethodGet), resp, login,
				Owner{ForgeID: org.ID, Login: org.Name, Kind: OwnerOrg, WebURL: c.core.WebBase().JoinPath(org.Name).String()})
		}
	}
	var user giteawire.User
	resp, err := c.get(ctx, op, "GET /users/{owner}", "/users/"+login, nil, http.StatusNotFound, &user)
	if err != nil {
		return Owner{}, err
	}
	kind := OwnerUser
	if typed {
		kind = ownerKindOf(user.Type)
	}
	return checkedOwner(ctx, c.core, op, transport.REST(http.MethodGet), resp, login,
		Owner{ForgeID: user.ID, Login: user.Login, Kind: kind, WebURL: user.WebURL})
}

// giteaMajor is the major release a version body opens with, 0 where it
// opens with no digit.
func giteaMajor(version string) int {
	end := 0
	for end < len(version) && version[end] >= '0' && version[end] <= '9' {
		end++
	}
	major, err := strconv.Atoi(version[:end])
	if err != nil {
		return 0
	}
	return major
}
