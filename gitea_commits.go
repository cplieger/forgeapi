package forgeapi

import (
	"context"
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
// limit the pages are sent at, and the history's count. The width is learnt
// from the first page: the limit on Forgejo and on Gitea without a path, but
// on Gitea under one the instance's COMMITS_RANGE_SIZE, which no API states,
// while its Link and X-PageCount still count pages of the limit
// (routers/api/v1/repo/commits.go at v1.26.0 and v1.27.3). So the walk
// trusts each answer's row count and X-Total-Count alone.
type giteaCommitWalk struct {
	pin                        commitID
	page, offset, width, limit int
	total                      int
}

func giteaCommitsAt(call transport.PageCall, c Cursor, bound int) (giteaCommitWalk, error) {
	if c == "" {
		return giteaCommitWalk{page: 1}, nil
	}
	pin, n, err := call.ResumePinned(transport.Cursor(c), giteaCommitsPrefix, 5)
	if err != nil {
		return giteaCommitWalk{}, err
	}
	w := giteaCommitWalk{pin: commitID(pin), page: n[0], offset: n[1], width: n[2], limit: n[3], total: n[4]}
	if !fullCommitID(string(w.pin)) || w.limit < 1 || w.limit > bound || w.width < 1 || w.width > w.total || w.page < 1 ||
		w.offset < 0 || w.offset >= w.width || w.page-1 > (w.total-1-w.offset)/w.width {
		return giteaCommitWalk{}, transport.Local(CodeCursorInvalid, "continuation's commit id, page, offset, width, limit and count name no row of a commit walk")
	}
	return w, nil
}

// mint is the continuation resuming at w, in the order [giteaCommitsAt] reads.
func (w giteaCommitWalk) mint(call transport.PageCall) Cursor {
	return Cursor(call.MintPinned(giteaCommitsPrefix, transport.Pin(w.pin), w.page, w.offset, w.width, w.limit, w.total))
}

func (c *giteaClient) listCommits(ctx context.Context, repo RepoRef, ref string, opts ...ListOption) (Page[Commit], error) {
	const op = "ListCommits"
	ctx = call(ctx, c.core, op, op)
	if err := giteaCheckRepo(repo); err != nil {
		return Page[Commit]{}, err
	}
	set, err := resolveHistory(ref, opts)
	if err != nil {
		return Page[Commit]{}, err
	}
	pages := c.core.PageCall(transport.CallName{Op: op, Scope: repo.Encode(), Ref: ref}, &set)
	walk, err := giteaCommitsAt(pages, Cursor(set.After), set.PageBound)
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
	served, err := c.commitPage(ctx, op, addr, &set, walk, walk.page, first && set.PathSet)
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
	if err != nil {
		return Page[Commit]{}, err
	}
	return c.slice(pages, walk, served, set.PageBound)
}

// pinAndLimit resolves a first page's ref to the commit the walk pins, and
// fixes the limit the walk's pages are sent at.
func (c *giteaClient) pinAndLimit(ctx context.Context, op string, addr *giteaAddress, ref string, bound int, walk *giteaCommitWalk) error {
	if walk.pin == "" {
		resolved, err := c.commitAt(ctx, op, addr, ref)
		if err != nil {
			return err
		}
		walk.pin = commitID(resolved.SHA)
	}
	limit, err := c.pageLimit(ctx, op, bound)
	if err != nil {
		return err
	}
	return giteaFixLimit(&walk.limit, limit)
}

// slice is the page of server page walk.page's rows from the walk's offset,
// at most bound of them, with the continuation past them.
func (c *giteaClient) slice(pages transport.PageCall, walk giteaCommitWalk, served giteaCommitPage, bound int) (Page[Commit], error) {
	end := min(walk.offset+bound, len(served.rows))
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
	case (walk.page-1)*walk.width+len(served.rows) < walk.total:
		next.page, next.offset = walk.page+1, 0
		page.Next = next.mint(pages)
	}
	page.Partial = c.pagePartial(len(page.Items), page.Next, walk.page)
	return page, nil
}

