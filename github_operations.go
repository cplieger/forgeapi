package forgeapi

import (
	"context"
	"net/http"
	"net/url"
	"strconv"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/githubwire"
	"github.com/cplieger/forgeapi/v3/internal/link"
	"github.com/cplieger/forgeapi/v3/internal/relay"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// The variables the RepoOwned document takes.
const (
	githubVarOwner   = "owner"
	githubVarFirst   = "first"
	githubVarAfter   = "after"
	githubVarPrivacy = "privacy"
)

const githubVarRef = "ref"

// githubVisibilities is the REST listing's visibility parameter for each
// filter, and githubPrivacies the owner document's privacy argument.
var (
	githubVisibilities = map[transport.Visibility]string{transport.VisibilityPrivate: githubPrivate, transport.VisibilityPublic: memberPublic, transport.VisibilityInternal: githubPrivate}
	githubPrivacies    = map[transport.Visibility]string{transport.VisibilityPrivate: "PRIVATE", transport.VisibilityPublic: "PUBLIC", transport.VisibilityInternal: "PRIVATE"}
)

// This product reports the credential's
// granted scopes in a response HEADER rather than in the account body, which
// was measured on a classic OAuth token, so a grant capability rests on
// evidence rather than on inference. A fine-grained token is documented to report
// an empty set there and was not measured, so on that credential kind the same
// capability degrades to unknown rather than to none. The account body's own
// email is the PUBLIC profile one and is null where the profile carries none.
func (c *githubClient) whoami(ctx context.Context) (Account, error) {
	const op = "Whoami"
	ctx = call(ctx, c.core, op, op)
	if isAppJWT(c.credential) {
		return c.whoamiApp(ctx, op)
	}
	user, resp, err := c.readUser(ctx, op)
	if err != nil {
		return Account{}, err
	}
	if user.ID <= 0 {
		return Account{}, c.core.FailBody(ctx, op, transport.REST(http.MethodGet), resp, errNoAccountID)
	}
	scopes := githubScopesOf(resp.Header)
	// The scope header this read already carried is what the grant capability
	// answers from, so recording it here is what prices that accessor at nothing
	// on a connection whose identity has been read.
	c.heldGrant(resp, scopes, user.Login)
	c.core.Bind(transport.QuotaAccount, user.ID)
	return Account{
		ID:         user.ID,
		Login:      user.Login,
		Name:       user.Name,
		Email:      user.Email,
		WebURL:     user.WebURL,
		Scopes:     scopes,
		CreatedAt:  user.CreatedAt,
		Kind:       githubMapped(c, "account type (rest)", user.Type, githubAccountKinds),
		Credential: tokenKindOf(c.credential, githubTokenKind),
	}, nil
}

// whoamiApp answers the App whose JWT the connection sends, which has no user
// record: GET /app is the one identity read it may make.
func (c *githubClient) whoamiApp(ctx context.Context, op string) (Account, error) {
	if err := c.ensurePin(ctx, op); err != nil {
		return Account{}, err
	}
	var app githubwire.RestApp
	req := declare(c.core, "GET /app", &transport.Request{Op: op, Method: http.MethodGet, Path: "/app", Page: 1, Into: &app})
	req.Unconditional = true
	resp, err := c.core.Do(ctx, req)
	c.noteResponse(resp)
	if err != nil {
		return Account{}, err
	}
	if app.ID <= 0 {
		return Account{}, c.core.FailBody(ctx, op, transport.REST(http.MethodGet), resp, errNoAccountID)
	}
	return Account{ID: app.ID, Login: app.Slug, Name: app.Name, WebURL: app.WebURL, CreatedAt: app.CreatedAt, Kind: AccountKindApp}, nil
}

// Without an owner scope it asks the identity-scoped route for the repositories the
// CREDENTIAL can reach, with no affiliation filter and the visibility filter the call
// names. Each row carries its
// own affordances but the merge strategies: this product's minimal repository
// representation omits all three flags, measured, so a row answers an empty set with
// evidence saying why and a caller that needs them pays [githubClient.RepoAffordances].
func (c *githubClient) listRepos(ctx context.Context, opts ...ListOption) (Page[Repository], error) {
	const op = "ListRepos"
	ctx = transport.Call(ctx, op)
	set, err := githubListOptions(opts)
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
		return c.ownedRepos(ctx, op, &set)
	}
	query := url.Values{}
	if v, ok := githubVisibilities[set.Visibility]; ok {
		query.Set("visibility", v)
	}
	var rows []githubwire.RestRepo
	var items []Repository
	req := &transport.Request{Op: op, Method: http.MethodGet, Path: githubPathUserRepos, Query: query, Into: &rows}
	next, partial, err := c.restList(ctx, "GET /user/repos", RepoRef{}.Encode(), &set, req, func(resp *transport.Response) (link.PageRows, error) {
		items = make([]Repository, 0, len(rows))
		for i := range rows {
			if rows[i].FullName == "" {
				return link.PageRows{}, c.core.FailBody(ctx, op, transport.REST(http.MethodGet), resp, errGitHubFullNameEmpty)
			}
			repo := githubNormalizeRepo(c.core, &rows[i])
			if !repoRowOK(&repo) {
				return link.PageRows{}, c.core.FailBody(ctx, op, transport.REST(http.MethodGet), resp, errRepoRowIncomplete)
			}
			items = append(items, repo)
		}
		return link.PageRows{Answered: len(rows)}, nil
	})
	if err != nil {
		return Page[Repository]{}, err
	}
	return Page[Repository]{Items: visibleRows(&set, items), Next: next, Partial: partial}, nil
}

