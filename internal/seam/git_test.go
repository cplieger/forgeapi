package seam

import (
	"crypto/fips140"
	"flag"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// The ids below are git's own: `git write-tree` and `git ls-tree` over the
// same files in a scratch repository, git 2 with core.fileMode on.
func TestATreeNamesItsObjectsAsGitDoes(t *testing.T) {
	tree := NewTree(map[string]File{
		"README.md":   {Content: []byte("readme\n")},
		"bin/run":     {Mode: "100755", Content: []byte("#!/bin/sh\n")},
		"a-b":         {Content: []byte("x")},
		"a.txt":       {Mode: "100644", Content: []byte("hello")},
		"a/inner.txt": {Content: []byte("inner")},
		"a0":          {Content: []byte("zero")},
		"link":        {Mode: "120000", Content: []byte("a.txt")},
		"vendor/lib":  {Mode: "160000", Content: []byte("1F0E7B3C9A5D84620EF1C3B7A6D5948E2F0B1C3D")},
	})
	if tree.Root != "b97d44042919ebf78738d05fbdd76c21dfc9669d" {
		t.Errorf("Root = %s, want git's b97d44042919ebf78738d05fbdd76c21dfc9669d", tree.Root)
	}
	root, ok := tree.Entries("B97D44042919EBF78738D05FBDD76C21DFC9669D")
	want := []Entry{
		{Name: "README.md", Mode: "100644", Type: "blob", ID: "8178c76d627cade75005b40711b92f4177bc6cfc", Size: 7},
		{Name: "a-b", Mode: "100644", Type: "blob", ID: "c1b0730e0133447badcfd47fd144e254807b06e1", Size: 1},
		{Name: "a.txt", Mode: "100644", Type: "blob", ID: "b6fc4c620b67d95f953a5c1c1230aaab5db5a1b0", Size: 5},
		{Name: "a", Mode: "040000", Type: "tree", ID: "219f68b0f53109cc1d8a726fd191d97fb7d29c50"},
		{Name: "a0", Mode: "100644", Type: "blob", ID: "1ed3c7a0feabb53ef171220aead75e806a350c46", Size: 4},
		{Name: "bin", Mode: "040000", Type: "tree", ID: "6f2c44ec570e49318e3d2f293795575fcf8c1f01"},
		{Name: "link", Mode: "120000", Type: "blob", ID: "8d14cbf983b3fad683171c9418998d9f68340823", Size: 5},
		{Name: "vendor", Mode: "040000", Type: "tree", ID: "3c3755cbf7e5d19f49c801ca6b0b3fdf21c65f77"},
	}
	if !ok || !slices.Equal(root, want) {
		t.Errorf("Entries(root, upper case) = %v, %v, want git's order and ids %v", root, ok, want)
	}
	if lib, ok := tree.Entries("3c3755cbf7e5d19f49c801ca6b0b3fdf21c65f77"); !ok ||
		!slices.Equal(lib, []Entry{{Name: "lib", Mode: "160000", Type: "commit", ID: "1f0e7b3c9a5d84620ef1c3b7a6d5948e2f0b1c3d"}}) {
		t.Errorf("Entries(vendor) = %v, %v, want the submodule at its pinned id, lower case", lib, ok)
	}
	for path, id := range map[string]string{"": tree.Root, "a": "219f68b0f53109cc1d8a726fd191d97fb7d29c50", "bin": "6f2c44ec570e49318e3d2f293795575fcf8c1f01"} {
		if got, ok := tree.Dir(path); !ok || got != id {
			t.Errorf("Dir(%q) = %s, %v, want %s", path, got, ok, id)
		}
	}
	for _, path := range []string{"a.txt", "a/", "/a", "nope"} {
		if got, ok := tree.Dir(path); ok {
			t.Errorf("Dir(%q) = %s, want no directory", path, got)
		}
	}
	if b, ok := tree.Blob("6B83A3B8C2F9D4F274E2ED33E159DDD32108F5A8"); !ok || string(b) != "inner" {
		t.Errorf("Blob(a/inner.txt's id) = %q, %v, want its content", b, ok)
	}
	if b, ok := tree.Blob(tree.Root); ok {
		t.Errorf("Blob(a tree's id) = %q, want no blob", b)
	}
	if f, ok := tree.File("bin/run"); !ok || f.Mode != "100755" || string(f.Content) != "#!/bin/sh\n" {
		t.Errorf("File(bin/run) = %+v, %v, want the executable", f, ok)
	}
	if f, ok := tree.File("README.md"); !ok || f.Mode != "100644" {
		t.Errorf("File(README.md) = %+v, %v, want an empty mode read as a regular file", f, ok)
	}
	if f, ok := tree.File("a"); ok {
		t.Errorf("File(a directory) = %+v, want no file", f)
	}
}

func TestATreeOfNoFilesIsGitsEmptyTree(t *testing.T) {
	tree := NewTree(nil)
	if entries, ok := tree.Entries(tree.Root); tree.Root != "4b825dc642cb6eb9a060e54bf8d69288fbee4904" || !ok || len(entries) != 0 {
		t.Errorf("NewTree(nil) = root %s with %v, %v, want git's empty tree", tree.Root, entries, ok)
	}
}

func TestATreeKeepsNoAliasOfItsSeed(t *testing.T) {
	content := []byte("hello")
	tree := NewTree(map[string]File{"a.txt": {Content: content}})
	content[0] = 'j'
	got, _ := tree.File("a.txt")
	got.Content[1] = 'a'
	if b, _ := tree.Blob("b6fc4c620b67d95f953a5c1c1230aaab5db5a1b0"); string(b) != "hello" {
		t.Errorf("Blob after the seed and an answer changed = %q, want hello", b)
	}
	if f, _ := tree.File("a.txt"); string(f.Content) != "hello" {
		t.Errorf("File after the seed and an answer changed = %q, want hello", f.Content)
	}
	blob, _ := tree.Blob("b6fc4c620b67d95f953a5c1c1230aaab5db5a1b0")
	blob[0] = 'j'
	entries, _ := tree.Entries(tree.Root)
	entries[0].Name = "b.txt"
	if b, _ := tree.Blob("b6fc4c620b67d95f953a5c1c1230aaab5db5a1b0"); string(b) != "hello" {
		t.Errorf("Blob after an earlier answer changed = %q, want hello", b)
	}
	if e, _ := tree.Entries(tree.Root); e[0].Name != "a.txt" {
		t.Errorf("Entries after an earlier answer changed = %v, want a.txt", e)
	}
}

func TestATreeRefusesASeedNoRepositoryHolds(t *testing.T) {
	for name, files := range map[string]map[string]File{
		"empty path":           {"": {}},
		"empty component":      {"a//b": {}},
		"leading slash":        {"/a": {}},
		"trailing slash":       {"a/": {}},
		"dot component":        {"a/./b": {}},
		"dot dot component":    {"a/../b": {}},
		"NUL in a name":        {"a\x00b": {}},
		"file and directory":   {"a": {}, "a/b": {}},
		"directory and file":   {"a/b/c": {}, "a/b": {}},
		"unlisted mode":        {"a": {Mode: "100664"}},
		"tree mode":            {"a": {Mode: "040000"}},
		"submodule without id": {"a": {Mode: "160000", Content: []byte("main")}},
	} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Errorf("NewTree(%v) did not panic", files)
				}
			}()
			NewTree(files)
		})
	}
}

