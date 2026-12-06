package forgeapi

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/cplieger/forgeapi/v4/internal/transport"
)

// giteaCursorPrefix opens this family's continuation encoding. The continuation is this
// library's own value and a consumer never interprets it, so the encoding is the
// smallest one that resumes a page-numbered list exactly: the page, the limit its
// walk is sent at, which the page number counts in, and the call and page bound
// [transport.PageCall] names.
const giteaCursorPrefix = "p"

// giteaRunCursorPrefix opens the run listing's continuation. It is apart from
// [giteaCursorPrefix] because it carries one fact more: the rows the walk has been
// served, which the listing's stated total is read against. So the run listing
// handed another list's could not tell how much of its walk was served, and each
// refusal names the list the continuation belongs to.
const giteaRunCursorPrefix = "r"

// The two page parameters every paged read of this product carries.
const (
	giteaKeyPage  = "page"
	giteaKeyLimit = "limit"
)

// giteaCheckRepo refuses a reference that is not safe to interpolate into a request
// path, before any request: a derived identifier is consumer-controlled input on
// its way into a URL.
func giteaCheckRepo(repo RepoRef) error {
	return ValidateSelector(FamilyGitea, repo.Selector)
}

// unpagedList is the answer a list gives when its page bound admits no page at all:
// nothing is issued, and the marker is the one the page cap carries, with here, the
// continuation naming the page nobody asked for, so the remainder is reachable
// without re-running a call this bound refuses. The caller mints here, because the
// encoding that names a page is the list's own.
//
// It is the literal zero the option publishes. A list that sent one page anyway
// would execute the opposite of what its own doc comment states, and clamping the
// bound up to one is the reading a single configuration door rules out.
func (c *giteaClient) unpagedList[T any](here Cursor) (Page[T], bool) {
	if c.core.Budget().ListPages > 0 {
		return Page[T]{}, false
	}
	return Page[T]{
		Next:    here,
		Partial: c.partial(PartialPaginationCap, 0),
	}, true
}

// readJSON performs one GET and decodes it, which is the shape of every read this
// family makes. [transport.Conn.Do] states when the read cache revalidates the read;
// neither product sends a validator on its JSON routes: spec.Revalidations.
func (c *giteaClient) readJSON(ctx context.Context, op, path string, query url.Values, out any) error {
	_, err := c.get(ctx, op, path, query, 0, out)
	return err
}

// get is the GET both reads make, answering the response beside the decoded body
// because [giteaClient.readAt] reads the redirect record it carries. ownerStatus is
// [transport.Request.OwnerStatus].
func (c *giteaClient) get(ctx context.Context, op, path string, query url.Values, ownerStatus int, out any) (*transport.Response, error) {
	resp, err := c.core.Do(ctx, &transport.Request{
		Op: op, Method: http.MethodGet, Exchange: transport.ExchangeRead, Replay: transport.ReplayRead, Path: path, Query: query, Page: giteaPageIn(query), OwnerStatus: ownerStatus,
		Into: out,
	})
	return resp, err
}

// giteaPageIn is the page a read asks for, so the per-request record carries it. It reads
// the query this family already built rather than taking a second parameter every
// call site would have to keep in step with it.
func giteaPageIn(query url.Values) int {
	page, err := strconv.Atoi(query.Get(giteaKeyPage))
	if err != nil {
		return 1
	}
	return page
}

// giteaListOptions resolves one list call's options. An owner here is ONE name, a user
// or an organization: neither product nests owners, so a path the shared form admits
// is refused by [ValidateOwner] before it reaches a request rather than sent
// as a name no instance can hold.
func giteaListOptions(opts []ListOption) (transport.ListSettings, error) {
	set, err := resolveList(opts...)
	if err != nil {
		return set, err
	}
	if set.OwnerSet {
		if err := ValidateOwner(FamilyGitea, set.Owner); err != nil {
			return set, err
		}
	}
	return set, nil
}

// listing resolves one page-numbered list call: its options and the walk its
// continuation stands it at. The page read sets the page and the limit once the
// instance's stated maximum is held. repo is the repository the call addresses, the
// zero reference on a list no repository addresses.
func (c *giteaClient) listing(op string, repo RepoRef, opts []ListOption) (transport.ListSettings, url.Values, giteaPageWalk, error) {
	set, err := giteaListOptions(opts)
	if err != nil {
		return set, nil, giteaPageWalk{}, err
	}
	walk, err := giteaPageWalkAt(c.core.PageCall(op, repo.Encode(), &set), Cursor(set.After))
	if err != nil {
		return set, nil, giteaPageWalk{}, err
	}
	return set, url.Values{}, walk, nil
}

// readPageResponse is readPage answering the response, for a list whose continuation
// rides a header.
func (c *giteaClient) readPageResponse(ctx context.Context, op, path string, query url.Values, ownerStatus int, walk *giteaPageWalk, bound int, out any) (*transport.Response, error) {
	if err := c.pageQuery(ctx, query, walk, bound); err != nil {
		return nil, err
	}
	return c.get(ctx, op, path, query, ownerStatus, out)
}

// giteaOwnerStatus is the status a list's route answers for an owner it was scoped to and
// does not resolve, zero where no owner scopes the call.
func giteaOwnerStatus(set *transport.ListSettings, status int) int {
	if set.OwnerSet {
		return status
	}
	return 0
}

