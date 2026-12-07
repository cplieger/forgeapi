package forgeapi

import (
	"context"
	"errors"

	"github.com/cplieger/forgeapi/v4/internal/spec"
	"github.com/cplieger/forgeapi/v4/internal/transport"
)

// Client is one connection's client, which [Open] answers. Every shared
// operation is a method, and every product answers each one; [Client.ConnectionCaps]
// says what a product supplies. A Client is safe for concurrent use.
type Client struct {
	d        driver
	instance Instance
}

// driver is one family's implementation of the shared operations, answering
// transport failures that [Client] turns into [*Error] values.
type driver interface {
	whoami(ctx context.Context) (Account, error)
	listRepos(ctx context.Context, opts ...ListOption) (Page[Repository], error)
	connectionCaps(ctx context.Context) (ConnectionCaps, error)
	grantCaps(ctx context.Context) (GrantCaps, error)
	repoAffordances(ctx context.Context, repo RepoRef) (RepoAffordances, error)
	wire() *transport.Conn
}

// Whoami returns the authenticated account, and the granted scopes where
// the family reports them.
//
// It is one request on every family, whoever calls it: a poller's first call
// of a cycle and a connect dialog's confirmation are the same read, and
// nothing about it is counted or rotated.
//
// Per forge:
//
//	GitHub   GET /user, whose X-OAuth-Scopes header carries the scopes; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   GET /api/v4/user, 1 request
//	Gitea    GET /api/v1/user, 1 request
//	Forgejo  GET /api/v1/user, 1 request
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	Whoami  GitHub core, estimate 1, 1 point; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1
//
// GitLab departs from the normalized contract:
//
//	Scopes                     cannot supply  nil: the user route carries no scope list among its 41 keys, and the token route's scopes describe one token rather than the grant
//	error, scope insufficient  not measured   unmeasured, needs a GitLab token holding no user read: the fine-grained token measured holds User: Read and the user route answered it 200
//
// Gitea and Forgejo depart from the normalized contract:
//
//	Scopes  cannot supply  nil: the user route carries no scope list and its response no scope header
func (c *Client) Whoami(ctx context.Context) (Account, error) {
	v, err := c.d.whoami(ctx)
	return v, errOf(err)
}

// ListRepos returns repositories accessible to the authenticated account.
//
// Under [WithOwner] it returns every repository that owner owns which the
// credential can see instead, private ones included where it can, archived
// repositories and forks included, each row carrying [Repository.Archived] and
// [Repository.Fork]. A GitLab group's projects include its subgroups' and exclude
// projects shared into it. An owner the instance does not resolve answers
// [CodeOwnerUnresolved].
//
// Per forge:
//
//	GitHub   GET /user/repos; under an owner scope the RepoOwned document, repositoryOwner(login: {owner}) with ownerAffiliations [OWNER], which resolves a user and an organization alike; on the connection's first REST request, GET /versions first, which decides the API version pin, 0 to 2 requests per page
//	GitLab   GET /api/v4/projects; under an owner scope GET /api/v4/groups/{owner}/projects with include_subgroups=true and with_shared=false, and where that answers 404 for a one-segment owner, GET /api/v4/users/{owner}/projects, the user's personal namespace, on the first page alone, since the continuation names the route; an owner named by digits alone, which every namespace route reads as a numeric id, is first resolved by name through the OwnerLookup document to the id the route takes, one request more on every page, the group or the user it names read with no fallback, 1 to 2 requests per page
//	Gitea    GET /api/v1/user/repos; under an owner scope GET /api/v1/users/{owner}/repos, which resolves a user and an organization alike and pages before it drops the rows the caller has no unit access to, so its walk continues while the pages read cover fewer rows than X-Total-Count, 1 request per page
//	Forgejo  GET /api/v1/user/repos; under an owner scope GET /api/v1/users/{owner}/repos, which resolves a user and an organization alike and pages before it drops the rows the caller has no unit access to, so its walk continues while the pages read cover fewer rows than X-Total-Count, 1 request per page
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	ListRepos:credential  GitHub core, estimate 1, 1 point; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1 (without WithOwner)
//	ListRepos:owner  GitHub graphql, estimate 1, 1 point; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1 (WithOwner naming a login with a character other than a digit)
//	ListRepos:digitowner  GitHub graphql, estimate 1, 1 point; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1 (WithOwner naming a login of digits alone)
//
// GitHub departs from the normalized contract:
//
//	Items[].Affordances.MergeStrategies     cannot supply     empty: absent on a listing row without an owner scope
//	Items[].Affordances.MergeTrain          cannot supply     no record field: a ruleset property
//	Items[].CloneURL, under an owner scope  differs in shape  the document has no HTTPS clone field, so it is the repository url with .git appended
//
// GitLab departs from the normalized contract:
//
//	Items[].Ref                                             differs in spelling  namespace path selector
//	Items[].Affordances.HasIssues                           differs in shape     varies by permission
//	Items[].Affordances.CanPush                             differs in shape     from a role integer
//	Items[].Affordances.CanPush, under a group owner scope  cannot supply        SupportUnknown: the group route answers its rows without the permissions object the other two routes carry
//	Items[].Affordances.Ev                                  cannot supply        no source on the row for its three keys, anonymous
//	Items[].Private                                         differs in shape     visibility string, no private key
//	error, owner unresolved                                 cannot supply        no refusal for a user whose profile is private: the user route answers it an empty list, so such an owner reads as owning nothing
//
// Gitea and Forgejo depart from the normalized contract:
//
//	Items[].Affordances.MergeTrain  cannot supply  SupportNo: no queue
func (c *Client) ListRepos(ctx context.Context, opts ...ListOption) (Page[Repository], error) {
	v, err := c.d.listRepos(ctx, opts...)
	return v, errOf(err)
}

