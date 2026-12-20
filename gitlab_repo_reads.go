package forgeapi

import (
	"context"
	"encoding/base64"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/gitlabwire"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// gitlabTreePrefix opens a ListDir continuation: the pinned commit's id and
// the forge's token for the next page.
const gitlabTreePrefix = "t"

// gitlabCommitsPrefix opens a ListCommits continuation: the pinned commit
// and the page it reads.
const gitlabCommitsPrefix = "c"

// gitlabCommitsPageMax is the most commits one page of the commit list
// answers (doc/api/rest/_index.md, offset-based pagination).
const gitlabCommitsPageMax = 100

// gitlabTreePageMax is the most entries one keyset page of the tree route
// answers (doc/api/rest/_index.md, keyset-based pagination).
const gitlabTreePageMax = 100

// The tree route's query keys a read sets: the commit it lists at, and a
// keyset page's position as the next link names it
// (lib/gitlab/pagination/gitaly_keyset_pager.rb).
const (
	gitlabKeyRef       = "ref"
	gitlabKeyPageToken = "page_token"
)

func (c *gitlabClient) resolveRef(ctx context.Context, repo RepoRef, ref string) (Commit, error) {
	const op = "ResolveRef"
	ctx = call(ctx, c.core, op, op)
	if err := gitlabCheckRepo(repo); err != nil {
		return Commit{}, err
	}
	return c.commitAt(ctx, op, repo, ref)
}

func (c *gitlabClient) readFile(ctx context.Context, repo RepoRef, at TreePath, opts ...ReadOption) (File, error) {
	const op = "ReadFile"
	ctx = call(ctx, c.core, op, op)
	if err := gitlabCheckRepo(repo); err != nil {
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
	commit, err := c.commitAt(ctx, op, repo, at.Ref)
	if err != nil {
		return File{}, err
	}
	newHash, err := objectHash(ctx, c.core, op, len(commit.SHA))
	if err != nil {
		return File{}, err
	}
	entry, err := c.entryAt(ctx, op, repo, commitID(commit.SHA), names)
	if err != nil {
		return File{}, err
	}
	if entry.Kind != EntryFile {
		return File{}, pathKindRefused(len(names), entry.Kind)
	}
	blob, err := transport.BuildPath(append(gitlabProjectRoute(repo, "/repository/blobs/"), transport.Segment(entry.SHA), transport.Literal("/raw"))...)
	if err != nil {
		return File{}, err
	}
	resp, err := c.send(ctx, "GET /projects/{id}/repository/blobs/{sha}/raw", &transport.Request{
		Op: op, Method: http.MethodGet, Built: blob, RawAnswer: true, MaxBytes: set.maxBytes,
	})
	if refused := c.unmoved(ctx, op, resp, err); refused != nil {
		return File{}, refused
	}
	if refused := blobRefusal(ctx, c.core, op, newHash, entry.SHA, resp); refused != nil {
		return File{}, refused
	}
	return File{Path: at.Path, Ref: at.Ref, SHA: entry.SHA, Size: int64(len(resp.Body)), Content: resp.Body}, nil
}

func (c *gitlabClient) listDir(ctx context.Context, repo RepoRef, at TreePath, opts ...ListOption) (Page[DirEntry], error) {
	const op = "ListDir"
	ctx = call(ctx, c.core, op, op)
	if err := gitlabCheckRepo(repo); err != nil {
		return Page[DirEntry]{}, err
	}
	set, err := gitlabListing(opts)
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
	sha, token, err := gitlabTreeAt(pages, Cursor(set.After))
	if err != nil {
		return Page[DirEntry]{}, err
	}
	if bounded, ok := c.unpagedList[DirEntry](Cursor(set.After)); ok {
		return bounded, nil
	}
	if sha == "" {
		if sha, err = c.dirCommit(ctx, op, repo, at.Ref, names); err != nil {
			return Page[DirEntry]{}, err
		}
	}
	entries, next, resp, err := c.treePage(ctx, op, repo, gitlabTree{commit: sha, path: at.Path}, min(set.PageBound, gitlabTreePageMax), token)
	if err != nil {
		return Page[DirEntry]{}, err
	}
	page := Page[DirEntry]{Items: entries}
	if next != "" {
		minted, err := pages.MintUpstream(ctx, transport.REST(http.MethodGet), resp, transport.UpstreamPosition{Prefix: gitlabTreePrefix, Fields: []string{string(sha)}, Token: next})
		if err != nil {
			return Page[DirEntry]{}, err
		}
		page.Next = Cursor(minted)
	}
	return page, nil
}

func (c *gitlabClient) listCommits(ctx context.Context, repo RepoRef, ref string, opts ...ListOption) (Page[Commit], error) {
	const op = "ListCommits"
	ctx = call(ctx, c.core, op, op)
	if err := gitlabCheckRepo(repo); err != nil {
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
	pin, page, err := gitlabCommitsAt(pages, Cursor(set.After))
	if err != nil {
		return Page[Commit]{}, err
	}
	if bounded, ok := c.unpagedList[Commit](Cursor(set.After)); ok {
		return bounded, nil
	}
	if pin == "" {
		var resolved Commit
		if resolved, err = c.commitAt(ctx, op, repo, ref); err != nil {
			return Page[Commit]{}, err
		}
		pin = commitID(resolved.SHA)
	}
	query := url.Values{"ref_name": {string(pin)}, gitlabKeyPage: {strconv.Itoa(page)}, gitlabKeyPerPage: {strconv.Itoa(min(set.PageBound, gitlabCommitsPageMax))}}
	if set.PathSet {
		query.Set("path", set.Path)
		query.Set("follow", memberFalse)
	}
	var rows []gitlabwire.Commit
	resp, err := c.readListed(ctx, op, "GET /projects/{id}/repository/commits", gitlabProjectRoute(repo, "/repository/commits"), query, nil, &rows)
	if refused := c.unmoved(ctx, op, resp, err); refused != nil {
		return Page[Commit]{}, refused
	}
	items, err := historyRows(ctx, c.core, op, resp, rows, gitlabCommitOf)
	if err != nil {
		return Page[Commit]{}, err
	}
	more, err := c.statesNextPage(ctx, op, resp, page)
	if err != nil {
		return Page[Commit]{}, err
	}
	listed := Page[Commit]{Items: items}
	// No continuation can name the page after the last page number.
	if more && page == math.MaxInt {
		listed.Partial = c.partial(PartialResultWindow, len(items))
		return listed, nil
	}
	if more {
		listed.Next = Cursor(pages.MintPinned(gitlabCommitsPrefix, transport.Pin(pin), page+1))
	}
	listed.Partial = c.pagePartial(len(listed.Items), listed.Next, page)
	return listed, nil
}

// statesNextPage reports whether a history page's X-Next-Page names the page
// after page: an absent or empty field names none, and any other value or a
// repeated field is refused.
func (c *gitlabClient) statesNextPage(ctx context.Context, op string, resp *transport.Response, page int) (bool, error) {
	after := strconv.Itoa(page + 1)
	if page == math.MaxInt {
		after = strconv.FormatUint(math.MaxInt+1, 10)
	}
	stated := resp.Header.Values(gitlabHeaderNextPage)
	switch {
	case len(stated) == 0, len(stated) == 1 && strings.TrimSpace(stated[0]) == "":
		return false, nil
	case len(stated) == 1 && strings.TrimSpace(stated[0]) == after:
		return true, nil
	}
	return false, c.core.Fail(ctx, op, transport.REST(http.MethodGet), resp, CodeAnswerMismatch, codes.KindUpstream,
		"the forge answered a history page whose next-page header names no page right after it, or names one twice")
}

// gitlabCommitsAt reads a ListCommits continuation's pinned commit and page,
// none and the first page for an empty one.
func gitlabCommitsAt(call transport.PageCall, c Cursor) (pin commitID, page int, err error) {
	if c == "" {
		return "", 1, nil
	}
	held, n, err := call.ResumePinned(transport.Cursor(c), gitlabCommitsPrefix, 1)
	if err != nil {
		return "", 0, err
	}
	if !objectID(string(held)) || n[0] < 2 {
		return "", 0, transport.Local(CodeCursorInvalid, "continuation's commit id and page name no page of a commit walk")
	}
	return commitID(held), n[0], nil
}

func gitlabTreeAt(call transport.PageCall, c Cursor) (sha commitID, token string, err error) {
	if c == "" {
		return "", "", nil
	}
	position, err := call.ResumePosition(transport.Cursor(c), gitlabTreePrefix, 2)
	if err != nil {
		return "", "", err
	}
	raw, decodeErr := base64.RawURLEncoding.DecodeString(position[1])
	if decodeErr != nil || len(raw) == 0 || !objectID(position[0]) {
		return "", "", transport.Local(CodeCursorInvalid, "continuation's pinned commit id is no full commit id, or its page token field is empty or not base64url")
	}
	return commitID(position[0]), string(raw), nil
}

func (c *gitlabClient) dirCommit(ctx context.Context, op string, repo RepoRef, ref string, names []string) (commitID, error) {
	commit, err := c.commitAt(ctx, op, repo, ref)
	if err != nil {
		return "", err
	}
	entry, err := c.entryAt(ctx, op, repo, commitID(commit.SHA), names)
	if err != nil {
		return "", err
	}
	if entry.Kind != EntryDir {
		return "", pathKindRefused(len(names), entry.Kind)
	}
	return commitID(commit.SHA), nil
}

func (c *gitlabClient) commitAt(ctx context.Context, op string, repo RepoRef, ref string) (Commit, error) {
	var record gitlabwire.Commit
	resp, err := c.readCommit(ctx, op, repo, ref, &record)
	if refused := c.unmoved(ctx, op, resp, err); refused != nil {
		return Commit{}, refused
	}
	commit := gitlabCommitOf(&record)
	if !fullCommit(&commit, ref) {
		return Commit{}, commitMismatch(ctx, c.core, op, transport.REST(http.MethodGet), resp)
	}
	return commit, nil
}

func gitlabCommitOf(record *gitlabwire.Commit) Commit {
	return Commit{
		SHA: record.ID, Message: record.Message, Author: record.AuthorName,
		AuthoredAt: record.AuthoredDate, CommittedAt: record.CommittedDate, WebURL: record.WebURL, Parents: record.ParentIDs,
	}
}

// readCommit reads the commit ref names into out. The route computes diff
// statistics by default (lib/api/commits.rb), so the read sends stats=false.
func (c *gitlabClient) readCommit(ctx context.Context, op string, repo RepoRef, ref string, out any) (*transport.Response, error) {
	return c.readListed(ctx, op, "GET /projects/{id}/repository/commits/{sha}",
		append(gitlabProjectRoute(repo, "/repository/commits/"), transport.Ref(ref)), url.Values{"stats": {memberFalse}}, nil, out)
}

// unmoved is the verdict on one project-addressed read: a hop the transport
// followed is the moved refusal, whether the read after it answered or
// failed, so a ref the new home lacks still names that home. A context that
// ended is its own answer even beside a hop, since the transport answers a
// redirected answer whose body the context cut beside the context's error.
func (c *gitlabClient) unmoved(ctx context.Context, op string, resp *transport.Response, err error) error {
	if transport.ContextSentinel(err) != nil {
		return err
	}
	moved, movedErr := c.listMoved(ctx, op, resp)
	switch {
	case movedErr != nil:
		return movedErr
	case moved != nil:
		return c.movedRead(ctx, op, resp, moved)
	}
	return err
}

// entryAt lists a path only once it is proven a directory, so GitLab's
// answer for a missing one (404 from 17.7, an empty list before,
// doc/api/repositories.md) never decides a read.
func (c *gitlabClient) entryAt(ctx context.Context, op string, repo RepoRef, commit commitID, names []string) (DirEntry, error) {
	entry := DirEntry{Kind: EntryDir}
	for i, name := range names {
		if entry.Kind != EntryDir {
			return DirEntry{}, pathKindRefused(i, entry.Kind)
		}
		found, err := c.lookup(ctx, op, repo, gitlabTree{commit: commit, path: strings.Join(names[:i], "/")}, name, i+1)
		if err != nil {
			return DirEntry{}, err
		}
		entry = found
	}
	return entry, nil
}

func (c *gitlabClient) lookup(ctx context.Context, op string, repo RepoRef, tree gitlabTree, name string, position int) (DirEntry, error) {
	var token string
	var read []string
	for range c.core.Budget().ListPages {
		entries, next, resp, err := c.treePage(ctx, op, repo, tree, gitlabTreePageMax, token)
		if err != nil {
			return DirEntry{}, err
		}
		if read = append(read, token); next != "" && slices.Contains(read, next) {
			return DirEntry{}, c.core.FailQuoted(ctx, op, transport.REST(http.MethodGet), resp, CodeAnswerMismatch, codes.KindUpstream,
				transport.Own("the next page's link names a page token this lookup already read"))
		}
		if i := slices.IndexFunc(entries, func(e DirEntry) bool { return e.Name == name }); i >= 0 {
			return entries[i], nil
		}
		if next == "" {
			return DirEntry{}, entryAbsent(ctx, c.core, op, resp, position)
		}
		token = next
	}
	return DirEntry{}, lookupCut(position)
}

type gitlabTree struct {
	commit commitID
	path   string
}

// treePage holds each row to the tree asked for by its path.
func (c *gitlabClient) treePage(ctx context.Context, op string, repo RepoRef, tree gitlabTree, perPage int, token string) ([]DirEntry, string, *transport.Response, error) {
	query := url.Values{gitlabKeyRef: {string(tree.commit)}, "pagination": {"keyset"}, gitlabKeyPerPage: {strconv.Itoa(perPage)}}
	// GitLab's tree route names a tree by its path, never by its id
	// (doc/api/repositories.md, "List repository tree").
	if tree.path != "" {
		query.Set("path", tree.path)
	}
	if token != "" {
		query.Set(gitlabKeyPageToken, token)
	}
	var rows []gitlabwire.TreeEntry
	resp, err := c.readListed(ctx, op, "GET /projects/{id}/repository/tree", gitlabProjectRoute(repo, "/repository/tree"), query, nil, &rows)
	if refused := c.unmoved(ctx, op, resp, err); refused != nil {
		return nil, "", resp, refused
	}
	if rows == nil {
		return nil, "", resp, c.core.Fail(ctx, op, transport.REST(http.MethodGet), resp, CodeAnswerMismatch, codes.KindUpstream,
			"the forge answered a tree without its entry list")
	}
	entries := make([]DirEntry, 0, len(rows))
	for _, row := range rows {
		entry, ok := treeEntry(treeRow{name: row.Name, id: row.ID, mode: row.Mode}, len(tree.commit))
		entry.placeIn(tree.path)
		if !ok || row.Path != entry.Path {
			return nil, "", resp, treeMismatch(ctx, c.core, op, resp)
		}
		entries = append(entries, entry)
	}
	if _, ok := treeOf(entries, false); !ok {
		return nil, "", resp, treeMismatch(ctx, c.core, op, resp)
	}
	linked, err := readNextLink(ctx, c.core, op, resp)
	if err != nil {
		return nil, "", resp, err
	}
	var next string
	if linked != nil {
		if next = linkToken(linked, gitlabKeyPageToken); next == "" || next == token {
			return nil, "", resp, c.core.FailQuoted(ctx, op, transport.REST(http.MethodGet), resp, CodeAnswerMismatch, codes.KindUpstream,
				transport.Own("the next page's link names no page token after this page's"))
		}
	}
	return entries, next, resp, nil
}