// giteaCommitPage is one server page of a commit history: its rows and
// stated count, or none where the path has no history; mismatch refuses on
// its answer.
type giteaCommitPage struct {
	mismatch func(message string) error
	rows     []giteawire.Commit
	total    int
	none     bool
}

// commitPage reads server page n. Under noHistory, a 404 is a path no commit
// touched, which both products answer so right after the commit resolved
// (Forgejo's message FileCommitsCount, Gitea 1.27's plain "not found").
func (c *giteaClient) commitPage(ctx context.Context, op string, addr *giteaAddress, set *transport.ListSettings, walk giteaCommitWalk, n int, noHistory bool) (giteaCommitPage, error) {
	query := url.Values{
		keySHA: {string(walk.pin)}, giteaKeyPage: {strconv.Itoa(n)}, giteaKeyLimit: {strconv.Itoa(walk.limit)},
		"stat": {memberFalse}, "verification": {memberFalse}, "files": {memberFalse},
	}
	if set.PathSet {
		query.Set("path", set.Path)
	}
	var rows []giteawire.Commit
	err := c.readAt(ctx, op, "GET /repos/{owner}/{repo}/commits", addr, "/commits", query, &rows)
	answer := addr.answer
	served := giteaCommitPage{rows: rows, mismatch: func(message string) error {
		return c.core.Fail(ctx, op, transport.REST(http.MethodGet), answer, CodeAnswerMismatch, codes.KindUpstream, message)
	}}
	if err != nil && noHistory && answer != nil && answer.Status == http.StatusNotFound && !answer.Redirected {
		served.none = true
		return served, nil
	}
	if refused := c.unmoved(ctx, op, addr, err); refused != nil {
		return giteaCommitPage{}, refused
	}
	total, ok := statedTotal(answer.Header, "X-Total-Count")
	if !ok || total == nil {
		return giteaCommitPage{}, served.mismatch("the forge answered a commit page without its commit count")
	}
	served.total = *total
	return served, nil
}

// widthHeld checks that a resumed server page holds the rows the walk's
// width leaves it. A count no width explains is refused answer_mismatch, and
// one only another width explains cursor_invalid. Where the walk's width and
// another both explain it, page 1 is read once more to tell them apart; the
// two reads are taken to see one pagination state, which nothing the route
// answers can prove.
func (c *giteaClient) widthHeld(ctx context.Context, op string, addr *giteaAddress, set *transport.ListSettings, walk giteaCommitWalk, served giteaCommitPage) error {
	if served.total != walk.total {
		return served.mismatch("the forge answered a commit page stating another count than the walk's earlier pages")
	}
	widths := giteaWidths(walk.total, walk.page, len(served.rows))
	switch {
	case len(widths) == 0:
		return served.mismatch("the forge answered a commit page holding rows no page width explains")
	case !slices.Contains(widths, walk.width):
		return giteaResized(walk.width)
	case len(widths) == 1:
		return nil
	}
	again, err := c.commitPage(ctx, op, addr, set, walk, 1, false)
	switch {
	case err != nil:
		return err
	case again.total != walk.total || !slices.Contains(widths, len(again.rows)):
		return again.mismatch("the forge answered its first commit page in a pagination state the page it serves does not share")
	case len(again.rows) != walk.width:
		return giteaResized(walk.width)
	}
	return nil
}

// giteaWidths is every page width under which page n of a history of total
// rows holds rows: a full page of that many, or the short last page of a
// wider one. Every product is divided before it is formed.
func giteaWidths(total, n, rows int) []int {
	if rows < 1 || rows > total {
		return nil
	}
	var widths []int
	if rows <= total/n {
		widths = append(widths, rows)
	}
	if n > 1 && (total-rows)%(n-1) == 0 && (total-rows)/(n-1) > rows {
		widths = append(widths, (total-rows)/(n-1))
	}
	return widths
}

func giteaResized(width int) error {
	return giteaErrorf(CodeCursorInvalid,
		"continuation records commit pages of %d rows and the forge now serves another size, so the page it names counts pages of another size; the walk starts again from the first page", width)
}