// ConnectionCaps reports what this instance can do, whoever is asking.
//
// Per forge:
//
//	GitHub   the X-GitHub-Request-Id header that names the product and the x-github-enterprise-version header that names an appliance's version, both riding traffic the connection already sent, then GET /meta where no header answered, beside GET /versions, which settles whether this instance serves the version this family pins, all cached with the connection, 0 to 2 requests
//	GitLab   the X-Gitlab-Meta header riding traffic the connection already sent, then GET /api/v4/metadata, cached with the connection, 0 to 1 request
//	Gitea    neither X-Gitea-Version nor X-Forgejo-Version, which neither product sends, so GET /api/v1/version, whose body separates the two, then GET /swagger.v1.json where no cheaper source answered, both cached with the connection, and GET /api/v1/settings/api, whose max_response_items every page-numbered list asks for at most, read once beside the version, 0 to 3 requests
//	Forgejo  neither X-Gitea-Version nor X-Forgejo-Version, which neither product sends, so GET /api/v1/version, whose body separates the two, then GET /swagger.v1.json where no cheaper source answered, both cached with the connection, and GET /api/v1/settings/api, whose max_response_items every page-numbered list asks for at most, read once beside the version, 0 to 3 requests
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	ConnectionCaps  GitHub core, estimate 1, 1 point, served anonymously; GitLab throttle_authenticated_api, estimate 1, served anonymously; Gitea service, estimate 1, served anonymously; Forgejo service, estimate 1, served anonymously
//
// GitHub departs from the normalized contract:
//
//	Caps[rerun_checks]  cannot supply  no wire field: per repository
//
// Forgejo departs from the normalized contract:
//
//	Caps[rerun_checks], before 17  cannot supply  no: the swagger document declares no re-run verb before Forgejo 17, so RerunScope is unknown
//	RerunScope                     cannot supply  RerunScopeWholeRun: the swagger document declares the whole-run re-run and no failed-jobs route
func (c *Client) ConnectionCaps(ctx context.Context) (ConnectionCaps, error) {
	v, err := c.d.connectionCaps(ctx)
	if err == nil {
		v.Instance = c.instance
	}
	return v, errOf(err)
}

