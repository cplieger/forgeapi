package forgeapi

import "context"

// Identity reads who the connection's credential belongs to.
type Identity interface {
	// Whoami returns the authenticated account, and the granted scopes where
	// the family reports them.
	//
	// It is one request on every family, whoever calls it: a poller's first call
	// of a cycle and a connect dialog's confirmation are the same read, and
	// nothing about it is counted or rotated.
	//
	// Per forge:
	//
	//	GitHub   GET /user, whose X-OAuth-Scopes header carries the scopes, 1 request
	//	GitLab   GET /api/v4/user, 1 request
	//	Gitea    GET /api/v1/user, 1 request
	//	Forgejo  GET /api/v1/user, 1 request
	//
	// GitLab departs from the normalized contract:
	//
	//	Scopes                     cannot supply  nil: the user route carries no scope list among its 41 keys, and the token route's scopes describe one token rather than the grant
	//	error, scope insufficient  not measured   unmeasured, needs a GitLab token holding no user read: the fine-grained token measured holds User: Read and the user route answered it 200
	//
	// Gitea and Forgejo depart from the normalized contract:
	//
	//	Scopes  cannot supply  nil: the user route carries no scope list and its response no scope header
	Whoami(ctx context.Context) (Account, error)
}

// Repos lists the repositories a connection can reach.
//
// No read on this surface takes a polling unit, and that is deliberate: a cycle
// is one consumer's control flow, so naming it here would put a product's loop in
// a 1.0 a second consumer with a different loop could neither use nor remove, and
// a caller cannot be handed the unit that spends a budget only the client can see.
// The two bounds on folded-status work are counted by the client over a rolling
// window of its own ([Budget.StatusReadsPerInterval] and
// [Budget.StatusTimePerInterval]), the rotation across repositories is the
// client's own policy, and the one value a consumer holds between two clients is
// the [RotationCursor] it stores. A consumer that wants its whole cycle bounded
// brings its own context.
type Repos interface {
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
	//	GitHub   GET /user/repos; under an owner scope the RepoOwned document, repositoryOwner(login: {owner}) with ownerAffiliations [OWNER], which resolves a user and an organization alike, 0 to 1 request per page
	//	GitLab   GET /api/v4/projects; under an owner scope GET /api/v4/groups/{owner}/projects with include_subgroups=true and with_shared=false, and where that answers 404 for a one-segment owner, GET /api/v4/users/{owner}/projects, the user's personal namespace, on the first page alone, since the continuation names the route; an owner named by digits alone, which every namespace route reads as a numeric id, is first resolved by name through the OwnerLookup document to the id the route takes, one request more on every page, the group or the user it names read with no fallback, 1 to 2 requests per page
	//	Gitea    GET /api/v1/user/repos; under an owner scope GET /api/v1/users/{owner}/repos, which resolves a user and an organization alike and pages before it drops the rows the caller has no unit access to, so its walk continues while the pages read cover fewer rows than X-Total-Count, 1 request per page
	//	Forgejo  GET /api/v1/user/repos; under an owner scope GET /api/v1/users/{owner}/repos, which resolves a user and an organization alike and pages before it drops the rows the caller has no unit access to, so its walk continues while the pages read cover fewer rows than X-Total-Count, 1 request per page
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
	ListRepos(ctx context.Context, opts ...ListOption) (Page[Repository], error)
}

