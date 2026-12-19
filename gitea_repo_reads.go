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

// giteaTreePrefix opens a ListDir continuation: the listed tree's id, the
// page it resumes at, the page bound and page size its walk was sent at, and the
// entry count the walk's first page stated, which every later page must
// state again. The ref and path the call asked for ride the call's digest.
const giteaTreePrefix = "t"

// The query keys the tree and raw routes take where the family's lists
// take limit.
const (
	giteaKeyPerPage = "per_page"
	giteaKeyRef     = "ref"
)

func (c *giteaClient) resolveRef(ctx context.Context, repo RepoRef, ref string) (Commit, error) {
	const op = "ResolveRef"
	ctx = call(ctx, c.core, op, op)
	if err := giteaCheckRepo(repo); err != nil {
		return Commit{}, err
	}
	return c.commitAt(ctx, op, &giteaAddress{named: repo}, ref)
}

func (c *giteaClient) readFile(ctx context.Context, repo RepoRef, at TreePath, opts ...ReadOption) (File, error) {
	const op = "ReadFile"
	ctx = call(ctx, c.core, op, op)
	if err := giteaCheckRepo(repo); err != nil {
		return File{}, err
	}
	set, err := fileReadOptions(opts)
	if err != nil {
		return File{}, err
	}
	names, err := repoPath(at.Path)
	if err != nil {
		return File{}, err
	}
	addr := &giteaAddress{named: repo}
	commit, err := c.commitAt(ctx, op, addr, at.Ref)
	if err != nil {
		return File{}, err
	}
	newHash, err := objectHash(ctx, c.core, op, commit.SHA)
	if err != nil {
		return File{}, err
	}
	entry, err := c.entryAt(ctx, op, addr, commit.SHA, names)
	if err != nil {
		return File{}, err
	}
	if entry.Kind != EntryFile {
		return File{}, pathKindRefused(len(names), entry.Kind)
	}
	parts := []transport.Part{transport.Literal(addr.route("/raw"))}
	for _, name := range names {
		parts = append(parts, transport.Literal("/"), transport.Segment(name))
	}
	raw, err := transport.BuildPath(parts...)
	if err != nil {
		return File{}, err
	}
	resp, err := c.send(ctx, "GET /repos/{owner}/{repo}/raw/{filepath}", &transport.Request{
		Op: op, Method: http.MethodGet, Built: raw, Query: url.Values{giteaKeyRef: {commit.SHA}}, RawAnswer: true, MaxBytes: set.maxBytes,
	})
	if refused := c.unmoved(ctx, op, addr, c.followAt(ctx, op, addr, resp, err)); refused != nil {
		return File{}, refused
	}
	if refused := blobRefusal(ctx, c.core, op, newHash, entry.SHA, resp); refused != nil {
		return File{}, refused
	}
	return File{Path: at.Path, Ref: at.Ref, SHA: entry.SHA, Size: int64(len(resp.Body)), Content: resp.Body}, nil
}

func (c *giteaClient) listDir(ctx context.Context, repo RepoRef, at TreePath, opts ...ListOption) (Page[DirEntry], error) {
	const op = "ListDir"
	ctx = call(ctx, c.core, op, op)
	if err := giteaCheckRepo(repo); err != nil {
		return Page[DirEntry]{}, err
	}
	set, err := giteaListOptions(opts)
	if err == nil {
		err = fixedListing(&set, op)
	}
	if err != nil {
		return Page[DirEntry]{}, err
	}
	names, err := dirPath(at.Path)
	if err == nil {
		err = ValidateRef(at.Ref)
	}
	if err != nil {
		return Page[DirEntry]{}, err
	}
	pages := c.core.PageCall(op, repo.Encode(), &set, at.Ref, at.Path)
	pos, err := giteaTreeAt(pages, Cursor(set.After), set.PageBound)
	if err != nil {
		return Page[DirEntry]{}, err
	}
	if bounded, ok := c.unpagedList[DirEntry](Cursor(set.After)); ok {
		return bounded, nil
	}
	addr := &giteaAddress{named: repo}
	if pos.tree == "" {
		if pos.tree, err = c.dirTree(ctx, op, addr, at.Ref, names); err != nil {
			return Page[DirEntry]{}, err
		}
		pos.page, pos.total = 1, -1
	}
	size, err := c.dirPageSize(ctx, op, set.PageBound, pos)
	if err != nil {
		return Page[DirEntry]{}, err
	}
	listed, err := c.treePage(ctx, op, addr, pos.tree, pos.page, size, pos.total)
	if err != nil {
		return Page[DirEntry]{}, err
	}
	for i := range listed.entries {
		listed.entries[i].placeIn(at.Path)
	}
	page := Page[DirEntry]{Items: listed.entries, Total: new(listed.total)}
	if listed.more {
		page.Next = Cursor(pages.MintPosition(giteaTreePrefix, pos.tree,
			strconv.Itoa(pos.page+1), strconv.Itoa(set.PageBound), strconv.Itoa(size), strconv.Itoa(listed.total)))
	}
	page.Partial = c.pagePartial(len(page.Items), page.Next, pos.page)
	return page, nil
}