// GrantCaps reports what this credential can do on it.
//
// Per forge:
//
//	GitHub   GET /user, whose X-OAuth-Scopes header carries the scope pair; on the connection's first REST request, GET /versions first, which decides the API version pin, 0 to 2 requests
//	GitLab   nothing: the merge-state grant answers from the default, or from the scope refusal the connection last met, no request
//	Gitea    nothing: the merge state rides the pull-request record's mergeable flag, which every read of a pull request carries, no request
//	Forgejo  nothing: the merge state rides the pull-request record's mergeable flag, which every read of a pull request carries, no request
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	GrantCaps  GitHub core, estimate 1, 1 point
//
// GitLab departs from the normalized contract:
//
//	Caps[read_merge_state], after a scope refusal  cannot supply  no token-permission source a request reads: the token route refused the fine-grained token for lacking [Personal Access Token: Read] at the user boundary, so once a refusal names what the credential lacks, the merge-state grant answers unknown with that refusal as its evidence
//
// Gitea and Forgejo depart from the normalized contract:
//
//	Ev  cannot supply  no evidence object; body mergeable
func (c *Client) GrantCaps(ctx context.Context) (GrantCaps, error) {
	// GitLab and the Gitea family answer it with no request, so the
	// transport's refusal of an anonymous call never meets it.
	if c.d.wire().Anonymous() {
		return GrantCaps{}, localError(CodeAnonymousRefused, "an anonymous connection holds no grant")
	}
	v, err := c.d.grantCaps(ctx)
	return v, errOf(err)
}

// RepoAffordances reports what one repository allows.
//
// It is NOT the way to fill a list: every row a repository listing returns
// already carries its own [Repository.Affordances], so calling this per row
// is the per-item fan-out inside a list that this library's budget exists
// to make visible. Call it for one repository a consumer holds an
// identifier for.
//
// Per forge:
//
//	GitHub   GET /repos/{owner}/{repo}, then one read against the id-addressed location to resolve the new home where it answered from another address; on the connection's first REST request, GET /versions first, which decides the API version pin, 0 to 4 requests
//	GitLab   GET /api/v4/projects/{id}, and where the project moved, the 301 to /projects/{id} it answers, followed to the new home the moved refusal names, 1 to 2 requests
//	Gitea    GET /api/v1/repos/{owner}/{repo}, and where the repository moved, the one 301 its first read answers, followed to the new home the moved refusal names, 1 to 2 requests
//	Forgejo  GET /api/v1/repos/{owner}/{repo}, and where the repository moved, the one 301 its first read answers, followed to the new home the moved refusal names, 1 to 2 requests
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	RepoAffordances  GitHub core, estimate 1, 1 point; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1
//
// GitHub departs from the normalized contract:
//
//	MergeTrain  cannot supply  not on the record: a rulesets read
//
// GitLab departs from the normalized contract:
//
//	HasIssues                  differs in shape  varies by permission
//	CanPush                    differs in shape  from a role integer
//	Ev                         cannot supply     no source on the row for its three keys, anonymous
//	error, scope insufficient  not measured      no refusal on a public project outside the token's group, which a fine-grained token reads without a permission and which answered 200 with its permission object; a private project outside it is unmeasured, needs a private project outside the token's group that the account can read
//
// Gitea and Forgejo depart from the normalized contract:
//
//	MergeTrain  cannot supply  SupportNo: no queue
func (c *Client) RepoAffordances(ctx context.Context, repo RepoRef) (RepoAffordances, error) {
	v, err := c.d.repoAffordances(ctx, repo)
	return v, errOf(err)
}

// BudgetState reports the remaining budget, when it renews, what the last call
// cost, and where the rotation stands. It performs no I/O and is safe to call
// concurrently with operations. On GitHub and GitLab the budget is the USER's
// quota, which every application acting for that user draws on, so it moves
// while this client sends nothing ([BudgetState.Remaining]). The [RotationCursor]
// a consumer persists is read back here, empty on a client that rotates nothing.
//
// Per forge:
//
//	GitHub   the signal riding every response the other operations already received, no request
//	GitLab   the signal riding every response the other operations already received, no request
//	Gitea    nothing: this product sends no signal, so the neutral value is the answer, no request
//	Forgejo  the signal riding every response the other operations already received, no request
//
// GitHub departs from the normalized contract:
//
//	Remaining       differs in shape  the pool the last response drew on, which its X-RateLimit-Resource header names: core after a REST call, graphql after a document
//	RotationCursor  cannot supply     empty: every response carries its budget
//
// GitLab departs from the normalized contract:
//
//	LastCost        differs in shape  queryComplexity.score; REST 1 per request
//	RotationCursor  cannot supply     empty: nothing rotates
//
// Gitea departs from the normalized contract:
//
//	Remaining  cannot supply  BudgetRemainingUnknown: no signal
//	Reset      cannot supply  zero time: no signal
//	LastCost   cannot supply  own per-call price
//
// Forgejo departs from the normalized contract:
//
//	LastCost  cannot supply  own per-call price
func (c *Client) BudgetState() BudgetState {
	b := c.d.wire().BudgetState()
	return budgetOf(&b)
}

