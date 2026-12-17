package forgeapi

import (
	"strconv"
	"time"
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
type DirEntry struct { //nolint:govet // fieldalignment: field order here is declared order, which api/forgeapi.txt records
	// Name is the entry's own name, its last path component.
	Name string
	// Path is the entry's path from the repository's root.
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
type Commit struct { //nolint:govet // fieldalignment: field order here is declared order, which api/forgeapi.txt records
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
// the first) is an entry of kind, which op does not take there. The message
// names the component by its position, never its text.
func pathKindRefused(op string, position int, kind EntryKind) error {
	return localError(CodePathKindRefused, op+" does not read the "+kind.String()+" at path component "+strconv.Itoa(position))
}
