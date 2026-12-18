package forgeapi

import (
	"context"
	"crypto/fips140"
	"crypto/sha1" //nolint:gosec // G505: git names a SHA-1 repository's objects by SHA-1
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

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

// DirEntry is one entry of a directory, as [Client.ListDir] lists it.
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
	// Message is the commit's whole message.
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

// fileReadOptions resolves [Client.ReadFile]'s options: [WithReviews],
// which only [Client.ReadPR] takes, and a cap not positive are refused.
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

// repoPath is path's components, refused [CodeRequestInvalid] before any
// request where path breaks [transport.CheckPathValue]'s rule.
func repoPath(path string) ([]string, error) {
	if fe := transport.CheckPathValue(path, CodeRequestInvalid); fe != nil {
		return nil, fe
	}
	return strings.Split(path, "/"), nil
}

// entryKinds are the kinds git's canonical tree entry modes name.
var entryKinds = map[string]EntryKind{"100644": EntryFile, "100755": EntryFile, "040000": EntryDir, "120000": EntrySymlink, "160000": EntrySubmodule}

// treeAnswer is one tree object as a forge answered it: its entries, each
// with its path unset, and whether the forge cut them short.
type treeAnswer struct {
	entries   []DirEntry
	truncated bool
}

// treeEntry is one entry of a tree whose ids are width digits long, as
// [DirEntry] holds it with its path unset, and false for an entry no read may
// hand out: its name becomes one component of [DirEntry.Path], and its id must
// name an object in the tree's own format.
func treeEntry(name, id, mode string, size *int64, width int) (DirEntry, bool) {
	if len(id) != width || !fullCommitID(id) || strings.Trim(id, "0") == "" || mode == "" || strings.Trim(mode, "01234567") != "" ||
		name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\x00") || (size != nil && *size < 0) {
		return DirEntry{}, false
	}
	entry := DirEntry{Name: name, SHA: id, Kind: entryKinds[mode], Size: CountUnknown}
	if size != nil && (entry.Kind == EntryFile || entry.Kind == EntrySymlink) {
		entry.Size = *size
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

// objectHash is the hash a repository names its objects by, chosen by the width
// of commit, a full id the repository answered. A SHA-1 repository is refused
// where Go's FIPS 140-only mode refuses SHA-1, before any file's bytes are read
// that could not be held to their id.
func objectHash(ctx context.Context, core *transport.Conn, op, commit string) (func() hash.Hash, error) {
	switch {
	case len(commit) == 2*sha256.Size:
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

// answersRef reports whether sha is a full commit id that may answer ref:
// where ref, its hex digits in either case, is a full id of sha's width,
// sha must be that id; any other ref may name any commit.
func answersRef(sha, ref string) bool {
	asked := transport.FoldASCII(ref)
	return fullCommitID(sha) && (len(asked) != len(sha) || !fullCommitID(asked) || sha == asked)
}

// fullCommit reports whether c answers ref as [answersRef] holds and names
// every parent by a full commit id, as [Commit] promises.
func fullCommit(c *Commit, ref string) bool {
	return answersRef(c.SHA, ref) && !slices.ContainsFunc(c.Parents, func(id string) bool { return !fullCommitID(id) })
}

// commitMismatch is the refusal of an answer, on exchange ex, that names no
// full commit id where one is wanted, or another commit than the one asked
// for.
func commitMismatch(ctx context.Context, core *transport.Conn, op string, ex transport.Exchange, answer *transport.Response) error {
	return core.Fail(ctx, op, ex, answer, CodeAnswerMismatch, codes.KindUpstream,
		"the forge answered no full commit id, or another commit than the one asked for")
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
//	Gitea    GET /api/v1/repos/{owner}/{repo}/git/commits/{ref} with stat, verification and files false, the ref sent as one argument; where the repository moved, the 301 its read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once to read its new home, which the stale refusal carries; an answer naming no full commit id, for the commit or a parent, or another commit than a full id asked for, is refused answer_mismatch, 1 to 3 requests
//	Forgejo  GET /api/v1/repos/{owner}/{repo}/git/commits/{ref} with stat, verification and files false, the ref sent as one argument; where the repository moved, the 301 its read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once to read its new home, which the stale refusal carries; an answer naming no full commit id, for the commit or a parent, or another commit than a full id asked for, is refused answer_mismatch, 1 to 3 requests
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	ResolveRef  GitHub core, estimate 1, 1 point, served anonymously; GitLab throttle_authenticated_api, estimate 1, served anonymously; Gitea service, estimate 1, served anonymously; Forgejo service, estimate 1, served anonymously
func (c *Client) ResolveRef(ctx context.Context, repo RepoRef, ref string) (Commit, error) {
	v, err := c.d.resolveRef(ctx, repo, ref)
	return v, errOf(err)
}
