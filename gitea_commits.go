package forgeapi

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/giteawire"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// giteaCommitWalk is where a ListCommits walk stands: the pinned commit, the
// server page and the offset of its next row, the server's page width, the
// limit the pages are sent at, the history's count, and whether it is a
// path's. The width is learnt from the first page. Under a path both products
// start page N at row (N-1) times COMMITS_RANGE_SIZE, which no API states:
// Gitea and Forgejo before 16 serve that whole range, Forgejo from 16 cuts it
// to the limit (modules/git/repo_commit.go CommitsByFileAndRange at Gitea
// v1.27.3 and v28.0.0, Forgejo v15.0.9 and v16.0.0).
type giteaCommitWalk struct {
	pin                        commitID
	page, offset, width, limit int
	total                      int
	path                       bool
}

func giteaCommitsAt(call transport.PageCall, c Cursor, set *transport.ListSettings) (giteaCommitWalk, error) {
	if c == "" {
		return giteaCommitWalk{page: 1, path: set.PathSet}, nil
	}
	pin, n, err := call.ResumePinned(transport.Cursor(c), giteaCommitsPrefixOf(set.PathSet), 5)
	if err != nil {
		return giteaCommitWalk{}, err
	}
	w := giteaCommitWalk{pin: commitID(pin), page: n[0], offset: n[1], width: n[2], limit: n[3], total: n[4], path: set.PathSet}
	if !objectID(string(w.pin)) || w.limit < 1 || !w.path && w.limit > set.PageBound || w.width < 1 || w.width > w.total || w.page < 1 ||
		w.offset < 0 || w.offset >= w.width || w.page-1 > (w.total-1-w.offset)/w.width {
		return giteaCommitWalk{}, transport.Local(CodeCursorInvalid, "continuation's commit id, page, offset, width, limit and count name no row of a commit walk")
	}
	return w, nil
}

// mint is the continuation resuming at w, in the order [giteaCommitsAt] reads.
func (w giteaCommitWalk) mint(call transport.PageCall) Cursor {
	return Cursor(call.MintPinned(giteaCommitsPrefixOf(w.path), transport.Pin(w.pin), w.page, w.offset, w.width, w.limit, w.total))
}

func giteaCommitsPrefixOf(path bool) string {
	if path {
		return giteaPathCommitsPrefix
	}
	return giteaCommitsPrefix
}

// returned is the ordinal of the page the walk returns at w, which the list
// page budget counts: every earlier server page was served in slices of bound.
func (w giteaCommitWalk) returned(bound int) int {
	return (w.page-1)*((w.width-1)/bound+1) + w.offset/bound + 1
}

func (c *giteaClient) listCommits(ctx context.Context, repo RepoRef, ref string, opts ...ListOption) (Page[Commit], error) {
	const op = "ListCommits"
	ctx = call(ctx, c.core, op, op)
	if err := giteaCheckRepo(repo); err != nil {
		return Page[Commit]{}, err
	}
	set, err := resolveHistory(opts)
	if err == nil {
		err = ValidateRef(ref)
	}
	if err != nil {
		return Page[Commit]{}, err
	}
	pages := c.core.PageCall(transport.CallName{Op: op, Scope: repo.Encode(), Ref: ref}, &set)
	walk, err := giteaCommitsAt(pages, Cursor(set.After), &set)
	if err != nil {
		return Page[Commit]{}, err
	}
	if bounded, ok := c.unpagedList[Commit](Cursor(set.After)); ok {
		return bounded, nil
	}
	addr := &giteaAddress{named: repo}
	first := walk.pin == ""
	err = c.pinAndLimit(ctx, op, addr, ref, set.PageBound, &walk)
	if err != nil {
		return Page[Commit]{}, err
	}
	served, err := c.commitPage(ctx, op, addr, &set, walk)
	switch {
	case err != nil:
		return Page[Commit]{}, err
	case served.none:
		return Page[Commit]{Items: []Commit{}, Total: new(0)}, nil
	case !first:
		err = c.widthHeld(ctx, op, addr, &set, walk, served)
	case len(served.rows) == 0 || len(served.rows) > served.total:
		err = served.mismatch("the forge answered a first commit page holding no row or more than its stated count")
	default:
		walk.width, walk.total = len(served.rows), served.total
	}
	cut := false
	if err == nil {
		cut, err = c.windowCut(ctx, op, addr, &set, walk, served)
	}
	if err != nil {
		return Page[Commit]{}, err
	}
	return c.slice(pages, walk, served, set.PageBound, cut)
}