// ownedRepos is the repository listing under an owner scope: one owner's repositories
// through the document, because no REST route lists a user's private repositories and
// an organization's alike in one request a page. A null owner is the schema's answer
// for a login no user or organization holds, unless an error other than NOT_FOUND
// nulled it.
func (c *githubClient) ownedRepos(ctx context.Context, op string, set *transport.ListSettings) (Page[Repository], error) {
	call := c.core.PageCall(transport.CallName{Op: op, Scope: RepoRef{}.Encode()}, set)
	after, err := githubDecodeAfter(call, Cursor(set.After))
	if err != nil {
		return Page[Repository]{}, err
	}
	if bounded, ok := c.unpagedList[Repository](Cursor(set.After)); ok {
		return bounded, nil
	}
	var privacy any
	if v, ok := githubPrivacies[set.Visibility]; ok {
		privacy = v
	}
	var payload githubwire.DocOwnerPayload
	result, err := c.execute(ctx, op, githubwire.RepoOwned, map[string]any{
		githubVarOwner:   set.Owner,
		githubVarFirst:   min(set.PageBound, githubwire.RepoOwnedPageCeiling),
		githubVarAfter:   githubNullableString(after),
		githubVarPrivacy: privacy,
	}, &payload)
	if err != nil {
		return Page[Repository]{}, err
	}
	if payload.Owner == nil {
		if result.failedAt(githubwire.RepoOwned.Absence) {
			return Page[Repository]{}, c.core.Fail(ctx, op, transport.Document(http.MethodPost), result.Answer,
				"", codes.KindUpstream, "the RepoOwned document could not resolve the owner")
		}
		return Page[Repository]{}, c.core.Fail(ctx, op, transport.Document(http.MethodPost), result.Answer,
			CodeOwnerUnresolved, codes.KindNotFound,
			"the instance resolves no user or organization for this owner")
	}
	rows := payload.Owner.Repositories
	if rows == nil {
		return Page[Repository]{}, c.core.FailBody(ctx, op, transport.Document(http.MethodPost), result.Answer, errGitHubRepositoriesNull)
	}
	owner := Owner{ForgeID: payload.Owner.DatabaseID, Login: payload.Owner.Login, Kind: ownerKindOf(payload.Owner.Typename), WebURL: payload.Owner.URL}
	items, err := c.ownedRows(ctx, op, &result, rows.Nodes, owner)
	if err != nil {
		return Page[Repository]{}, err
	}
	next, err := c.documentNext(ctx, op, call, result.Answer, rows.PageInfo, after)
	if err != nil {
		return Page[Repository]{}, err
	}
	page := Page[Repository]{Items: visibleRows(set, items), Next: next}
	if result.Partial {
		page.Partial = c.partial(PartialGraphQLPartial, len(items))
	}
	return page, nil
}

