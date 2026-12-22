package forgeapi

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/link"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// gitlabCursorPrefix opens this family's continuation encoding. The continuation is this
// library's own value and a consumer never interprets it, so the encoding is the
// smallest one that resumes a page-numbered list.
const gitlabCursorPrefix = "p"

// gitlabUserCursorPrefix opens the continuation of an owner-scoped project walk that reads
// a user's personal namespace, so a resumed page goes to that route directly.
const gitlabUserCursorPrefix = "u"

// The page parameters every paged REST read of this product carries.
const (
	gitlabKeyPage    = "page"
	gitlabKeyPerPage = "per_page"
)

// The sort parameters of a REST list, and the value that sorts newest, or
// highest, first.
const (
	gitlabKeyOrderBy = "order_by"
	gitlabKeySort    = "sort"
	gitlabSortDesc   = "desc"
)

// gitlabHeaderNextPage is the page number a page-numbered list answers as its next,
// blank on its last page ([gitlabStatesNext]).
const gitlabHeaderNextPage = "x-next-page"

// gitlabProjectRoute is one project's own subtree: the full namespace path as ONE
// path segment with its separators encoded, the only spelling gitlab.com
// resolves (the decoded path reads as extra segments, a doubly-encoded one as no
// project).
func gitlabProjectRoute(repo RepoRef, rest string) []transport.Part {
	return []transport.Part{transport.Literal("/projects/"), transport.ProjectPath(repo.Selector), transport.Literal(rest)}
}

// gitlabCheckRepo refuses a reference that is not safe to interpolate into a request
// path, before any request: a derived identifier is consumer-controlled input on
// its way into a URL. The separator bound is this family's own, because its
// selector is a nested namespace path rather than an owner-and-name pair.
func gitlabCheckRepo(repo RepoRef) error {
	return checkRepo(FamilyGitLab, repo)
}

// unpagedList is the answer a list gives when its page bound admits no page at all:
// nothing is issued, and the marker is the one the page cap carries, with resume
// naming the page nobody asked for so the remainder is reachable without re-running a
// call this bound refuses.
//
// It is the literal zero the option publishes. A list that sent one page anyway
// would execute the opposite of what its own doc comment states, and clamping the
// bound up to one is the reading a single configuration door rules out.
//
// resume is the CALLER's, because this family mints two continuation encodings: the
// page-numbered one its REST lists resume from, and the document's own opaque cursor.
// On the document arm the first page IS the absence of a cursor, so a first call that
// admitted no page answers the marker with an empty continuation, which tells a
// consumer the whole list remains and that a bound is what it owes.
func (c *gitlabClient) unpagedList[T any](resume Cursor) (Page[T], bool) {
	if c.core.Budget().ListPages > 0 {
		return Page[T]{}, false
	}
	return Page[T]{
		Next:    resume,
		Partial: c.partial(PartialPaginationCap, 0),
	}, true
}

// readJSON performs one GET and decodes it, answering the response headers beside
// the error because two of this product's facts ride there rather than in the body:
// the continuation for a paged list and the budget signal. [transport.Conn.Do]
// states when the read cache revalidates the read.
func (c *gitlabClient) readJSON(ctx context.Context, op, row string, route []transport.Part, out any) (*transport.Response, error) {
	return c.readListed(ctx, op, row, route, nil, nil, out)
}

// readListed is readJSON for a list an owner can scope: under one, the route is the
// owner's, and this product answers 404 for an owner it does not resolve.
func (c *gitlabClient) readListed(ctx context.Context, op, row string, route []transport.Part, query url.Values, set *transport.ListSettings, out any) (*transport.Response, error) {
	path, err := transport.BuildPath(route...)
	if err != nil {
		return nil, err
	}
	req := declare(c.core, row, &transport.Request{Op: op, Method: http.MethodGet, Built: path, Query: query, Page: gitlabPageIn(query), Into: out})
	if set != nil && set.OwnerSet {
		req.OwnerStatus = http.StatusNotFound
	}
	return c.do(ctx, req)
}

