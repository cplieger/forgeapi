package forgeapi

import (
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// Expected values are both products' repository API (routers/api/v1/repo
// tree.go GetTree, file.go GetRawFile): a tree page answers its id, its
// entries by name with mode, type, size and id, its page and the whole
// tree's total_count, paged at per_page up to the instance's
// default_git_trees_per_page; a commit answer names its root tree, which
// [TestGiteaRepositoryReadsWalkFromTheRootTreeTheCommitNames] reads per
// product; the raw route answers the bytes stored at a path at ref. The blob
// ids are git hash-object's, as the GitHub file tests write them.

const (
	gtAt      = "GET /api/v1/repos/" + giteaTestSelector + "/"
	gtResolve = gtAt + "git/commits/main?files=false&stat=false&verification=false"
	gtRoot    = gtAt + "git/trees/" + filesRoot + "?page=1&per_page=1000"
	gtDocs    = gtAt + "git/trees/" + filesDocs + "?page=1&per_page=1000"
	gtDocsDir = gtAt + "git/trees/" + filesDocs + "?page=1&per_page=100"
	gtRaw     = gtAt + "raw/docs/a.txt?ref=" + filesCommit
)

// giteaTestTreesPerPage is the products' shipped default_git_trees_per_page
// (modules/setting/api.go), which every connection here holds.
const giteaTestTreesPerPage = 1000

func giteaTargetHarness(t *testing.T, replies map[string]giteaReply, opts ...Option) *giteaHarness {
	t.Helper()
	in := giteaNewInstance()
	in.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		target := r.Method + " " + r.RequestURI
		in.mu.Lock()
		in.requests = append(in.requests, target)
		in.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		reply, ok := replies[target]
		switch {
		case !ok:
			w.WriteHeader(http.StatusInternalServerError)
			return
		case reply.location != "":
			http.Redirect(w, r, reply.location, http.StatusMovedPermanently)
			return
		}
		maps.Copy(w.Header(), reply.header)
		if reply.status != 0 {
			w.WriteHeader(reply.status)
		}
		githubWrite(t, w, reply.body)
	}))
	t.Cleanup(in.server.Close)
	h := giteaNewHarnessOver(t, in, time.Now, opts...)
	h.driver.treesPerPage = giteaTestTreesPerPage
	return h
}

// gtRow is one tree entry a Gitea tree page answers.
type gtRow struct {
	id, name, mode string
	size           int
}

func gtEntry(row gtRow) string {
	kind := map[string]string{"040000": "tree", "160000": "commit", "120000": "symlink"}[row.mode]
	if kind == "" {
		kind = "blob"
	}
	return `{"path":"` + row.name + `","mode":"` + row.mode + `","type":"` + kind + `","size":` + strconv.Itoa(row.size) + `,"sha":"` + row.id + `"}`
}

// gtTreePage is a tree page's number and the tree's stated entry count.
type gtTreePage struct{ page, total int }

func gtTree(sha string, at gtTreePage, entries ...string) giteaReply {
	return giteaReply{body: `{"sha":"` + sha + `","tree":[` + strings.Join(entries, ",") + `],"truncated":false,"page":` + strconv.Itoa(at.page) + `,"total_count":` + strconv.Itoa(at.total) + `}`}
}

func giteaFiles() map[string]giteaReply {
	return map[string]giteaReply{
		gtResolve: {body: `{"sha":"` + filesCommit + `","commit":{"tree":{"sha":"` + filesRoot + `"}},"parents":[]}`},
		gtRoot: gtTree(filesRoot, gtTreePage{page: 1, total: 4}, gtEntry(gtRow{id: filesBlob, name: "top.txt", mode: "100644", size: 5}), gtEntry(gtRow{id: filesDocs, name: "docs", mode: "040000", size: 0}),
			gtEntry(gtRow{id: filesLink, name: "link", mode: "120000", size: 6}), gtEntry(gtRow{id: filesPinned, name: "sub", mode: "160000", size: 0})),
		gtDocs: gtTree(filesDocs, gtTreePage{page: 1, total: 3}, gtEntry(gtRow{id: filesBlob, name: "a.txt", mode: "100644", size: 5}), gtEntry(gtRow{id: filesScript, name: "run.sh", mode: "100755", size: 0}),
			gtEntry(gtRow{id: filesImages, name: "img", mode: "040000", size: 0})),
		gtRaw: {body: "hello"},
		gtDocsDir: gtTree(filesDocs, gtTreePage{page: 1, total: 3}, gtEntry(gtRow{id: filesBlob, name: "a.txt", mode: "100644", size: 5}), gtEntry(gtRow{id: filesScript, name: "run.sh", mode: "100755", size: 0}),
			gtEntry(gtRow{id: filesImages, name: "img", mode: "040000", size: 0})),
		gtAt + "raw/docs/run.sh?ref=" + filesCommit: {body: ""},
		gtAt + "raw/top.txt?ref=" + filesCommit:     {body: "hello"},
	}
}

func TestGiteaReadFileReadsTheBlobItsPathNames(t *testing.T) {
	for _, test := range []struct {
		path, sha, content string
		walk               []string
	}{
		{"docs/a.txt", filesBlob, "hello", []string{gtResolve, gtRoot, gtDocs, gtRaw}},
		{"docs/run.sh", filesScript, "", []string{gtResolve, gtRoot, gtDocs, gtAt + "raw/docs/run.sh?ref=" + filesCommit}},
		{"top.txt", filesBlob, "hello", []string{gtResolve, gtRoot, gtAt + "raw/top.txt?ref=" + filesCommit}},
	} {
		t.Run(test.path, func(t *testing.T) {
			h := giteaTargetHarness(t, giteaFiles())
			got, err := h.driver.readFile(t.Context(), giteaTestRef(), TreePath{Ref: "main", Path: test.path})
			if err != nil || got.Path != test.path || got.Ref != "main" || got.SHA != test.sha || got.Size != int64(len(test.content)) || string(got.Content) != test.content {
				t.Errorf("readFile(%s) = (%+v, %v), want %q, blob %s", test.path, got, err, test.content, test.sha)
			}
			if sent := h.instance.arrived(); !slices.Equal(sent, test.walk) {
				t.Errorf("readFile(%s) sent %v, want %v: the resolve, one tree per component from the commit, the raw read at the commit", test.path, sent, test.walk)
			}
		})
	}
}

