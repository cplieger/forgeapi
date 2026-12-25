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

const giteaTreePrefix = "t"

// giteaCommitsPrefix opens a ListCommits continuation ([giteaCommitWalk]),
// and giteaPathCommitsPrefix one under WithPath, whose pages are sent at
// another limit ([giteaClient.pinAndLimit]).
const (
	giteaCommitsPrefix     = "c"
	giteaPathCommitsPrefix = "h"
)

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
	commit, _, err := c.commitAt(ctx, op, &giteaAddress{named: repo}, ref)
	return commit, err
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
	commit, root, err := c.commitAt(ctx, op, addr, at.Ref)
	if err != nil {
		return File{}, err
	}
	newHash, err := objectHash(ctx, c.core, op, len(commit.SHA))
	if err != nil {
		return File{}, err
	}
	entry, err := c.entryAt(ctx, op, addr, commitID(commit.SHA), root, names)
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
	pages := c.core.PageCall(transport.CallName{Op: op, Scope: repo.Encode(), Ref: at.Ref, Path: at.Path}, &set)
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
	pos.size = size
	listed, err := c.treePage(ctx, op, addr, pos)
	if err != nil {
		return Page[DirEntry]{}, err
	}
	for i := range listed.entries {
		listed.entries[i].placeIn(at.Path)
	}
	page := Page[DirEntry]{Items: listed.entries, Total: new(listed.total)}
	if listed.more {
		page.Next = giteaTreeWalk{tree: pos.tree, page: pos.page + 1, size: size, total: listed.total}.mint(pages)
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
	tree       treeID
	page, size int
	// total is the count an earlier page stated, -1 before any.
	total int
	// resumed marks a walk a continuation named, whose tree id an earlier
	// call read.
	resumed bool
}

func giteaTreeAt(call transport.PageCall, c Cursor, bound int) (giteaTreeWalk, error) {
	if c == "" {
		return giteaTreeWalk{}, nil
	}
	tree, n, err := call.ResumePinned(transport.Cursor(c), giteaTreePrefix, 3)
	if err != nil {
		return giteaTreeWalk{}, err
	}
	at := giteaTreeWalk{tree: treeID(tree), page: n[0], size: n[1], total: n[2], resumed: true}
	if !objectID(string(at.tree)) || at.size < 1 || at.size > bound || at.total < 1 || at.page < 2 || at.page > (at.total-1)/at.size+1 {
		return giteaTreeWalk{}, transport.Local(CodeCursorInvalid, "continuation's tree id, page, size and count name no page of a tree walk")
	}
	return at, nil
}

// mint is the continuation resuming at w, in the order [giteaTreeAt] reads.
func (w giteaTreeWalk) mint(call transport.PageCall) Cursor {
	return Cursor(call.MintPinned(giteaTreePrefix, transport.Pin(w.tree), w.page, w.size, w.total))
}

func (c *giteaClient) dirTree(ctx context.Context, op string, addr *giteaAddress, ref string, names []string) (treeID, error) {
	commit, root, err := c.commitAt(ctx, op, addr, ref)
	if err != nil {
		return "", err
	}
	entry, err := c.entryAt(ctx, op, addr, commitID(commit.SHA), root, names)
	if err != nil {
		return "", err
	}
	if entry.Kind != EntryDir {
		return "", pathKindRefused(len(names), entry.Kind)
	}
	return treeID(entry.SHA), nil
}

func (c *giteaClient) commitAt(ctx context.Context, op string, addr *giteaAddress, ref string) (Commit, treeID, error) {
	var record giteawire.Commit
	query := url.Values{"stat": {memberFalse}, "verification": {memberFalse}, "files": {memberFalse}}
	err := c.readRefAt(ctx, op, "GET /repos/{owner}/{repo}/git/commits/{ref}", addr, "/git/commits/", ref, "", query, &record)
	if refused := c.unmoved(ctx, op, addr, err); refused != nil {
		return Commit{}, "", refused
	}
	commit := giteaCommitOf(&record)
	if !fullCommit(&commit, ref) {
		return Commit{}, "", commitMismatch(ctx, c.core, op, transport.REST(http.MethodGet), addr.answer)
	}
	return commit, treeID(record.Commit.Tree.SHA), nil
}

func giteaCommitOf(record *giteawire.Commit) Commit {
	parents := make([]string, 0, len(record.Parents))
	for _, p := range record.Parents {
		parents = append(parents, p.SHA)
	}
	return Commit{
		SHA: record.SHA, Message: record.Commit.Message, Author: record.Commit.Author.Name,
		AuthoredAt: record.Commit.Author.Date, CommittedAt: record.Commit.Committer.Date, WebURL: record.WebURL, Parents: parents,
	}
}

func (c *giteaClient) unmoved(ctx context.Context, op string, addr *giteaAddress, err error) error {
	if err != nil {
		return err
	}
	return c.movedAt(ctx, op, addr)
}