func (c *gitlabClient) send(ctx context.Context, row string, req *transport.Request) (*transport.Response, error) {
	return c.do(ctx, declare(c.core, row, req))
}

// do sends one request through the core, REST and document alike, and records a
// refusal for a permission or scope the credential lacks, which is where
// [gitlabClient.GrantCaps] learns of one at no request of its own. A write to a
// moved project, whose refusal names no new home, carries the move with none.
func (c *gitlabClient) do(ctx context.Context, req *transport.Request) (*transport.Response, error) {
	resp, err := c.core.Do(ctx, req)
	var fe *transport.Failure
	switch {
	case !gitlabAsForgeError(err, &fe):
	case fe.Code == CodeScopeInsufficient:
		c.rememberRefusal(fe)
	case fe.Code == CodeRepoRefStale && fe.Moved == nil:
		fe.Moved = &transport.Move{}
	}
	return resp, err
}

// gitlabHeaderOf is the headers of a response that came back with a failure, which the
// caller still reads: this product answers its own metadata header on a refusal as
// well as on a success, and that header is what establishes the family.
func gitlabHeaderOf(resp *transport.Response) http.Header {
	if resp == nil {
		return nil
	}
	return resp.Header
}

// gitlabPageIn is the page a read asks for, so the per-request record carries it.
func gitlabPageIn(query url.Values) int {
	page, err := strconv.Atoi(query.Get(gitlabKeyPage))
	if err != nil {
		return 1
	}
	return page
}

// gitlabListing resolves one list call's options. A group nests, so an owner may be a
// PATH; [gitlabClient.ownerRoutes] decides its address.
//
// It resolves NOT the continuation, which is the caller's: this family mints two
// encodings, the REST page number and the list document's opaque cursor, and a shared
// reading of one would refuse the other.
func gitlabListing(opts []ListOption) (transport.ListSettings, error) {
	return resolveList(opts...)
}

// restQuery turns one REST list call's resolved options into this product's page
// query, and answers the walk its continuation stands it at beside it, so a caller can
// mint the continuation for the next page. repo is the repository the call
// addresses, the zero reference on a list no repository addresses.
func (c *gitlabClient) restQuery(op string, repo RepoRef, set *transport.ListSettings) (url.Values, gitlabRestWalk, error) {
	walk, err := gitlabRestWalkAt(c.core.PageCall(transport.CallName{Op: op, Scope: repo.Encode()}, set), Cursor(set.After))
	if err != nil {
		return nil, gitlabRestWalk{}, err
	}
	query := url.Values{
		gitlabKeyPage:    {strconv.Itoa(walk.page)},
		gitlabKeyPerPage: {strconv.Itoa(set.PageBound)},
	}
	return query, walk, nil
}

// restList sends req as one page of an extension's REST list declared as
// row, its page keys set's, its continuations naming scope and set's
// options, and the answer handed to decode; a page decode accepted is
// continued where it states a next ([gitlabClient.statesNext]). A bound
// admitting no page answers [gitlabClient.unpagedList]'s continuation and
// marker with nothing sent.
func (c *gitlabClient) restList(ctx context.Context, row, scope string, set *transport.ListSettings, req *transport.Request, decode func(*transport.Response) (link.PageRows, error)) (Cursor, *Partial, error) {
	walk, err := gitlabRestWalkAt(c.core.PageCall(transport.CallName{Op: req.Op, Scope: scope}, set), Cursor(set.After))
	if err != nil {
		return "", nil, err
	}
	if bounded, ok := c.unpagedList[struct{}](walk.here()); ok {
		return bounded.Next, bounded.Partial, nil
	}
	if req.Query == nil {
		req.Query = url.Values{}
	}
	req.Query.Set(gitlabKeyPage, strconv.Itoa(walk.page))
	req.Query.Set(gitlabKeyPerPage, strconv.Itoa(set.PageBound))
	req.Page = walk.page
	resp, err := c.send(ctx, row, req)
	if err != nil {
		return "", nil, err
	}
	rows, err := decode(resp)
	if err != nil {
		return "", nil, err
	}
	more, err := c.statesNext(ctx, req.Op, resp, walk.page)
	if err != nil {
		return "", nil, err
	}
	next := walk.next(more)
	return next, c.pagePartial(rows.Answered, next, walk.page), nil
}