// The products name a commit's root tree two ways (gitea-src v28.0.0 and
// v1.27.3, forgejo-src v17.0.3: services/convert/git_commit.go ToCommit,
// services/repository/files/tree.go GetTreeBySHA): Gitea from 28 names the
// tree's own id and answers a commit's id with it, where Forgejo and earlier
// Gitea name the commit's id, which their tree route echoes.
func TestGiteaRepositoryReadsWalkFromTheRootTreeTheCommitNames(t *testing.T) {
	rows := []string{
		gtEntry(gtRow{id: filesBlob, name: "top.txt", mode: "100644", size: 5}), gtEntry(gtRow{id: filesDocs, name: "docs", mode: "040000", size: 0}),
		gtEntry(gtRow{id: filesLink, name: "link", mode: "120000", size: 6}), gtEntry(gtRow{id: filesPinned, name: "sub", mode: "160000", size: 0}),
	}
	want := []DirEntry{
		{Name: "top.txt", Path: "top.txt", SHA: filesBlob, Kind: EntryFile, Size: 5},
		{Name: "docs", Path: "docs", SHA: filesDocs, Kind: EntryDir, Size: CountUnknown},
		{Name: "link", Path: "link", SHA: filesLink, Kind: EntrySymlink, Size: 6},
		{Name: "sub", Path: "sub", SHA: filesPinned, Kind: EntrySubmodule, Size: CountUnknown},
	}
	for _, test := range []struct{ name, root string }{{"gitea_28_and_later", filesRoot}, {"forgejo_and_earlier_gitea", filesCommit}} {
		t.Run(test.name, func(t *testing.T) {
			replies := giteaFiles()
			replies[gtResolve] = giteaReply{body: `{"sha":"` + filesCommit + `","commit":{"tree":{"sha":"` + test.root + `"}},"parents":[]}`}
			for _, size := range []string{"1000", "100"} {
				for _, asked := range []string{filesCommit, test.root} {
					replies[gtAt+"git/trees/"+asked+"?page=1&per_page="+size] = gtTree(test.root, gtTreePage{page: 1, total: 4}, rows...)
				}
			}
			h := giteaTargetHarness(t, replies)
			t.Run("read_file", func(t *testing.T) {
				before := len(h.instance.arrived())
				got, err := h.client.ReadFile(t.Context(), giteaTestRef(), TreePath{Ref: "main", Path: "docs/a.txt"})
				if err != nil || string(got.Content) != "hello" || got.SHA != filesBlob {
					t.Errorf("ReadFile(docs/a.txt) = (%+v, %v), want hello, blob %s", got, err, filesBlob)
				}
				walk := gtAt + "git/trees/" + test.root + "?page=1&per_page=1000"
				if sent, want := h.instance.arrived()[before:], []string{gtResolve, walk, gtDocs, gtRaw}; !slices.Equal(sent, want) {
					t.Errorf("ReadFile sent %v, want %v", sent, want)
				}
			})
			t.Run("list_root", func(t *testing.T) {
				before := len(h.instance.arrived())
				page, err := h.client.ListDir(t.Context(), giteaTestRef(), TreePath{Ref: "main"})
				if err != nil || !slices.Equal(page.Items, want) || page.Next != "" || page.Total == nil || *page.Total != 4 {
					t.Errorf("ListDir(the root) = (%+v, %v), want %+v, total 4", page, err, want)
				}
				listing := gtAt + "git/trees/" + test.root + "?page=1&per_page=100"
				if sent, want := h.instance.arrived()[before:], []string{gtResolve, listing}; !slices.Equal(sent, want) {
					t.Errorf("ListDir(the root) sent %v, want %v", sent, want)
				}
			})
		})
	}
}

// A root continuation minted while an instance named a commit's id as its
// root tree, resumed once it names the tree's own id, as an upgrade to Gitea
// 28 does.
func TestGiteaListDirRestartsAContinuationWhoseTreeTheForgeRenamed(t *testing.T) {
	first := gtAt + "git/trees/" + filesCommit + "?page=1&per_page=2"
	second := gtAt + "git/trees/" + filesCommit + "?page=2&per_page=2"
	rows := gtEntry(gtRow{id: filesLink, name: "link", mode: "120000", size: 6}) + "," + gtEntry(gtRow{id: filesPinned, name: "sub", mode: "160000", size: 0})
	for _, test := range []struct{ name, id, code string }{
		{"renamed", `"sha":"` + filesRoot + `",`, CodeCursorInvalid},
		{"no_tree_id", ``, CodeAnswerMismatch},
		{"short_tree_id", `"sha":"1b2c3d4",`, CodeAnswerMismatch},
		{"tree_id_of_the_other_width", `"sha":"` + sha256Root + `",`, CodeAnswerMismatch},
		{"upper_case_tree_id", `"sha":"` + strings.ToUpper(filesRoot) + `",`, CodeAnswerMismatch},
		{"all_zero_tree_id", `"sha":"` + strings.Repeat("0", 40) + `",`, CodeAnswerMismatch},
	} {
		t.Run(test.name, func(t *testing.T) {
			replies := giteaFiles()
			replies[gtResolve] = giteaReply{body: `{"sha":"` + filesCommit + `","commit":{"tree":{"sha":"` + filesCommit + `"}},"parents":[]}`}
			replies[first] = gtTree(filesCommit, gtTreePage{page: 1, total: 4}, gtEntry(gtRow{id: filesBlob, name: "top.txt", mode: "100644", size: 5}), gtEntry(gtRow{id: filesDocs, name: "docs", mode: "040000", size: 0}))
			replies[second] = giteaReply{body: `{` + test.id + `"tree":[` + rows + `],"truncated":false,"page":2,"total_count":4}`}
			h := giteaTargetHarness(t, replies)
			page, err := h.client.ListDir(t.Context(), giteaTestRef(), TreePath{Ref: "main"}, WithPageBound(2))
			if err != nil || page.Next == "" {
				t.Fatalf("Setup: the root's first page = (%+v, %v), want a continuation", page, err)
			}
			before := len(h.instance.arrived())
			_, err = h.client.ListDir(t.Context(), giteaTestRef(), TreePath{Ref: "main"}, WithPageBound(2), WithAfter(page.Next))
			if fe := asError(t, err); fe.Code != test.code || fe.Op != "ListDir" || fe.Status != http.StatusOK {
				t.Errorf("ListDir(the root) resumed under the commit's id = %v (op %q, status %d), want %s on the answered page", err, fe.Op, fe.Status, test.code)
			}
			if sent := h.instance.arrived()[before:]; !slices.Equal(sent, []string{second}) {
				t.Errorf("ListDir(the root) resumed sent %v, want the pinned page alone", sent)
			}
		})
	}
}

