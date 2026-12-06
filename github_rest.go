package forgeapi

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/cplieger/forgeapi/v4/internal/codes"
	"github.com/cplieger/forgeapi/v4/internal/transport"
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

// githubHeaderLink is this product's own pagination witness: the next page's URL under a
// next relation, absent on the last page.
//
// It is read as a WITNESS rather than as an address, and the continuation this
// family mints is the page NUMBER, because that header is measured to be
// id-addressed on repositories that were never renamed. Resuming from its URL would
// therefore address the repository by an id no selector on this surface pins, and
// comparing its path against the selector, which is the other thing a reader is
// tempted to do with it, would report a rename on page two of every list.
const githubHeaderLink = "Link"

// githubHeaderVersionSelected is the header that names the REST API version the instance
// answered under. It rides every response of this product, which is what makes the
// version pin's precondition free: a connection that has seen this header naming the
// version this family pins knows the instance carries it, and one that has not sends
// no pin.
const githubHeaderVersionSelected = "X-GitHub-Api-Version-Selected"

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
	return ValidateSelector(FamilyGitHub, repo.Selector)
}

// githubRepoRoute is the escaped path of one repository's own subtree.
func githubRepoRoute(repo RepoRef, rest string) string {
	return "/repos/" + repo.Selector + rest
}

// readJSON performs one GET and decodes it, answering the response beside the error
// because two of this product's facts ride there rather than in the body: the
// pagination witness and the record that a redirect was followed, which is how a
// renamed repository is detected. [transport.Conn.Do] states when the read cache
// revalidates the read.
func (c *githubClient) readJSON(ctx context.Context, op, path string, query url.Values, out any) (*transport.Response, error) {
	resp, err := c.core.Do(ctx, &transport.Request{
		Op: op, Method: http.MethodGet, Exchange: transport.ExchangeRead, Replay: transport.ReplayRead, Path: path, Query: query, Page: githubPageIn(query),
		Headers: c.restHeaders(), Into: out,
	})
	c.noteResponse(resp)
	return resp, err
}

// githubRename is what one call learned about the address it was given: the successor a
// followed hop led to, resolved at the ONE further read the price states however many
// reads the call itself makes.
//
// read is what holds it to one. A call that reads twice meets the same hop twice, and
// the second meeting has nothing left to learn.
type githubRename struct {
	to   *RepoRef
	read bool
}

// readRepoJSON is readJSON for a REPOSITORY-addressed route whose own answer declares
// no successor carrier: a hop the transport followed is the rename witness, and here
// it becomes the stale code carrying the successor the further read resolved.
func (c *githubClient) readRepoJSON(ctx context.Context, op, path string, query url.Values, out any) (*transport.Response, error) {
	var moved githubRename
	resp, err := c.readMovedJSON(ctx, op, path, query, out, &moved)
	if err != nil {
		return resp, err
	}
	if moved.to != nil {
		return resp, c.stale(ctx, op, http.MethodGet, resp, moved.to)
	}
	return resp, nil
}

// readMovedJSON is readJSON for a repository-addressed route on a call whose ANSWER
// declares a successor carrier: where the read followed a hop it resolves the
// successor once and hands it back for the caller to publish, so the rows the
// successor answered are returned rather than refused. A read the successor refused
// or answered undecodably is the stale refusal carrying that successor, and so is a
// move whose successor could NOT be resolved, carrying none: a carrier left nil beside
// rows from an address the caller did not name would say the read was ordinary. A cut
// answer leaves no response to read the hop from and is the transport failure.
func (c *githubClient) readMovedJSON(ctx context.Context, op, path string, query url.Values, out any, moved *githubRename) (*transport.Response, error) {
	resp, err := c.readJSON(ctx, op, path, query, out)
	return resp, c.followMove(ctx, op, resp, err, moved)
}

// followMove is [githubClient.readMovedJSON]'s verdict on one read's answer, for a caller
// that reads the hop's location itself before deciding it is a move.
func (c *githubClient) followMove(ctx context.Context, op string, resp *transport.Response, err error, moved *githubRename) error {
	if resp == nil || !resp.Redirected || transport.ContextSentinel(err) != nil {
		return err
	}
	if !moved.read {
		moved.read = true
		moved.to = c.successorOf(ctx, op, resp.Ended)
	}
	if moved.to == nil || err != nil {
		return c.stale(ctx, op, http.MethodGet, resp, moved.to)
	}
	return nil
}

// successorOf is the repository a followed hop led to, resolved at one read against
// the id-addressed location the hop ended on, and nil where that read could not
// answer.
//
// It is nil rather than a failure by decision, and the decision is the caller's
// remedy: the refusal the caller then answers with is the reconnect-and-relist one,
// which is what a consumer can act on where a successor it cannot see is not. Both
// arms of the nil are real, an address naming no repository id and a read the
// credential cannot make, and neither tells the caller anything it could use.
func (c *githubClient) successorOf(ctx context.Context, op, address string) *RepoRef {
	id := githubRepoIDIn(address)
	if id == "" {
		return nil
	}
	var record githubRestRepo
	if _, err := c.readJSON(ctx, op, "/repositories/"+id, nil, &record); err != nil {
		return nil
	}
	if record.FullName == "" {
		return nil
	}
	ref := githubRepoRef(record.FullName)
	return &ref
}