// Capabilities reads the three response-level capability scopes, so a consumer
// can gate a control on what this instance, this credential and this repository
// actually allow.
//
// All three are accessors over state the client detected, but resolving one can
// cost a request: the evidence order includes a bounded probe and, for a
// capability nothing cheaper answered, a swagger fetch. They take a context for
// that reason.
type Capabilities interface {
	// ConnectionCaps reports what this instance can do, whoever is asking.
	//
	// Per forge:
	//
	//	GitHub   the X-GitHub-Request-Id header that names the product and the x-github-enterprise-version header that names an appliance's version, both riding traffic the connection already sent, then GET /meta where no header answered, beside GET /versions, which settles whether this instance serves the version this family pins, all cached with the connection, 0 to 2 requests
	//	GitLab   the X-Gitlab-Meta header riding traffic the connection already sent, then GET /api/v4/metadata, cached with the connection, 0 to 1 request
	//	Gitea    neither X-Gitea-Version nor X-Forgejo-Version, which neither product sends, so GET /api/v1/version, whose body separates the two, then GET /swagger.v1.json where no cheaper source answered, both cached with the connection, and GET /api/v1/settings/api, whose max_response_items every page-numbered list asks for at most, read once beside the version, 0 to 3 requests
	//	Forgejo  neither X-Gitea-Version nor X-Forgejo-Version, which neither product sends, so GET /api/v1/version, whose body separates the two, then GET /swagger.v1.json where no cheaper source answered, both cached with the connection, and GET /api/v1/settings/api, whose max_response_items every page-numbered list asks for at most, read once beside the version, 0 to 3 requests
	//
	// GitHub departs from the normalized contract:
	//
	//	Caps[rerun_checks]  cannot supply  no wire field: per repository
	//
	// Forgejo departs from the normalized contract:
	//
	//	Caps[rerun_checks], before 17  cannot supply  no: the swagger document declares no re-run verb before Forgejo 17, so RerunScope is unknown
	//	RerunScope                     cannot supply  RerunScopeWholeRun: the swagger document declares the whole-run re-run and no failed-jobs route
	ConnectionCaps(ctx context.Context) (ConnectionCaps, error)

	// GrantCaps reports what this credential can do on it.
	//
	// Per forge:
	//
	//	GitHub   GET /user, whose X-OAuth-Scopes header carries the scope pair, 0 to 1 request
	//	GitLab   nothing: the merge-state grant answers from the default, or from the scope refusal the connection last met, no request
	//	Gitea    GET /api/v1/repos/{owner}/{repo}/pulls/{number}, whose body carries the mergeable flag, 0 to 1 request
	//	Forgejo  GET /api/v1/repos/{owner}/{repo}/pulls/{number}, whose body carries the mergeable flag, 0 to 1 request
	//
	// GitLab departs from the normalized contract:
	//
	//	Caps[read_merge_state], after a scope refusal  cannot supply  no token-permission source a request reads: the token route refused the fine-grained token for lacking [Personal Access Token: Read] at the user boundary, so once a refusal names what the credential lacks, the merge-state grant answers unknown with that refusal as its evidence
	//
	// Gitea and Forgejo depart from the normalized contract:
	//
	//	Ev  cannot supply  no evidence object; body mergeable
	GrantCaps(ctx context.Context) (GrantCaps, error)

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
	//	GitHub   GET /repos/{owner}/{repo}, then one read against the id-addressed location to resolve the successor where it answered from another address, 0 to 3 requests
	//	GitLab   GET /api/v4/projects/{id}, 1 request
	//	Gitea    GET /api/v1/repos/{owner}/{repo}, and where the repository moved, the one 301 its first read answers, whose Location names the successor the stale refusal carries, 1 to 2 requests
	//	Forgejo  GET /api/v1/repos/{owner}/{repo}, and where the repository moved, the one 301 its first read answers, whose Location names the successor the stale refusal carries, 1 to 2 requests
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
	RepoAffordances(ctx context.Context, repo RepoRef) (RepoAffordances, error)
}

// Governor reads the per-connection budget the library paces itself against, and
// the rotation cursor a consumer persists on its behalf.
//
// It is a role of its own, in [Core], rather than a method on each family client
// alone, for the reason the three capability accessors are: the one cross-forge
// entry point, the families subpackage's Open, hands out a Core, and a consumer
// on that path has to render the budget beside the capabilities, and store the
// cursor, without asserting a concrete client. One method, because the governor
// exposes one value and is never written from outside.
type Governor interface {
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
	BudgetState() BudgetState
}

// Core is the union of the roles every family satisfies. A consumer declares
// the narrowest role it uses.
//
// Adding a method to any of these interfaces breaks every implementor, so an
// additive change is a NEW role, family, struct field or enum member.
type Core interface {
	Identity
	Repos
	Capabilities
	Governor

	// Close releases the client's pool, the idle connections of the transport the
	// library built for its connection: a caller that disconnects or re-addresses a
	// connection calls it to release them at once, and otherwise they close after
	// that transport's idle timeout. It adds no closed state, so a call after it
	// dials afresh.
	Close()
}
