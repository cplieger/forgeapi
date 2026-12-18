package forgeapi

import (
	"context"
	"encoding/base64"
	"net/http"
	"strconv"
	"strings"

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

// githubDirPrefix marks a ListDir continuation: the listed tree's id, the
// offset of its next entry, and the ref and path the call asked for.
const githubDirPrefix = "d"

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
	commit, _, _, err := c.gitCommit(ctx, op, repo, sha, &moved)
	return commit, err
}

func (c *githubClient) readFile(ctx context.Context, repo RepoRef, ref, path string, opts ...ReadOption) (File, error) {
	const op = "ReadFile"
	ctx = call(ctx, c.core, op, op)
	if err := githubCheckRepo(repo); err != nil {
		return File{}, err
	}
	set, err := fileReadOptions(opts)
	if err != nil {
		return File{}, err
	}
	names, err := repoPath(path)
	if err != nil {
		return File{}, err
	}
	var moved githubRename
	entry, err := c.entryAt(ctx, op, repo, ref, names, &moved)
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
	return File{Path: path, Ref: ref, SHA: entry.SHA, Size: int64(len(resp.Body)), Content: resp.Body}, nil
}

func (c *githubClient) listDir(ctx context.Context, repo RepoRef, ref, path string, opts ...ListOption) (Page[DirEntry], error) {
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
	names, err := repoPath(path)
	if err == nil {
		err = ValidateRef(ref)
	}
	if err != nil {
		return Page[DirEntry]{}, err
	}
	pages := c.core.PageCall(op, repo.Encode(), &set)
	asked := base64.RawURLEncoding.EncodeToString([]byte(ref + "\n" + path))
	tree, offset, err := githubDirAt(pages, Cursor(set.After), asked)
	if err != nil {
		return Page[DirEntry]{}, err
	}
	var moved githubRename
	if tree == "" {
		var entry DirEntry
		if entry, err = c.entryAt(ctx, op, repo, ref, names, &moved); err != nil {
			return Page[DirEntry]{}, err
		}
		if entry.Kind != EntryDir {
			return Page[DirEntry]{}, pathKindRefused(len(names), entry.Kind)
		}
		tree = entry.SHA
	}
	listed, _, err := c.gitTree(ctx, op, repo, tree, &moved)
	if err != nil {
		return Page[DirEntry]{}, err
	}
	if offset > len(listed.Entries) {
		return Page[DirEntry]{}, localError(CodeCursorInvalid, "continuation names an entry past the tree's end")
	}
	end := min(offset+set.PageBound, len(listed.Entries))
	page := Page[DirEntry]{Items: make([]DirEntry, 0, end-offset)}
	for i := offset; i < end; i++ {
		page.Items = append(page.Items, githubDirEntry(path+"/"+listed.Entries[i].Path, &listed.Entries[i]))
	}
	switch {
	case end < len(listed.Entries):
		page.Next = Cursor(pages.MintPosition(githubDirPrefix, tree, strconv.Itoa(end), asked))
	case listed.Truncated:
		page.Partial = c.partial(PartialResultWindow, len(listed.Entries))
	}
	return page, nil
}

// githubDirAt is the tree and entry offset a ListDir continuation names,
// none and 0 for the first page, refusing one minted for another ref or
// path, as asked encodes them.
func githubDirAt(call transport.PageCall, c Cursor, asked string) (tree string, offset int, err error) {
	if c == "" {
		return "", 0, nil
	}
	if invalid := ValidateCursor(c); invalid != nil {
		return "", 0, invalid
	}
	if !strings.HasPrefix(string(c), githubDirPrefix) {
		return "", 0, transport.Local(CodeCursorInvalid, "continuation was minted by another of this family's lists, so it names no position here")
	}
	position, err := call.ResumePosition(transport.Cursor(c), githubDirPrefix, 3)
	if err != nil {
		return "", 0, err
	}
	offset, err = strconv.Atoi(position[1])
	if err != nil || offset < 1 || !fullCommitID(position[0]) {
		return "", 0, transport.Local(CodeCursorInvalid, "continuation is not one of this library's own")
	}
	if position[2] != asked {
		return "", 0, transport.Local(CodeCursorInvalid, "continuation was minted for another ref or path, so it names no position here")
	}
	return position[0], offset, nil
}

// githubDirEntry is e, the tree entry at path, as [DirEntry] holds it.
func githubDirEntry(path string, e *githubwire.GitTreeEntry) DirEntry {
	size := int64(CountUnknown)
	if e.Size != nil {
		size = *e.Size
	}
	return DirEntry{Name: e.Path, Path: path, SHA: e.SHA, Kind: entryKinds[e.Mode], Size: size}
}

