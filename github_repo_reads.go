package forgeapi

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strconv"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/githubwire"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// githubSHAMedia asks the commit route for the commit's id alone, as text
// (https://docs.github.com/en/rest/commits/commits#get-a-commit, custom media
// types), rather than the commit with up to 300 changed files.
const githubSHAMedia = "application/vnd.github.sha"

// githubSHABytes bounds the id answer: a SHA-256 id is 64 bytes.
const githubSHABytes = 128

// githubRawMedia asks the blob route for the blob's bytes as stored
// (https://docs.github.com/en/rest/git/blobs#get-a-blob, custom media types).
const githubRawMedia = "application/vnd.github.raw+json"

// githubDirPrefix opens a ListDir continuation: the listed tree's id and the
// offset of its next entry.
const githubDirPrefix = "d"

// githubCommitsPrefix opens a ListCommits continuation: the pinned commit and
// the page it reads.
const githubCommitsPrefix = "c"

func (c *githubClient) resolveRef(ctx context.Context, repo RepoRef, ref string) (Commit, error) {
	const op = "ResolveRef"
	ctx = call(ctx, c.core, op, op)
	if err := githubCheckRepo(repo); err != nil {
		return Commit{}, err
	}
	var moved githubRename
	sha, err := c.commitSHA(ctx, op, repo, ref, &moved)
	if err != nil {
		return Commit{}, err
	}
	record, _, err := c.gitCommit(ctx, op, repo, sha, &moved)
	if err != nil {
		return Commit{}, err
	}
	return githubCommitOf(&record), nil
}

