package forgeapi

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/giteawire"
	"github.com/cplieger/forgeapi/v3/internal/transport"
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
		return Account{}, c.core.FailBody(ctx, op, transport.REST(http.MethodGet), resp, errNoAccountID)
	}
	c.core.Bind(transport.QuotaAccount, user.ID)
	c.holdAccount(user.ID)
	_, kind := c.author(&user)
	return Account{
		ID:         user.ID,
		CreatedAt:  giteaStamp(user.Created),
		Kind:       kind,
		Login:      user.Login,
		Name:       user.FullName,
		Email:      user.Email,
		WebURL:     user.WebURL,
		Scopes:     user.Scopes,
		Credential: TokenClassic,
	}, nil
}

// Under an owner it reads the owner's own route, which both products resolve for a
// user and an organization alike and which pages in SQL before dropping the rows the
// caller has no unit access to, so its walk continues from the stated total, which
// is then no count of the rows answered. Its 404 is an owner the instance does not
// hold (services/context/user.go), so it carries [CodeOwnerUnresolved]. Neither
// route filters by visibility, so the rows are filtered here.
func (c *giteaClient) listRepos(ctx context.Context, opts ...ListOption) (Page[Repository], error) {
	const op = "ListRepos"
	ctx = transport.Call(ctx, op)
	set, query, walk, err := c.listing(op, RepoRef{}, opts)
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
		return Page[Repository]{}, err
	}
	typed := c.typedUsers()
	items, err := c.listedRepos(ctx, op, resp, &set, rows, typed)
	if err != nil {
		return Page[Repository]{}, err
	}
	total, ok := statedTotal(resp.Header, "X-Total-Count")
	if !ok || (set.OwnerSet && total == nil) {
		return Page[Repository]{}, c.core.Fail(ctx, op, transport.REST(http.MethodGet), resp, CodeValidation,
			codes.KindUpstream, "the repository list answered no X-Total-Count it can count by")
	}
	page, err := c.reposPage(ctx, op, walk, &set, len(rows), total)
	if err != nil {
		return Page[Repository]{}, err
	}
	if !typed {
		if items, err = c.ownerKinds(ctx, op, resp, items); err != nil {
			return c.heldKinds(items, walk.here(), err)
		}
	}
	page.Items = items
	page.Partial = c.pagePartial(len(items), page.Next, walk.page)
	return page, nil
}

// reposPage is a repository list's page without its items: where the walk goes
// on, and the total where it counts the rows answered.
func (c *giteaClient) reposPage(ctx context.Context, op string, walk giteaPageWalk, set *transport.ListSettings, rows int, total *int) (Page[Repository], error) {
	if set.OwnerSet {
		return Page[Repository]{Next: walk.nextOfTotal(*total)}, nil
	}
	next, err := c.next(ctx, op, walk, rows, total)
	if err != nil || set.VisibilitySet {
		return Page[Repository]{Next: next}, err
	}
	return Page[Repository]{Next: next, Total: total}, nil
}

// listedRepos is the rows of one repository list page set's visibility
// keeps, each owner's kind read from the record where typed says it states
// one.
func (c *giteaClient) listedRepos(ctx context.Context, op string, resp *transport.Response, set *transport.ListSettings, rows []giteawire.Repo, typed bool) ([]Repository, error) {
	items := make([]Repository, 0, len(rows))
	for i := range rows {
		if rows[i].FullName == "" {
			return nil, c.core.FailBody(ctx, op, transport.REST(http.MethodGet), resp, errGiteaFullNameEmpty)
		}
		repo := c.normalizeRepo(&rows[i])
		if !repoRowOK(&repo) {
			return nil, c.core.FailBody(ctx, op, transport.REST(http.MethodGet), resp, errRepoRowIncomplete)
		}
		if typed {
			repo.Owner.Kind = ownerKindOf(rows[i].Owner.Type)
		}
		if visible(set, &repo) {
			items = append(items, repo)
		}
	}
	return items, nil
}

// heldKinds is the page an owner read that failed with err answers: where
// the governor or the instance held it, the rows marked with its reason and
// no row omitted, resuming at their own page, here, whose next read sends
// the owner reads again; any other failure is err.
func (c *giteaClient) heldKinds(items []Repository, here Cursor, err error) (Page[Repository], error) {
	reason, pool, held := ownersHeld(err)
	if !held {
		return Page[Repository]{}, err
	}
	p := c.partial(reason, len(items))
	p.Pool, p.OmittedAtLeast = pool, 0
	return Page[Repository]{Items: items, Next: here, Partial: p}, nil
}