// githubRepoIDIn is the repository id an id-addressed address names, empty where the
// address is not one. The id is held to digits, because it is on its way back into a
// request path.
func githubRepoIDIn(address string) string {
	u, err := url.Parse(address)
	if err != nil {
		return ""
	}
	segments := strings.Split(u.EscapedPath(), "/")
	for i, segment := range segments {
		if segment != "repositories" || i+1 >= len(segments) {
			continue
		}
		id := segments[i+1]
		if id == "" || strings.TrimLeft(id, "0123456789") != "" {
			return ""
		}
		return id
	}
	return ""
}

// stale is the refusal a repository-addressed call answers when the transport followed
// a redirect to reach its answer, which on this product is what a rename or a transfer
// looks like.
//
// It carries the successor where one resolved, which is the value a consumer re-points
// its stored reference to, and none where the further read could not answer, which is
// the case whose remedy is listing the repositories again. answer is the answer the
// move arrived on.
func (c *githubClient) stale(ctx context.Context, op, method string, answer *transport.Response, to *RepoRef) error {
	reason := "this repository answered from another address, which on this product is a rename or a transfer; the location it sends is id-addressed and the read that resolves its canonical name did not answer, so re-point by listing the repositories again"
	if to != nil {
		reason = "this repository answered from another address, which on this product is a rename or a transfer; the successor named here is its canonical selector, so re-point the reference that was stored"
	}
	fe := c.core.Fail(ctx, op, transport.REST(method), answer, CodeRepoRefStale, codes.KindNotFound, reason)
	if to != nil {
		fe.Moved = repoOf(*to)
	}
	return fe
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
func (c *githubClient) listQuery(op string, repo RepoRef, set *transport.ListSettings) (url.Values, githubRestWalk, error) {
	walk, err := githubRestWalkAt(c.core.PageCall(op, repo.Encode(), set), Cursor(set.After))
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

// githubRestWalk is where one call of a REST list stands: the call its continuations name,
// the page it reads and the rows a full page holds.
type githubRestWalk struct {
	call transport.PageCall
	page int
	size int
}

// githubRestWalkAt reads where a REST list call stands from its continuation, the empty one
// being the first page, refusing one this library did not mint and one another call
// minted rather than resuming from garbage or at a row of another walk.
func githubRestWalkAt(call transport.PageCall, c Cursor) (githubRestWalk, error) {
	if c == "" {
		return githubRestWalk{call: call, page: 1}, nil
	}
	if err := ValidateCursor(c); err != nil {
		return githubRestWalk{}, err
	}
	if strings.HasPrefix(string(c), githubDocumentPrefix) || strings.HasPrefix(string(c), githubSearchPrefix) {
		return githubRestWalk{}, transport.Local(CodeCursorInvalid,
			"continuation was minted by one of this family's documents and this call reads REST, so it names no position here")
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

// next is the continuation for the page after this one, empty where the list is
// complete. The witness is this product's own link header, read for the presence of a
// next relation rather than for the URL it carries.
func (w githubRestWalk) next(header http.Header) Cursor {
	if !githubHasNextLink(header) {
		return ""
	}
	return Cursor(w.call.Mint(githubCursorPrefix, w.page+1))
}

// nextAfter is next for a list whose body states no total, given the rows the page
// answered before any was dropped. A revalidated page's link header is the held
// one: this product's 304 omits it and its ETag covers the body alone (measured), so
// rows added beyond an unchanged page leave both as they were. A full revalidated
// page therefore continues too, and the next page's own read answers what follows.
func (w githubRestWalk) nextAfter(resp *transport.Response, rows int) Cursor {
	if resp.Revalidated && rows >= w.size {
		return Cursor(w.call.Mint(githubCursorPrefix, w.page+1))
	}
	return w.next(resp.Header)
}

// githubHasNextLink reports whether one response's link header offers a next page.
func githubHasNextLink(header http.Header) bool {
	for _, value := range header.Values(githubHeaderLink) {
		for field := range strings.SplitSeq(value, ",") {
			if strings.Contains(field, `rel="next"`) {
				return true
			}
		}
	}
	return false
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

// partial mints one partial marker and counts it, which is the one place this family
// reports an incomplete result: the counter is what separates a partial the governor
// chose from one upstream imposed, and a marker minted without it is a partial no
// consumer's metrics can see.
func (c *githubClient) partial(reason PartialReason, fetched int) *Partial {
	if counters := c.core.Counters(); counters.PartialResult != nil {
		counters.PartialResult(transport.ProductGitHub, transport.Partial(reason))
	}
	return &Partial{Reason: reason, Fetched: fetched, OmittedAtLeast: 1}
}

// deferredPage turns the governor's deferral into the empty page that carries the
// rate-limited reason. A read held back to keep the mutation reserve is not a
// failure: nothing was issued, so the list has no rows and says why, and a consumer
// tells it from an upstream throttle by the remaining figure the governor reports.
func (c *githubClient) deferredPage[T any](err error) (Page[T], bool) {
	if !transport.IsDeferred(err) {
		return Page[T]{}, false
	}
	return Page[T]{Partial: c.partial(PartialRateLimited, 0)}, true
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
