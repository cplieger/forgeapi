package forgeapi

import (
	"context"
	"encoding/base64"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/githubwire"
	"github.com/cplieger/forgeapi/v3/internal/link"
	"github.com/cplieger/forgeapi/v3/internal/spec"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// githubCursorPrefix opens this family's continuation encoding for a REST list. The
// continuation is this library's own value and a consumer never interprets it, so
// the encoding is the smallest one that resumes a page-numbered list.
const githubCursorPrefix = "p"

// The two page parameters every paged REST read of this product carries.
const (
	githubKeyPage    = "page"
	githubKeyPerPage = "per_page"
)

// githubRestPerPageMax is the most rows a REST page serves whatever per_page asks: "The
// number of results per page (max 100)", per the REST reference's list parameters.
const githubRestPerPageMax = 100

// githubPathUserRepos is the identity-scoped repository list's route.
const githubPathUserRepos = "/user/repos"

// githubHeaderRequestID is the header this product names itself with, which is the family
// witness here. The reason it can be one is that the NAME is this product's own: a
// release number identifies nobody, and every other service would have to send a
// header called after this product to be mistaken for it. Measured: it rides every
// response including a refusal.
const githubHeaderRequestID = "X-GitHub-Request-Id"

// githubHeaderSunset is the header upstream announces a closing window with. It is counted
// rather than acted on, because the remedy is moving the pin in a release and a
// library cannot take it at run time.
const githubHeaderSunset = "Sunset"

// githubCheckRepo refuses a reference that is not safe to interpolate into a request path,
// before any request: a derived identifier is consumer-controlled input on its way
// into a URL, and this family's selector is an owner and a name, so one separator is
// the bound.
func githubCheckRepo(repo RepoRef) error {
	return checkRepo(FamilyGitHub, repo)
}

// githubRepoRoute is the escaped path of one repository's own subtree.
func githubRepoRoute(repo RepoRef, rest string) string {
	return "/repos/" + repo.Selector + rest
}

// readJSON performs one GET and decodes it, answering the response beside the error
// because two of this product's facts ride there rather than in the body: the
// pagination witness and the record that a redirect was followed, which is how a
// renamed repository is detected. [transport.Conn.Do] states when the read cache
// revalidates the read. The connection's versions read runs first.
func (c *githubClient) readJSON(ctx context.Context, op, row, path string, query url.Values, out any) (*transport.Response, error) {
	if err := c.ensurePin(ctx, op); err != nil {
		return nil, err
	}
	return c.rawJSON(ctx, op, row, path, query, out)
}

// rawJSON is readJSON with no versions read first, for the connection reads
// that establish the family before it may run. An owner-spanning page keeps
// its revalidation on an App's token alone, which GitHub authorizes for every
// organisation's SAML SSO ("Authenticating to the REST API", "Personal access
// tokens and SAML SSO"); the token's kind is known once the source answered
// one, which the versions read before every list asks for.
func (c *githubClient) rawJSON(ctx context.Context, op, row, path string, query url.Values, out any) (*transport.Response, error) {
	return c.sendREST(ctx, row, &transport.Request{
		Op: op, Method: http.MethodGet, Path: path, Query: query, Page: githubPageIn(query), Into: out,
	})
}

// send is readJSON for a request already built: the versions read first.
func (c *githubClient) send(ctx context.Context, row string, req *transport.Request) (*transport.Response, error) {
	if err := c.ensurePin(ctx, req.Op); err != nil {
		return nil, err
	}
	return c.sendREST(ctx, row, req)
}

// sendREST sends req declared as row, rawJSON's exchange.
func (c *githubClient) sendREST(ctx context.Context, row string, req *transport.Request) (*transport.Response, error) {
	req = declare(c.core, row, req)
	if kind := tokenKindOf(c.credential, githubTokenKind); kind == TokenAppUser || kind == TokenAppInstallation {
		req.Unconditional = false
	}
	resp, err := c.core.Do(ctx, req)
	c.noteResponse(resp)
	return resp, err
}

// githubRename is what one call learned about the address it was given: the move a
// followed hop showed, its new home resolved at the ONE further read the price states
// however many reads the call itself makes.
//
// read is what holds it to one. A call that reads twice meets the same hop twice, and
// the second meeting has nothing left to learn.
type githubRename struct {
	to      *Repository
	forgeID int64
	read    bool
}

// readRepoJSON is readJSON for a REPOSITORY-addressed route whose own answer declares
// no move carrier: a hop the transport followed is the rename witness, and here it
// becomes the moved refusal carrying what the further read resolved.
func (c *githubClient) readRepoJSON(ctx context.Context, op, row, path string, query url.Values, out any) error {
	var moved githubRename
	resp, err := c.readJSON(ctx, op, row, path, query, out)
	return c.repoAnswer(ctx, op, resp, err, &moved)
}

// followMove is the verdict on one repository-addressed read: one call looks
// its new home up once, into moved, however many of its reads followed a hop,
// and a hop the read failed after or whose home is unknown is the moved
// refusal.
func (c *githubClient) followMove(ctx context.Context, op string, resp *transport.Response, err error, moved *githubRename) error {
	if resp == nil || !resp.Redirected || transport.ContextSentinel(err) != nil {
		return err
	}
	if !moved.read {
		moved.read = true
		moved.forgeID = c.core.ForgeIDIn(resp)
		moved.to = c.newHomeOf(ctx, op, moved.forgeID)
	}
	if moved.to == nil || err != nil {
		return c.stale(ctx, op, resp, moved)
	}
	return nil
}

// repoAnswer is [githubClient.followMove]'s verdict for a read whose answer
// declares no move carrier: a followed hop is the moved refusal, carrying the
// new home where the further read resolved it.
func (c *githubClient) repoAnswer(ctx context.Context, op string, resp *transport.Response, err error, moved *githubRename) error {
	if stale := c.followMove(ctx, op, resp, err, moved); stale != nil {
		return stale
	}
	if moved.read {
		return c.stale(ctx, op, resp, moved)
	}
	return nil
}

// newHomeOf is the repository the forge id names, read once at /repositories/{id},
// and nil where there is no id or that read could not answer.
//
// It is nil rather than a failure by decision, and the decision is the caller's
// remedy: the refusal the caller then answers with is the reconnect-and-relist one,
// which is what a consumer can act on where a home it cannot see is not.
func (c *githubClient) newHomeOf(ctx context.Context, op string, forgeID int64) *Repository {
	if forgeID == 0 {
		return nil
	}
	var record githubwire.RestRepo
	if _, err := c.readJSON(ctx, op, "GET /repositories/{id}", "/repositories/"+strconv.FormatInt(forgeID, 10), nil, &record); err != nil {
		return nil
	}
	if record.FullName == "" {
		return nil
	}
	repo := githubNormalizeRepo(c.core, &record)
	return &repo
}

// stale is the refusal a repository-addressed call answers when the transport followed
// a redirect to reach its answer, which on this product is what a rename or a transfer
// looks like. answer is the answer the move arrived on.
func (c *githubClient) stale(ctx context.Context, op string, answer *transport.Response, moved *githubRename) error {
	reason := "this repository answered from another address, which on this product is a rename or a transfer; the read that resolves its new home did not answer, so re-point by its forge id or by listing the repositories again"
	if moved.to != nil {
		reason = "this repository answered from another address, which on this product is a rename or a transfer; its new home is named here, so re-point the reference that was stored"
	}
	fe := c.core.Fail(ctx, op, transport.REST(http.MethodGet), answer, CodeRepoRefStale, codes.KindMoved, reason)
	return movedError(fe, moved.forgeID, moved.to)
}

// githubPageIn is the page a read asks for, so the per-request record carries it.
func githubPageIn(query url.Values) int {
	page, err := strconv.Atoi(query.Get(githubKeyPage))
	if err != nil {
		return 1
	}
	return page
}

// githubListOptions resolves one list call's options. An owner is ONE login, because the
// owner-scoped document's repositoryOwner takes a single account, so a path the
// shared form admits is refused by [ValidateOwner] rather than sent.
func githubListOptions(opts []ListOption) (transport.ListSettings, error) {
	set, err := resolveList(opts...)
	if err != nil {
		return set, err
	}
	if set.OwnerSet {
		if err := ValidateOwner(FamilyGitHub, set.Owner); err != nil {
			return set, err
		}
	}
	return set, nil
}

// listQuery is listing over options already resolved.
func (c *githubClient) listQuery(op, scope string, set *transport.ListSettings) (url.Values, githubRestWalk, error) {
	walk, err := githubRestWalkAt(c.core.PageCall(transport.CallName{Op: op, Scope: scope}, set), Cursor(set.After))
	if err != nil {
		return nil, githubRestWalk{}, err
	}
	walk.size = min(set.PageBound, githubRestPerPageMax)
	query := url.Values{
		githubKeyPage:    {strconv.Itoa(walk.page)},
		githubKeyPerPage: {strconv.Itoa(set.PageBound)},
	}
	return query, walk, nil
}

// restList sends req as one page of a REST list declared as row: the page
// set's continuation names, added to req's query, its continuations naming
// scope and set's options, and the answer handed to decode. The
// continuation and the partial marker ([githubClient.restPartial]) are read
// only from a page decode accepted. A bound admitting no page answers
// [githubClient.unpagedList]'s continuation and marker with nothing sent.
func (c *githubClient) restList(ctx context.Context, row, scope string, set *transport.ListSettings, req *transport.Request, decode func(*transport.Response) (link.PageRows, error)) (Cursor, *Partial, error) {
	if declared, ok := spec.Physical(spec.GitHub, req.Op, row); ok && githubKeyset(&declared) {
		return c.keysetList(ctx, row, scope, set, req, decode)
	}
	query, walk, err := c.listQuery(req.Op, scope, set)
	if err != nil {
		return "", nil, err
	}
	if declared, ok := spec.Physical(spec.GitHub, req.Op, row); ok && declared.PageMax > 0 && declared.PageMax < walk.size {
		walk.size = declared.PageMax
		query.Set(githubKeyPerPage, strconv.Itoa(walk.size))
	}
	if bounded, ok := c.unpagedList[struct{}](walk.here()); ok {
		return bounded.Next, bounded.Partial, nil
	}
	if req.Query == nil {
		req.Query = url.Values{}
	}
	maps.Copy(req.Query, query)
	req.Page = walk.page
	resp, err := c.send(ctx, row, req)
	if err != nil {
		return "", nil, err
	}
	rows, err := decode(resp)
	if err != nil {
		return "", nil, err
	}
	next, err := walk.nextAfter(ctx, c.core, req.Op, resp, rows.Answered)
	if err != nil {
		return "", nil, err
	}
	// A stated count ends the walk where it is served, whatever a revalidated
	// full page implies, and at GitHub's result window, past which it links a
	// page with no row and a count of 0.
	if rows.Window != nil && (walk.page >= githubWindowPages(walk.size) || *rows.Window-rows.Answered <= (walk.page-1)*walk.size) {
		next = ""
	}
	return next, c.restPartial(resp, walk, rows, next), nil
}

func (c *githubClient) restPartial(resp *transport.Response, walk githubRestWalk, rows link.PageRows, next Cursor) *Partial {
	partial := c.listPartial(resp, rows.Answered, next, walk.page)
	if partial != nil || next != "" || rows.Window == nil {
		return partial
	}
	// Dividing first proves the served count fits below the window before
	// the page is multiplied: a caller may hand back a continuation at any
	// page.
	if left := *rows.Window - rows.Answered; left > 0 && walk.page-1 <= (left-1)/walk.size {
		served := (walk.page-1)*walk.size + rows.Answered
		partial = c.partial(PartialResultWindow, served)
		partial.OmittedAtLeast = *rows.Window - served
	}
	return partial
}

// githubKeysetPrefix opens the continuation of a REST list GitHub pages by
// an after cursor alone: the page it reads, then the cursor base64url.
const githubKeysetPrefix = "k"

// githubKeyAfter is the cursor parameter of a list GitHub pages by cursor.
const githubKeyAfter = "after"

// githubKeyset reports whether row is a list GitHub pages by its after
// cursor and no page number, as the Dependabot alert list
// (https://docs.github.com/en/rest/dependabot/alerts#list-dependabot-alerts-for-a-repository).
func githubKeyset(row *spec.Row) bool {
	return slices.Contains(row.Query, githubKeyAfter) && !slices.Contains(row.Query, githubKeyPage)
}

// keysetList is [githubClient.restList] on a list GitHub pages by cursor:
// each continuation carries the after cursor the page's next link names,
// which the next page sends.
func (c *githubClient) keysetList(ctx context.Context, row, scope string, set *transport.ListSettings, req *transport.Request, decode func(*transport.Response) (link.PageRows, error)) (Cursor, *Partial, error) {
	call := c.core.PageCall(transport.CallName{Op: req.Op, Scope: scope}, set)
	page, after, err := githubKeysetAt(call, Cursor(set.After))
	if err != nil {
		return "", nil, err
	}
	here, err := githubKeysetMint(ctx, call, nil, page, after)
	if err != nil {
		return "", nil, err
	}
	if bounded, ok := c.unpagedList[struct{}](here); ok {
		return bounded.Next, bounded.Partial, nil
	}
	if req.Query == nil {
		req.Query = url.Values{}
	}
	req.Query.Set(githubKeyPerPage, strconv.Itoa(min(set.PageBound, githubRestPerPageMax)))
	if after != "" {
		req.Query.Set(githubKeyAfter, after)
	}
	req.Page = page
	resp, err := c.send(ctx, row, req)
	if err != nil {
		return "", nil, err
	}
	rows, err := decode(resp)
	if err != nil {
		return "", nil, err
	}
	linked, err := readNextLink(ctx, c.core, req.Op, resp)
	if err != nil {
		return "", nil, err
	}
	// A revalidated page holds the link of its first answer ([githubMore]),
	// and only a link names the cursor, so a full page without one is read
	// again unconditionally before it ends the list.
	if linked == nil && resp.Revalidated && rows.Answered >= min(set.PageBound, githubRestPerPageMax) {
		req.Unconditional = true
		return c.keysetList(ctx, row, scope, set, req, decode)
	}
	next, err := c.keysetNext(ctx, call, req.Op, resp, linked, page, after)
	if err != nil {
		return "", nil, err
	}
	return next, c.listPartial(resp, rows.Answered, next, page), nil
}

// keysetNext is the continuation of page, read after the cursor after, that
// linked, its next link, names, empty where it has none.
func (c *githubClient) keysetNext(ctx context.Context, call transport.PageCall, op string, resp *transport.Response, linked *url.URL, page int, after string) (Cursor, error) {
	if linked == nil {
		return "", nil
	}
	cursor := linkToken(linked, githubKeyAfter)
	if cursor == "" || cursor == after {
		return "", c.core.FailQuoted(ctx, op, transport.REST(http.MethodGet), resp, CodeAnswerMismatch, codes.KindUpstream,
			transport.Own("the next page's link names no after cursor past this page's"))
	}
	return githubKeysetMint(ctx, call, resp, page+1, cursor)
}

// githubKeysetMint is the continuation reading page at cursor after, which
// answer named, nil where a continuation the call already resumed carried it.
func githubKeysetMint(ctx context.Context, call transport.PageCall, answer *transport.Response, page int, after string) (Cursor, error) {
	next, err := call.MintUpstream(ctx, transport.REST(http.MethodGet), answer, transport.UpstreamPosition{Prefix: githubKeysetPrefix, Fields: []string{strconv.Itoa(page)}, Token: after})
	return Cursor(next), err
}

func githubKeysetAt(call transport.PageCall, c Cursor) (page int, after string, err error) {
	if c == "" {
		return 1, "", nil
	}
	if invalid := ValidateCursor(c); invalid != nil {
		return 0, "", invalid
	}
	if !strings.HasPrefix(string(c), githubKeysetPrefix) {
		return 0, "", transport.Local(CodeCursorInvalid, "continuation is not in this list's encoding")
	}
	position, err := call.ResumePosition(transport.Cursor(c), githubKeysetPrefix, 2)
	if err != nil {
		return 0, "", err
	}
	page, err = strconv.Atoi(position[0])
	raw, decoded := base64.RawURLEncoding.DecodeString(position[1])
	if err != nil || decoded != nil || page < 1 || (page > 1) != (len(raw) > 0) {
		return 0, "", transport.Local(CodeCursorInvalid, "continuation's page and forge cursor fields name no keyset position")
	}
	return page, string(raw), nil
}

// githubRestWalk is where one call of a REST list stands: the call its continuations name,
// the page it reads and the rows a full page holds.
type githubRestWalk struct {
	call transport.PageCall
	page int
	size int
}

func githubRestWalkAt(call transport.PageCall, c Cursor) (githubRestWalk, error) {
	if c == "" {
		return githubRestWalk{call: call, page: 1}, nil
	}
	if err := ValidateCursor(c); err != nil {
		return githubRestWalk{}, err
	}
	if strings.HasPrefix(string(c), githubDocumentPrefix) {
		return githubRestWalk{}, transport.Local(CodeCursorInvalid,
			"continuation has the prefix of this family's list documents and this call reads REST")
	}
	if strings.HasPrefix(string(c), githubSearchPrefix) {
		return githubRestWalk{}, transport.Local(CodeCursorInvalid,
			"continuation has the prefix of this family's cross-repository searches and this call reads REST")
	}
	position, err := call.Resume(transport.Cursor(c), githubCursorPrefix, 1)
	if err != nil {
		return githubRestWalk{}, err
	}
	if position[0] < 1 {
		return githubRestWalk{}, transport.Local(CodeCursorInvalid, "continuation names no page")
	}
	return githubRestWalk{call: call, page: position[0]}, nil
}

// here is the continuation naming the page this walk reads, which is what a list
// whose bound admitted no page hands back so the remainder stays reachable.
func (w githubRestWalk) here() Cursor {
	return Cursor(w.call.Mint(githubCursorPrefix, w.page))
}

// nextAfter is the continuation for the page after this one, empty where the list
// is complete, given the rows the page answered before any was dropped.
func (w githubRestWalk) nextAfter(ctx context.Context, core *transport.Conn, op string, resp *transport.Response, rows int) (Cursor, error) {
	more, err := githubMore(ctx, core, op, resp, rows >= w.size)
	if err != nil || !more {
		return "", err
	}
	return Cursor(w.call.Mint(githubCursorPrefix, w.page+1)), nil
}

// githubMore reports whether a REST list page, full or not, has a page
// after it. The next link is a witness, never an address: a walk resumes
// on the route it pinned, by page number, so no address the forge writes
// is sent. A revalidated page's link is the held one, since GitHub's 304
// omits it and its ETag covers the body alone (measured): rows added past
// an unchanged page change neither, so a full revalidated page continues
// and the next page's own read answers what follows.
func githubMore(ctx context.Context, core *transport.Conn, op string, resp *transport.Response, full bool) (bool, error) {
	linked, err := readNextLink(ctx, core, op, resp)
	if err != nil {
		return false, err
	}
	return linked != nil || (resp.Revalidated && full), nil
}

// unpagedList is the answer a list gives when its page bound admits no page at all:
// nothing is issued, and the marker is the one the page cap carries, with resume
// naming the page nobody asked for so the remainder is reachable without re-running a
// call this bound refuses.
//
// It is the literal zero the option publishes. A list that sent one page anyway would
// execute the opposite of what its own doc comment states, and clamping the bound up
// to one is the reading a single configuration door rules out.
func (c *githubClient) unpagedList[T any](resume Cursor) (Page[T], bool) {
	if c.core.Budget().ListPages > 0 {
		return Page[T]{}, false
	}
	return Page[T]{
		Next:    resume,
		Partial: c.partial(PartialPaginationCap, 0),
	}, true
}

// pagePartial is the response-level marker for a list that reached its page cap. It
// always arrives with a continuation, so a consumer fetches the next page with that
// cursor rather than re-running the same capped call.
func (c *githubClient) pagePartial(rows int, next Cursor, pages int) *Partial {
	if next == "" || pages < c.core.Budget().ListPages {
		return nil
	}
	return c.partial(PartialPaginationCap, rows)
}

// listPartial is a REST list page's marker: [PartialSSOWithheld] where its
// answer, a 304 included, says GitHub withheld organizations' rows, since a
// withheld page also ends a walk the page cap would continue; else the page
// cap's. The header counts organizations, so no row is counted as omitted.
func (c *githubClient) listPartial(resp *transport.Response, rows int, next Cursor, pages int) *Partial {
	if githubwire.SSOWithheld(resp.Header) {
		p := c.partial(PartialSSOWithheld, rows)
		p.OmittedAtLeast = 0
		return p
	}
	return c.pagePartial(rows, next, pages)
}

// partial mints one partial marker and counts it.
func (c *githubClient) partial(reason PartialReason, fetched int) *Partial {
	return c.counted(githubMark(reason, fetched))
}

// githubMark is a marker not yet counted, for a result that decides its one
// marker among several causes before [githubClient.counted] publishes it.
func githubMark(reason PartialReason, fetched int) *Partial {
	return &Partial{Reason: reason, Fetched: fetched, OmittedAtLeast: 1}
}

// counted counts p and answers it, nil staying nil. It is the one place this
// family reports an incomplete result: the counter is what separates a
// partial the governor chose from one upstream imposed, and a marker
// published without it is a partial no consumer's metrics can see.
func (c *githubClient) counted(p *Partial) *Partial {
	if counters := c.core.Counters(); p != nil && counters.PartialResult != nil {
		counters.PartialResult(transport.ProductGitHub, transport.Partial(p.Reason))
	}
	return p
}

// githubAsForgeError reports whether err is this library's own error type, which is one of
// the three answers every operation can give.
func githubAsForgeError(err error, out **transport.Failure) bool {
	fe, ok := err.(*transport.Failure)
	if !ok {
		return false
	}
	*out = fe
	return true
}