// PoolOf is the pool variant v's first exchange draws on, from its row for
// this connection's product, before any answer: the row's answer naming another
// of the product's known pools refines it until an answer names the row's own
// again. v is a variant the operation's godoc lists with the inputs that select
// it ("ListRepos:credential" without WithOwner, "ListRepos:owner" with it); an
// operation with one variant is its own name. On the Gitea family it is
// [PoolService], the whole service. ok is false, and the pool empty, for
// anything else: an operation's bare name where its inputs choose between
// variants, a method that sends nothing (BudgetState, PoolOf, Close), or no
// operation of this client. No I/O; safe concurrently.
func (c *Client) PoolOf(v string) (pool string, ok bool) {
	conn := c.d.wire()
	e, row, ok := spec.Start(specProduct(conn.Product()), v)
	if !ok {
		return "", false
	}
	return conn.PoolOf(e.Op(), wireRow(&row)), true
}

// Close releases the client's pool, the idle connections of the transport the
// library built for its connection: a caller that disconnects or re-addresses a
// connection calls it to release them at once, and otherwise they close after
// that transport's idle timeout. It adds no closed state, so a call after it
// dials afresh.
//
// A transport supplied through [WithWireTransport] stays its author's to release,
// and a call in flight keeps its connection until it returns.
func (c *Client) Close() {
	c.d.wire().Close()
}

// errOf is err as a caller receives it: a transport failure becomes its
// [*Error], nil stays nil, and every other error passes unchanged.
func errOf(err error) error {
	if f, ok := errors.AsType[*transport.Failure](err); ok && f == err {
		return errorOf(f, nil)
	}
	return err
}

// budgetOf converts the governor's state field by field.
func budgetOf(b *transport.Budget) BudgetState {
	var pools []PoolState //nolint:prealloc // nil where no pool was reported
	for _, p := range b.Pools {
		pools = append(pools, PoolState{Reset: p.Reset, Name: p.Name, Remaining: p.Remaining, Limit: p.Limit})
	}
	return BudgetState{
		Remaining:      b.Remaining,
		Reset:          b.Reset,
		LastCost:       b.LastCost,
		RotationCursor: RotationCursor(b.RotationCursor),
		ReadCache:      ReadCacheState(b.ReadCache),
		Pools:          pools,
	}
}

// repoOf is ref as the transport carries it.
func repoOf(ref RepoRef) *transport.RepoRef {
	return &transport.RepoRef{ID: ref.ID, Family: transport.Product(ref.Family), Selector: ref.Selector, DisplayPath: ref.DisplayPath}
}

// configOf is conn as the transport reaches it.
// witnessOf is the header a connection pinned to family must see on its
// first answer, empty on a connection detection establishes.
func witnessOf(conn *Connection, family Family, header string) string {
	if conn.Family != family {
		return ""
	}
	return header
}

func configOf(conn *Connection) *transport.Config {
	headers := make([]transport.Header, 0, len(conn.Headers))
	for _, h := range conn.Headers {
		headers = append(headers, transport.Header{Name: h.Name, Value: h.Value})
	}
	return &transport.Config{
		WebBaseURL:    conn.WebBaseURL,
		APIBaseURL:    conn.APIBaseURL,
		CABytes:       conn.CABytes,
		ClientCert:    conn.ClientCert,
		ClientKey:     conn.ClientKey,
		Proxy:         conn.Proxy,
		ProxyUsername: conn.ProxyUsername,
		ProxyPassword: conn.ProxyPassword,
		Headers:       headers,
	}
}