func (c *giteaClient) dirPageSize(ctx context.Context, op string, bound int, at giteaTreeWalk) (int, error) {
	size, err := c.treePageSize(ctx, op)
	if err != nil {
		return 0, err
	}
	size = min(bound, size)
	if at.page > 1 && at.size != size {
		return 0, giteaErrorf(CodeCursorInvalid,
			"continuation records tree pages of %d entries and this connection would request %d for the same page bound, so the page it names counts pages of another size; a walk on this connection starts again from the first page",
			at.size, size)
	}
	return size, nil
}

type giteaTreeWalk struct {
	tree                     string
	page, size, total, bound int
}

func giteaTreeAt(call transport.PageCall, c Cursor, bound int) (giteaTreeWalk, error) {
	if c == "" {
		return giteaTreeWalk{}, nil
	}
	position, err := call.ResumePosition(transport.Cursor(c), giteaTreePrefix, 5)
	if err != nil {
		return giteaTreeWalk{}, err
	}
	numbers := make([]int, 4)
	for i, field := range position[1:] {
		if numbers[i], err = strconv.Atoi(field); err != nil {
			return giteaTreeWalk{}, transport.Local(CodeCursorInvalid, "continuation is not in this list's encoding")
		}
	}
	at := giteaTreeWalk{tree: position[0], page: numbers[0], bound: numbers[1], size: numbers[2], total: numbers[3]}
	if !fullCommitID(at.tree) || at.size < 1 || at.size > at.bound || at.total < 1 || at.page < 2 || at.page > (at.total-1)/at.size+1 {
		return giteaTreeWalk{}, transport.Local(CodeCursorInvalid, "continuation's tree id, page, size and count name no page of a tree walk")
	}
	if at.bound != bound {
		return giteaTreeWalk{}, giteaErrorf(CodeCursorInvalid,
			"continuation records a page bound of %d, and a page number counts pages of one size, so it resumes at that bound alone; a walk at another bound starts again from the first page", at.bound)
	}
	return at, nil
}

func (c *giteaClient) dirTree(ctx context.Context, op string, addr *giteaAddress, ref string, names []string) (string, error) {
	commit, err := c.commitAt(ctx, op, addr, ref)
	if err != nil {
		return "", err
	}
	entry, err := c.entryAt(ctx, op, addr, commit.SHA, names)
	if err != nil {
		return "", err
	}
	if entry.Kind != EntryDir {
		return "", pathKindRefused(len(names), entry.Kind)
	}
	return entry.SHA, nil
}

func (c *giteaClient) commitAt(ctx context.Context, op string, addr *giteaAddress, ref string) (Commit, error) {
	var record giteawire.Commit
	query := url.Values{"stat": {memberFalse}, "verification": {memberFalse}, "files": {memberFalse}}
	err := c.readRefAt(ctx, op, "GET /repos/{owner}/{repo}/git/commits/{ref}", addr, "/git/commits/", ref, "", query, &record)
	if refused := c.unmoved(ctx, op, addr, err); refused != nil {
		return Commit{}, refused
	}
	parents := make([]string, 0, len(record.Parents))
	for _, p := range record.Parents {
		parents = append(parents, p.SHA)
	}
	commit := Commit{
		SHA: record.SHA, Message: record.Commit.Message, Author: record.Commit.Author.Name,
		AuthoredAt: record.Commit.Author.Date, CommittedAt: record.Commit.Committer.Date, WebURL: record.WebURL, Parents: parents,
	}
	if !fullCommit(&commit, ref) {
		return Commit{}, commitMismatch(ctx, c.core, op, transport.REST(http.MethodGet), addr.answer)
	}
	return commit, nil
}

func (c *giteaClient) unmoved(ctx context.Context, op string, addr *giteaAddress, err error) error {
	if err != nil {
		return err
	}
	return c.movedAt(ctx, op, addr)
}