// gitlabRestWalk is where one call of a REST list stands: the call its continuations name,
// the page it reads, and the prefix its continuations carry, empty for [gitlabCursorPrefix].
type gitlabRestWalk struct {
	prefix string
	call   transport.PageCall
	page   int
}

// encoding is the prefix this walk's continuations carry.
func (w gitlabRestWalk) encoding() string {
	if w.prefix == "" {
		return gitlabCursorPrefix
	}
	return w.prefix
}

func gitlabRestWalkAt(call transport.PageCall, c Cursor) (gitlabRestWalk, error) {
	if c == "" {
		return gitlabRestWalk{call: call, page: 1}, nil
	}
	if err := ValidateCursor(c); err != nil {
		return gitlabRestWalk{}, err
	}
	if strings.HasPrefix(string(c), gitlabDocumentPrefix) {
		return gitlabRestWalk{}, transport.Local(CodeCursorInvalid,
			"continuation has the prefix of this family's list documents and this call reads REST")
	}
	position, err := call.Resume(transport.Cursor(c), gitlabCursorPrefix, 1)
	if err != nil {
		return gitlabRestWalk{}, err
	}
	if position[0] < 1 {
		return gitlabRestWalk{}, transport.Local(CodeCursorInvalid, "continuation names no page")
	}
	return gitlabRestWalk{call: call, page: position[0]}, nil
}

// gitlabOwnedWalkAt reads where an owner-scoped project walk stands, on the group route
// or, under [gitlabUserCursorPrefix], on the user route.
func gitlabOwnedWalkAt(call transport.PageCall, c Cursor) (gitlabRestWalk, error) {
	if !strings.HasPrefix(string(c), gitlabUserCursorPrefix) {
		return gitlabRestWalkAt(call, c)
	}
	if err := ValidateCursor(c); err != nil {
		return gitlabRestWalk{}, err
	}
	position, err := call.Resume(transport.Cursor(c), gitlabUserCursorPrefix, 1)
	if err != nil {
		return gitlabRestWalk{}, err
	}
	if position[0] < 1 {
		return gitlabRestWalk{}, transport.Local(CodeCursorInvalid, "continuation names no page")
	}
	return gitlabRestWalk{call: call, prefix: gitlabUserCursorPrefix, page: position[0]}, nil
}

// here is the continuation naming the page this walk reads, which is what a list
// whose bound admitted no page hands back so the remainder stays reachable.
func (w gitlabRestWalk) here() Cursor {
	return Cursor(w.call.Mint(w.encoding(), w.page))
}

// next is the continuation for the page after this walk's, empty where the
// page's answer stated none ([gitlabClient.statesNext]).
func (w gitlabRestWalk) next(more bool) Cursor {
	if !more {
		return ""
	}
	return Cursor(w.call.Mint(w.encoding(), w.page+1))
}

// statesNext reports whether resp, op's answer at page of a page-numbered
// list, states a page after it, refused answer_mismatch where
// [gitlabStatesNext] reads no verdict.
func (c *gitlabClient) statesNext(ctx context.Context, op string, resp *transport.Response, page int) (bool, error) {
	more, ok := gitlabStatesNext(resp.Header, page)
	if !ok {
		return false, c.core.Fail(ctx, op, transport.REST(http.MethodGet), resp, CodeAnswerMismatch, codes.KindUpstream, gitlabUnstatedNext)
	}
	return more, nil
}