func (c *githubClient) readFile(ctx context.Context, repo RepoRef, at TreePath, opts ...ReadOption) (File, error) {
	const op = "ReadFile"
	ctx = call(ctx, c.core, op, op)
	if err := githubCheckRepo(repo); err != nil {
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
	var moved githubRename
	sha, err := c.commitSHA(ctx, op, repo, at.Ref, &moved)
	if err != nil {
		return File{}, err
	}
	newHash, err := objectHash(ctx, c.core, op, len(sha))
	if err != nil {
		return File{}, err
	}
	entry, err := c.entryAt(ctx, op, repo, sha, names, &moved)
	if err != nil {
		return File{}, err
	}
	if entry.Kind != EntryFile {
		return File{}, pathKindRefused(len(names), entry.Kind)
	}
	blob, err := transport.BuildPath(transport.Literal(githubRepoRoute(repo, "/git/blobs/")), transport.Segment(entry.SHA))
	if err != nil {
		return File{}, err
	}
	resp, err := c.send(ctx, "GET /repos/{owner}/{repo}/git/blobs/{sha}", &transport.Request{
		Op: op, Method: http.MethodGet, Built: blob, Accept: githubRawMedia, RawAnswer: true, MaxBytes: set.maxBytes,
	})
	if refused := c.repoAnswer(ctx, op, resp, err, &moved); refused != nil {
		return File{}, refused
	}
	if refused := blobRefusal(ctx, c.core, op, newHash, entry.SHA, resp); refused != nil {
		return File{}, refused
	}
	return File{Path: at.Path, Ref: at.Ref, SHA: entry.SHA, Size: int64(len(resp.Body)), Content: resp.Body}, nil
}

func (c *githubClient) listDir(ctx context.Context, repo RepoRef, at TreePath, opts ...ListOption) (Page[DirEntry], error) {
	const op = "ListDir"
	ctx = call(ctx, c.core, op, op)
	if err := githubCheckRepo(repo); err != nil {
		return Page[DirEntry]{}, err
	}
	set, err := githubListOptions(opts)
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
	walk, err := githubDirAt(pages, Cursor(set.After))
	if err != nil {
		return Page[DirEntry]{}, err
	}
	if bounded, ok := c.unpagedList[DirEntry](Cursor(set.After)); ok {
		return bounded, nil
	}
	var moved githubRename
	if walk.tree == "" {
		if walk.tree, err = c.dirTree(ctx, op, repo, at.Ref, names, &moved); err != nil {
			return Page[DirEntry]{}, err
		}
	}
	listed, _, err := c.gitTree(ctx, op, repo, walk.tree, &moved)
	if err != nil {
		return Page[DirEntry]{}, err
	}
	return c.dirPage(pages, walk, at.Path, listed, set.PageBound)
}

func (c *githubClient) dirPage(pages transport.PageCall, walk githubDirWalk, path string, listed treeAnswer, bound int) (Page[DirEntry], error) {
	entries, offset := listed.entries, walk.offset
	if offset > 0 && offset >= len(entries) {
		return Page[DirEntry]{}, localError(CodeCursorInvalid, "continuation names no entry of its tree")
	}
	end := offset + min(bound, len(entries)-offset)
	page := Page[DirEntry]{Items: make([]DirEntry, 0, end-offset)}
	for _, e := range entries[offset:end] {
		e.placeIn(path)
		page.Items = append(page.Items, e)
	}
	switch {
	case end < len(entries):
		page.Next = githubDirWalk{tree: walk.tree, offset: end}.mint(pages)
	case listed.truncated:
		page.Partial = c.partial(PartialResultWindow, len(entries))
	}
	return page, nil
}

type githubDirWalk struct {
	tree   treeID
	offset int
}

func githubDirAt(call transport.PageCall, c Cursor) (githubDirWalk, error) {
	if c == "" {
		return githubDirWalk{}, nil
	}
	position, err := call.ResumePosition(transport.Cursor(c), githubDirPrefix, 2)
	if err != nil {
		return githubDirWalk{}, err
	}
	offset, err := strconv.Atoi(position[1])
	if err != nil || offset < 1 || !objectID(position[0]) {
		return githubDirWalk{}, transport.Local(CodeCursorInvalid, "continuation carries an invalid tree id or entry offset")
	}
	return githubDirWalk{tree: treeID(position[0]), offset: offset}, nil
}

// mint is the continuation resuming at w, in the order [githubDirAt] reads.
func (w githubDirWalk) mint(call transport.PageCall) Cursor {
	return Cursor(call.MintPosition(githubDirPrefix, string(w.tree), strconv.Itoa(w.offset)))
}

func (c *githubClient) dirTree(ctx context.Context, op string, repo RepoRef, ref string, names []string, moved *githubRename) (treeID, error) {
	sha, err := c.commitSHA(ctx, op, repo, ref, moved)
	if err != nil {
		return "", err
	}
	entry, err := c.entryAt(ctx, op, repo, sha, names, moved)
	if err != nil {
		return "", err
	}
	if entry.Kind != EntryDir {
		return "", pathKindRefused(len(names), entry.Kind)
	}
	return treeID(entry.SHA), nil
}

// entryAt is the entry names reach from the root tree of commit sha, each name
// but the last a directory.
func (c *githubClient) entryAt(ctx context.Context, op string, repo RepoRef, sha commitID, names []string, moved *githubRename) (DirEntry, error) {
	record, resp, err := c.gitCommit(ctx, op, repo, sha, moved)
	if err != nil {
		return DirEntry{}, err
	}
	if len(record.Tree.SHA) != len(sha) || !objectID(record.Tree.SHA) {
		return DirEntry{}, c.core.Fail(ctx, op, transport.REST(http.MethodGet), resp, CodeAnswerMismatch, codes.KindUpstream,
			"the forge answered a commit naming no root tree of its own id width")
	}
	entry := DirEntry{SHA: record.Tree.SHA, Kind: EntryDir}
	for i, name := range names {
		if entry.Kind != EntryDir {
			return DirEntry{}, pathKindRefused(i, entry.Kind)
		}
		listed, resp, err := c.gitTree(ctx, op, repo, treeID(entry.SHA), moved)
		if err != nil {
			return DirEntry{}, err
		}
		j := slices.IndexFunc(listed.entries, func(e DirEntry) bool { return e.Name == name })
		switch {
		case j >= 0:
			entry = listed.entries[j]
		case listed.truncated:
			return DirEntry{}, treeCut(ctx, c.core, op, resp, i+1)
		default:
			return DirEntry{}, entryAbsent(ctx, c.core, op, resp, i+1)
		}
	}
	return entry, nil
}

func (c *githubClient) listCommits(ctx context.Context, repo RepoRef, ref string, opts ...ListOption) (Page[Commit], error) {
	const op = "ListCommits"
	ctx = call(ctx, c.core, op, op)
	if err := githubCheckRepo(repo); err != nil {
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
	walk, err := githubCommitsAt(pages, Cursor(set.After))
	if err != nil {
		return Page[Commit]{}, err
	}
	if bounded, ok := c.unpagedList[Commit](Cursor(set.After)); ok {
		return bounded, nil
	}
	var moved githubRename
	if walk.pin == "" {
		if walk.pin, err = c.commitSHA(ctx, op, repo, ref, &moved); err != nil {
			return Page[Commit]{}, err
		}
	}
	size := min(set.PageBound, githubRestPerPageMax)
	query := url.Values{keySHA: {string(walk.pin)}, githubKeyPage: {strconv.Itoa(walk.page)}, githubKeyPerPage: {strconv.Itoa(size)}}
	if set.PathSet {
		query.Set("path", set.Path)
	}
	var rows []githubwire.ListedCommit
	resp, err := c.send(ctx, "GET /repos/{owner}/{repo}/commits", &transport.Request{
		Op: op, Method: http.MethodGet, Path: githubRepoRoute(repo, "/commits"), Query: query, Page: walk.page, Into: &rows,
	})
	if refused := c.repoAnswer(ctx, op, resp, err, &moved); refused != nil {
		return Page[Commit]{}, refused
	}
	items, err := historyRows(ctx, c.core, op, resp, rows, githubListedCommit)
	if err != nil {
		return Page[Commit]{}, err
	}
	page := Page[Commit]{Items: items}
	more, err := githubMore(ctx, c.core, op, resp, len(rows) >= size)
	if err != nil {
		return Page[Commit]{}, err
	}
	if more && !lastPage(walk.page) {
		page.Next = githubCommitsWalk{pin: walk.pin, page: walk.page + 1}.mint(pages)
	}
	page.Partial = c.historyPartial(resp, len(rows), page.Next, walk.page, more)
	return page, nil
}

// historyPartial is a history page's marker, the page's own first. At the
// last page number no Next is minted, so more, which [githubMore] read from
// the Link field or a full revalidated page, alone says rows may remain.
func (c *githubClient) historyPartial(resp *transport.Response, rows int, next Cursor, page int, more bool) *Partial {
	if p := c.listPartial(resp, rows, next, page); p != nil || !more || !lastPage(page) {
		return p
	}
	p := c.partial(PartialResultWindow, rows)
	p.OmittedAtLeast = 0
	return p
}

type githubCommitsWalk struct {
	pin  commitID
	page int
}

func githubCommitsAt(call transport.PageCall, c Cursor) (githubCommitsWalk, error) {
	if c == "" {
		return githubCommitsWalk{page: 1}, nil
	}
	pin, n, err := call.ResumePinned(transport.Cursor(c), githubCommitsPrefix, 1)
	if err != nil {
		return githubCommitsWalk{}, err
	}
	if !objectID(string(pin)) || n[0] < 2 {
		return githubCommitsWalk{}, transport.Local(CodeCursorInvalid, "continuation's commit id and page name no page of a commit walk")
	}
	return githubCommitsWalk{pin: commitID(pin), page: n[0]}, nil
}

// mint is the continuation resuming at w, in the order [githubCommitsAt] reads.
func (w githubCommitsWalk) mint(call transport.PageCall) Cursor {
	return Cursor(call.MintPinned(githubCommitsPrefix, transport.Pin(w.pin), w.page))
}

func githubListedCommit(row *githubwire.ListedCommit) Commit {
	listed := Commit{SHA: row.SHA, Message: row.Commit.Message, WebURL: row.WebURL, Parents: make([]string, 0, len(row.Parents))}
	if a := row.Commit.Author; a != nil {
		listed.Author, listed.AuthoredAt = a.Name, a.Date
	}
	if c := row.Commit.Committer; c != nil {
		listed.CommittedAt = c.Date
	}
	for _, p := range row.Parents {
		listed.Parents = append(listed.Parents, p.SHA)
	}
	return listed
}

// commitSHA is the full id of the commit ref names, read as text.
func (c *githubClient) commitSHA(ctx context.Context, op string, repo RepoRef, ref string, moved *githubRename) (commitID, error) {
	path, err := transport.BuildPath(transport.Literal(githubRepoRoute(repo, "/commits/")), transport.Ref(ref))
	if err != nil {
		return "", err
	}
	resp, err := c.send(ctx, "GET /repos/{owner}/{repo}/commits/{ref}", &transport.Request{
		Op: op, Method: http.MethodGet, Built: path, Accept: githubSHAMedia, RawAnswer: true, MaxBytes: githubSHABytes,
	})
	if refused := c.repoAnswer(ctx, op, resp, err, moved); refused != nil {
		return "", refused
	}
	if sha := commitID(resp.Body); answersRef(sha, ref) {
		return sha, nil
	}
	return "", commitMismatch(ctx, c.core, op, transport.REST(http.MethodGet), resp)
}

func (c *githubClient) gitCommit(ctx context.Context, op string, repo RepoRef, sha commitID, moved *githubRename) (githubwire.GitCommit, *transport.Response, error) {
	var record githubwire.GitCommit
	path, err := transport.BuildPath(transport.Literal(githubRepoRoute(repo, "/git/commits/")), transport.Segment(string(sha)))
	if err != nil {
		return record, nil, err
	}
	resp, err := c.send(ctx, "GET /repos/{owner}/{repo}/git/commits/{sha}", &transport.Request{
		Op: op, Method: http.MethodGet, Built: path, Into: &record,
	})
	if refused := c.repoAnswer(ctx, op, resp, err, moved); refused != nil {
		return record, resp, refused
	}
	if record.SHA != string(sha) || slices.ContainsFunc(record.Parents, func(p githubwire.GitObjectRef) bool { return !objectID(p.SHA) }) {
		return record, resp, commitMismatch(ctx, c.core, op, transport.REST(http.MethodGet), resp)
	}
	return record, resp, nil
}

func githubCommitOf(record *githubwire.GitCommit) Commit {
	parents := make([]string, 0, len(record.Parents))
	for _, p := range record.Parents {
		parents = append(parents, p.SHA)
	}
	return Commit{
		SHA: record.SHA, Message: record.Message, Author: record.Author.Name,
		AuthoredAt: record.Author.Date, CommittedAt: record.Committer.Date, WebURL: record.WebURL, Parents: parents,
	}
}

// gitTree is the tree object sha names, read without recursion and held to
// that id, with its entries list and cut flag present.
func (c *githubClient) gitTree(ctx context.Context, op string, repo RepoRef, sha treeID, moved *githubRename) (treeAnswer, *transport.Response, error) {
	var record githubwire.GitTree
	path, err := transport.BuildPath(transport.Literal(githubRepoRoute(repo, "/git/trees/")), transport.Segment(string(sha)))
	if err != nil {
		return treeAnswer{}, nil, err
	}
	resp, err := c.send(ctx, "GET /repos/{owner}/{repo}/git/trees/{sha}", &transport.Request{
		Op: op, Method: http.MethodGet, Built: path, Into: &record,
	})
	if refused := c.repoAnswer(ctx, op, resp, err, moved); refused != nil {
		return treeAnswer{}, resp, refused
	}
	if record.Entries == nil || record.Truncated == nil {
		return treeAnswer{}, resp, c.core.Fail(ctx, op, transport.REST(http.MethodGet), resp, CodeAnswerMismatch, codes.KindUpstream,
			"the forge answered a tree without its entry list or cut flag")
	}
	if record.SHA != string(sha) {
		return treeAnswer{}, resp, treeMismatch(ctx, c.core, op, resp)
	}
	entries := make([]DirEntry, 0, len(*record.Entries))
	for _, e := range *record.Entries {
		entry, ok := treeEntry(treeRow{name: e.Path, id: e.SHA, mode: e.Mode, size: e.Size}, len(sha))
		if !ok {
			return treeAnswer{}, resp, treeMismatch(ctx, c.core, op, resp)
		}
		entries = append(entries, entry)
	}
	listed, ok := treeOf(entries, *record.Truncated)
	if !ok {
		return treeAnswer{}, resp, treeMismatch(ctx, c.core, op, resp)
	}
	return listed, resp, nil
}