// entryAt walks from the commit's own id, which both products read as its
// root tree (modules/git/repo_tree.go GetTree).
func (c *giteaClient) entryAt(ctx context.Context, op string, addr *giteaAddress, sha string, names []string) (DirEntry, error) {
	if c.core.Budget().ListPages == 0 {
		return DirEntry{}, lookupCut(1)
	}
	size, err := c.treePageSize(ctx, op)
	if err != nil {
		return DirEntry{}, err
	}
	entry := DirEntry{SHA: sha, Kind: EntryDir}
	for i, name := range names {
		if entry.Kind != EntryDir {
			return DirEntry{}, pathKindRefused(i, entry.Kind)
		}
		found, err := c.lookup(ctx, op, addr, entry.SHA, name, i+1, size)
		if err != nil {
			return DirEntry{}, err
		}
		entry = found
	}
	return entry, nil
}

func (c *giteaClient) lookup(ctx context.Context, op string, addr *giteaAddress, tree, name string, position, size int) (DirEntry, error) {
	total := -1
	for page := range c.core.Budget().ListPages {
		listed, err := c.treePage(ctx, op, addr, tree, page+1, size, total)
		if err != nil {
			return DirEntry{}, err
		}
		if i := slices.IndexFunc(listed.entries, func(e DirEntry) bool { return e.Name == name }); i >= 0 {
			return listed.entries[i], nil
		}
		if !listed.more {
			return DirEntry{}, entryAbsent(ctx, c.core, op, addr.answer, position)
		}
		total = listed.total
	}
	return DirEntry{}, lookupCut(position)
}

type giteaTreePage struct {
	entries []DirEntry
	total   int
	more    bool
}

// treePage decides the last page by the entry count alone: Forgejo sets
// truncated from the whole tree's size, so it stays true on the last page
// (services/repository/files/tree.go GetTreeBySHA). total is the count an
// earlier page of the walk stated, -1 before any.
func (c *giteaClient) treePage(ctx context.Context, op string, addr *giteaAddress, sha string, n, size, total int) (giteaTreePage, error) {
	var record giteawire.Tree
	query := url.Values{giteaKeyPage: {strconv.Itoa(n)}, giteaKeyPerPage: {strconv.Itoa(size)}}
	err := c.readAt(ctx, op, "GET /repos/{owner}/{repo}/git/trees/{sha}", addr, "/git/trees/"+sha, query, &record)
	if refused := c.unmoved(ctx, op, addr, err); refused != nil {
		return giteaTreePage{}, refused
	}
	mismatch := func(message string) error {
		return c.core.Fail(ctx, op, transport.REST(http.MethodGet), addr.answer, CodeAnswerMismatch, codes.KindUpstream, message)
	}
	stated := record.TotalCount
	switch {
	case stated == nil:
		return giteaTreePage{}, mismatch("the forge answered a tree page without its entry count")
	case *stated < 0:
		return giteaTreePage{}, c.core.Fail(ctx, op, transport.REST(http.MethodGet), addr.answer, CodeValidation, codes.KindUpstream,
			"the forge answered a tree page stating an entry count below zero")
	case total >= 0 && *stated != total:
		return giteaTreePage{}, mismatch("the forge answered a tree page stating another entry count than the walk's earlier pages")
	case record.SHA != sha:
		return giteaTreePage{}, treeMismatch(ctx, c.core, op, addr.answer)
	case record.Page == nil || *record.Page != n:
		return giteaTreePage{}, mismatch("the forge answered a tree page without its page number, or another page than the one asked for")
	}
	last := 1
	if *stated > 0 {
		last = (*stated-1)/size + 1
	}
	want := size
	if n == last {
		want = *stated - (n-1)*size
	}
	var rows []giteawire.TreeEntry
	if record.Entries != nil {
		rows = *record.Entries
	}
	if len(rows) != want {
		return giteaTreePage{}, mismatch("the forge answered a tree page holding other than the entries its page size and entry count leave it")
	}
	entries, ok := giteaTreeEntries(rows, len(sha))
	if !ok {
		return giteaTreePage{}, treeMismatch(ctx, c.core, op, addr.answer)
	}
	return giteaTreePage{entries: entries, total: *stated, more: n < last}, nil
}

func giteaTreeEntries(rows []giteawire.TreeEntry, width int) ([]DirEntry, bool) {
	entries := make([]DirEntry, 0, len(rows))
	for _, e := range rows {
		entry, ok := treeEntry(e.Path, e.SHA, e.Mode, e.Size, width)
		if !ok {
			return nil, false
		}
		entries = append(entries, entry)
	}
	_, ok := treeOf(entries, false)
	return entries, ok
}