// ownerKinds fills the kind of each row's owner, one owner read per
// distinct owner, on a product whose repository record states none. A read
// that fails answers rows with the kinds read before it and the error.
func (c *giteaClient) ownerKinds(ctx context.Context, op string, resp *transport.Response, rows []Repository) ([]Repository, error) {
	kinds := make(map[int64]OwnerKind)
	for i := range rows {
		o := &rows[i].Owner
		kind, ok := kinds[o.ForgeID]
		if !ok {
			var err error
			if kind, err = c.recordOwnerKind(ctx, op, resp, *o); err != nil {
				return rows, err
			}
			kinds[o.ForgeID] = kind
		}
		o.Kind = kind
	}
	return rows, nil
}

// recordOwnerKind is the kind of o, the owner a repository record answered on
// resp names, read with [giteaClient.ownerOf]. An owner whose login no route can
// address, or whose read answers another id, is [CodeAnswerMismatch]: the kind
// would be another owner's. A 403 on the owner read is [OwnerUnknown] with no
// error: both products refuse the owner routes to a token without the
// organization or user scope, which a token held to repositories never has, and
// the record itself was authorized.
func (c *giteaClient) recordOwnerKind(ctx context.Context, op string, resp *transport.Response, o Owner) (OwnerKind, error) {
	if ValidateOwner(FamilyGitea, o.Login) != nil {
		return OwnerUnknown, c.core.Fail(ctx, op, transport.REST(http.MethodGet), resp, CodeAnswerMismatch, codes.KindUpstream,
			"the repository record names an owner no login can address")
	}
	owner, err := c.ownerOf(ctx, op, o.Login, false)
	if fe, ok := errors.AsType[*transport.Failure](err); ok && !fe.Source && fe.Kind == codes.KindForbidden && fe.Status == http.StatusForbidden {
		return OwnerUnknown, nil
	}
	if err != nil {
		return OwnerUnknown, err
	}
	if owner.ForgeID != o.ForgeID {
		return OwnerUnknown, c.core.Fail(ctx, op, transport.REST(http.MethodGet), resp, CodeAnswerMismatch, codes.KindUpstream,
			"the owner read answers another id than the repository record's owner")
	}
	return owner.Kind, nil
}

// giteaTypedUsersRelease is the first Gitea major whose users route answers
// an organization too with the record's type naming it; Forgejo's user
// record carries no type.
const giteaTypedUsersRelease = 28

func (c *giteaClient) resolveOwner(ctx context.Context, login string) (Owner, error) {
	const op = "ResolveOwner"
	ctx = call(ctx, c.core, op, ownerVariant(login))
	if err := ValidateOwner(FamilyGitea, login); err != nil {
		return Owner{}, err
	}
	return c.ownerOf(ctx, op, login, c.typedUsers())
}

// typedUsers reports whether this instance's users route answers an
// organization too, with the record's type naming it.
func (c *giteaClient) typedUsers() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.product != ProductForgejo && giteaMajor(c.version) >= giteaTypedUsersRelease
}

// ownerOf is the owner login names, read under op. On Forgejo and Gitea
// before 28 the organization route is read first, and the users route only
// where it answers 404, so a user costs two requests.
func (c *giteaClient) ownerOf(ctx context.Context, op, login string, typed bool) (Owner, error) {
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

// On Forgejo and Gitea before 28 the record's owner states no kind, so it is
// read with [giteaClient.ownerOf], priced on the operation's own rows.
func (c *giteaClient) readRepo(ctx context.Context, sel RepoSelector) (Repository, error) {
	const op = "ReadRepo"
	ctx = call(ctx, c.core, op, sel.variant())
	row, path := "GET /repositories/{id}", "/repositories/"+strconv.FormatInt(sel.forgeID, 10)
	if !sel.byID {
		if err := giteaCheckRepo(sel.ref); err != nil {
			return Repository{}, err
		}
		row, path = "GET /repos/{owner}/{repo}", "/repos/"+sel.ref.Selector
	}
	var record giteawire.Repo
	resp, err := c.get(ctx, op, row, path, nil, 0, &record)
	if err != nil {
		return Repository{}, err
	}
	if err := checkedRepo(ctx, c.core, op, resp, sel, record.ID); err != nil {
		return Repository{}, err
	}
	repo := c.normalizeRepo(&record)
	if typed := c.typedUsers(); typed {
		repo.Owner.Kind = ownerKindOf(record.Owner.Type)
	} else {
		kind, err := c.recordOwnerKind(ctx, op, resp, repo.Owner)
		if err != nil {
			return Repository{}, err
		}
		repo.Owner.Kind = kind
	}
	return repo, nil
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
