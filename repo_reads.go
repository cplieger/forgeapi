package forgeapi

import (
	"context"
	"crypto/fips140"
	"crypto/sha1" //nolint:gosec // G505: git names a SHA-1 repository's objects by SHA-1
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// TreePath names a path in the commit a ref resolves to, as
// [Client.ReadFile] and [Client.ListDir] take it. Both fields take
// [ValidateRef]'s form, ListDir's empty path aside, and are checked before
// any request, the path first: the zero value is refused
// [CodeRequestInvalid] by ReadFile and [CodeRefInvalid] by ListDir.
type TreePath struct {
	// Ref is a branch, a tag or a commit id, as [Client.ResolveRef] takes
	// it; another is refused [CodeRefInvalid].
	Ref string
	// Path is a path from the repository's root, its components joined by
	// "/", or on ListDir alone the empty path, which names the root itself;
	// another is refused [CodeRequestInvalid].
	Path string
}

// File is one regular file's bytes at the commit a ref resolved to, as
// [Client.ReadFile] read them.
type File struct { //nolint:govet // fieldalignment: field order here is declared order, which api/forgeapi.txt records
	// Path is the path as it was asked for.
	Path string
	// Ref is the ref as it was asked for.
	Ref string
	// SHA is the file's blob id at that commit.
	SHA string
	// Size is the number of bytes read, len(Content).
	Size int64
	// Content is the file's bytes as the repository stores them: a Git LFS
	// file answers its pointer, never the object it points to.
	Content []byte
}

// DirEntry is one entry of a directory, as [Client.ListDir] lists it. A read
// takes a tree only where each entry has a nonzero lowercase hex id of the
// tree's width, a mode of octal digits, a size not below zero where stated
// and a name that is one path component (no "/" or NUL, not "." or ".."),
// each name once per answer; any other tree refuses the read with
// [CodeAnswerMismatch]. A mode git would not write lists as [EntryKindUnknown].
type DirEntry struct {
	// Name is the entry's own name, its last path component.
	Name string
	// Path is the entry's path from the repository's root, its components
	// joined by "/". A component may hold any byte git allows but "/" and
	// NUL, a backslash among them: a consumer that writes Path to a
	// filesystem checks it against that filesystem's rules.
	Path string
	// SHA is the entry's object id: a blob, a tree, or the commit a
	// submodule pins.
	SHA string
	// Kind is what the entry is, read from its mode.
	Kind EntryKind
	// Size is a blob's size where the forge states it, [CountUnknown]
	// where it does not, and for a directory or a submodule.
	Size int64
}

// EntryKind is what a repository tree entry is, read from its mode.
type EntryKind int

// The EntryKind members.
const (
	// EntryKindUnknown is a mode no other member names, a non-canonical one
	// an old repository can hold included; [Client.ReadFile] refuses it as
	// it refuses any entry that is not a regular file.
	EntryKindUnknown EntryKind = iota
	// EntryFile is a regular file, executable or not (modes 100644 and
	// 100755).
	EntryFile
	// EntryDir is a directory (mode 040000).
	EntryDir
	// EntrySymlink is a symbolic link (mode 120000), never followed.
	EntrySymlink
	// EntrySubmodule is a submodule (mode 160000): a pinned commit of
	// another repository.
	EntrySubmodule
)

var entryKindNames = []string{nameUnknown, "file", "dir", "symlink", "submodule"}

// String returns the member's spelling: "unknown", "file", "dir",
// "symlink" or "submodule".
func (k EntryKind) String() string { return nameOf(entryKindNames, k) }

// Commit is one commit, as [Client.ResolveRef] and [Client.ListCommits]
// answer it.
type Commit struct {
	// SHA is the commit's full id.
	SHA string
	// Message is the commit's whole message, trailers included.
	Message string
	// Author is the git author's name as the commit records it, never a
	// forge account's login; no email is answered.
	Author string
	// AuthoredAt is when the commit was authored.
	AuthoredAt time.Time
	// CommittedAt is when it was committed.
	CommittedAt time.Time
	// WebURL is the commit's page on the forge.
	WebURL string
	// Parents are the full ids of its parents, in the order the commit
	// records them.
	Parents []string
}

// WithMaxBytes caps the bytes [Client.ReadFile] reads at n: a file longer
// than n is refused with [CodeResponseTooLarge], never cut short. An n of
// zero or less is refused with [CodeRequestInvalid] before any request, as
// is the option on [Client.ReadPR].
//
// Default: the client's body bound, 8 MiB.
func WithMaxBytes(n int64) ReadOption {
	return readOptionFunc(func(s *readSettings) { s.maxBytes, s.maxBytesSet = n, true })
}

func fileReadOptions(opts []ReadOption) (readSettings, error) {
	s := applyRead(opts)
	switch {
	case s.reviewsSet:
		return readSettings{}, localError(CodeRequestInvalid, "ReadFile reads no pull request and takes no WithReviews")
	case s.maxBytesSet && s.maxBytes <= 0:
		return readSettings{}, localError(CodeRequestInvalid, "WithMaxBytes is not positive")
	}
	return s, nil
}

// pathKindRefused refuses a read whose path's component at position (1 for
// the first) is an entry of kind, which the read does not take there. The
// message names the component by its position, never its text.
func pathKindRefused(position int, kind EntryKind) error {
	return localError(CodePathKindRefused, fmt.Sprintf("path component %d is a %s, which this read does not take there", position, kind))
}

func repoPath(path string) ([]string, error) {
	if fe := transport.CheckPathValue(path, CodeRequestInvalid); fe != nil {
		return nil, fe
	}
	return strings.Split(path, "/"), nil
}

func dirPath(path string) ([]string, error) {
	if path == "" {
		return nil, nil
	}
	return repoPath(path)
}

func (e *DirEntry) placeIn(dir string) {
	e.Path = e.Name
	if dir != "" {
		e.Path = dir + "/" + e.Name
	}
}

// entryKinds are the kinds git's canonical tree entry modes name.
var entryKinds = map[string]EntryKind{"100644": EntryFile, "100755": EntryFile, "040000": EntryDir, "120000": EntrySymlink, "160000": EntrySubmodule}

// treeAnswer is one tree object as a forge answered it: its entries, each
// with its path unset, and whether the forge cut them short.
type treeAnswer struct {
	entries   []DirEntry
	truncated bool
}

type treeRow struct {
	size           *int64
	name, id, mode string
}

// treeEntry is row as [DirEntry] holds it, path unset, and false where no
// read may hand it out: its name must be one path component and its id a
// full id width digits long, the tree's own format.
func treeEntry(row treeRow, width int) (DirEntry, bool) {
	if len(row.id) != width || !objectID(row.id) || row.mode == "" || strings.Trim(row.mode, "01234567") != "" ||
		row.name == "" || row.name == "." || row.name == ".." || strings.ContainsAny(row.name, "/\x00") || (row.size != nil && *row.size < 0) {
		return DirEntry{}, false
	}
	entry := DirEntry{Name: row.name, SHA: row.id, Kind: entryKinds[row.mode], Size: CountUnknown}
	if row.size != nil && (entry.Kind == EntryFile || entry.Kind == EntrySymlink) {
		entry.Size = *row.size
	}
	return entry, true
}

// treeOf is the tree answer holding entries, and false where two share a name,
// which git's fsck rates an error: no lookup could tell which entry a path names.
func treeOf(entries []DirEntry, truncated bool) (treeAnswer, bool) {
	names := make(map[string]bool, len(entries))
	for _, e := range entries {
		if names[e.Name] {
			return treeAnswer{}, false
		}
		names[e.Name] = true
	}
	return treeAnswer{entries: entries, truncated: truncated}, true
}

// objectHash refuses SHA-1 under Go's FIPS 140-only mode before any file is
// read, since those bytes could not be held to their id.
func objectHash(ctx context.Context, core *transport.Conn, op string, width int) (func() hash.Hash, error) {
	switch {
	case width == 2*sha256.Size:
		return sha256.New, nil
	case fips140.Enforced():
		return nil, core.Fail(ctx, op, transport.Exchange{}, nil, "", codes.KindUnsupported,
			"the repository names its objects by SHA-1, which this process's FIPS 140-only mode refuses")
	}
	return sha1.New, nil
}

// blobRefusal holds a raw read's bytes to the blob id names, by git's object
// hash newHash of "blob <n>\0" and the bytes: bytes another blob names are
// answer_mismatch.
func blobRefusal(ctx context.Context, core *transport.Conn, op string, newHash func() hash.Hash, id string, answer *transport.Response) error {
	h := newHash()
	h.Write([]byte("blob " + strconv.Itoa(len(answer.Body)) + "\x00"))
	h.Write(answer.Body)
	if hex.EncodeToString(h.Sum(nil)) != id {
		return blobMismatch(ctx, core, op, answer)
	}
	return nil
}

func blobMismatch(ctx context.Context, core *transport.Conn, op string, answer *transport.Response) error {
	return core.Fail(ctx, op, transport.REST(http.MethodGet), answer, CodeAnswerMismatch, codes.KindUpstream,
		"the forge answered bytes that are not the blob its tree named")
}

// entryAbsent refuses a path whose component at position (1 for the first)
// is not in the tree the answer listed.
func entryAbsent(ctx context.Context, core *transport.Conn, op string, answer *transport.Response, position int) error {
	return core.Fail(ctx, op, transport.REST(http.MethodGet), answer, "", codes.KindNotFound,
		fmt.Sprintf("path component %d is not in its tree", position))
}

// treeCut refuses a path whose component at position the forge's answer
// may have cut from its tree.
func treeCut(ctx context.Context, core *transport.Conn, op string, answer *transport.Response, position int) error {
	return core.Fail(ctx, op, transport.REST(http.MethodGet), answer, CodeListIncomplete, codes.KindUpstream,
		fmt.Sprintf("the forge cut the tree holding path component %d before reaching its entry", position))
}

func lookupCut(position int) error {
	return listIncomplete(codes.KindUpstream, false, fmt.Sprintf("the list page budget ended the listing holding path component %d before its entry", position))
}

// namesRoot reports whether a commit answer naming root as commit's root tree
// names an object id of commit's width.
func namesRoot(commit commitID, root treeID) bool {
	return len(root) == len(commit) && objectID(string(root))
}

// rootMismatch is the refusal of a commit answer [namesRoot] refuses.
func rootMismatch(ctx context.Context, core *transport.Conn, op string, answer *transport.Response) error {
	return core.Fail(ctx, op, transport.REST(http.MethodGet), answer, CodeAnswerMismatch, codes.KindUpstream,
		"the forge answered a commit naming no root tree of its own id width")
}

// treeMismatch is the refusal of a tree answer naming another tree than the one
// asked for, or holding an entry [treeEntry] or [treeOf] refuses.
func treeMismatch(ctx context.Context, core *transport.Conn, op string, answer *transport.Response) error {
	return core.Fail(ctx, op, transport.REST(http.MethodGet), answer, CodeAnswerMismatch, codes.KindUpstream,
		"the forge answered another tree than the one asked for, or a tree entry no read may hand out")
}

// fullCommitID reports a full commit id as every forge records one: lower
// hex, 40 digits under SHA-1 and 64 under SHA-256.
func fullCommitID(id string) bool {
	if len(id) != 40 && len(id) != 64 {
		return false
	}
	for _, r := range id {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

// objectID reports an id a forge answered, or a continuation recorded, for
// an object a read walks: a full id that is not git's all-zero null id, which
// names no object.
func objectID(id string) bool { return fullCommitID(id) && strings.Trim(id, "0") != "" }

// lastPage reports the largest page number a continuation can carry: no
// continuation can name the page after it, so a history walk ends there.
func lastPage(page int) bool { return page == math.MaxInt }

// keySHA is the query and body key every family names a commit id by.
const keySHA = "sha"

// The ids of the objects a read walks, as a forge answered them or a
// continuation recorded them, against a ref a caller names.
type (
	commitID string
	treeID   string
)

// answersRef reports whether sha is a full commit id that may answer ref:
// where ref, its hex digits in either case, is a full id of sha's width,
// sha must be that id; any other ref may name any commit.
func answersRef(sha commitID, ref string) bool {
	asked := transport.FoldASCII(ref)
	return objectID(string(sha)) && (len(asked) != len(sha) || !fullCommitID(asked) || string(sha) == asked)
}

func fullCommit(c *Commit, ref string) bool {
	return answersRef(commitID(c.SHA), ref) && !slices.ContainsFunc(c.Parents, func(id string) bool { return !objectID(id) })
}

// commitMismatch is the refusal of an answer, on exchange ex, that names no
// full commit id where one is wanted, or another commit than the one asked
// for.
func commitMismatch(ctx context.Context, core *transport.Conn, op string, ex transport.Exchange, answer *transport.Response) error {
	return core.Fail(ctx, op, ex, answer, CodeAnswerMismatch, codes.KindUpstream,
		"the forge answered no full commit id, or another commit than the one asked for")
}

// historyRows refuses a null list, since GitHub and GitLab, its callers,
// answer an empty history with [].
func historyRows[T any](ctx context.Context, core *transport.Conn, op string, answer *transport.Response, rows []T, commitOf func(*T) Commit) ([]Commit, error) {
	if rows == nil {
		return nil, core.Fail(ctx, op, transport.REST(http.MethodGet), answer, CodeAnswerMismatch, codes.KindUpstream,
			"the forge answered a history page without its commit list")
	}
	commits := make([]Commit, 0, len(rows))
	for i := range rows {
		commit := commitOf(&rows[i])
		if !fullCommit(&commit, "") {
			return nil, commitMismatch(ctx, core, op, transport.REST(http.MethodGet), answer)
		}
		commits = append(commits, commit)
	}
	return commits, nil
}

// ResolveRef resolves ref, a branch, a tag or a commit id, to the commit it
// names, peeling an annotated tag to its commit. Branch and tag names may be
// qualified (heads/main, tags/v1) where the forge takes that form.
//
// A ref outside the ref form is refused with [CodeRefInvalid] before any
// request, and a ref the repository does not hold answers [KindNotFound].
//
// Per forge:
//
//	GitHub   GET /repos/{owner}/{repo}/commits/{ref} with the application/vnd.github.sha media type, which answers the commit's id alone, an answer over 128 bytes refused response_too_large, the ref sent as one argument, the 422 it answers a ref naming no commit read as not found; then GET /repos/{owner}/{repo}/git/commits/{sha}, the commit with no diff, which must answer that id; where the repository moved, the redirect it answers, followed, then GET /repositories/{id} once to read its new home, which the stale refusal carries; an answer naming no full commit id, for the commit or a parent, or another commit than a full id asked for, is refused answer_mismatch; on the connection's first REST request, GET /versions first, which decides the API version pin; a move met on the second read costs both reads, the hop and the new home's, 1 to 5 requests
//	GitLab   GET /api/v4/projects/{id}/repository/commits/{ref} with stats=false, the ref sent as one argument with its / encoded; where the project moved, the 301 its old path answers, followed, then GET /api/v4/projects/{id} once to read its new home, which the stale refusal carries; an answer naming no full commit id, for the commit or a parent, or another commit than a full id asked for, is refused answer_mismatch, 1 to 3 requests
//	Gitea    GET /api/v1/repos/{owner}/{repo}/git/commits/{ref} with stat, verification and files false, the ref sent as one argument; where the repository moved, the 301 its read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once to read its new home, which the stale refusal carries; a read the new path refuses after the hop refused repo_ref_stale naming no new home, 1 more; an answer naming no full commit id, for the commit or a parent, or another commit than a full id asked for, is refused answer_mismatch, 1 to 3 requests
//	Forgejo  GET /api/v1/repos/{owner}/{repo}/git/commits/{ref} with stat, verification and files false, the ref sent as one argument; where the repository moved, the 301 its read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once to read its new home, which the stale refusal carries; a read the new path refuses after the hop refused repo_ref_stale naming no new home, 1 more; an answer naming no full commit id, for the commit or a parent, or another commit than a full id asked for, is refused answer_mismatch, 1 to 3 requests
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	ResolveRef  GitHub core, estimate 1, 1 point, served anonymously; GitLab throttle_authenticated_api, estimate 1, served anonymously; Gitea service, estimate 1, served anonymously; Forgejo service, estimate 1, served anonymously
func (c *Client) ResolveRef(ctx context.Context, repo RepoRef, ref string) (Commit, error) {
	v, err := c.d.resolveRef(ctx, repo, ref)
	return v, c.errOf(err)
}

// ReadFile reads the regular file at at.Path in the commit at.Ref resolves
// to: its bytes as stored, held to the blob id its tree names, a Git LFS
// file as its pointer. It follows no symlink and takes [WithMaxBytes]. A
// [TreePath] outside its form is refused before any request; a missing ref
// or component answers [KindNotFound], a component of the wrong kind
// [CodePathKindRefused].
//
// Per forge:
//
//	GitHub   GET /repos/{owner}/{repo}/commits/{ref} with the application/vnd.github.sha media type and GET /repos/{owner}/{repo}/git/commits/{sha} resolve the ref as ResolveRef does; then GET /repos/{owner}/{repo}/git/trees/{sha} without recursion for each path component, from the commit's root tree, every component but the last a directory; a component a tree answered truncated lacks refused list_incomplete; a commit naming no root tree of its own id width, or a tree answer missing its entry list or cut flag, naming another tree, or holding an entry no read may hand out, refused answer_mismatch; then GET /repos/{owner}/{repo}/git/blobs/{sha} with the application/vnd.github.raw+json media type for a regular file alone, its bytes as stored, which the route serves up to 100 MB (https://docs.github.com/en/rest/git/blobs#get-a-blob), an answer over the cap refused response_too_large and bytes that are not the blob its tree named refused answer_mismatch; a path of n components costs n + 3 requests; each count is of fresh answers, since an authorized read GitHub answers not modified bills none; where the repository moved, the redirect it answers, followed, then GET /repositories/{id} once to read its new home, which the stale refusal carries, 2 more; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 more; a SHA-1 repository, in a process under Go's FIPS 140-only mode, refused unsupported with no code after the ref's first read, 1 to 6 requests plus up to one per path component
//	GitLab   GET /api/v4/projects/{id}/repository/commits/{ref} with stats=false resolves the ref as ResolveRef does; then GET /api/v4/projects/{id}/repository/tree with ref the resolved id, pagination=keyset, per_page=100 and path the listed directory's (none for the root) for each path component, from the root, every component but the last a directory, each listing read in keyset pages by the page_token its next link names, at most the list page budget's per listing; a component its listing lacks is not found, one the budget ended the listing before refused list_incomplete; a listing answering no entry list, a row whose path is not the listed directory's joined with its name, a next link naming no page token after the page's own, or a tree entry no read may hand out, refused answer_mismatch; then GET /api/v4/projects/{id}/repository/blobs/{sha}/raw for a regular file alone, its bytes as stored, an answer over the cap refused response_too_large and bytes that are not the blob its tree named refused answer_mismatch; a path of n components costs n + 2 requests, each further page of a listing 1 more; where the project moved, the 301 its old path answers, followed, then GET /api/v4/projects/{id} once to read its new home, which the stale refusal carries, 2 more; a SHA-1 repository, in a process under Go's FIPS 140-only mode, refused unsupported with no code after the ref's first read, 1 to 4 requests plus one per tree listing page the walk reads
//	Gitea    GET /api/v1/repos/{owner}/{repo}/git/commits/{ref} with stat, verification and files false resolves the ref as ResolveRef does; then GET /api/v1/repos/{owner}/{repo}/git/trees/{sha} with page and per_page the instance's default_git_trees_per_page for each path component, from the root tree the commit's answer names as commit.tree.sha, every component but the last a directory, each tree read in pages until its total_count is covered, at most the list page budget's per tree; GET /api/v1/settings/api before the first tree page where the client holds no default_git_trees_per_page, which Open's walk reads and a pinned connection does not, 1 more; a component its tree lacks is not found, one the budget ended the reading before refused list_incomplete; a tree page stating an entry count below zero refused validation; a commit naming no root tree of its own id width, or a tree page missing its entry count or stating another than the tree's earlier pages, naming another tree or page, holding other than the entries its page size and count leave it, or holding a tree entry no read may hand out, refused answer_mismatch; then GET /api/v1/repos/{owner}/{repo}/raw/{filepath} with ref the resolved id for a regular file alone, each path component escaped once, its bytes as stored, an answer over the cap refused response_too_large and bytes that are not the blob its tree named refused answer_mismatch; a path of n components costs n + 2 requests, each further page of a tree 1 more; where the repository moved, the 301 its read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once to read its new home, which the stale refusal carries, 2 more; a read the new path refuses after the hop refused repo_ref_stale naming no new home, 1 more; a SHA-1 repository, in a process under Go's FIPS 140-only mode, refused unsupported with no code after the ref's first read, 1 to 4 requests plus one per tree listing page the walk reads
//	Forgejo  GET /api/v1/repos/{owner}/{repo}/git/commits/{ref} with stat, verification and files false resolves the ref as ResolveRef does; then GET /api/v1/repos/{owner}/{repo}/git/trees/{sha} with page and per_page the instance's default_git_trees_per_page for each path component, from the root tree the commit's answer names as commit.tree.sha, every component but the last a directory, each tree read in pages until its total_count is covered, at most the list page budget's per tree; GET /api/v1/settings/api before the first tree page where the client holds no default_git_trees_per_page, which Open's walk reads and a pinned connection does not, 1 more; a component its tree lacks is not found, one the budget ended the reading before refused list_incomplete; a tree page stating an entry count below zero refused validation; a commit naming no root tree of its own id width, or a tree page missing its entry count or stating another than the tree's earlier pages, naming another tree or page, holding other than the entries its page size and count leave it, or holding a tree entry no read may hand out, refused answer_mismatch; then GET /api/v1/repos/{owner}/{repo}/raw/{filepath} with ref the resolved id for a regular file alone, each path component escaped once, its bytes as stored, an answer over the cap refused response_too_large and bytes that are not the blob its tree named refused answer_mismatch; a path of n components costs n + 2 requests, each further page of a tree 1 more; where the repository moved, the 301 its read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once to read its new home, which the stale refusal carries, 2 more; a read the new path refuses after the hop refused repo_ref_stale naming no new home, 1 more; a SHA-1 repository, in a process under Go's FIPS 140-only mode, refused unsupported with no code after the ref's first read, 1 to 4 requests plus one per tree listing page the walk reads
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	ReadFile  GitHub core, estimate 1, 1 point, served anonymously; GitLab throttle_authenticated_api, estimate 1, served anonymously; Gitea service, estimate 1, served anonymously; Forgejo service, estimate 1, served anonymously
func (c *Client) ReadFile(ctx context.Context, repo RepoRef, at TreePath, opts ...ReadOption) (File, error) {
	v, err := c.d.readFile(ctx, repo, at, opts...)
	return v, c.errOf(err)
}

// ListDir lists one page of the directory at at.Path, the repository's root
// where it is empty, in the commit at.Ref resolves to, walked to as
// [Client.ReadFile] walks and refused as it is, a last component that is no
// directory included. Its continuation pins the directory's tree, so later
// pages read that snapshot with no resolve; one bound to another call is
// refused with [CodeCursorInvalid]. It takes [WithPageBound] and [WithAfter].
//
// Per forge:
//
//	GitHub   GET /repos/{owner}/{repo}/commits/{ref} with the application/vnd.github.sha media type and GET /repos/{owner}/{repo}/git/commits/{sha} resolve the ref as ResolveRef does; then GET /repos/{owner}/{repo}/git/trees/{sha} without recursion for each path component, from the commit's root tree, every component but the last a directory; a component a tree answered truncated lacks refused list_incomplete; a commit naming no root tree of its own id width, or a tree answer missing its entry list or cut flag, naming another tree, or holding an entry no read may hand out, refused answer_mismatch; then the directory's own tree, cut into pages of the page bound, and once the pinned tree is read, a continuation whose nonzero entry offset lies at or past its entry count refused cursor_invalid; a tree answered truncated marks its last page result_window; the continuation counts no pages and records no page bound, so a positive page budget marks no page pagination_cap and a walk resumes under any bound; the first page of a path of n components costs n + 3 requests, a later page reads the tree the first pinned alone, 1 request, and a zero page budget sends none; each count is of fresh answers, since an authorized read GitHub answers not modified bills none; where the repository moved, the redirect it answers, followed, then GET /repositories/{id} once to read its new home, which the stale refusal carries, 2 more; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 more, 0 to 6 requests plus up to one per path component
//	GitLab   GET /api/v4/projects/{id}/repository/commits/{ref} with stats=false resolves the ref as ResolveRef does; then GET /api/v4/projects/{id}/repository/tree with ref the resolved id, pagination=keyset, per_page=100 and path the listed directory's (none for the root) for each path component, from the root, every component but the last a directory, each listing read in keyset pages by the page_token its next link names, at most the list page budget's per listing; a component its listing lacks is not found, one the budget ended the listing before refused list_incomplete; a listing answering no entry list, a row whose path is not the listed directory's joined with its name, a next link naming no page token after the page's own, or a tree entry no read may hand out, refused answer_mismatch; then the directory's own listing, a page of the page bound up to 100 entries, the next by the page_token its next link names; the continuation counts no pages and records no page bound, so a positive page budget marks no page pagination_cap and a walk resumes under any bound; the first page of a path of n components costs n + 2 requests, a later page reads the pinned commit's listing alone, 1 request, each further page of a walked listing 1 more, and a zero page budget sends none; a page token too long for a continuation refused answer_mismatch; where the project moved, the 301 its old path answers, followed, then GET /api/v4/projects/{id} once to read its new home, which the stale refusal carries, 2 more, 0 to 4 requests plus up to one per tree listing page the walk reads
//	Gitea    GET /api/v1/repos/{owner}/{repo}/git/commits/{ref} with stat, verification and files false resolves the ref as ResolveRef does; then GET /api/v1/repos/{owner}/{repo}/git/trees/{sha} with page and per_page the instance's default_git_trees_per_page for each path component, from the root tree the commit's answer names as commit.tree.sha, every component but the last a directory, each tree read in pages until its total_count is covered, at most the list page budget's per tree; GET /api/v1/settings/api before the first tree page where the client holds no default_git_trees_per_page, which Open's walk reads and a pinned connection does not, 1 more; a component its tree lacks is not found, one the budget ended the reading before refused list_incomplete; a tree page stating an entry count below zero refused validation; a commit naming no root tree of its own id width, or a tree page missing its entry count or stating another than the tree's earlier pages, naming another tree or page, holding other than the entries its page size and count leave it, or holding a tree entry no read may hand out, refused answer_mismatch; then the directory's own tree, a page of the smaller of the page bound and default_git_trees_per_page entries, the next while total_count is not covered, which states the page's Total; a page at or past the list page budget that names a next page marked pagination_cap; the first page of a path of n components costs n + 2 requests, a later page reads the tree the first pinned alone, 1 request, each further page of a walked tree 1 more, and a zero page budget sends none; a continuation recording another page bound refused cursor_invalid before any request, one whose page size the connection's tree page size no longer gives refused cursor_invalid under a page budget above zero, once that size is known from the settings the client holds or reads, and a resumed page whose count its walk's checks pass and which names another full id of its tree's width, as Gitea from 28 answers a root tree an earlier release named by its commit's id, refused cursor_invalid whatever page number it names, where one naming no full id of that width stays refused answer_mismatch; where the repository moved, the 301 its read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once to read its new home, which the stale refusal carries, 2 more; a read the new path refuses after the hop refused repo_ref_stale naming no new home, 1 more, 0 to 4 requests plus up to one per tree listing page the walk reads
//	Forgejo  GET /api/v1/repos/{owner}/{repo}/git/commits/{ref} with stat, verification and files false resolves the ref as ResolveRef does; then GET /api/v1/repos/{owner}/{repo}/git/trees/{sha} with page and per_page the instance's default_git_trees_per_page for each path component, from the root tree the commit's answer names as commit.tree.sha, every component but the last a directory, each tree read in pages until its total_count is covered, at most the list page budget's per tree; GET /api/v1/settings/api before the first tree page where the client holds no default_git_trees_per_page, which Open's walk reads and a pinned connection does not, 1 more; a component its tree lacks is not found, one the budget ended the reading before refused list_incomplete; a tree page stating an entry count below zero refused validation; a commit naming no root tree of its own id width, or a tree page missing its entry count or stating another than the tree's earlier pages, naming another tree or page, holding other than the entries its page size and count leave it, or holding a tree entry no read may hand out, refused answer_mismatch; then the directory's own tree, a page of the smaller of the page bound and default_git_trees_per_page entries, the next while total_count is not covered, which states the page's Total; a page at or past the list page budget that names a next page marked pagination_cap; the first page of a path of n components costs n + 2 requests, a later page reads the tree the first pinned alone, 1 request, each further page of a walked tree 1 more, and a zero page budget sends none; a continuation recording another page bound refused cursor_invalid before any request, one whose page size the connection's tree page size no longer gives refused cursor_invalid under a page budget above zero, once that size is known from the settings the client holds or reads, and a resumed page whose count its walk's checks pass and which names another full id of its tree's width, as Gitea from 28 answers a root tree an earlier release named by its commit's id, refused cursor_invalid whatever page number it names, where one naming no full id of that width stays refused answer_mismatch; where the repository moved, the 301 its read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once to read its new home, which the stale refusal carries, 2 more; a read the new path refuses after the hop refused repo_ref_stale naming no new home, 1 more, 0 to 4 requests plus up to one per tree listing page the walk reads
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	ListDir  GitHub core, estimate 1, 1 point, served anonymously; GitLab throttle_authenticated_api, estimate 1, served anonymously; Gitea service, estimate 1, served anonymously; Forgejo service, estimate 1, served anonymously
//
// GitHub departs from the normalized contract:
//
//	Total  cannot supply  nil: the tree route states no entry count
//
// GitLab departs from the normalized contract:
//
//	Items[].Size  cannot supply  CountUnknown: the tree route answers no entry's size
//	Total         cannot supply  nil: the keyset tree listing states no count
func (c *Client) ListDir(ctx context.Context, repo RepoRef, at TreePath, opts ...ListOption) (Page[DirEntry], error) {
	v, err := c.d.listDir(ctx, repo, at, opts...)
	return v, c.errOf(err)
}

// ListCommits lists one page of the history of the commit ref resolves to,
// newest first in the forge's order, which follows parents, so a commit can
// carry a later CommittedAt than one before it; under [WithPath], only the
// commits that touched that path. Its continuation pins the resolved commit,
// so a push between calls moves nothing. It takes [WithPageBound],
// [WithAfter] and [WithPath], and refuses a ref outside [ValidateRef]'s form
// [CodeRefInvalid] and [WithSince] [CodeListSinceInvalid] before any request.
//
// Per forge:
//
//	GitHub   GET /repos/{owner}/{repo}/commits/{ref} with the application/vnd.github.sha media type resolves the ref to its commit id on a first page, as ResolveRef's first read does; then GET /repos/{owner}/{repo}/commits with sha the resolved id, path where WithPath names one, page, and per_page the page bound up to 100, the next page while the next link names one or a revalidated page came back full; a returned row naming no full commit id, for the commit or a parent, refused answer_mismatch; a page at or past the list page budget that names a next page marked pagination_cap; a continuation recording another page bound refused cursor_invalid before any request; the first page costs the resolve and one list read, a later page reads the pinned history alone, 1 request, and a zero page budget sends none; the page at the largest page number a continuation can name carries no continuation, and where the walk would read on it is marked result_window, since rows may remain, Fetched its rows and OmittedAtLeast 0, unless the page carries another marker; each count is of fresh answers, since an authorized read GitHub answers not modified bills none; where the repository moved, the redirect it answers, followed, then GET /repositories/{id} once to read its new home, which the stale refusal carries, 2 more; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 more, 0 to 5 requests
//	GitLab   GET /api/v4/projects/{id}/repository/commits/{ref} with stats=false resolves the ref to its commit on a first page; then GET /api/v4/projects/{id}/repository/commits with ref_name the resolved id, path and follow=false where WithPath names a path, which lists the commits that touched it at that path and follows no rename (follow exists from GitLab 18.10, and an older release ignores it), page, and per_page the page bound up to 100, the next page while the answer names the page after it, in x-next-page or the link field's next relation, an answer naming another page, naming one twice, naming the two apart or naming neither refused answer_mismatch; a returned row naming no full commit id, for the commit or a parent, refused answer_mismatch; a page at or past the list page budget that names a next page marked pagination_cap; a continuation recording another page bound refused cursor_invalid before any request; the first page costs the resolve and one list read, a later page reads the pinned history alone, 1 request, and a zero page budget sends none; the page at the largest page number a continuation can name carries no continuation, and where the walk would read on it is marked result_window, since rows may remain, Fetched its rows and OmittedAtLeast 0, unless the page carries another marker; where the project moved, the 301 its old path answers, followed, then GET /api/v4/projects/{id} once to read its new home, which the stale refusal carries, 2 more, 0 to 4 requests
//	Gitea    GET /api/v1/repos/{owner}/{repo}/git/commits/{ref} with stat, verification and files false resolves the ref to its commit on a first page; then GET /api/v1/repos/{owner}/{repo}/commits with sha the resolved id, path where WithPath names one, stat, verification and files false, page, and limit the smaller of the page bound and the instance's max_response_items, or under WithPath that maximum whatever the bound, read from GET /api/v1/settings/api where the client holds none, 1 more; both products cap the limit at the instance's COMMITS_RANGE_SIZE, which no API states, and under a path start server page N at row (N-1) times it, Gitea and Forgejo before 16 serving that whole range whatever the limit and Forgejo from 16 cutting it to the limit, so the walk trusts each answer's row count and X-Total-Count alone, never its Link or X-PageCount, takes the first page's rows as the server's page width, and serves each server page in slices of the page bound, each stating the history's count as Total; under WithPath, before a call hands out a continuation into server page 2 where page 1 held no more rows than the limit sent and fewer than the count, it reads server page 1 + (count - 1) / w once, w page 1's rows, billed and not counted against the list page budget: holding the rows a width of w leaves it, the walk goes on; holding none, or fewer by a multiple of the pages before it, the instance cuts each range to the limit, and the call's page ends the walk with no continuation, marked result_window, Fetched w and OmittedAtLeast the count minus w; stating another count or holding another row count, refused answer_mismatch; that one read per walk takes the instance's range size to stay fixed while it walks, so a walk resumed after the range size changed can skip or repeat commits, and its caller starts it again from page 1; under WithPath, a call without a continuation whose server page 1 is answered 404 at the address it was sent to, as both products answer a path no commit touched once the commit resolved, is an empty history, Total 0, and every other 404 is the repository's not-found refusal; an answer without its count or that is no list, a first page holding no row or more than its count, or a later page stating another count or holding rows no page width explains, refused answer_mismatch; a later page that only another width explains, an empty one past the first included, refused cursor_invalid; where the walk's width and another both explain it, page 1 is read once more, billed and not counted against the list page budget: a width other than the walk's refused cursor_invalid, and a page 1 stating another count or holding a row count neither width gives refused answer_mismatch; a continuation recording another page bound refused cursor_invalid before any request and one recording another limit refused cursor_invalid under a page budget above zero; a returned row naming no full commit id, for the commit or a parent, refused answer_mismatch; a page at or past the list page budget that names a next page marked pagination_cap, the budget counting the pages returned, each slice one; the first page costs the resolve and one list read, a later page one list read, 1 more where page 1 is read once more or the last server page is read to tell the range, each slice of a server page a full read of it, since the family sends no validators, and a zero page budget sends none; where the repository moved, the 301 its read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once to read its new home, which the stale refusal carries, 2 more; a read the new path refuses after the hop refused repo_ref_stale naming no new home, 1 more, 0 to 6 requests
//	Forgejo  GET /api/v1/repos/{owner}/{repo}/git/commits/{ref} with stat, verification and files false resolves the ref to its commit on a first page; then GET /api/v1/repos/{owner}/{repo}/commits with sha the resolved id, path where WithPath names one, stat, verification and files false, page, and limit the smaller of the page bound and the instance's max_response_items, or under WithPath that maximum whatever the bound, read from GET /api/v1/settings/api where the client holds none, 1 more; both products cap the limit at the instance's COMMITS_RANGE_SIZE, which no API states, and under a path start server page N at row (N-1) times it, Gitea and Forgejo before 16 serving that whole range whatever the limit and Forgejo from 16 cutting it to the limit, so the walk trusts each answer's row count and X-Total-Count alone, never its Link or X-PageCount, takes the first page's rows as the server's page width, and serves each server page in slices of the page bound, each stating the history's count as Total; under WithPath, before a call hands out a continuation into server page 2 where page 1 held no more rows than the limit sent and fewer than the count, it reads server page 1 + (count - 1) / w once, w page 1's rows, billed and not counted against the list page budget: holding the rows a width of w leaves it, the walk goes on; holding none, or fewer by a multiple of the pages before it, the instance cuts each range to the limit, and the call's page ends the walk with no continuation, marked result_window, Fetched w and OmittedAtLeast the count minus w; stating another count or holding another row count, refused answer_mismatch; that one read per walk takes the instance's range size to stay fixed while it walks, so a walk resumed after the range size changed can skip or repeat commits, and its caller starts it again from page 1; under WithPath, a call without a continuation whose server page 1 is answered 404 at the address it was sent to, as both products answer a path no commit touched once the commit resolved, is an empty history, Total 0, and every other 404 is the repository's not-found refusal; an answer without its count or that is no list, a first page holding no row or more than its count, or a later page stating another count or holding rows no page width explains, refused answer_mismatch; a later page that only another width explains, an empty one past the first included, refused cursor_invalid; where the walk's width and another both explain it, page 1 is read once more, billed and not counted against the list page budget: a width other than the walk's refused cursor_invalid, and a page 1 stating another count or holding a row count neither width gives refused answer_mismatch; a continuation recording another page bound refused cursor_invalid before any request and one recording another limit refused cursor_invalid under a page budget above zero; a returned row naming no full commit id, for the commit or a parent, refused answer_mismatch; a page at or past the list page budget that names a next page marked pagination_cap, the budget counting the pages returned, each slice one; the first page costs the resolve and one list read, a later page one list read, 1 more where page 1 is read once more or the last server page is read to tell the range, each slice of a server page a full read of it, since the family sends no validators, and a zero page budget sends none; where the repository moved, the 301 its read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once to read its new home, which the stale refusal carries, 2 more; a read the new path refuses after the hop refused repo_ref_stale naming no new home, 1 more, 0 to 6 requests
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	ListCommits  GitHub core, estimate 1, 1 point, served anonymously; GitLab throttle_authenticated_api, estimate 1, served anonymously; Gitea service, estimate 1, served anonymously; Forgejo service, estimate 1, served anonymously
//
// GitHub departs from the normalized contract:
//
//	Items[].Author       differs in shape  empty, and AuthoredAt zero, where the list answers a null git author, which its schema allows
//	Items[].CommittedAt  differs in shape  zero where the list answers a null git committer, which its schema allows
//	Total                cannot supply     nil: the commit list states no count
//
// GitLab departs from the normalized contract:
//
//	Total  cannot supply  nil: the commit list withholds x-total and x-total-pages (doc/api/commits.md)
func (c *Client) ListCommits(ctx context.Context, repo RepoRef, ref string, opts ...ListOption) (Page[Commit], error) {
	v, err := c.d.listCommits(ctx, repo, ref, opts...)
	return v, c.errOf(err)
}