func TestGiteaRepositoryReadsRefuseACommitNamingNoRootTreeOfItsWidth(t *testing.T) {
	reads := []struct {
		name string
		read func(t *testing.T, h *giteaHarness) error
	}{
		{"read_file", func(t *testing.T, h *giteaHarness) error {
			_, err := h.client.ReadFile(t.Context(), giteaTestRef(), TreePath{Ref: "main", Path: "docs/a.txt"})
			return err
		}},
		{"list_path", func(t *testing.T, h *giteaHarness) error {
			_, err := h.client.ListDir(t.Context(), giteaTestRef(), TreePath{Ref: "main", Path: "docs"})
			return err
		}},
		{"list_root", func(t *testing.T, h *giteaHarness) error {
			_, err := h.client.ListDir(t.Context(), giteaTestRef(), TreePath{Ref: "main"})
			return err
		}},
	}
	for _, test := range []struct{ name, tree string }{
		{"no_tree", ``},
		{"no_tree_id", `,"commit":{"tree":{}}`},
		{"short_tree_id", `,"commit":{"tree":{"sha":"1b2c3d4"}}`},
		{"upper_case_tree_id", `,"commit":{"tree":{"sha":"` + strings.ToUpper(filesRoot) + `"}}`},
		{"all_zero_tree_id", `,"commit":{"tree":{"sha":"` + strings.Repeat("0", 40) + `"}}`},
		{"tree_id_of_the_other_width", `,"commit":{"tree":{"sha":"` + sha256Root + `"}}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			for _, read := range reads {
				t.Run(read.name, func(t *testing.T) {
					replies := giteaFiles()
					replies[gtResolve] = giteaReply{body: `{"sha":"` + filesCommit + `"` + test.tree + `,"parents":[]}`}
					h := giteaTargetHarness(t, replies)
					err := read.read(t, h)
					if fe := asError(t, err); fe.Code != CodeAnswerMismatch || fe.Kind != KindUpstream || !strings.Contains(fe.Message, "naming no root tree of its own id width") {
						t.Errorf("%s = %v, want %s, %v, naming the commit's root tree", read.name, err, CodeAnswerMismatch, KindUpstream)
					}
					if sent := h.instance.arrived(); !slices.Equal(sent, []string{gtResolve}) {
						t.Errorf("%s sent %v, want the resolve alone", read.name, sent)
					}
				})
			}
		})
	}
}

func TestGiteaReadFileRefusesAPathThatIsNoRegularFile(t *testing.T) {
	for _, test := range []struct {
		path, code string
		kind       ErrorKind
		walk       []string
	}{
		{"docs", CodePathKindRefused, KindUnknown, []string{gtResolve, gtRoot}},
		{"link", CodePathKindRefused, KindUnknown, []string{gtResolve, gtRoot}},
		{"sub", CodePathKindRefused, KindUnknown, []string{gtResolve, gtRoot}},
		{"link/x", CodePathKindRefused, KindUnknown, []string{gtResolve, gtRoot}},
		{"docs/a.txt/x", CodePathKindRefused, KindUnknown, []string{gtResolve, gtRoot, gtDocs}},
		{"docs/img", CodePathKindRefused, KindUnknown, []string{gtResolve, gtRoot, gtDocs}},
		{"docs/missing", "", KindNotFound, []string{gtResolve, gtRoot, gtDocs}},
		{"missing/a.txt", "", KindNotFound, []string{gtResolve, gtRoot}},
	} {
		t.Run(test.path, func(t *testing.T) {
			h := giteaTargetHarness(t, giteaFiles())
			_, err := h.driver.readFile(t.Context(), giteaTestRef(), TreePath{Ref: "main", Path: test.path})
			if fe := asError(t, err); fe.Code != test.code || fe.Kind != test.kind {
				t.Errorf("readFile(%s) = %v (code %q, kind %v), want code %q, kind %v", test.path, err, fe.Code, fe.Kind, test.code, test.kind)
			}
			if position := len(test.walk) - 1; test.kind == KindNotFound && !strings.Contains(asError(t, err).Message, fmt.Sprintf("path component %d is not in its tree", position)) {
				t.Errorf("readFile(%s) = %v, want the message to name path component %d", test.path, err, position)
			}
			if sent := h.instance.arrived(); !slices.Equal(sent, test.walk) {
				t.Errorf("readFile(%s) sent %v, want %v and no raw read", test.path, sent, test.walk)
			}
		})
	}
}

func TestGiteaRepoReadsRefuseTheirInputsBeforeAnyRequest(t *testing.T) {
	for _, test := range []struct {
		name, ref, path, code string
		// list is ListDir's code, none where ListDir takes the input or the
		// row holds a read option.
		list string
		opts []ReadOption
	}{
		{"zero", "", "", CodeRequestInvalid, CodeRefInvalid, nil},
		{"empty_path", "main", "", CodeRequestInvalid, "", nil},
		{"root_spelled_dot", "main", ".", CodeRequestInvalid, CodeRequestInvalid, nil},
		{"root_spelled_slash", "main", "/", CodeRequestInvalid, CodeRequestInvalid, nil},
		{"parent_segment", "main", "docs/../a.txt", CodeRequestInvalid, CodeRequestInvalid, nil},
		{"ref", "../main", "docs/a.txt", CodeRefInvalid, CodeRefInvalid, nil},
		{"zero_cap", "main", "docs/a.txt", CodeRequestInvalid, "", []ReadOption{WithMaxBytes(0)}},
		{"reviews", "main", "docs/a.txt", CodeRequestInvalid, "", []ReadOption{WithReviews(true)}},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := giteaTargetHarness(t, giteaFiles())
			_, err := h.client.ReadFile(t.Context(), giteaTestRef(), TreePath{Ref: test.ref, Path: test.path}, test.opts...)
			if fe := asError(t, err); fe.Code != test.code {
				t.Errorf("ReadFile = %v, want %s", err, test.code)
			}
			if sent := h.instance.arrived(); len(sent) != 0 {
				t.Errorf("ReadFile sent %v, want nothing", sent)
			}
			if test.list == "" {
				return
			}
			_, err = h.client.ListDir(t.Context(), giteaTestRef(), TreePath{Ref: test.ref, Path: test.path})
			if fe := asError(t, err); fe.Code != test.list || len(h.instance.arrived()) != 0 {
				t.Errorf("ListDir = %v after %v, want %s with nothing sent", err, h.instance.arrived(), test.list)
			}
		})
	}
}

// pagedGiteaDocs is giteaFiles with docs' tree in two pages of two at a
// tree page size of 2, a.txt on the second; truncated stays true on the
// last page, as Forgejo answers it.
func pagedGiteaDocs() map[string]giteaReply {
	replies := giteaFiles()
	for at, reply := range replies {
		if strings.Contains(at, "per_page=1000") {
			delete(replies, at)
			replies[strings.Replace(at, "per_page=1000", "per_page=2", 1)] = reply
		}
	}
	replies[gtAt+"git/trees/"+filesRoot+"?page=1&per_page=2"] = gtTree(filesRoot, gtTreePage{page: 1, total: 2}, gtEntry(gtRow{id: filesBlob, name: "top.txt", mode: "100644", size: 5}), gtEntry(gtRow{id: filesDocs, name: "docs", mode: "040000", size: 0}))
	replies[gtAt+"git/trees/"+filesDocs+"?page=1&per_page=2"] = gtTree(filesDocs, gtTreePage{page: 1, total: 3}, gtEntry(gtRow{id: filesScript, name: "run.sh", mode: "100755", size: 0}), gtEntry(gtRow{id: filesImages, name: "img", mode: "040000", size: 0}))
	last := gtTree(filesDocs, gtTreePage{page: 2, total: 3}, gtEntry(gtRow{id: filesBlob, name: "a.txt", mode: "100644", size: 5}))
	last.body = strings.Replace(last.body, `"truncated":false`, `"truncated":true`, 1)
	replies[gtAt+"git/trees/"+filesDocs+"?page=2&per_page=2"] = last
	return replies
}

func TestGiteaReadFileFindsAnEntryOnALaterPageWithinTheBudget(t *testing.T) {
	root, docs, docsTwo := gtAt+"git/trees/"+filesRoot+"?page=1&per_page=2", gtAt+"git/trees/"+filesDocs+"?page=1&per_page=2", gtAt+"git/trees/"+filesDocs+"?page=2&per_page=2"
	h := giteaTargetHarness(t, pagedGiteaDocs())
	h.driver.named(true)
	h.driver.treesPerPage = 2
	got, err := h.driver.readFile(t.Context(), giteaTestRef(), TreePath{Ref: "main", Path: "docs/a.txt"})
	if err != nil || string(got.Content) != "hello" {
		t.Errorf("readFile(docs/a.txt) on docs' second page = (%+v, %v), want hello", got, err)
	}
	if sent, want := h.instance.arrived(), []string{gtResolve, root, docs, docsTwo, gtRaw}; !slices.Equal(sent, want) {
		t.Errorf("readFile sent %v, want %v: the second page while the total is not covered", sent, want)
	}
	for _, test := range []struct {
		name  string
		reply giteaReply
	}{
		{"another_count", gtTree(filesDocs, gtTreePage{page: 2, total: 4}, gtEntry(gtRow{id: filesBlob, name: "a.txt", mode: "100644", size: 5}), gtEntry(gtRow{id: filesScript, name: "b.txt", mode: "100644", size: 0}))},
		{"another_page", gtTree(filesDocs, gtTreePage{page: 1, total: 3}, gtEntry(gtRow{id: filesBlob, name: "a.txt", mode: "100644", size: 5}))},
	} {
		replies := pagedGiteaDocs()
		replies[docsTwo] = test.reply
		h := giteaTargetHarness(t, replies)
		h.driver.treesPerPage = 2
		if _, err := h.driver.readFile(t.Context(), giteaTestRef(), TreePath{Ref: "main", Path: "docs/a.txt"}); asError(t, err).Code != CodeAnswerMismatch {
			t.Errorf("readFile through a second page of %s = %v, want %s", test.name, err, CodeAnswerMismatch)
		}
		if sent, want := h.instance.arrived(), []string{gtResolve, root, docs, docsTwo}; !slices.Equal(sent, want) {
			t.Errorf("readFile through a second page of %s sent %v, want %v", test.name, sent, want)
		}
	}
	h = giteaTargetHarness(t, pagedGiteaDocs())
	h.driver.treesPerPage = 2
	if _, err := h.driver.readFile(t.Context(), giteaTestRef(), TreePath{Ref: "main", Path: "docs/missing"}); asError(t, err).Kind != KindNotFound {
		t.Errorf("readFile(docs/missing) = %v, want %v once the total is covered", err, KindNotFound)
	}
	if sent, want := h.instance.arrived(), []string{gtResolve, root, docs, docsTwo}; !slices.Equal(sent, want) {
		t.Errorf("readFile sent %v, want %v, ending where the last page's truncated flag would not", sent, want)
	}
	for _, test := range []struct {
		name  string
		pages int
		walk  []string
	}{
		{"one_page", 1, []string{gtResolve, root, docs}},
		{"no_page", 0, []string{gtResolve}},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := giteaTargetHarness(t, pagedGiteaDocs(), WithListPages(test.pages))
			h.driver.treesPerPage = 2
			if test.pages == 0 {
				h.driver.treesPerPage = 0
			}
			_, err := h.driver.readFile(t.Context(), giteaTestRef(), TreePath{Ref: "main", Path: "docs/a.txt"})
			if fe := asError(t, err); fe.Code != CodeListIncomplete || fe.Kind != KindUpstream || fe.Retryable || fe.Status != 0 {
				t.Errorf("readFile under WithListPages(%d) = %v, want %s, upstream, not retryable, no status", test.pages, err, CodeListIncomplete)
			}
			if sent := h.instance.arrived(); !slices.Equal(sent, test.walk) {
				t.Errorf("readFile under WithListPages(%d) sent %v, want %v", test.pages, sent, test.walk)
			}
		})
	}
}

func TestGiteaReadFileRefusesAnAnswerItCannotTrust(t *testing.T) {
	const (
		badEntry = "a tree entry no read may hand out"
		count    = "without its entry count"
		number   = "without its page number, or another page"
		held     = "holding other than the entries"
	)
	docs := func(entries ...string) giteaReply {
		return gtTree(filesDocs, gtTreePage{page: 1, total: len(entries)}, entries...)
	}
	a := gtEntry(gtRow{id: filesBlob, name: "a.txt", mode: "100644", size: 5})
	for _, test := range []struct {
		name  string
		reply giteaReply
		says  string
	}{
		{"short_entry_id", docs(gtEntry(gtRow{id: "b6fc4c6", name: "a.txt", mode: "100644", size: 5})), badEntry},
		{"id_of_the_other_width", docs(gtEntry(gtRow{id: sha256Blob, name: "a.txt", mode: "100644", size: 5})), badEntry},
		{"all_zero_id", docs(gtEntry(gtRow{id: strings.Repeat("0", 40), name: "a.txt", mode: "100644", size: 5})), badEntry},
		{"no_mode", docs(gtEntry(gtRow{id: filesBlob, name: "a.txt", mode: "", size: 5})), badEntry},
		{"mode_not_octal", docs(gtEntry(gtRow{id: filesBlob, name: "a.txt", mode: "10064x", size: 5})), badEntry},
		{"name_with_separator", docs(gtEntry(gtRow{id: filesBlob, name: "x/a.txt", mode: "100644", size: 5})), badEntry},
		{"dot_dot_name", docs(gtEntry(gtRow{id: filesBlob, name: "..", mode: "100644", size: 5})), badEntry},
		{"negative_size", docs(gtEntry(gtRow{id: filesBlob, name: "a.txt", mode: "100644", size: -1})), badEntry},
		{"duplicate_name", docs(a, gtEntry(gtRow{id: filesScript, name: "a.txt", mode: "100755", size: 0})), badEntry},
		{"another_tree", gtTree(filesImages, gtTreePage{page: 1, total: 1}, a), "another tree than the one asked for"},
		{"no_entry_count", giteaReply{body: `{"sha":"` + filesDocs + `","tree":[` + a + `],"page":1}`}, count},
		{"no_page", giteaReply{body: `{"sha":"` + filesDocs + `","tree":[` + a + `],"total_count":1}`}, number},
		{"another_page", gtTree(filesDocs, gtTreePage{page: 2, total: 1}, a), number},
		{"no_entry_list", giteaReply{body: `{"sha":"` + filesDocs + `","tree":null,"page":1,"total_count":1}`}, held},
		{"more_entries_than_counted", gtTree(filesDocs, gtTreePage{page: 1, total: 1}, a, gtEntry(gtRow{id: filesScript, name: "run.sh", mode: "100755", size: 0})), held},
		{"fewer_entries_than_counted", gtTree(filesDocs, gtTreePage{page: 1, total: 2}, gtEntry(gtRow{id: filesScript, name: "run.sh", mode: "100755", size: 0})), held},
	} {
		t.Run(test.name, func(t *testing.T) {
			replies := giteaFiles()
			replies[gtDocs] = test.reply
			h := giteaTargetHarness(t, replies)
			_, err := h.driver.readFile(t.Context(), giteaTestRef(), TreePath{Ref: "main", Path: "docs/a.txt"})
			if fe := asError(t, err); fe.Code != CodeAnswerMismatch || fe.Kind != KindUpstream || !strings.Contains(fe.Message, test.says) {
				t.Errorf("readFile = %v, want %s, %v, saying %q", err, CodeAnswerMismatch, KindUpstream, test.says)
			}
			if sent, want := h.instance.arrived(), []string{gtResolve, gtRoot, gtDocs}; !slices.Equal(sent, want) {
				t.Errorf("readFile sent %v, want %v, ending at the altered answer", sent, want)
			}
		})
	}
}

func TestGiteaReadFileRefusesATreePageStatingACountBelowZero(t *testing.T) {
	replies := giteaFiles()
	replies[gtDocs] = gtTree(filesDocs, gtTreePage{page: 1, total: -1})
	h := giteaTargetHarness(t, replies)
	_, err := h.driver.readFile(t.Context(), giteaTestRef(), TreePath{Ref: "main", Path: "docs/a.txt"})
	if fe := asError(t, err); fe.Code != CodeValidation || fe.Kind != KindUpstream {
		t.Errorf("readFile on a tree page stating -1 entries = %v, want %s, %v", err, CodeValidation, KindUpstream)
	}
	if sent, want := h.instance.arrived(), []string{gtResolve, gtRoot, gtDocs}; !slices.Equal(sent, want) {
		t.Errorf("readFile sent %v, want %v, ending at the altered answer", sent, want)
	}
}

func TestGiteaReadFileHoldsTheBlobToItsIdAndCap(t *testing.T) {
	for _, test := range []struct {
		name, body, code string
		opts             []ReadOption
	}{
		{"another_blobs_bytes", "hellO", CodeAnswerMismatch, nil},
		{"over_the_cap", "hello", CodeResponseTooLarge, []ReadOption{WithMaxBytes(4)}},
	} {
		t.Run(test.name, func(t *testing.T) {
			replies := giteaFiles()
			replies[gtRaw] = giteaReply{body: test.body}
			h := giteaTargetHarness(t, replies)
			got, err := h.driver.readFile(t.Context(), giteaTestRef(), TreePath{Ref: "main", Path: "docs/a.txt"}, test.opts...)
			if fe := asError(t, err); fe.Code != test.code || got.Content != nil {
				t.Errorf("readFile = (%d bytes, %v), want %s and no bytes", len(got.Content), err, test.code)
			}
			if sent, want := h.instance.arrived(), []string{gtResolve, gtRoot, gtDocs, gtRaw}; !slices.Equal(sent, want) {
				t.Errorf("readFile sent %v, want %v", sent, want)
			}
		})
	}
	h := giteaTargetHarness(t, giteaFiles())
	if got, err := h.driver.readFile(t.Context(), giteaTestRef(), TreePath{Ref: "main", Path: "docs/a.txt"}, WithMaxBytes(5)); err != nil || string(got.Content) != "hello" {
		t.Errorf("readFile at exactly the cap = (%+v, %v), want hello", got, err)
	}
}

// Both products answer a moved repository's old path with a 301 to its new
// path, whose repository one further read names after an answered read; a
// read refused after the hop is the moved refusal naming no new home.
func TestGiteaRepositoryReadsRefuseAMoveMetOnAnyRead(t *testing.T) {
	readFile := func(h *giteaHarness) error {
		_, err := h.driver.readFile(t.Context(), giteaTestRef(), TreePath{Ref: "main", Path: "docs/a.txt"})
		return err
	}
	for _, test := range []struct {
		name, at string
		read     func(h *giteaHarness) error
		before   []string
	}{
		{"resolve_ref", gtResolve, func(h *giteaHarness) error {
			_, err := h.driver.resolveRef(t.Context(), giteaTestRef(), "main")
			return err
		}, nil},
		{"read_file_tree", gtDocs, readFile, []string{gtResolve, gtRoot}},
		{"read_file_raw", gtRaw, readFile, []string{gtResolve, gtRoot, gtDocs}},
		{"list_dir_tree", gtDocsDir, func(h *giteaHarness) error {
			_, err := h.driver.listDir(t.Context(), giteaTestRef(), TreePath{Ref: "main", Path: "docs"})
			return err
		}, []string{gtResolve, gtRoot}},
		{"list_commits_under_a_path", gtCommitsAt(gtList{page: 1, limit: 50, path: "docs"}), func(h *giteaHarness) error {
			_, err := h.driver.listCommits(t.Context(), giteaTestRef(), "main", WithPageBound(2), WithPath("docs"))
			return err
		}, []string{gtResolve}},
	} {
		for _, answered := range []bool{true, false} {
			t.Run(test.name+"/answered_"+strconv.FormatBool(answered), func(t *testing.T) {
				replies := giteaFiles()
				replies[gtCommitsAt(gtList{page: 1, limit: 50, path: "docs"})] = gtCommitRows(gtSpan{total: 1, from: 0, to: 1})
				moved := strings.Replace(test.at, "/repos/"+giteaTestSelector+"/", "/repos/"+giteaMovedSelector+"/", 1)
				replies[moved], replies[test.at] = replies[test.at], giteaReply{location: strings.TrimPrefix(moved, "GET ")}
				if !answered {
					replies[moved] = giteaReply{status: http.StatusNotFound, body: `{"message":"not found"}`}
				}
				replies["GET /api/v1/repos/"+giteaMovedSelector] = giteaReply{body: giteaMovedRow}
				h := giteaTargetHarness(t, replies)
				err := test.read(h)
				fe := asError(t, err)
				want := append(slices.Clone(test.before), test.at, moved)
				switch {
				case fe.Code != CodeRepoRefStale || fe.Kind != KindMoved || fe.Moved == nil:
					t.Errorf("a move met at %s = %v, want %s", test.at, err, CodeRepoRefStale)
				case answered && (fe.Moved.ForgeID != 7 || fe.Moved.To == nil || fe.Moved.To.Ref.Selector != giteaMovedSelector):
					t.Errorf("a move met at %s = move %+v, want forge id 7 and new home %s", test.at, fe.Moved, giteaMovedSelector)
				case !answered && (fe.Moved.ForgeID != 0 || fe.Moved.To != nil):
					t.Errorf("a move met at %s and refused after it = move %+v, want no new home", test.at, fe.Moved)
				}
				if answered {
					want = append(want, "GET /api/v1/repos/"+giteaMovedSelector)
				}
				if sent := h.instance.arrived(); !slices.Equal(sent, want) {
					t.Errorf("sent %v, want %v: the hop, and the new home's read after an answered one", sent, want)
				}
			})
		}
	}
}

func TestGiteaListDirListsADirectorysEntries(t *testing.T) {
	h := giteaTargetHarness(t, giteaFiles())
	page, err := h.driver.listDir(t.Context(), giteaTestRef(), TreePath{Ref: "main", Path: "docs"})
	want := []DirEntry{
		{Name: "a.txt", Path: "docs/a.txt", SHA: filesBlob, Kind: EntryFile, Size: 5},
		{Name: "run.sh", Path: "docs/run.sh", SHA: filesScript, Kind: EntryFile, Size: 0},
		{Name: "img", Path: "docs/img", SHA: filesImages, Kind: EntryDir, Size: CountUnknown},
	}
	if err != nil || !slices.Equal(page.Items, want) || page.Next != "" || page.Partial != nil || page.Total == nil || *page.Total != 3 {
		t.Errorf("listDir(docs) = (%+v, %v), want %+v, complete, total 3", page, err, want)
	}
	if sent, walk := h.instance.arrived(), []string{gtResolve, gtRoot, gtDocsDir}; !slices.Equal(sent, walk) {
		t.Errorf("listDir sent %v, want %v: the resolve, the commit's tree finding docs, docs' own tree at the page bound", sent, walk)
	}
	for _, test := range []struct {
		path, code string
		kind       ErrorKind
		walk       []string
	}{
		{"docs/a.txt", CodePathKindRefused, KindUnknown, []string{gtResolve, gtRoot, gtDocs}},
		{"docs/missing", "", KindNotFound, []string{gtResolve, gtRoot, gtDocs}},
	} {
		h := giteaTargetHarness(t, giteaFiles())
		_, err := h.driver.listDir(t.Context(), giteaTestRef(), TreePath{Ref: "main", Path: test.path})
		if fe := asError(t, err); fe.Code != test.code || fe.Kind != test.kind {
			t.Errorf("listDir(%s) = %v, want code %q, kind %v", test.path, err, test.code, test.kind)
		}
		if test.kind == KindNotFound && !strings.Contains(asError(t, err).Message, "path component 2 is not in its tree") {
			t.Errorf("listDir(%s) = %v, want the message to name path component 2", test.path, err)
		}
		if sent := h.instance.arrived(); !slices.Equal(sent, test.walk) {
			t.Errorf("listDir(%s) sent %v, want %v", test.path, sent, test.walk)
		}
	}
	replies := giteaFiles()
	replies[gtAt+"git/trees/"+filesImages+"?page=1&per_page=100"] = giteaReply{body: `{"sha":"` + filesImages + `","tree":null,"truncated":false,"page":1,"total_count":0}`}
	empty, err := giteaTargetHarness(t, replies).driver.listDir(t.Context(), giteaTestRef(), TreePath{Ref: "main", Path: "docs/img"})
	if err != nil || empty.Items == nil || len(empty.Items) != 0 || empty.Next != "" || empty.Partial != nil || empty.Total == nil || *empty.Total != 0 {
		t.Errorf("listDir of an empty directory = (%+v, %v), want an empty list, complete, total 0", empty, err)
	}
}

func TestGiteaListDirListsTheRootForTheEmptyPath(t *testing.T) {
	first := gtAt + "git/trees/" + filesRoot + "?page=1&per_page=2"
	second := gtAt + "git/trees/" + filesRoot + "?page=2&per_page=2"
	replies := giteaFiles()
	replies[first] = gtTree(filesRoot, gtTreePage{page: 1, total: 4}, gtEntry(gtRow{id: filesBlob, name: "top.txt", mode: "100644", size: 5}), gtEntry(gtRow{id: filesDocs, name: "docs", mode: "040000", size: 0}))
	replies[second] = gtTree(filesRoot, gtTreePage{page: 2, total: 4}, gtEntry(gtRow{id: filesLink, name: "link", mode: "120000", size: 6}), gtEntry(gtRow{id: filesPinned, name: "sub", mode: "160000", size: 0}))
	replies[gtDocsAt(1)] = gtTree(filesDocs, gtTreePage{page: 1, total: 3}, gtEntry(gtRow{id: filesBlob, name: "a.txt", mode: "100644", size: 5}), gtEntry(gtRow{id: filesScript, name: "run.sh", mode: "100755", size: 0}))
	h := giteaTargetHarness(t, replies)
	root := TreePath{Ref: "main"}
	page, err := h.client.ListDir(t.Context(), giteaTestRef(), root, WithPageBound(2))
	want := []DirEntry{
		{Name: "top.txt", Path: "top.txt", SHA: filesBlob, Kind: EntryFile, Size: 5},
		{Name: "docs", Path: "docs", SHA: filesDocs, Kind: EntryDir, Size: CountUnknown},
	}
	if sent := h.instance.arrived(); !slices.Equal(sent, []string{gtResolve, first}) {
		t.Errorf("ListDir(the root) sent %v, want the resolve and the commit's tree at the page bound", sent)
	}
	if err != nil || !slices.Equal(page.Items, want) || page.Next == "" || page.Total == nil || *page.Total != 4 {
		t.Fatalf("listDir(the root) at a bound of 2 = (%+v, %v), want %+v, total 4 and a continuation", page, err, want)
	}
	before := len(h.instance.arrived())
	rest, err := h.client.ListDir(t.Context(), giteaTestRef(), root, WithPageBound(2), WithAfter(page.Next))
	if want := []DirEntry{
		{Name: "link", Path: "link", SHA: filesLink, Kind: EntrySymlink, Size: 6},
		{Name: "sub", Path: "sub", SHA: filesPinned, Kind: EntrySubmodule, Size: CountUnknown},
	}; err != nil || !slices.Equal(rest.Items, want) || rest.Next != "" {
		t.Errorf("the root's second page = (%+v, %v), want %+v and no continuation", rest, err, want)
	}
	if sent := h.instance.arrived()[before:]; !slices.Equal(sent, []string{second}) {
		t.Errorf("the root's second page sent %v, want the pinned tree's second page alone", sent)
	}
	docs, err := h.client.ListDir(t.Context(), giteaTestRef(), TreePath{Ref: "main", Path: "docs"}, WithPageBound(2))
	if err != nil || docs.Next == "" {
		t.Fatalf("listDir(docs) at a bound of 2 = (%+v, %v), want a continuation", docs, err)
	}
	for path, next := range map[string]Cursor{"docs": page.Next, "": docs.Next} {
		before := len(h.instance.arrived())
		_, err := h.client.ListDir(t.Context(), giteaTestRef(), TreePath{Ref: "main", Path: path}, WithPageBound(2), WithAfter(next))
		if fe := asError(t, err); fe.Code != CodeCursorInvalid || len(h.instance.arrived()) != before {
			t.Errorf("ListDir(%q) resumed with the other directory's continuation = %v, want %s with nothing sent", path, err, CodeCursorInvalid)
		}
	}
}

func pagedGiteaDir() map[string]giteaReply {
	replies := giteaFiles()
	replies[gtAt+"git/trees/"+filesRoot+"?page=1&per_page=2"] = gtTree(filesRoot, gtTreePage{page: 1, total: 2}, gtEntry(gtRow{id: filesBlob, name: "top.txt", mode: "100644", size: 5}), gtEntry(gtRow{id: filesDocs, name: "docs", mode: "040000", size: 0}))
	replies[gtDocsAt(1)] = gtTree(filesDocs, gtTreePage{page: 1, total: 7}, gtEntry(gtRow{id: filesBlob, name: "a.txt", mode: "100644", size: 5}), gtEntry(gtRow{id: filesScript, name: "run.sh", mode: "100755", size: 0}))
	replies[gtDocsAt(2)] = gtTree(filesDocs, gtTreePage{page: 2, total: 7}, gtEntry(gtRow{id: filesImages, name: "img", mode: "040000", size: 0}), gtEntry(gtRow{id: filesBlob, name: "b.txt", mode: "100644", size: 5}))
	replies[gtDocsAt(3)] = gtTree(filesDocs, gtTreePage{page: 3, total: 7}, gtEntry(gtRow{id: filesScript, name: "c.txt", mode: "100644", size: 0}), gtEntry(gtRow{id: filesBlob, name: "d.txt", mode: "100644", size: 5}))
	last := gtTree(filesDocs, gtTreePage{page: 4, total: 7}, gtEntry(gtRow{id: filesScript, name: "e.txt", mode: "100644", size: 0}))
	last.body = strings.Replace(last.body, `"truncated":false`, `"truncated":true`, 1)
	replies[gtDocsAt(4)] = last
	return replies
}

func gtDocsAt(n int) string {
	return gtAt + "git/trees/" + filesDocs + "?page=" + strconv.Itoa(n) + "&per_page=2"
}

func TestGiteaListDirPagesUntilTheTotalIsCovered(t *testing.T) {
	root := gtAt + "git/trees/" + filesRoot + "?page=1&per_page=2"
	replies := pagedGiteaDir()
	replies[gtAt+"git/trees/"+filesImages+"?page=2&per_page=2"] = gtTree(filesImages, gtTreePage{page: 2, total: 4}, gtEntry(gtRow{id: filesBlob, name: "a.png", mode: "100644", size: 5}), gtEntry(gtRow{id: filesScript, name: "b.png", mode: "100644", size: 0}))
	h := giteaTargetHarness(t, replies)
	h.driver.treesPerPage = 2
	bound := WithPageBound(3)
	page, err := h.driver.listDir(t.Context(), giteaTestRef(), TreePath{Ref: "main", Path: "docs"}, bound)
	if err != nil || len(page.Items) != 2 || page.Next == "" || page.Total == nil || *page.Total != 7 {
		t.Fatalf("listDir page 1 = (%+v, %v), want two entries, total 7 and a continuation", page, err)
	}
	if sent := h.instance.arrived(); !slices.Equal(sent, []string{gtResolve, root, gtDocsAt(1)}) {
		t.Errorf("page 1 sent %v, want the resolve, the root's page and docs' first page of 2", sent)
	}
	before := len(h.instance.arrived())
	second, err := h.driver.listDir(t.Context(), giteaTestRef(), TreePath{Ref: "main", Path: "docs"}, bound, WithAfter(page.Next))
	if err != nil || len(second.Items) != 2 || second.Items[0].Path != "docs/img" || second.Next == "" || second.Total == nil || *second.Total != 7 {
		t.Errorf("listDir page 2 = (%+v, %v), want docs/img first, total 7 on a page that is not the last, and a continuation", second, err)
	}
	third, err := h.driver.listDir(t.Context(), giteaTestRef(), TreePath{Ref: "main", Path: "docs"}, bound, WithAfter(second.Next))
	if err != nil || len(third.Items) != 2 || third.Next == "" {
		t.Errorf("listDir page 3 = (%+v, %v), want two entries and a continuation", third, err)
	}
	fourth, err := h.driver.listDir(t.Context(), giteaTestRef(), TreePath{Ref: "main", Path: "docs"}, bound, WithAfter(third.Next))
	if err != nil || len(fourth.Items) != 1 || fourth.Items[0].Path != "docs/e.txt" || fourth.Next != "" || fourth.Total == nil || *fourth.Total != 7 {
		t.Errorf("listDir page 4 = (%+v, %v), want docs/e.txt, total 7 and no continuation though truncated is true", fourth, err)
	}
	if sent := h.instance.arrived()[before:]; !slices.Equal(sent, []string{gtDocsAt(2), gtDocsAt(3), gtDocsAt(4)}) {
		t.Errorf("pages 2 to 4 sent %v, want the pinned tree's pages alone", sent)
	}
	mintedAt := func(tree string, fields ...string) Cursor {
		call := h.driver.core.PageCall(transport.CallName{Op: "ListDir", Scope: giteaTestRef().Encode(), Ref: "main", Path: "docs"}, &transport.ListSettings{PageBound: 3})
		return Cursor(call.MintPosition("t.", append([]string{tree}, fields...)...))
	}
	type treeCursor struct {
		tree              string
		page, size, total int
	}
	minted := func(at treeCursor) Cursor {
		return mintedAt(at.tree, strconv.Itoa(at.page), strconv.Itoa(at.size), strconv.Itoa(at.total), "3")
	}
	if third.Next != minted(treeCursor{tree: filesDocs, page: 4, size: 2, total: 7}) {
		t.Errorf("listDir page 3 continuation = %q, want the tree, page 4, size 2, total 7 and bound 3", third.Next)
	}
	// Cold, so a row the continuation's own checks let through sends the settings read.
	h.driver.treesPerPage = 0
	for _, test := range []struct {
		name, ref, path string
		opts            []ListOption
		code            string
	}{
		{"another_page_bound", "main", "docs", []ListOption{WithPageBound(1), WithAfter(page.Next)}, CodeCursorInvalid},
		{"another_path", "main", "docs/img", []ListOption{bound, WithAfter(page.Next)}, CodeCursorInvalid},
		{"another_ref", "dev", "docs", []ListOption{bound, WithAfter(page.Next)}, CodeCursorInvalid},
		{"not_minted", "main", "docs", []ListOption{WithAfter("t." + filesDocs + ".2.2.7.3.x")}, CodeCursorInvalid},
		{"no_tree_id", "main", "docs", []ListOption{bound, WithAfter(minted(treeCursor{tree: "docs", page: 2, size: 2, total: 7}))}, CodeCursorInvalid},
		{"a_zero_tree_id", "main", "docs", []ListOption{bound, WithAfter(minted(treeCursor{tree: strings.Repeat("0", 40), page: 2, size: 2, total: 7}))}, CodeCursorInvalid},
		{"first_page", "main", "docs", []ListOption{bound, WithAfter(minted(treeCursor{tree: filesDocs, page: 1, size: 2, total: 7}))}, CodeCursorInvalid},
		{"past_the_tree", "main", "docs", []ListOption{bound, WithAfter(minted(treeCursor{tree: filesDocs, page: 5, size: 2, total: 7}))}, CodeCursorInvalid},
		{"a_total_no_int_holds", "main", "docs", []ListOption{bound, WithAfter(mintedAt(filesDocs, "2", "2", "9223372036854775808", "3"))}, CodeCursorInvalid},
		{"no_total", "main", "docs", []ListOption{bound, WithAfter(minted(treeCursor{tree: filesDocs, page: 2, size: 2, total: 0}))}, CodeCursorInvalid},
		{"a_size_over_its_bound", "main", "docs", []ListOption{bound, WithAfter(minted(treeCursor{tree: filesDocs, page: 2, size: 4, total: 7}))}, CodeCursorInvalid},
		{"since", "main", "docs", []ListOption{WithSince(time.Unix(1, 0))}, CodeListSinceInvalid},
	} {
		t.Run(test.name, func(t *testing.T) {
			from := len(h.instance.arrived())
			_, err := h.driver.listDir(t.Context(), giteaTestRef(), TreePath{Ref: test.ref, Path: test.path}, test.opts...)
			if fe := asError(t, err); fe.Code != test.code {
				t.Errorf("listDir = %v, want %s", err, test.code)
			}
			if sent := h.instance.arrived()[from:]; len(sent) != 0 {
				t.Errorf("listDir sent %v, want nothing", sent)
			}
		})
	}
	for _, held := range []int{2, 0} {
		h.driver.treesPerPage = held
		from := len(h.instance.arrived())
		if _, err := h.driver.listDir(t.Context(), giteaTestRef(), TreePath{Ref: "main", Path: "docs"}, WithPageBound(4), WithAfter(page.Next)); asError(t, err).Code != CodeCursorInvalid {
			t.Errorf("listDir at another page bound of the same page size (held size %d) = %v, want %s", held, err, CodeCursorInvalid)
		}
		if sent := h.instance.arrived()[from:]; len(sent) != 0 {
			t.Errorf("listDir at another page bound (held size %d) sent %v, want nothing, the settings read included", held, sent)
		}
	}
	from := len(h.instance.arrived())
	h.driver.treesPerPage = 1
	if _, err := h.driver.listDir(t.Context(), giteaTestRef(), TreePath{Ref: "main", Path: "docs"}, bound, WithAfter(page.Next)); asError(t, err).Code != CodeCursorInvalid {
		t.Errorf("listDir on a connection whose tree page size gives another page size = %v, want %s", err, CodeCursorInvalid)
	}
	if sent := h.instance.arrived()[from:]; len(sent) != 0 {
		t.Errorf("listDir on a connection whose tree page size gives another page size sent %v, want nothing", sent)
	}
	h.driver.treesPerPage = 2
	if _, err := h.driver.listDir(t.Context(), giteaTestRef(), TreePath{Ref: "main", Path: "docs"}, bound, WithAfter(minted(treeCursor{tree: filesImages, page: 2, size: 2, total: 7}))); asError(t, err).Code != CodeAnswerMismatch {
		t.Errorf("listDir from a page stating another count than the first = %v, want %s", err, CodeAnswerMismatch)
	}
	settings := "GET /api/v1/settings/api"
	for _, test := range []struct {
		name, body string
		walk       []string
	}{
		{"same_size", `{"max_response_items":50,"default_git_trees_per_page":2}`, []string{settings, gtDocsAt(2)}},
		{"another_size", `{"max_response_items":50,"default_git_trees_per_page":3}`, []string{settings}},
	} {
		t.Run("cold_resume_"+test.name, func(t *testing.T) {
			replies := pagedGiteaDir()
			replies[settings] = giteaReply{body: test.body}
			warm := giteaTargetHarness(t, replies)
			warm.driver.treesPerPage = 2
			first, err := warm.driver.listDir(t.Context(), giteaTestRef(), TreePath{Ref: "main", Path: "docs"}, bound)
			if err != nil {
				t.Fatalf("Setup: listDir page 1 = %v", err)
			}
			from := len(warm.instance.arrived())
			cold := giteaNewHarnessOver(t, warm.instance, time.Now)
			_, err = cold.driver.listDir(t.Context(), giteaTestRef(), TreePath{Ref: "main", Path: "docs"}, bound, WithAfter(first.Next))
			switch {
			case test.name == "same_size" && err != nil:
				t.Errorf("listDir resumed on a cold connection = %v, want the pinned page", err)
			case test.name == "another_size" && asError(t, err).Code != CodeCursorInvalid:
				t.Errorf("listDir resumed on a cold connection whose settings give another page size = %v, want %s", err, CodeCursorInvalid)
			}
			if sent := warm.instance.arrived()[from:]; !slices.Equal(sent, test.walk) {
				t.Errorf("listDir resumed on a cold connection sent %v, want %v", sent, test.walk)
			}
		})
	}
	unpaged := giteaNewHarnessOver(t, h.instance, time.Now, WithListPages(0))
	before = len(h.instance.arrived())
	if got, err := unpaged.driver.listDir(t.Context(), giteaTestRef(), TreePath{Ref: "main", Path: "docs"}, bound, WithAfter(page.Next)); err != nil ||
		got.Next != page.Next || got.Partial == nil || got.Partial.Reason != PartialPaginationCap || len(h.instance.arrived()) != before {
		t.Errorf("listDir under WithListPages(0) = (%+v, %v) after %v, want the same continuation, pagination_cap, nothing sent", got, err, h.instance.arrived()[before:])
	}
}

func TestGiteaListDirMarksThePageBudget(t *testing.T) {
	for _, test := range []struct {
		pages  int
		capped []bool
	}{
		{1, []bool{true, true, true, false}},
		{3, []bool{false, false, true, false}},
		{4, []bool{false, false, false, false}},
	} {
		t.Run("pages_"+strconv.Itoa(test.pages), func(t *testing.T) {
			h := giteaTargetHarness(t, pagedGiteaDir(), WithListPages(test.pages))
			h.driver.treesPerPage = 2
			var after Cursor
			for i, capped := range test.capped {
				page, err := h.driver.listDir(t.Context(), giteaTestRef(), TreePath{Ref: "main", Path: "docs"}, WithPageBound(3), WithAfter(after))
				marked := page.Partial != nil && page.Partial.Reason == PartialPaginationCap && page.Partial.Fetched == len(page.Items)
				if err != nil || marked != capped || (!capped && page.Partial != nil) {
					t.Errorf("listDir page %d under WithListPages(%d) = (partial %+v, %v), want pagination_cap counting its rows %v", i+1, test.pages, page.Partial, err, capped)
				}
				after = page.Next
			}
		})
	}
}

// A cold connection's first ListDir page resolves the ref before it reads
// the settings, so a ref the repository lacks costs no settings read.
func TestGiteaListDirReadsTheSettingsAfterTheResolve(t *testing.T) {
	settings := "GET /api/v1/settings/api"
	root, docs := gtAt+"git/trees/"+filesRoot+"?page=1&per_page=3", gtAt+"git/trees/"+filesDocs+"?page=1&per_page=3"
	gone := gtAt + "git/commits/gone?files=false&stat=false&verification=false"
	replies := giteaFiles()
	replies[settings] = giteaReply{body: `{"max_response_items":50,"default_git_trees_per_page":3}`}
	replies[root] = gtTree(filesRoot, gtTreePage{page: 1, total: 4}, gtEntry(gtRow{id: filesBlob, name: "top.txt", mode: "100644", size: 5}), gtEntry(gtRow{id: filesDocs, name: "docs", mode: "040000", size: 0}), gtEntry(gtRow{id: filesLink, name: "link", mode: "120000", size: 6}))
	replies[docs] = replies[gtDocs]
	replies[gone] = giteaReply{status: http.StatusNotFound, body: `{"message":"not found"}`}
	h := giteaTargetHarness(t, replies)
	h.driver.treesPerPage = 0
	if _, err := h.driver.listDir(t.Context(), giteaTestRef(), TreePath{Ref: "main", Path: "docs"}); err != nil {
		t.Errorf("listDir on a cold connection = %v", err)
	}
	if sent := h.instance.arrived(); !slices.Equal(sent, []string{gtResolve, settings, root, docs}) {
		t.Errorf("listDir on a cold connection sent %v, want the resolve, then the settings, then the trees", sent)
	}
	cold := giteaTargetHarness(t, replies)
	cold.driver.treesPerPage = 0
	if _, err := cold.driver.listDir(t.Context(), giteaTestRef(), TreePath{Ref: "gone", Path: "docs"}); err == nil {
		t.Error("listDir of a ref the repository lacks = nil, want the resolve's refusal")
	}
	if sent := cold.instance.arrived(); !slices.Equal(sent, []string{gone}) {
		t.Errorf("listDir of a ref the repository lacks sent %v, want the resolve alone", sent)
	}
}

func TestGiteaRepositoryReadsTakeTheTreePageSizeTheSettingsState(t *testing.T) {
	settings := "GET /api/v1/settings/api"
	root, docs := gtAt+"git/trees/"+filesRoot+"?page=1&per_page=3", gtAt+"git/trees/"+filesDocs+"?page=1&per_page=3"
	for _, test := range []struct {
		name, body string
		ok         bool
	}{
		{"stated", `{"max_response_items":50,"default_git_trees_per_page":3}`, true},
		{"not_stated", `{"max_response_items":50}`, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			replies := giteaFiles()
			replies[settings] = giteaReply{body: test.body}
			replies[root] = gtTree(filesRoot, gtTreePage{page: 1, total: 4}, gtEntry(gtRow{id: filesBlob, name: "top.txt", mode: "100644", size: 5}), gtEntry(gtRow{id: filesDocs, name: "docs", mode: "040000", size: 0}), gtEntry(gtRow{id: filesLink, name: "link", mode: "120000", size: 6}))
			replies[docs] = replies[gtDocs]
			h := giteaTargetHarness(t, replies)
			h.driver.treesPerPage = 0
			_, err := h.driver.readFile(t.Context(), giteaTestRef(), TreePath{Ref: "main", Path: "docs/a.txt"})
			want := []string{gtResolve, settings, root, docs, gtRaw}
			if !test.ok {
				want = want[:2]
				if fe := asError(t, err); fe.Code != CodeValidation || fe.Kind != KindUpstream {
					t.Errorf("readFile on settings stating no tree page size = %v, want %s", err, CodeValidation)
				}
			} else if err != nil {
				t.Errorf("readFile reading the settings first = %v", err)
			}
			if sent := h.instance.arrived(); !slices.Equal(sent, want) {
				t.Errorf("readFile sent %v, want %v: the settings read once, before the first tree page", sent, want)
			}
			if !test.ok {
				return
			}
			before := len(h.instance.arrived())
			if _, err := h.driver.listDir(t.Context(), giteaTestRef(), TreePath{Ref: "main", Path: "docs"}); err != nil {
				t.Errorf("listDir at a page bound above the tree page size = %v", err)
			}
			if sent := h.instance.arrived()[before:]; !slices.Equal(sent, []string{gtResolve, root, docs}) {
				t.Errorf("listDir sent %v, want no settings read and pages of 3: the connection holds the tree page size", sent)
			}
		})
	}
}

func TestGiteaRepositoryReadsWalkASHA256Repository(t *testing.T) {
	replies := map[string]giteaReply{
		gtResolve: {body: `{"sha":"` + sha256Commit + `","commit":{"tree":{"sha":"` + sha256Root + `"}},"parents":[]}`},
		gtAt + "git/trees/" + sha256Root + "?page=1&per_page=1000": gtTree(sha256Root, gtTreePage{page: 1, total: 1}, gtEntry(gtRow{id: sha256Docs, name: "docs", mode: "040000", size: 0})),
		gtAt + "git/trees/" + sha256Docs + "?page=1&per_page=1000": gtTree(sha256Docs, gtTreePage{page: 1, total: 1}, gtEntry(gtRow{id: sha256Blob, name: "hello.txt", mode: "100644", size: 5})),
		gtAt + "raw/docs/hello.txt?ref=" + sha256Commit:            {body: "hello"},
	}
	h := giteaTargetHarness(t, replies)
	if got, err := h.driver.readFile(t.Context(), giteaTestRef(), TreePath{Ref: "main", Path: "docs/hello.txt"}); err != nil || got.SHA != sha256Blob || string(got.Content) != "hello" {
		t.Errorf("readFile in a SHA-256 repository = (%+v, %v), want hello, blob %s", got, err, sha256Blob)
	}
}