// pageQuery sets the page a walk stands at on its query, at the limit
// [giteaClient.pageLimit] answers for the call's bound, and fixes that limit on the walk,
// which is what a short page is measured against and what its continuation carries.
func (c *giteaClient) pageQuery(ctx context.Context, query url.Values, walk *giteaPageWalk, bound int) error {
	limit, err := c.pageLimit(ctx, bound)
	if err != nil {
		return err
	}
	if refused := giteaFixLimit(&walk.limit, limit); refused != nil {
		return refused
	}
	query.Set(giteaKeyPage, strconv.Itoa(walk.page))
	query.Set(giteaKeyLimit, strconv.Itoa(limit))
	return nil
}

// giteaFixLimit holds a walk to the limit its page is about to be sent at. A walk no page
// has fixed takes it. A walk begun at another limit is refused before its page is
// sent, because its page number counts pages of the limit it began at, and the same
// bound answers another limit only on a connection whose instance states another
// maximum than the one the walk began under.
func giteaFixLimit(began *int, limit int) error {
	if *began != 0 && *began != limit {
		return giteaErrorf(CodeCursorInvalid,
			"continuation was minted where its pages were sent at a limit of %d and this connection's instance sends %d for the same page bound, so the page it names counts pages of another size; a walk on this connection starts again from the first page",
			*began, limit)
	}
	*began = limit
	return nil
}

// giteaPageWalk is where one call of a page-numbered list stands: the call its
// continuations name, the page it reads, and the limit the walk's pages are sent
// at, zero on a walk no page has fixed yet.
type giteaPageWalk struct {
	call  transport.PageCall
	page  int
	limit int
}

// giteaPageWalkAt reads where a page-numbered list call stands from its continuation, the
// empty one being the first page with no limit fixed. It refuses one this library
// did not mint and one another call minted, rather than resuming from garbage or at
// a row of another walk.
//
// It refuses the run listing's with a message of its own, which is a real case rather
// than a defensive one: this family mints both encodings, so a caller holding a run
// continuation can hand it to another list, and the message names the change.
func giteaPageWalkAt(call transport.PageCall, c Cursor) (giteaPageWalk, error) {
	if c == "" {
		return giteaPageWalk{call: call, page: 1}, nil
	}
	if err := ValidateCursor(c); err != nil {
		return giteaPageWalk{}, err
	}
	if strings.HasPrefix(string(c), giteaRunCursorPrefix) {
		return giteaPageWalk{}, transport.Local(CodeCursorInvalid,
			"continuation was minted by this family's run listing and this call reads another list, so it names no position here")
	}
	position, err := call.Resume(transport.Cursor(c), giteaCursorPrefix, 2)
	if err != nil {
		return giteaPageWalk{}, err
	}
	page, limit := position[0], position[1]
	if page < 1 || limit < 0 || (limit == 0 && page != 1) {
		return giteaPageWalk{}, transport.Local(CodeCursorInvalid, "continuation names no page and the limit its walk is sent at")
	}
	return giteaPageWalk{call: call, page: page, limit: limit}, nil
}

// here is the continuation naming the page this walk stands at, which is the one an
// unpaged answer hands back.
func (w giteaPageWalk) here() Cursor {
	return Cursor(w.call.Mint(giteaCursorPrefix, w.page, w.limit))
}

// next is the continuation for the page after one that served rows, empty where the
// list is complete. The witness is a page SHORT of the limit it was sent at: this
// product sends no next link a read can rely on, and a page that came back full is
// the only evidence that a remainder exists, which holds because the limit is never
// above the instance's stated maximum.
func (w giteaPageWalk) next(rows int) Cursor {
	if rows < w.limit {
		return ""
	}
	return giteaPageWalk{call: w.call, page: w.page + 1, limit: w.limit}.here()
}

// nextOfTotal is the continuation while the pages this walk has stood at cover fewer
// rows than the stated total, for a route that pages in SQL and then drops rows, so a
// short page is no end.
func (w giteaPageWalk) nextOfTotal(total int) Cursor {
	if w.page*w.limit >= total {
		return ""
	}
	return giteaPageWalk{call: w.call, page: w.page + 1, limit: w.limit}.here()
}

// pagePartial is the response-level marker for a list that reached its page cap.
// It always arrives with a continuation, so a consumer fetches the next page with
// that cursor rather than re-running the same capped call.
func (c *giteaClient) pagePartial(rows int, next Cursor, pages int) *Partial {
	if next == "" || pages < c.core.Budget().ListPages {
		return nil
	}
	return c.partial(PartialPaginationCap, rows)
}

// partial mints one partial marker and counts it, which is the one place this
// family reports an incomplete result: the counter is what separates a partial the
// governor chose from one upstream imposed, and a marker minted without it is a
// partial no consumer's metrics can see.
func (c *giteaClient) partial(reason PartialReason, fetched int) *Partial {
	if counters := c.core.Counters(); counters.PartialResult != nil {
		counters.PartialResult(transport.ProductGitea, transport.Partial(reason))
	}
	return &Partial{Reason: reason, Fetched: fetched, OmittedAtLeast: 1}
}

// deferredPage turns the governor's deferral into the empty page that carries the
// rate-limited reason. A read held back to keep the mutation reserve is not a
// failure: nothing was issued, so the list has no rows and says why, and a consumer
// tells it from an upstream throttle by the remaining figure the governor reports.
func (c *giteaClient) deferredPage[T any](err error) (Page[T], bool) {
	if !transport.IsDeferred(err) {
		return Page[T]{}, false
	}
	return Page[T]{Partial: c.partial(PartialRateLimited, 0)}, true
}

// giteaErrorf is the local shape for a refusal this family reaches with a formatted
// reason.
func giteaErrorf(code, format string, args ...any) *transport.Failure {
	return transport.Local(code, fmt.Sprintf(format, args...))
}