const fipsChild = "fips140-only-child"

// Go's FIPS 140-only mode refuses SHA-1, so a fake that seeds no files
// names its one tree without hashing, and one that seeds files panics. A
// build Go cannot run in that mode panics at init, naming why, and the
// parent skips it.
func TestATreeOfNoFilesHashesNothing(t *testing.T) {
	if slices.Contains(flag.Args(), fipsChild) {
		if !fips140.Enforced() {
			t.Fatal("Setup: the child runs outside FIPS 140-only mode")
		}
		if tree := NewTree(nil); tree.Root != "4b825dc642cb6eb9a060e54bf8d69288fbee4904" {
			t.Errorf("NewTree(nil) in FIPS 140-only mode = root %s, want git's empty tree", tree.Root)
		}
		defer func() {
			if recover() == nil {
				t.Error("NewTree with a file in FIPS 140-only mode did not panic")
			}
		}()
		NewTree(map[string]File{"a": {}})
		return
	}
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestATreeOfNoFilesHashesNothing$", "-test.count=1", "-test.v", "--", fipsChild)
	cmd.Env = append(os.Environ(), "GODEBUG=fips140=only")
	out, err := cmd.CombinedOutput()
	if _, why, ok := strings.Cut(string(out), "panic: fips140: FIPS 140-3 mode is "); ok && err != nil {
		why, _, _ = strings.Cut(why, "\n")
		t.Skip("this build cannot run FIPS 140-3 mode: it is " + why)
	}
	if err != nil || !strings.Contains(string(out), "--- PASS: TestATreeOfNoFilesHashesNothing") {
		t.Errorf("the FIPS 140-only run = %v:\n%s", err, out)
	}
}