// pinAndLimit pins the walk's commit and holds it to the limit its pages are
// sent at: the smaller of the bound and the instance's max_response_items, or
// under a path that maximum, so that a server page holds the whole range on
// every instance whose maximum covers its range size.
func (c *giteaClient) pinAndLimit(ctx context.Context, op string, addr *giteaAddress, ref string, bound int, walk *giteaCommitWalk) error {
	if walk.pin == "" {
		resolved, _, err := c.commitAt(ctx, op, addr, ref)
		if err != nil {
			return err
		}
		walk.pin = commitID(resolved.SHA)
	}
	if walk.path {
		bound = math.MaxInt
	}
	limit, err := c.pageLimit(ctx, op, bound)
	if err != nil {
		return err
	}
	return giteaFixLimit(&walk.limit, limit)
}

func (c *giteaClient) slice(pages transport.PageCall, walk giteaCommitWalk, served giteaCommitPage, bound int, cut bool) (Page[Commit], error) {
	end := walk.offset + min(bound, len(served.rows)-walk.offset)
	page := Page[Commit]{Items: make([]Commit, 0, end-walk.offset), Total: new(walk.total)}
	for i := range served.rows[walk.offset:end] {
		commit := giteaCommitOf(&served.rows[walk.offset+i])
		if !fullCommit(&commit, "") {
			return Page[Commit]{}, served.mismatch("the forge answered no full commit id, or another commit than the one asked for")
		}
		page.Items = append(page.Items, commit)
	}
	switch next := walk; {
	case end < len(served.rows):
		next.offset = end
		page.Next = next.mint(pages)
	case !cut && (walk.page-1)*walk.width+len(served.rows) < walk.total:
		next.page, next.offset = walk.page+1, 0
		page.Next = next.mint(pages)
	}
	page.Partial = c.pagePartial(len(page.Items), page.Next, walk.returned(bound))
	if cut {
		page.Partial = c.partial(PartialResultWindow, walk.width)
		page.Partial.OmittedAtLeast = walk.total - walk.width
	}
	return page, nil
}

// windowCut reports whether a path's instance cuts each range to the limit,
// read before a call hands out the walk's first continuation into server page
// 2. A first page holding no more rows than the limit sent, and fewer than the
// count, is a whole range or a cut one; the last page a stride of its rows
// leaves the history tells them apart, both reads taken to see one pagination
// state. After a cut no continuation reaches the rows each range left out.
func (c *giteaClient) windowCut(ctx context.Context, op string, addr *giteaAddress, set *transport.ListSettings, walk giteaCommitWalk, served giteaCommitPage) (bool, error) {
	rows := len(served.rows)
	if !walk.path || walk.page > 1 || rows > walk.limit || rows >= walk.total || rows-walk.offset > set.PageBound {
		return false, nil
	}
	before := (walk.total - 1) / walk.width
	last := walk
	last.page, last.offset = before+1, 0
	probe, err := c.commitPage(ctx, op, addr, set, last)
	want := walk.total - before*walk.width
	switch {
	case err != nil:
		return false, err
	case probe.total != walk.total:
		return false, probe.mismatch("the forge answered the last commit page of a path stating another count than its first page")
	case len(probe.rows) == want:
		return false, nil
	case len(probe.rows) == 0, len(probe.rows) < want && (want-len(probe.rows))%before == 0:
		return true, nil
	}
	return false, probe.mismatch("the forge answered the last commit page of a path holding rows no stride of its first page explains")
}

// giteaCommitPage is one server page of a commit history: its rows and
// stated count, or none where the path has no history; mismatch and resized
// refuse on its answer.
type giteaCommitPage struct {
	mismatch func(message string) error
	resized  func(width int) error
	rows     []giteawire.Commit
	total    int
	none     bool
}