// gitlabUnstatedNext is the refusal of a list page whose answer states no
// verdict [gitlabStatesNext] reads.
const gitlabUnstatedNext = "the forge answered a list page whose next-page header and link field disagree, repeat a field, name a page other than the one right after it, or do not say whether the list goes on"

// gitlabStatesNext is whether a page-numbered list's answer at page states a
// page after it, and whether it states a verdict at all. GitLab writes it
// from one value (lib/gitlab/pagination/offset_header_builder.rb): X-Next-Page,
// blank on the last page, and a link field naming first, with next where a
// page follows. Either alone states it, the link field only beside first,
// prev or last; each names page+1 by one decimal number, since a walk resumes
// on its pinned route. A keyset link, neither field, two that disagree, or a
// last link naming a later page beside no next one read none.
func gitlabStatesNext(header http.Header, page int) (more, ok bool) {
	stated := header.Values(gitlabHeaderNextPage)
	linked, last, paged, err := parseNextLink(header)
	if len(stated) > 1 || err != nil || (linked != nil && !gitlabOffsetLink(linked, page+1)) || (linked == nil && last != nil && gitlabPageAfter(last, page)) {
		return false, false
	}
	hasLink := len(header.Values(headerLink)) > 0
	if len(stated) == 0 {
		return linked != nil, linked != nil || paged
	}
	switch value := strings.Trim(stated[0], " \t"); {
	case value == "":
		return false, linked == nil
	case gitlabPageIs(value, page+1) && (linked != nil || !hasLink):
		return true, true
	}
	return false, false
}

// gitlabOffsetLink reports whether next, a next link, names page want once
// and no keyset position: no page_token, cursor or pagination=keyset
// (lib/gitlab/pagination/gitaly_keyset_pager.rb, keyset/pager.rb).
func gitlabOffsetLink(next *url.URL, want int) bool {
	query, err := url.ParseQuery(next.RawQuery)
	if err != nil || query.Has(gitlabKeyPageToken) || query.Has("cursor") || slices.Contains(query["pagination"], "keyset") {
		return false
	}
	pages := query[gitlabKeyPage]
	return len(pages) == 1 && gitlabPageIs(pages[0], want)
}

// gitlabPageAfter reports whether target names, by number, a page after page.
func gitlabPageAfter(target *url.URL, page int) bool {
	n, err := strconv.ParseInt(linkToken(target, gitlabKeyPage), 10, 64)
	return err == nil && n > int64(page)
}

// gitlabPageIs reports whether value is page want as decimal digits alone,
// leading zeros allowed.
func gitlabPageIs(value string, want int) bool {
	n, err := strconv.ParseUint(value, 10, 63)
	return err == nil && n == uint64(want) //nolint:gosec // G115: want is a page after a positive one
}

// pagePartial is the response-level marker for a list that reached its page cap.
// It always arrives with a continuation, so a consumer fetches the next page with
// that cursor rather than re-running the same capped call.
func (c *gitlabClient) pagePartial(rows int, next Cursor, pages int) *Partial {
	if next == "" || pages < c.core.Budget().ListPages {
		return nil
	}
	return c.partial(PartialPaginationCap, rows)
}

// partial mints one partial marker and counts it, which is the one place this
// family reports an incomplete result: the counter is what separates a partial the
// governor chose from one upstream imposed, and a marker minted without it is a
// partial no consumer's metrics can see.
func (c *gitlabClient) partial(reason PartialReason, fetched int) *Partial {
	if counters := c.core.Counters(); counters.PartialResult != nil {
		counters.PartialResult(transport.ProductGitLab, transport.Partial(reason))
	}
	return &Partial{Reason: reason, Fetched: fetched, OmittedAtLeast: 1}
}

// gitlabAsForgeError reports whether err is this library's own error type, which is one
// of the three answers every operation can give.
func gitlabAsForgeError(err error, out **transport.Failure) bool {
	fe, ok := err.(*transport.Failure)
	if !ok {
		return false
	}
	*out = fe
	return true
}