// entryAt walks from root, the tree the commit's answer names, since Gitea
// from 28 answers a tree read by a commit's id under the tree's own id.
func (c *giteaClient) entryAt(ctx context.Context, op string, addr *giteaAddress, sha commitID, root treeID, names []string) (DirEntry, error) {
	if !namesRoot(sha, root) {
		return DirEntry{}, rootMismatch(ctx, c.core, op, addr.answer)
	}
	if c.core.Budget().ListPages == 0 {
		return DirEntry{}, lookupCut(1)
	}
	size, err := c.treePageSize(ctx, op)
	if err != nil {
		return DirEntry{}, err
	}
	entry := DirEntry{SHA: string(root), Kind: EntryDir}
	for i, name := range names {
		if entry.Kind != EntryDir {
			return DirEntry{}, pathKindRefused(i, entry.Kind)
		}
		found, err := c.lookup(ctx, op, addr, giteaTreeWalk{tree: treeID(entry.SHA), page: 1, size: size, total: -1}, name, i+1)
		if err != nil {
			return DirEntry{}, err
		}
		entry = found
	}
	return entry, nil
}

func (c *giteaClient) lookup(ctx context.Context, op string, addr *giteaAddress, walk giteaTreeWalk, name string, position int) (DirEntry, error) {
	for range c.core.Budget().ListPages {
		listed, err := c.treePage(ctx, op, addr, walk)
		if err != nil {
			return DirEntry{}, err
		}
		if i := slices.IndexFunc(listed.entries, func(e DirEntry) bool { return e.Name == name }); i >= 0 {
			return listed.entries[i], nil
		}
		if !listed.more {
			return DirEntry{}, entryAbsent(ctx, c.core, op, addr.answer, position)
		}
		walk.page, walk.total = walk.page+1, listed.total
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
// (services/repository/files/tree.go GetTreeBySHA).
func (c *giteaClient) treePage(ctx context.Context, op string, addr *giteaAddress, at giteaTreeWalk) (giteaTreePage, error) {
	var record giteawire.Tree
	query := url.Values{giteaKeyPage: {strconv.Itoa(at.page)}, giteaKeyPerPage: {strconv.Itoa(at.size)}}
	err := c.readAt(ctx, op, "GET /repos/{owner}/{repo}/git/trees/{sha}", addr, "/git/trees/"+string(at.tree), query, &record)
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
	case at.total >= 0 && *stated != at.total:
		return giteaTreePage{}, mismatch("the forge answered a tree page stating another entry count than the walk's earlier pages")
	}
	if refused := c.sameTree(ctx, op, addr, at, record.SHA); refused != nil {
		return giteaTreePage{}, refused
	}
	if record.Page == nil || *record.Page != at.page {
		return giteaTreePage{}, mismatch("the forge answered a tree page without its page number, or another page than the one asked for")
	}
	last := 1
	if *stated > 0 {
		last = (*stated-1)/at.size + 1
	}
	want := at.size
	if at.page == last {
		want = *stated - (at.page-1)*at.size
	}
	var rows []giteawire.TreeEntry
	if record.Entries != nil {
		rows = *record.Entries
	}
	if len(rows) != want {
		return giteaTreePage{}, mismatch("the forge answered a tree page holding other than the entries its page size and entry count leave it")
	}
	entries, ok := giteaTreeEntries(rows, len(at.tree))
	if !ok {
		return giteaTreePage{}, treeMismatch(ctx, c.core, op, addr.answer)
	}
	return giteaTreePage{entries: entries, total: *stated, more: at.page < last}, nil
}

// sameTree passes a tree page naming at's tree and refuses one naming another;
// a continuation saved before its root's id changed ([giteaClient.entryAt])
// starts again.
func (c *giteaClient) sameTree(ctx context.Context, op string, addr *giteaAddress, at giteaTreeWalk, id string) error {
	switch {
	case id == string(at.tree):
		return nil
	case at.resumed && len(id) == len(at.tree) && objectID(id):
		return c.core.Fail(ctx, op, transport.REST(http.MethodGet), addr.answer, CodeCursorInvalid, codes.KindUnknown,
			"the forge answers the continuation's tree under another id; the walk starts again from the first page")
	}
	return treeMismatch(ctx, c.core, op, addr.answer)
}

func giteaTreeEntries(rows []giteawire.TreeEntry, width int) ([]DirEntry, bool) {
	entries := make([]DirEntry, 0, len(rows))
	for _, e := range rows {
		entry, ok := treeEntry(treeRow{name: e.Path, id: e.SHA, mode: e.Mode, size: e.Size}, width)
		if !ok {
			return nil, false
		}
		entries = append(entries, entry)
	}
	_, ok := treeOf(entries, false)
	return entries, ok
}