// commitPage reads the walk's server page. A plain 404 to server page 1 of a
// call without a continuation under WithPath is a path no commit touched,
// which both products answer so once the commit resolved: Forgejo and Gitea
// before 1.27 with the message FileCommitsCount, Gitea 1.27 with a bare "not
// found" (routers/api/v1/repo/commits.go).
func (c *giteaClient) commitPage(ctx context.Context, op string, addr *giteaAddress, set *transport.ListSettings, walk giteaCommitWalk) (giteaCommitPage, error) {
	query := url.Values{
		keySHA: {string(walk.pin)}, giteaKeyPage: {strconv.Itoa(walk.page)}, giteaKeyLimit: {strconv.Itoa(walk.limit)},
		"stat": {memberFalse}, "verification": {memberFalse}, "files": {memberFalse},
	}
	if set.PathSet {
		query.Set("path", set.Path)
	}
	var rows []giteawire.Commit
	resp, err := c.get(ctx, op, "GET /repos/{owner}/{repo}/commits", addr.route("/commits"), query, 0, &rows)
	served := giteaCommitPage{rows: rows, mismatch: func(message string) error {
		return c.core.Fail(ctx, op, transport.REST(http.MethodGet), resp, CodeAnswerMismatch, codes.KindUpstream, message)
	}, resized: func(width int) error {
		message := fmt.Sprintf("continuation records commit pages of %d rows and the forge now serves another size, so the page it names counts pages of another size; the walk starts again from the first page", width)
		return c.core.Fail(ctx, op, transport.REST(http.MethodGet), resp, CodeCursorInvalid, codes.KindUnknown, message)
	}}
	if set.After == "" && set.PathSet && walk.page == 1 && giteaNotFoundHere(resp, err) {
		served.none = true
		return served, nil
	}
	if refused := c.unmoved(ctx, op, addr, c.followAt(ctx, op, addr, resp, err)); refused != nil {
		return giteaCommitPage{}, refused
	}
	total, ok := statedTotal(resp.Header, "X-Total-Count")
	if !ok || total == nil {
		return giteaCommitPage{}, served.mismatch("the forge answered a commit page without its commit count")
	}
	if rows == nil {
		return giteaCommitPage{}, served.mismatch("the forge answered a commit page that is no list")
	}
	served.total = *total
	return served, nil
}

// giteaNotFoundHere reports whether a read answered the not-found refusal
// at the address it was sent to, which a body cut short or a call ended
// while the 404 was read is not.
func giteaNotFoundHere(resp *transport.Response, err error) bool {
	fe, ok := errors.AsType[*transport.Failure](err)
	return ok && fe.Kind == codes.KindNotFound && resp != nil && resp.Status == http.StatusNotFound && !resp.Redirected
}

// widthHeld checks that a resumed server page holds the rows the walk's
// width leaves it. A count no width explains is refused answer_mismatch, and
// one only another width explains cursor_invalid, an empty page past the
// first included, which only a wider width leaves. Where the walk's width
// and another both explain it, page 1 is read once more to tell them apart;
// the two reads are taken to see one pagination state, which nothing the
// route answers can prove.
func (c *giteaClient) widthHeld(ctx context.Context, op string, addr *giteaAddress, set *transport.ListSettings, walk giteaCommitWalk, served giteaCommitPage) error {
	if served.total != walk.total {
		return served.mismatch("the forge answered a commit page stating another count than the walk's earlier pages")
	}
	widths := walk.widths(len(served.rows))
	switch {
	case len(served.rows) == 0 && walk.page > 1:
		return served.resized(walk.width)
	case len(widths) == 0:
		return served.mismatch("the forge answered a commit page holding rows no page width explains")
	case !slices.Contains(widths, walk.width):
		return served.resized(walk.width)
	case len(widths) == 1:
		return nil
	}
	pageOne := walk
	pageOne.page = 1
	again, err := c.commitPage(ctx, op, addr, set, pageOne)
	switch {
	case err != nil:
		return err
	case again.total != walk.total || !slices.Contains(widths, len(again.rows)):
		return again.mismatch("the forge answered its first commit page in a pagination state the page it serves does not share")
	case len(again.rows) != walk.width:
		return again.resized(walk.width)
	}
	return nil
}

// widths is every page width under which server page w.page of the walk's
// history holds rows rows: a full page of that many, or the short last page
// of a wider one. Every product is divided before it is formed.
func (w giteaCommitWalk) widths(rows int) []int {
	if rows < 1 || rows > w.total {
		return nil
	}
	var widths []int
	if rows <= w.total/w.page {
		widths = append(widths, rows)
	}
	if w.page > 1 && (w.total-rows)%(w.page-1) == 0 && (w.total-rows)/(w.page-1) > rows {
		widths = append(widths, (w.total-rows)/(w.page-1))
	}
	return widths
}