// ownedRows is nodes as owner's repositories. One GitHub could not read is
// left out, which the page's marker says.
func (c *githubClient) ownedRows(ctx context.Context, op string, result *githubDocResult, nodes []githubwire.DocOwnedRepo, owner Owner) ([]Repository, error) {
	items := make([]Repository, 0, len(nodes))
	for i := range nodes {
		if nodes[i].NameWithOwner == "" {
			if result.Partial {
				continue
			}
			return nil, c.core.FailBody(ctx, op, transport.Document(http.MethodPost), result.Answer, errGitHubNameWithOwnerEmpty)
		}
		repo := c.normalizeOwnedRepo(&nodes[i], owner)
		if !repoRowOK(&repo) {
			return nil, c.core.FailBody(ctx, op, transport.Document(http.MethodPost), result.Answer, errRepoRowIncomplete)
		}
		items = append(items, repo)
	}
	return items, nil
}

// documentNext is the continuation a list document's page mints from
// info, its connection's position after the cursor after ([readPageInfo]).
func (c *githubClient) documentNext(ctx context.Context, op string, call transport.PageCall, answer *transport.Response, info relay.PageInfo, after string) (Cursor, error) {
	next, err := readPageInfo(ctx, c.core, op, answer, info, after)
	if err != nil {
		return "", err
	}
	return githubEncodeAfter(ctx, call, answer, next)
}

func (c *githubClient) resolveOwner(ctx context.Context, login string) (Owner, error) {
	const op = "ResolveOwner"
	ctx = call(ctx, c.core, op, ownerVariant(login))
	if err := ValidateOwner(FamilyGitHub, login); err != nil {
		return Owner{}, err
	}
	if err := c.ensurePin(ctx, op); err != nil {
		return Owner{}, err
	}
	var user githubwire.RestUser
	resp, err := c.core.Do(ctx, declare(c.core, "GET /users/{owner}", &transport.Request{
		Op: op, Method: http.MethodGet, Path: "/users/" + login, Page: 1, OwnerStatus: http.StatusNotFound, Into: &user,
	}))
	c.noteResponse(resp)
	if err != nil {
		return Owner{}, err
	}
	return checkedOwner(ctx, c.core, op, transport.REST(http.MethodGet), resp, login,
		Owner{ForgeID: user.ID, Login: user.Login, Kind: ownerKindOf(user.Type), WebURL: user.WebURL})
}

func (c *githubClient) readRepo(ctx context.Context, sel RepoSelector) (Repository, error) {
	const op = "ReadRepo"
	ctx = call(ctx, c.core, op, sel.variant())
	row, path := "GET /repositories/{id}", "/repositories/"+strconv.FormatInt(sel.forgeID, 10)
	if !sel.byID {
		if err := githubCheckRepo(sel.ref); err != nil {
			return Repository{}, err
		}
		row, path = "GET /repos/{owner}/{repo}", githubRepoRoute(sel.ref, "")
	}
	var record githubwire.RestRepo
	resp, err := c.readJSON(ctx, op, row, path, nil, &record)
	if err != nil {
		return Repository{}, err
	}
	if err := checkedRepo(ctx, c.core, op, resp, sel, record.ID); err != nil {
		return Repository{}, err
	}
	return githubNormalizeRepo(c.core, &record), nil
}
