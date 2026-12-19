package seam

import (
	"bytes"
	"crypto/sha1" //nolint:gosec // G505: git names a SHA-1 repository's objects by SHA-1
	"encoding/hex"
	"slices"
	"strconv"
	"strings"
)

// File is one file of a test fake's commit: its git mode and its bytes. A
// Mode of "100644", or empty, is a regular file, "100755" an executable,
// "120000" a symlink whose Content is its target, and "160000" a
// submodule whose Content is the commit id it pins.
type File struct {
	Mode    string
	Content []byte
}

// Entry is one entry of a git tree object: its name, its mode as the forges
// answer it ("040000" for a directory), its object type ("blob", "tree" or
// "commit") and id, and a blob's size.
type Entry struct {
	Name string
	Mode string
	Type string
	ID   string
	Size int64
}

// Tree is a commit's files as git's objects, each named by SHA-1 of git's
// encoding of it, so an id a fake answers holds under the hash a reader
// checks. Root is the root tree's id. [NewTree] makes one.
type Tree struct {
	files map[string]File
	trees map[string][]Entry
	blobs map[string][]byte
	dirs  map[string]string
	Root  string
}

// NewTree is the tree files make, keyed by path from the root ("docs/a.txt").
// It panics on a path that is not slash-separated names, a path that names
// both a file and a directory, a mode File does not list, or a submodule
// whose content is not a full id, none of which a fake seeds; and, as
// crypto/sha1 does, under Go's FIPS 140-only mode where files is not empty.
func NewTree(files map[string]File) Tree {
	t := Tree{files: map[string]File{}, trees: map[string][]Entry{}, blobs: map[string][]byte{}, dirs: map[string]string{}}
	if len(files) == 0 {
		t.Root, t.trees[emptyTree], t.dirs[""] = emptyTree, []Entry{}, emptyTree
		return t
	}
	root := dir{}
	for path, f := range files {
		if f.Mode == "" {
			f.Mode = "100644"
		}
		names := strings.Split(path, "/")
		if slices.ContainsFunc(names, func(n string) bool { return n == "" || n == "." || n == ".." || strings.Contains(n, "\x00") }) {
			panic("seam: file path " + strconv.Quote(path) + " is not slash-separated names")
		}
		root.add(names, path, f)
		t.files[path] = File{Mode: f.Mode, Content: bytes.Clone(f.Content)}
	}
	t.Root = t.store("", root)
	return t
}

// emptyTree is git's id of the tree of no entries, named without hashing so
// a fake that seeds no files runs under FIPS 140-only mode.
const emptyTree = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"

// dir is one directory while a tree is built: each name a file or a
// directory.
type dir map[string]any

func (d dir) add(names []string, path string, f File) {
	if len(names) == 1 {
		if _, taken := d[names[0]]; taken {
			panic("seam: file path " + strconv.Quote(path) + " names both a file and a directory")
		}
		d[names[0]] = f
		return
	}
	sub, ok := d[names[0]].(dir)
	if _, taken := d[names[0]]; taken && !ok {
		panic("seam: file path " + strconv.Quote(path) + " names both a file and a directory")
	}
	if !ok {
		sub = dir{}
		d[names[0]] = sub
	}
	sub.add(names[1:], path, f)
}

func (t *Tree) store(path string, d dir) string {
	entries := make([]Entry, 0, len(d))
	for name, v := range d {
		switch v := v.(type) {
		case dir:
			child := name
			if path != "" {
				child = path + "/" + name
			}
			entries = append(entries, Entry{Name: name, Mode: "040000", Type: "tree", ID: t.store(child, v)})
		case File:
			entries = append(entries, t.blob(name, v))
		}
	}
	slices.SortFunc(entries, func(a, b Entry) int { return strings.Compare(sortKey(a), sortKey(b)) })
	var body []byte
	for _, e := range entries {
		id, _ := hex.DecodeString(e.ID)
		body = append(body, strings.TrimPrefix(e.Mode, "0")+" "+e.Name+"\x00"...)
		body = append(body, id...)
	}
	id := objectID("tree", body)
	t.trees[id], t.dirs[path] = entries, id
	return id
}

func (t *Tree) blob(name string, f File) Entry {
	switch f.Mode {
	case "100644", "100755", "120000":
		id := objectID("blob", f.Content)
		t.blobs[id] = bytes.Clone(f.Content)
		return Entry{Name: name, Mode: f.Mode, Type: "blob", ID: id, Size: int64(len(f.Content))}
	case "160000":
		if id := string(f.Content); fullID(id) {
			return Entry{Name: name, Mode: f.Mode, Type: "commit", ID: GitID(id)}
		}
		panic("seam: submodule " + strconv.Quote(name) + " pins no full commit id")
	}
	panic("seam: file " + strconv.Quote(name) + " has mode " + strconv.Quote(f.Mode) + ", which File does not list")
}

// sortKey is git's tree order: by name, a directory's name read with a
// trailing slash.
func sortKey(e Entry) string {
	if e.Type == "tree" {
		return e.Name + "/"
	}
	return e.Name
}

func objectID(kind string, body []byte) string {
	sum := sha1.Sum(append([]byte(kind+" "+strconv.Itoa(len(body))+"\x00"), body...)) //nolint:gosec // G401: git's object name, as the import says
	return hex.EncodeToString(sum[:])
}

// GitID is id as git spells an object name, in lower-case hex, as every
// forge answers one.
func GitID(id string) string { return strings.ToLower(id) }

// Entries is the tree object whose id is id, in either case, in git's order;
// false where t holds none.
func (t Tree) Entries(id string) ([]Entry, bool) {
	entries, ok := t.trees[GitID(id)]
	return slices.Clone(entries), ok
}

// Dir is the id of the tree at directory path, "" the root; false where
// path names no directory.
func (t Tree) Dir(path string) (string, bool) {
	id, ok := t.dirs[path]
	return id, ok
}

// Blob is the content of the blob whose id is id, in either case; false
// where t holds none.
func (t Tree) Blob(id string) ([]byte, bool) {
	b, ok := t.blobs[GitID(id)]
	return bytes.Clone(b), ok
}

// At is the mode and id of the entry at path, as git compares one path
// across two commits; "" where t holds none, and for the root.
func (t Tree) At(path string) string {
	if id, ok := t.dirs[path]; ok && path != "" {
		return "040000 " + id
	}
	f, ok := t.files[path]
	switch {
	case !ok:
		return ""
	case f.Mode == "160000":
		return f.Mode + " " + GitID(string(f.Content))
	}
	return f.Mode + " " + objectID("blob", f.Content)
}

// File is the file at path with its mode, false where path names no file;
// a submodule is a file here, its content its pinned id.
func (t Tree) File(path string) (File, bool) {
	f, ok := t.files[path]
	return File{Mode: f.Mode, Content: bytes.Clone(f.Content)}, ok
}