// entryAt is the id and kind of the entry names reach from the root tree of
// the commit ref resolves to, each name but the last a directory.
func (c *githubClient) entryAt(ctx context.Context, op string, repo RepoRef, ref string, names []string, moved *githubRename) (DirEntry, error) {
	sha, err := c.commitSHA(ctx, op, repo, ref, moved)
	if err != nil {
		return DirEntry{}, err
	}
	_, root, resp, err := c.gitCommit(ctx, op, repo, sha, moved)
	if err != nil {
		return DirEntry{}, err
	}
	if !fullCommitID(root) {
		return DirEntry{}, treeMismatch(ctx, c.core, op, resp)
	}
	entry := DirEntry{SHA: root, Kind: EntryDir}
	for i, name := range names {
		if entry.Kind != EntryDir {
			return DirEntry{}, pathKindRefused(i, entry.Kind)
		}
		listed, resp, err := c.gitTree(ctx, op, repo, entry.SHA, moved)
		if err != nil {
			return DirEntry{}, err
		}
		j := -1
		for k := range listed.Entries {
			if listed.Entries[k].Path == name {
				j = k
				break
			}
		}
		switch {
		case j >= 0:
			entry = DirEntry{SHA: listed.Entries[j].SHA, Kind: entryKinds[listed.Entries[j].Mode]}
		case listed.Truncated:
			return DirEntry{}, treeCut(ctx, c.core, op, resp, i+1)
		default:
			return DirEntry{}, entryAbsent(ctx, c.core, op, resp, i+1)
		}
	}
	return entry, nil
}

// commitSHA is the full id of the commit ref names, read as text.
func (c *githubClient) commitSHA(ctx context.Context, op string, repo RepoRef, ref string, moved *githubRename) (string, error) {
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
	if sha := string(resp.Body); answersRef(sha, ref) {
		return sha, nil
	}
	return "", commitMismatch(ctx, c.core, op, transport.REST(http.MethodGet), resp)
}

// gitCommit is the git commit object of sha, which must answer that id, its
// root tree's id as answered, and the answer.
func (c *githubClient) gitCommit(ctx context.Context, op string, repo RepoRef, sha string, moved *githubRename) (Commit, string, *transport.Response, error) {
	var record githubwire.GitCommit
	path, err := transport.BuildPath(transport.Literal(githubRepoRoute(repo, "/git/commits/")), transport.Segment(sha))
	if err != nil {
		return Commit{}, "", nil, err
	}
	resp, err := c.send(ctx, "GET /repos/{owner}/{repo}/git/commits/{sha}", &transport.Request{
		Op: op, Method: http.MethodGet, Built: path, Into: &record,
	})
	if refused := c.repoAnswer(ctx, op, resp, err, moved); refused != nil {
		return Commit{}, "", resp, refused
	}
	parents := make([]string, 0, len(record.Parents))
	for _, p := range record.Parents {
		parents = append(parents, p.SHA)
	}
	commit := Commit{
		SHA: record.SHA, Message: record.Message, Author: record.Author.Name,
		AuthoredAt: record.Author.Date, CommittedAt: record.Committer.Date, WebURL: record.WebURL, Parents: parents,
	}
	if commit.SHA != sha || !fullCommit(&commit, sha) {
		return Commit{}, "", resp, commitMismatch(ctx, c.core, op, transport.REST(http.MethodGet), resp)
	}
	return commit, record.Tree.SHA, resp, nil
}

// gitTree is the tree object sha names, read without recursion, which must
// answer that id and name each entry by a full object id.
func (c *githubClient) gitTree(ctx context.Context, op string, repo RepoRef, sha string, moved *githubRename) (githubwire.GitTree, *transport.Response, error) {
	var record githubwire.GitTree
	path, err := transport.BuildPath(transport.Literal(githubRepoRoute(repo, "/git/trees/")), transport.Segment(sha))
	if err != nil {
		return record, nil, err
	}
	resp, err := c.send(ctx, "GET /repos/{owner}/{repo}/git/trees/{sha}", &transport.Request{
		Op: op, Method: http.MethodGet, Built: path, Into: &record,
	})
	if refused := c.repoAnswer(ctx, op, resp, err, moved); refused != nil {
		return record, resp, refused
	}
	if record.SHA != sha {
		return record, resp, treeMismatch(ctx, c.core, op, resp)
	}
	for i := range record.Entries {
		if !fullCommitID(record.Entries[i].SHA) {
			return record, resp, treeMismatch(ctx, c.core, op, resp)
		}
	}
	return record, resp, nil
}
