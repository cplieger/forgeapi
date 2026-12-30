package forgeapi

import (
	"context"
	"errors"
	"slices"

	"github.com/cplieger/forgeapi/v3/internal/spec"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// Client is one connection's client, which [Open] answers. Every shared
// operation is a method, and every product answers each one; [Client.Caps]
// says what a product supplies. A Client is safe for concurrent use. Only
// [Open] makes a usable one: a nil or zero Client is not.
type Client struct {
	d        driver
	instance Instance
}

// driver is one family's implementation of the shared operations, answering
// transport failures that [Client] turns into [*Error] values.
type driver interface {
	whoami(ctx context.Context) (Account, error)
	resolveOwner(ctx context.Context, login string) (Owner, error)
	listOwners(ctx context.Context, opts ...ListOption) (Page[Owner], error)
	readRepo(ctx context.Context, sel RepoSelector) (Repository, error)
	listRepos(ctx context.Context, opts ...ListOption) (Page[Repository], error)
	connectionCaps(ctx context.Context) (ConnectionCaps, error)
	heldCaps(version string) ConnectionCaps
	holder() *versionHolder
	grantCaps(ctx context.Context, probe grantProbe) (GrantCaps, error)
	repoAffordances(ctx context.Context, repo RepoRef) (RepoAffordances, error)
	listIssues(ctx context.Context, repo RepoRef, opts ...ListOption) (Page[Issue], error)
	readIssue(ctx context.Context, repo RepoRef, issue IssueRef, opts ...ReadOption) (Issue, error)
	listMyIssues(ctx context.Context, opts ...ListOption) (Page[Issue], error)
	createIssue(ctx context.Context, repo RepoRef, req *NewIssue) (Issue, error)
	closeIssue(ctx context.Context, repo RepoRef, issue IssueRef, req IssueClose) (Issue, error)
	reopenIssue(ctx context.Context, repo RepoRef, issue IssueRef) (Issue, error)
	editIssue(ctx context.Context, repo RepoRef, issue IssueRef, req *IssueEdit) (Issue, error)
	lockIssue(ctx context.Context, repo RepoRef, issue IssueRef, req IssueLock) error
	unlockIssue(ctx context.Context, repo RepoRef, issue IssueRef) error
	addComment(ctx context.Context, repo RepoRef, issue IssueRef, req NewComment) (Comment, error)
	listLabels(ctx context.Context, repo RepoRef, opts ...ListOption) (Page[Label], error)
	addLabels(ctx context.Context, repo RepoRef, target LabelTarget, names []string) error
	removeLabels(ctx context.Context, repo RepoRef, target LabelTarget, names []string) error
	createLabel(ctx context.Context, repo RepoRef, req *NewLabel) (Label, error)
	editLabel(ctx context.Context, repo RepoRef, name string, req *LabelEdit) (Label, error)
	deleteLabel(ctx context.Context, repo RepoRef, name string) error
	commitStatus(ctx context.Context, repo RepoRef, ref string) (CommitChecks, error)
	setCommitStatus(ctx context.Context, repo RepoRef, sha string, req *NewCommitStatus) (CheckContext, error)
	listRuns(ctx context.Context, repo RepoRef, opts ...ListOption) (Page[Run], error)
	readRun(ctx context.Context, repo RepoRef, run RunRef) (Run, error)
	rerunFailedRun(ctx context.Context, repo RepoRef, run RunRef) error
	cancelRun(ctx context.Context, repo RepoRef, run RunRef, req RunCancel) error
	listReleases(ctx context.Context, repo RepoRef, opts ...ListOption) (Page[Release], error)
	latestRelease(ctx context.Context, repo RepoRef) (Release, error)
	releaseByTag(ctx context.Context, repo RepoRef, tag string) (Release, error)
	createRelease(ctx context.Context, repo RepoRef, req *NewRelease) (Release, error)
	listTags(ctx context.Context, repo RepoRef, opts ...ListOption) (Page[Tag], error)
	editRelease(ctx context.Context, repo RepoRef, tag string, req *ReleaseEdit) (Release, error)
	deleteRelease(ctx context.Context, repo RepoRef, tag string) error
	createTag(ctx context.Context, repo RepoRef, req *NewTag) (Tag, error)
	deleteTag(ctx context.Context, repo RepoRef, name string) error
	addReleaseAsset(ctx context.Context, repo RepoRef, tag string, req *NewAsset) (Asset, error)
	deleteReleaseAsset(ctx context.Context, repo RepoRef, tag, name string) error
	editRepo(ctx context.Context, repo RepoRef, req *RepoEdit) (Repository, error)
	archiveRepo(ctx context.Context, repo RepoRef, archived bool) (Repository, error)
	listPRs(ctx context.Context, repo RepoRef, opts ...ListOption) (Page[PullRequest], error)
	readPR(ctx context.Context, repo RepoRef, pr PRRef, opts ...ReadOption) (PullRequest, error)
	resolveRef(ctx context.Context, repo RepoRef, ref string) (Commit, error)
	readFile(ctx context.Context, repo RepoRef, at TreePath, opts ...ReadOption) (File, error)
	listDir(ctx context.Context, repo RepoRef, at TreePath, opts ...ListOption) (Page[DirEntry], error)
	listCommits(ctx context.Context, repo RepoRef, ref string, opts ...ListOption) (Page[Commit], error)
	listMyPRs(ctx context.Context, opts ...ListOption) (Page[PullRequest], error)
	createPR(ctx context.Context, repo RepoRef, req *NewPullRequest) (PullRequest, error)
	closePR(ctx context.Context, repo RepoRef, pr PRRef) (PullRequest, error)
	reopenPR(ctx context.Context, repo RepoRef, pr PRRef) (PullRequest, error)
	rerunFailedChecks(ctx context.Context, repo RepoRef, pr PRRef, headSHA string) error
	editPR(ctx context.Context, repo RepoRef, pr PRRef, req *PREdit) (PullRequest, error)
	mergePR(ctx context.Context, repo RepoRef, pr PRRef, req *MergeRequest) (MergeOutcome, error)
	mergeResult(ctx context.Context, repo RepoRef, pr PRRef, t MergeTicket) (MergeOutcome, error)
	mergeStatus(ctx context.Context, repo RepoRef, pr PRRef, forgeID int64) (MergeStatus, error)
	cancelAutoMerge(ctx context.Context, repo RepoRef, pr PRRef, req *CancelRequest) error
	setDraft(ctx context.Context, repo RepoRef, pr PRRef, draft bool) error
	submitReview(ctx context.Context, repo RepoRef, pr PRRef, req *NewReview) error
	requestReview(ctx context.Context, repo RepoRef, pr PRRef, logins []string) error
	updateBranch(ctx context.Context, repo RepoRef, pr PRRef, req BranchUpdate) error
	wire() *transport.Conn
	// send sends req declared as its operation's row named row, as the
	// family's own reads are sent.
	send(ctx context.Context, row string, req *transport.Request) (*transport.Response, error)
}

// Whoami returns the authenticated account, the kind of token it
// authenticates with ([Account.Credential]), and the granted scopes where the
// family reports them.
//
// Its identity read is one request on every family, whoever calls it: a
// poller's first call of a cycle and a connect dialog's confirmation are the
// same read, and nothing about it is counted or rotated.
//
// Per forge:
//
//	GitHub   GET /user, whose X-OAuth-Scopes header carries the scopes, and the token's kind from its documented prefix with no request, or GET /app under an App's own JWT, whose account is the App and whose token kind is TokenUnknown; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   GET /api/v4/user, and for a token carrying the glpat- prefix GET /api/v4/personal_access_tokens/self once per client, whose granular flag tells a fine-grained token, 1 to 2 requests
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
// Gitea departs from the normalized contract:
//
//	Scopes           cannot supply  nil: the user route carries no scope list and its response no scope header
//	Kind, before 28  cannot supply  AccountKindUnknown before 28, whose user record carries no type (modules/structs/user.go at v1.27.3); from 28 its type
//
// Forgejo departs from the normalized contract:
//
//	Scopes  cannot supply  nil: the user route carries no scope list and its response no scope header
//	Kind    cannot supply  AccountKindUnknown: Forgejo 17's user record carries no type and no is_bot (modules/structs/user.go at v17.0.3); its bot mark where a later release sends one
func (c *Client) Whoami(ctx context.Context) (Account, error) {
	v, err := c.d.whoami(ctx)
	return v, c.errOf(err)
}

// ResolveOwner answers the owner login names: its kind, its forge id and its
// page. An owner the credential cannot see answers [CodeOwnerUnresolved], an
// answer naming another owner [CodeAnswerMismatch], and a login outside
// [ValidateOwner]'s form [CodeListOwnerInvalid] with nothing sent.
//
// Per forge:
//
//	GitHub   GET /users/{owner}, whose type names a user or an organization alike; on the connection's first REST request, GET /versions first, which decides the API version pin, 0 to 2 requests
//	GitLab   GET /api/v4/namespaces/{owner}, whose kind names a user or a group; a login of digits alone, which that route reads as a numeric id, by name through the OwnerLookup document instead, the group or the user whose path is the login, 1 request
//	Gitea    GET /api/v1/orgs/{owner}, then GET /api/v1/users/{owner} where that answers 404; from 28, GET /api/v1/users/{owner} alone, whose type names a user or an organization, 1 to 2 requests
//	Forgejo  GET /api/v1/orgs/{owner}, then GET /api/v1/users/{owner} where that answers 404, since the user record carries no type, 1 to 2 requests
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	ResolveOwner:login  GitHub core, estimate 1, 1 point, served anonymously; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1, served anonymously; Forgejo service, estimate 1, served anonymously (a login with a character other than a digit)
//	ResolveOwner:digits  GitHub core, estimate 1, 1 point, served anonymously; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1, served anonymously; Forgejo service, estimate 1, served anonymously (a login of digits alone)
func (c *Client) ResolveOwner(ctx context.Context, login string) (Owner, error) {
	v, err := c.d.resolveOwner(ctx, login)
	return v, c.errOf(err)
}

// ListOwners answers the account's own namespace, alone on the first page,
// then every organization or group it belongs to. It takes [WithAfter] and
// [WithPageBound] and refuses [WithOwner] with [CodeRequestInvalid].
// [PartialTokenScoped] marks a page the credential reaches only in part, the
// own namespace alone where the forge refuses the token the list of the others
// for a scope it lacks, and
// [PartialReserveHeld] or [PartialRateLimited] a read held after the own
// namespace; an App user token's walk answers [CodeListChanged] where its
// organizations change between its two lists.
//
// Per forge:
//
//	GitHub   GET /user for the own namespace on the first page alone, then by the token's kind: a fine-grained token, which GET /user/orgs answers an empty list, its own namespace alone; an App user token GET /user/orgs, then GET /user/installations, each of whose pages reads GET /user/orgs again to its end to drop the owners already answered; any other token GET /user/orgs; under a positive page budget, a continuation of an App user token's walk resumed on another kind of token, or of another kind's walk resumed on an App user token, refused cursor_invalid, as is any continuation on a fine-grained token, whose list is one page; on an App user token, an installations page whose reread of GET /user/orgs chains other organization ids than the walk's first list, or the same ids in another order, refused list_changed; on the connection's first REST request, GET /versions first, which decides the API version pin, 0 to 3 requests per page plus up to one per 100 organizations
//	GitLab   the CurrentNamespace document for the own namespace on the first page alone, then GET /api/v4/groups with all_available=false, the groups the account belongs to at any level and their descendants and ancestors, never a public group it does not belong to, 1 to 2 requests per page
//	Gitea    GET /api/v1/user for the own namespace on the first page alone, then GET /api/v1/user/orgs; before the first list page, GET /api/v1/settings/api where the client read no max_response_items within the last minute, which Open's walk reads and a pinned connection does not, 1 to 3 requests per page
//	Forgejo  GET /api/v1/user for the own namespace on the first page alone, then GET /api/v1/user/orgs; before the first list page, GET /api/v1/settings/api where the client read no max_response_items within the last minute, which Open's walk reads and a pinned connection does not, 1 to 3 requests per page
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	ListOwners  GitHub core, estimate 1, 1 point; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1
//
// GitLab sends this, where a wrong default would change the request silently:
//
//	all_available     query  the groups the account belongs to, never every group an administrator can read
//	min_access_level  query  no access floor, which would drop a Minimal Access membership and every group reached through a project or a subgroup
func (c *Client) ListOwners(ctx context.Context, opts ...ListOption) (Page[Owner], error) {
	v, err := c.d.listOwners(ctx, opts...)
	return v, c.errOf(err)
}

// ReadRepo reads the repository sel names, with its forge id, its owner and
// its affordances. It never answers [KindMoved]: a moved repository is read
// from its new home, which [Repository.Ref] names. A repository deleted or out of the credential's sight answers
// [KindNotFound], and an answer naming another repository than sel
// [CodeAnswerMismatch] with no [Repository].
//
// Per forge:
//
//	GitHub   GET /repos/{owner}/{repo}, whose owner.type names the owner's kind, and where the repository moved, the 301 to /repositories/{id} it answers, followed to the new home; by forge id GET /repositories/{id}; on the connection's first REST request, GET /versions first, which decides the API version pin, 0 to 3 requests
//	GitLab   GET /api/v4/projects/{id} by path or by forge id, whose namespace.kind names the owner's kind, and where the project moved, the 301 to /projects/{id} it answers, followed to the new home; where a project's role allows a push, GET /api/v4/personal_access_tokens/self once per client, whose scopes say whether the token may push, 1 to 3 requests
//	Gitea    GET /api/v1/repos/{owner}/{repo}, and where the repository moved, the 301 it answers, followed to the new home; by forge id GET /api/v1/repositories/{id}, which authenticates; from 28 the record's owner.type names the owner's kind, before 28 GET /api/v1/orgs/{owner}, then GET /api/v1/users/{owner} where that answers 404, 1 to 4 requests
//	Forgejo  GET /api/v1/repos/{owner}/{repo}, and where the repository moved, the 301 it answers, followed to the new home; by forge id GET /api/v1/repositories/{id}, which authenticates; the record's owner states no kind, so GET /api/v1/orgs/{owner}, then GET /api/v1/users/{owner} where that answers 404, 1 to 4 requests
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	ReadRepo:path  GitHub core, estimate 1, 1 point, served anonymously; GitLab throttle_authenticated_api, estimate 1, served anonymously; Gitea service, estimate 1, served anonymously; Forgejo service, estimate 1, served anonymously (a ByRef selector)
//	ReadRepo:id  GitHub core, estimate 1, 1 point, served anonymously; GitLab throttle_authenticated_api, estimate 1, served anonymously; Gitea service, estimate 1; Forgejo service, estimate 1 (a ByForgeID selector)
//
// GitHub departs from the normalized contract:
//
//	ArchivedAt  cannot supply  zero: the REST repository record carries no archive time; the owner-scoped list's document reads archivedAt
//	Empty       cannot supply  false: the REST repository record carries no emptiness; the owner-scoped list's document reads isEmpty
//
// GitLab departs from the normalized contract:
//
//	Ref                                         differs in spelling  namespace path selector
//	Affordances.Support(CapHasIssues)           differs in shape     varies by permission
//	Affordances.Support(CapCanPush)             differs in shape     from a role integer, held to the token's scopes
//	Affordances.Support(CapHasIssues).Evidence  cannot supply        no source on the row, anonymous
//	PushedAt                                    cannot supply        zero: the project entities carry no push time; last_activity_at is UpdatedAt
//	ArchivedAt                                  cannot supply        zero: the project entities carry archived and no archive time (lib/api/entities/project.rb:49)
//	IsTemplate                                  cannot supply        false: a GitLab project carries no template flag
//
// Gitea and Forgejo depart from the normalized contract:
//
//	PushedAt  cannot supply  zero: the repository record carries no push time (modules/structs/repo.go)
func (c *Client) ReadRepo(ctx context.Context, sel RepoSelector) (Repository, error) {
	if sel.byID && sel.forgeID <= 0 {
		return Repository{}, c.errOf(localError(CodeRequestInvalid, "a forge id is a positive number"))
	}
	v, err := c.d.readRepo(ctx, sel)
	return v, c.errOf(err)
}

// ListRepos returns the account's repositories, or under [WithOwner] every
// repository of that owner the credential sees, archived and forks included; a
// GitLab group's include its subgroups' and no shared projects, and an owner
// not found answers [CodeOwnerUnresolved]. [WithVisibility] narrows to private
// or public. A row lacking its [Repository.ForgeID] or owner login fails the
// page with [CodeValidation]; [Page.Total] is the forge's own count, nil where
// it states none or rows were dropped.
//
// Per forge:
//
//	GitHub   GET /user/repos, under WithVisibility with visibility=public, or private for the private and internal filters, the route's private counting an internal repository, the rows of the other dropped after reading, so a page can hold fewer rows than its bound; under an owner scope the RepoOwned document, repositoryOwner(login: {owner}) with ownerAffiliations [OWNER], which resolves a user and an organization alike, its repositoryTopics at their most of 20, under WithVisibility with privacy PUBLIC, or PRIVATE for the private and internal filters, the rows of the other dropped the same way, and under an owner scope the continuation records no page bound, so a walk resumes under any; on the connection's first REST request, GET /versions first, which decides the API version pin, 0 to 2 requests per page
//	GitLab   GET /api/v4/projects; under an owner scope GET /api/v4/groups/{owner}/projects with include_subgroups=true and with_shared=false, and where that answers 404 for a one-segment owner, GET /api/v4/users/{owner}/projects, the user's personal namespace, on the first page alone, since the continuation names the route; an owner named by digits alone, which every namespace route reads as a numeric id, is first resolved by name through the OwnerLookup document to the id the route takes, one request more on every page, the group or the user it names read with no fallback, and a resumed walk of the group route whose lookup now finds no group, or of the user route whose lookup now finds no user, refused owner_unresolved; under WithVisibility each route with visibility=private, public or internal, GitLab's three levels; an empty first page of the user route that states the list ends is marked profile_hidden, GitLab's answer for a private profile too, except under WithVisibility where GET /api/v4/users/{owner}/projects with per_page=1 and no filter, one request more, answers a project or states more follow, so the user owns none at that level; X-Total states the page's Total; where a project's role allows a push, GET /api/v4/personal_access_tokens/self once per client, whose scopes say whether the token may push, 1 to 4 requests per page
//	Gitea    GET /api/v1/user/repos; under an owner scope GET /api/v1/users/{owner}/repos, which resolves a user and an organization alike and pages before it drops the rows the caller has no unit access to, so its walk continues while the pages read cover fewer rows than X-Total-Count; before the first page, GET /api/v1/settings/api where the client read no max_response_items within the last minute, which Open's walk reads and a pinned connection does not; on Gitea before 28, whose record's owner states no kind, GET /api/v1/orgs/{owner}, then GET /api/v1/users/{owner} where that answers 404, once per distinct owner on the page; from 28 the record's owner type; neither route filters by visibility, so WithVisibility drops rows after reading; X-Total-Count on GET /api/v1/user/repos states the page's Total but under WithVisibility, 1 to 2 requests per page plus up to 2 per distinct owner
//	Forgejo  GET /api/v1/user/repos; under an owner scope GET /api/v1/users/{owner}/repos, which resolves a user and an organization alike and pages before it drops the rows the caller has no unit access to, so its walk continues while the pages read cover fewer rows than X-Total-Count; before the first page, GET /api/v1/settings/api where the client read no max_response_items within the last minute, which Open's walk reads and a pinned connection does not; the record's owner states no kind, so GET /api/v1/orgs/{owner}, then GET /api/v1/users/{owner} where that answers 404, once per distinct owner on the page; neither route filters by visibility, so WithVisibility drops rows after reading; X-Total-Count on GET /api/v1/user/repos states the page's Total but under WithVisibility, 1 to 2 requests per page plus one to 2 per distinct owner
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	ListRepos:credential  GitHub core, estimate 1, 1 point; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1 (without WithOwner)
//	ListRepos:owner  GitHub graphql, estimate 2, 1 point; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1 (WithOwner naming a login with a character other than a digit)
//	ListRepos:digitowner  GitHub graphql, estimate 2, 1 point; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1 (WithOwner naming a login of digits alone)
//
// GitHub departs from the normalized contract:
//
//	Items[].Affordances.MergeStrategies     cannot supply     empty: absent on a listing row without an owner scope
//	Items[].CloneURL, under an owner scope  differs in shape  the document has no HTTPS clone field, so it is the repository url with .git appended
//	Total                                   cannot supply     nil: neither the listing route nor the owner document states a total
//	Items[].ArchivedAt                      cannot supply     zero: the REST repository record carries no archive time; the owner-scoped list's document reads archivedAt
//	Items[].Empty                           cannot supply     false: the REST repository record carries no emptiness; the owner-scoped list's document reads isEmpty
//	Items[].Parent                          cannot supply     zero without WithOwner: the list's rows are the repository schema, which carries no parent; ReadRepo and the owner-scoped list's document read it
//
// GitLab departs from the normalized contract:
//
//	Items[].Ref                                                         differs in spelling  namespace path selector
//	Items[].Affordances.Support(CapHasIssues)                           differs in shape     varies by permission
//	Items[].Affordances.Support(CapCanPush)                             differs in shape     from a role integer, held to the token's scopes
//	Items[].Affordances.Support(CapCanPush), under a group owner scope  cannot supply        SupportUnknown: the group route answers its rows without the permissions object the other two routes carry
//	Items[].Affordances.Support(CapHasIssues).Evidence                  cannot supply        no source on the row, anonymous
//	error, owner unresolved                                             cannot supply        no refusal for a user whose profile is private: the user route answers it an empty list, which the page marks profile_hidden, since it is no proof of a user owning nothing
//	Items[].PushedAt                                                    cannot supply        zero: the project entities carry no push time; last_activity_at is UpdatedAt
//	Items[].ArchivedAt                                                  cannot supply        zero: the project entities carry archived and no archive time (lib/api/entities/project.rb:49)
//	Items[].IsTemplate                                                  cannot supply        false: a GitLab project carries no template flag
//
// Gitea and Forgejo depart from the normalized contract:
//
//	Items[].PushedAt  cannot supply  zero: the repository record carries no push time (modules/structs/repo.go)
//
// GitHub sends this, where a wrong default would change the request silently:
//
//	visibility  query  every visibility the credential reaches, unless WithVisibility names one
//
// GitLab sends this, where a wrong default would change the request silently:
//
//	membership  query  the projects the account is a member of, never every project the instance makes visible
//	visibility  query  every visibility, unless WithVisibility names one
func (c *Client) ListRepos(ctx context.Context, opts ...ListOption) (Page[Repository], error) {
	v, err := c.d.listRepos(ctx, opts...)
	return v, c.errOf(err)
}

// Caps reports what this instance can do, whoever is asking, from what the
// client has read: Open's detection on a walked connection, the witness on a
// pinned one. It never sends a request, and each answer is a copy.
func (c *Client) Caps() ConnectionCaps {
	version, state := c.d.holder().held()
	caps := c.d.heldCaps(version)
	caps.Version, caps.VersionState = version, state
	withFields(&caps)
	caps.Pacing.Writes = slices.Clone(caps.Pacing.Writes)
	caps.Instance = c.instance
	return caps
}

// GrantCaps reports what this credential can do, held for the client's life.
// [WithProbe] also asks whether it reaches an owner and holds each named
// permission. A token stating its scopes (GitHub classic and OAuth, any GitLab
// personal token) answers from them: a named scope is held, any other unknown.
// A GitHub fine-grained token is probed with reads only, so a write or admin
// level is unknown. Gitea and Forgejo state nothing and answer unknown.
//
// Per forge:
//
//	GitHub   GET /user, whose X-OAuth-Scopes header carries the scope pair, once per client; on the connection's first REST request, GET /versions first, which decides the API version pin; WithProbe on a fine-grained token reads GET /users/{owner}, one page of the owner's private repositories, and one read route per probed permission against the first one, 0 to 4 requests plus one per probed permission
//	GitLab   nothing: the merge-state grant answers from the default, or from the scope refusal the connection last met; WithProbe reads GET /api/v4/personal_access_tokens/self once per client, whose scopes or granular permissions answer it, 0 to 1 request
//	Gitea    nothing: the merge state rides the pull-request record's mergeable flag, which every read of a pull request carries, no request
//	Forgejo  nothing: the merge state rides the pull-request record's mergeable flag, which every read of a pull request carries, no request
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	GrantCaps  GitHub core, estimate 1, 1 point; GitLab throttle_authenticated_api, estimate 1
//
// GitLab departs from the normalized contract:
//
//	Support(CapReadMergeState), after a scope refusal  cannot supply  no token-permission source a request reads: the token route refused the fine-grained token for lacking [Personal Access Token: Read] at the user boundary, so once a refusal names what the credential lacks, the merge-state grant answers unknown with that refusal as its evidence
//
// Gitea and Forgejo depart from the normalized contract:
//
//	Support(CapReadMergeState).Evidence  cannot supply  no evidence object; body mergeable
//
// GitHub sends this, where a wrong default would change the request silently:
//
//	hide_secret  query  the secret-scanning probe's alerts without the secret each one detected, which GitHub sends in clear by default
func (c *Client) GrantCaps(ctx context.Context, opts ...GrantOption) (GrantCaps, error) {
	// GitLab and the Gitea family answer it with no request, so the
	// transport's refusal of an anonymous call never meets it.
	if c.d.wire().Anonymous() {
		return GrantCaps{}, c.errOf(localError(CodeAnonymousRefused, "an anonymous connection holds no grant"))
	}
	probe, err := resolveGrant(opts)
	if err != nil {
		return GrantCaps{}, c.errOf(err)
	}
	v, err := c.d.grantCaps(ctx, probe)
	return v, c.errOf(err)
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
//	GitLab   GET /api/v4/projects/{id}, and where the project moved, the 301 to /projects/{id} it answers, followed to the new home the moved refusal names; where a project's role allows a push, GET /api/v4/personal_access_tokens/self once per client, whose scopes say whether the token may push, 1 to 3 requests
//	Gitea    GET /api/v1/repos/{owner}/{repo}, and where the repository moved, the one 301 its first read answers, followed to the new home the moved refusal names, 1 to 2 requests
//	Forgejo  GET /api/v1/repos/{owner}/{repo}, and where the repository moved, the one 301 its first read answers, followed to the new home the moved refusal names, 1 to 2 requests
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	RepoAffordances  GitHub core, estimate 1, 1 point; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1
//
// GitLab departs from the normalized contract:
//
//	Support(CapHasIssues)           differs in shape  varies by permission
//	Support(CapCanPush)             differs in shape  from a role integer, held to the token's scopes
//	Support(CapHasIssues).Evidence  cannot supply     no source on the row, anonymous
//	error, scope insufficient       not measured      no refusal on a public project outside the token's group, which a fine-grained token reads without a permission and which answered 200 with its permission object; a private project outside it is unmeasured, needs a private project outside the token's group that the account can read
func (c *Client) RepoAffordances(ctx context.Context, repo RepoRef) (RepoAffordances, error) {
	v, err := c.d.repoAffordances(ctx, repo)
	return v, c.errOf(err)
}

// BudgetState reports the remaining budget, when it renews and what the last call
// cost. It performs no I/O and is safe to call
// concurrently with operations. On GitHub and GitLab the budget is the USER's
// quota, which every application acting for that user draws on, so it moves
// while this client sends nothing ([BudgetState.Remaining]).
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
//	Remaining  differs in shape  the pool the last response drew on, which its X-RateLimit-Resource header names: core after a REST call, graphql after a document
//
// GitLab departs from the normalized contract:
//
//	LastCost  differs in shape  queryComplexity.score; REST 1 per request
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

// PoolOf is the pool variant v's first exchange draws on, from its row, before
// any answer; an answer naming another known pool refines it until one names
// the row's own. v is a variant the operation's godoc lists ("ListRepos:owner"
// under WithOwner), an operation's name where it has one, or instanceVersion.
// On the Gitea family it is [PoolService]. ok is false, the pool empty, for a
// bare name whose inputs choose a variant, a method that sends nothing, or no
// operation of this client. No I/O; safe concurrently.
func (c *Client) PoolOf(v string) (pool string, ok bool) {
	conn := c.d.wire()
	e, row, ok := spec.Start(specProduct(conn.Product()), v)
	if !ok {
		return "", false
	}
	wire := wireRow(&row)
	return conn.PoolOf(e.Op(), &wire), true
}

// Close releases the client's pool, the idle connections of the transport the
// library built for its connection: a caller that disconnects or re-addresses a
// connection calls it to release them at once, and otherwise they close after
// that transport's idle timeout. It ends nothing else: a call after it works, and
// opens new connections that stay until they are idle for long, so stop your own
// calls first.
//
// A transport supplied through [WithWireTransport] stays its author's to release,
// and a call in flight keeps its connection until it returns.
func (c *Client) Close() {
	c.d.wire().Close()
}

// errOf is err as a function no client answers returns it: a transport
// failure becomes its [*Error]. A [Client] method answers through
// [Client.errOf].
func errOf(err error) error {
	if f, ok := errors.AsType[*transport.Failure](err); ok && f == err {
		return errorOf(f, nil)
	}
	return err
}

// errOf is how every error of c's exported methods leaves: an [*Error] as its
// own copy, carrying c's posture.
func (c *Client) errOf(err error) error {
	err = errOf(err)
	if fe, ok := errors.AsType[*Error](err); ok && fe == err {
		return fe.of(c.d.wire().Anonymous())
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

// witnessOf is the header a connection pinned to family must see on its
// first answer, empty on a connection detection establishes.
func witnessOf(conn *Connection, family Family, header string) string {
	if conn.Family != family {
		return ""
	}
	return header
}

// configOf is conn as the transport reaches it.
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
