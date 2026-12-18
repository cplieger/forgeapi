package forgeapi

import (
	"fmt"
	"math"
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
// default_git_trees_per_page; a commit's id reads as its root tree; the raw
// route answers the bytes stored at a path at ref. The blob ids are git
// hash-object's, as the GitHub file tests write them.

const (
	gtAt      = "GET /api/v1/repos/" + giteaTestSelector + "/"
	gtResolve = gtAt + "git/commits/main?files=false&stat=false&verification=false"
	gtRoot    = gtAt + "git/trees/" + filesCommit + "?page=1&per_page=1000"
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
		case reply.status != 0:
			w.WriteHeader(reply.status)
		}
		githubWrite(t, w, reply.body)
	}))
	t.Cleanup(in.server.Close)
	h := giteaNewHarnessOver(t, in, time.Now, opts...)
	h.driver.treesPerPage = giteaTestTreesPerPage
	return h
}

func gtEntry(id, name, mode string, size int) string {
	kind := map[string]string{"040000": "tree", "160000": "commit", "120000": "symlink"}[mode]
	if kind == "" {
		kind = "blob"
	}
	return `{"path":"` + name + `","mode":"` + mode + `","type":"` + kind + `","size":` + strconv.Itoa(size) + `,"sha":"` + id + `"}`
}

func gtTree(sha string, page, total int, entries ...string) giteaReply {
	return giteaReply{body: `{"sha":"` + sha + `","tree":[` + strings.Join(entries, ",") + `],"truncated":false,"page":` + strconv.Itoa(page) + `,"total_count":` + strconv.Itoa(total) + `}`}
}

func giteaFiles() map[string]giteaReply {
	return map[string]giteaReply{
		gtResolve: {body: `{"sha":"` + filesCommit + `","parents":[]}`},
		gtRoot: gtTree(filesCommit, 1, 4, gtEntry(filesBlob, "top.txt", "100644", 5), gtEntry(filesDocs, "docs", "040000", 0),
			gtEntry(filesLink, "link", "120000", 6), gtEntry(filesPinned, "sub", "160000", 0)),
		gtDocs: gtTree(filesDocs, 1, 3, gtEntry(filesBlob, "a.txt", "100644", 5), gtEntry(filesScript, "run.sh", "100755", 0),
			gtEntry(filesImages, "img", "040000", 0)),
		gtRaw: {body: "hello"},
		gtDocsDir: gtTree(filesDocs, 1, 3, gtEntry(filesBlob, "a.txt", "100644", 5), gtEntry(filesScript, "run.sh", "100755", 0),
			gtEntry(filesImages, "img", "040000", 0)),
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
			got, err := h.driver.readFile(t.Context(), giteaTestRef(), "main", test.path)
			if err != nil || got.Path != test.path || got.Ref != "main" || got.SHA != test.sha || got.Size != int64(len(test.content)) || string(got.Content) != test.content {
				t.Errorf("readFile(%s) = (%+v, %v), want %q, blob %s", test.path, got, err, test.content, test.sha)
			}
			if sent := h.instance.arrived(); !slices.Equal(sent, test.walk) {
				t.Errorf("readFile(%s) sent %v, want %v: the resolve, one tree per component from the commit, the raw read at the commit", test.path, sent, test.walk)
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
			_, err := h.driver.readFile(t.Context(), giteaTestRef(), "main", test.path)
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

func TestGiteaReadFileRefusesItsInputsBeforeAnyRequest(t *testing.T) {
	for _, test := range []struct {
		name, ref, path, code string
		opts                  []ReadOption
	}{
		{"empty_path", "main", "", CodeRequestInvalid, nil},
		{"parent_segment", "main", "docs/../a.txt", CodeRequestInvalid, nil},
		{"ref", "../main", "docs/a.txt", CodeRefInvalid, nil},
		{"zero_cap", "main", "docs/a.txt", CodeRequestInvalid, []ReadOption{WithMaxBytes(0)}},
		{"reviews", "main", "docs/a.txt", CodeRequestInvalid, []ReadOption{WithReviews(true)}},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := giteaTargetHarness(t, giteaFiles())
			_, err := h.driver.readFile(t.Context(), giteaTestRef(), test.ref, test.path, test.opts...)
			if fe := asError(t, err); fe.Code != test.code {
				t.Errorf("readFile = %v, want %s", err, test.code)
			}
			if sent := h.instance.arrived(); len(sent) != 0 {
				t.Errorf("readFile sent %v, want nothing", sent)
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
	replies[gtAt+"git/trees/"+filesCommit+"?page=1&per_page=2"] = gtTree(filesCommit, 1, 2, gtEntry(filesBlob, "top.txt", "100644", 5), gtEntry(filesDocs, "docs", "040000", 0))
	replies[gtAt+"git/trees/"+filesDocs+"?page=1&per_page=2"] = gtTree(filesDocs, 1, 3, gtEntry(filesScript, "run.sh", "100755", 0), gtEntry(filesImages, "img", "040000", 0))
	last := gtTree(filesDocs, 2, 3, gtEntry(filesBlob, "a.txt", "100644", 5))
	last.body = strings.Replace(last.body, `"truncated":false`, `"truncated":true`, 1)
	replies[gtAt+"git/trees/"+filesDocs+"?page=2&per_page=2"] = last
	return replies
}

func TestGiteaReadFileFindsAnEntryOnALaterPageWithinTheBudget(t *testing.T) {
	root, docs, docsTwo := gtAt+"git/trees/"+filesCommit+"?page=1&per_page=2", gtAt+"git/trees/"+filesDocs+"?page=1&per_page=2", gtAt+"git/trees/"+filesDocs+"?page=2&per_page=2"
	h := giteaTargetHarness(t, pagedGiteaDocs())
	h.driver.named(true)
	h.driver.treesPerPage = 2
	got, err := h.driver.readFile(t.Context(), giteaTestRef(), "main", "docs/a.txt")
	if err != nil || string(got.Content) != "hello" {
		t.Fatalf("readFile(docs/a.txt) on docs' second page = (%+v, %v), want hello", got, err)
	}
	if sent, want := h.instance.arrived(), []string{gtResolve, root, docs, docsTwo, gtRaw}; !slices.Equal(sent, want) {
		t.Errorf("readFile sent %v, want %v: the second page while the total is not covered", sent, want)
	}
	for _, test := range []struct {
		name  string
		reply giteaReply
	}{
		{"another_count", gtTree(filesDocs, 2, 4, gtEntry(filesBlob, "a.txt", "100644", 5), gtEntry(filesScript, "b.txt", "100644", 0))},
		{"another_page", gtTree(filesDocs, 1, 3, gtEntry(filesBlob, "a.txt", "100644", 5))},
	} {
		replies := pagedGiteaDocs()
		replies[docsTwo] = test.reply
		h := giteaTargetHarness(t, replies)
		h.driver.treesPerPage = 2
		if _, err := h.driver.readFile(t.Context(), giteaTestRef(), "main", "docs/a.txt"); asError(t, err).Code != CodeAnswerMismatch {
			t.Errorf("readFile through a second page of %s = %v, want %s", test.name, err, CodeAnswerMismatch)
		}
		if sent, want := h.instance.arrived(), []string{gtResolve, root, docs, docsTwo}; !slices.Equal(sent, want) {
			t.Errorf("readFile through a second page of %s sent %v, want %v", test.name, sent, want)
		}
	}
	h = giteaTargetHarness(t, pagedGiteaDocs())
	h.driver.treesPerPage = 2
	if _, err := h.driver.readFile(t.Context(), giteaTestRef(), "main", "docs/missing"); asError(t, err).Kind != KindNotFound {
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
			_, err := h.driver.readFile(t.Context(), giteaTestRef(), "main", "docs/a.txt")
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
	docs := func(entries ...string) giteaReply { return gtTree(filesDocs, 1, len(entries), entries...) }
	for _, test := range []struct {
		name  string
		reply giteaReply
	}{
		{"short_entry_id", docs(gtEntry("b6fc4c6", "a.txt", "100644", 5))},
		{"id_of_the_other_width", docs(gtEntry(sha256Blob, "a.txt", "100644", 5))},
		{"all_zero_id", docs(gtEntry(strings.Repeat("0", 40), "a.txt", "100644", 5))},
		{"no_mode", docs(gtEntry(filesBlob, "a.txt", "", 5))},
		{"mode_not_octal", docs(gtEntry(filesBlob, "a.txt", "10064x", 5))},
		{"name_with_separator", docs(gtEntry(filesBlob, "x/a.txt", "100644", 5))},
		{"dot_dot_name", docs(gtEntry(filesBlob, "..", "100644", 5))},
		{"negative_size", docs(gtEntry(filesBlob, "a.txt", "100644", -1))},
		{"duplicate_name", docs(gtEntry(filesBlob, "a.txt", "100644", 5), gtEntry(filesScript, "a.txt", "100755", 0))},
		{"another_tree", gtTree(filesImages, 1, 1, gtEntry(filesBlob, "a.txt", "100644", 5))},
		{"no_entry_count", giteaReply{body: `{"sha":"` + filesDocs + `","tree":[` + gtEntry(filesBlob, "a.txt", "100644", 5) + `]}`}},
		{"negative_entry_count", gtTree(filesDocs, 1, -1)},
		{"no_entry_list", giteaReply{body: `{"sha":"` + filesDocs + `","tree":null,"total_count":1}`}},
		{"more_entries_than_counted", gtTree(filesDocs, 1, 1, gtEntry(filesBlob, "a.txt", "100644", 5), gtEntry(filesScript, "run.sh", "100755", 0))},
		{"fewer_entries_than_counted", gtTree(filesDocs, 1, 2, gtEntry(filesScript, "run.sh", "100755", 0))},
	} {
		t.Run(test.name, func(t *testing.T) {
			replies := giteaFiles()
			replies[gtDocs] = test.reply
			h := giteaTargetHarness(t, replies)
			_, err := h.driver.readFile(t.Context(), giteaTestRef(), "main", "docs/a.txt")
			if fe := asError(t, err); fe.Code != CodeAnswerMismatch || fe.Kind != KindUpstream {
				t.Errorf("readFile = %v, want %s, %v", err, CodeAnswerMismatch, KindUpstream)
			}
			if sent, want := h.instance.arrived(), []string{gtResolve, gtRoot, gtDocs}; !slices.Equal(sent, want) {
				t.Errorf("readFile sent %v, want %v, ending at the altered answer", sent, want)
			}
		})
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
			got, err := h.driver.readFile(t.Context(), giteaTestRef(), "main", "docs/a.txt", test.opts...)
			if fe := asError(t, err); fe.Code != test.code || got.Content != nil {
				t.Errorf("readFile = (%d bytes, %v), want %s and no bytes", len(got.Content), err, test.code)
			}
			if sent, want := h.instance.arrived(), []string{gtResolve, gtRoot, gtDocs, gtRaw}; !slices.Equal(sent, want) {
				t.Errorf("readFile sent %v, want %v", sent, want)
			}
		})
	}
	h := giteaTargetHarness(t, giteaFiles())
	if got, err := h.driver.readFile(t.Context(), giteaTestRef(), "main", "docs/a.txt", WithMaxBytes(5)); err != nil || string(got.Content) != "hello" {
		t.Errorf("readFile at exactly the cap = (%+v, %v), want hello", got, err)
	}
}

// Both products answer a moved repository's old path with a 301 to its new
// path, whose repository one further read names after an answered read; a
// read refused after the hop is the moved refusal naming no new home.
func TestGiteaRepositoryReadsRefuseAMoveMetOnAnyRead(t *testing.T) {
	readFile := func(h *giteaHarness) error {
		_, err := h.driver.readFile(t.Context(), giteaTestRef(), "main", "docs/a.txt")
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
			_, err := h.driver.listDir(t.Context(), giteaTestRef(), "main", "docs")
			return err
		}, []string{gtResolve, gtRoot}},
	} {
		for _, answered := range []bool{true, false} {
			t.Run(test.name+"/answered_"+strconv.FormatBool(answered), func(t *testing.T) {
				replies := giteaFiles()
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
	page, err := h.driver.listDir(t.Context(), giteaTestRef(), "main", "docs")
	want := []DirEntry{
		{Name: "a.txt", Path: "docs/a.txt", SHA: filesBlob, Kind: EntryFile, Size: 5},
		{Name: "run.sh", Path: "docs/run.sh", SHA: filesScript, Kind: EntryFile, Size: 0},
		{Name: "img", Path: "docs/img", SHA: filesImages, Kind: EntryDir, Size: CountUnknown},
	}
	if err != nil || !slices.Equal(page.Items, want) || page.Next != "" || page.Partial != nil || page.Total == nil || *page.Total != 3 {
		t.Fatalf("listDir(docs) = (%+v, %v), want %+v, complete, total 3", page, err, want)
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
		_, err := h.driver.listDir(t.Context(), giteaTestRef(), "main", test.path)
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
}

func TestGiteaListDirPagesUntilTheTotalIsCovered(t *testing.T) {
	first, second := gtAt+"git/trees/"+filesDocs+"?page=1&per_page=2", gtAt+"git/trees/"+filesDocs+"?page=2&per_page=2"
	replies := giteaFiles()
	replies[first] = gtTree(filesDocs, 1, 3, gtEntry(filesBlob, "a.txt", "100644", 5), gtEntry(filesScript, "run.sh", "100755", 0))
	last := gtTree(filesDocs, 2, 3, gtEntry(filesImages, "img", "040000", 0))
	last.body = strings.Replace(last.body, `"truncated":false`, `"truncated":true`, 1)
	replies[second] = last
	replies[gtAt+"git/trees/"+filesImages+"?page=2&per_page=2"] = gtTree(filesImages, 2, 4, gtEntry(filesBlob, "a.png", "100644", 5), gtEntry(filesScript, "b.png", "100644", 0))
	h := giteaTargetHarness(t, replies)
	page, err := h.driver.listDir(t.Context(), giteaTestRef(), "main", "docs", WithPageBound(2))
	if err != nil || len(page.Items) != 2 || page.Next == "" {
		t.Fatalf("listDir page 1 = (%+v, %v), want two entries and a continuation", page, err)
	}
	before := len(h.instance.arrived())
	next, err := h.driver.listDir(t.Context(), giteaTestRef(), "main", "docs", WithPageBound(2), WithAfter(page.Next))
	if err != nil || len(next.Items) != 1 || next.Items[0].Path != "docs/img" || next.Next != "" || next.Total == nil || *next.Total != 3 {
		t.Errorf("listDir page 2 = (%+v, %v), want docs/img, total 3 and no continuation though truncated is true", next, err)
	}
	if sent := h.instance.arrived()[before:]; !slices.Equal(sent, []string{second}) {
		t.Errorf("page 2 sent %v, want the pinned tree's second page alone", sent)
	}
	minted := func(tree string, page, size, total int) Cursor {
		call := h.driver.core.PageCall("ListDir", giteaTestRef().Encode(), &transport.ListSettings{PageBound: 2}, "main", "docs")
		return Cursor(call.MintPosition("t", tree, strconv.Itoa(page), "2", strconv.Itoa(size), strconv.Itoa(total)))
	}
	if page.Next != minted(filesDocs, 2, 2, 3) {
		t.Errorf("listDir page 1 continuation = %q, want the tree, page 2, bound 2, size 2 and total 3", page.Next)
	}
	for _, test := range []struct {
		name, ref, path string
		opts            []ListOption
		code            string
	}{
		{"another_page_bound", "main", "docs", []ListOption{WithPageBound(1), WithAfter(page.Next)}, CodeCursorInvalid},
		{"another_path", "main", "docs/img", []ListOption{WithPageBound(2), WithAfter(page.Next)}, CodeCursorInvalid},
		{"another_ref", "dev", "docs", []ListOption{WithPageBound(2), WithAfter(page.Next)}, CodeCursorInvalid},
		{"not_minted", "main", "docs", []ListOption{WithAfter("t" + filesDocs + ".2.2.2.3.x")}, CodeCursorInvalid},
		{"no_tree_id", "main", "docs", []ListOption{WithPageBound(2), WithAfter(minted("docs", 2, 2, 3))}, CodeCursorInvalid},
		{"first_page", "main", "docs", []ListOption{WithPageBound(2), WithAfter(minted(filesDocs, 1, 2, 3))}, CodeCursorInvalid},
		{"past_the_tree", "main", "docs", []ListOption{WithPageBound(2), WithAfter(minted(filesDocs, 3, 2, 3))}, CodeCursorInvalid},
		{"an_offset_no_int_holds", "main", "docs", []ListOption{WithPageBound(2), WithAfter(minted(filesDocs, math.MaxInt, 2, 3))}, CodeCursorInvalid},
		{"no_total", "main", "docs", []ListOption{WithPageBound(2), WithAfter(minted(filesDocs, 2, 2, 0))}, CodeCursorInvalid},
		{"a_size_over_its_bound", "main", "docs", []ListOption{WithPageBound(2), WithAfter(minted(filesDocs, 2, 3, 3))}, CodeCursorInvalid},
		{"since", "main", "docs", []ListOption{WithSince(time.Unix(1, 0))}, CodeListSinceInvalid},
	} {
		t.Run(test.name, func(t *testing.T) {
			from := len(h.instance.arrived())
			_, err := h.driver.listDir(t.Context(), giteaTestRef(), test.ref, test.path, test.opts...)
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
		if _, err := h.driver.listDir(t.Context(), giteaTestRef(), "main", "docs", WithPageBound(3), WithAfter(page.Next)); asError(t, err).Code != CodeCursorInvalid {
			t.Errorf("listDir at another page bound of the same page size (held size %d) = %v, want %s", held, err, CodeCursorInvalid)
		}
		if sent := h.instance.arrived()[from:]; len(sent) != 0 {
			t.Errorf("listDir at another page bound (held size %d) sent %v, want nothing, the settings read included", held, sent)
		}
	}
	from := len(h.instance.arrived())
	h.driver.treesPerPage = 1
	if _, err := h.driver.listDir(t.Context(), giteaTestRef(), "main", "docs", WithPageBound(2), WithAfter(page.Next)); asError(t, err).Code != CodeCursorInvalid {
		t.Errorf("listDir on a connection whose tree page size gives another page size = %v, want %s", err, CodeCursorInvalid)
	}
	if sent := h.instance.arrived()[from:]; len(sent) != 0 {
		t.Errorf("listDir on a connection whose tree page size gives another page size sent %v, want nothing", sent)
	}
	h.driver.treesPerPage = giteaTestTreesPerPage
	if _, err := h.driver.listDir(t.Context(), giteaTestRef(), "main", "docs", WithPageBound(2), WithAfter(minted(filesImages, 2, 2, 3))); asError(t, err).Code != CodeAnswerMismatch {
		t.Errorf("listDir from a page stating another count than the first = %v, want %s", err, CodeAnswerMismatch)
	}
	unpaged := giteaNewHarnessOver(t, h.instance, time.Now, WithListPages(0))
	before = len(h.instance.arrived())
	if got, err := unpaged.driver.listDir(t.Context(), giteaTestRef(), "main", "docs", WithPageBound(2), WithAfter(page.Next)); err != nil ||
		got.Next != page.Next || got.Partial == nil || got.Partial.Reason != PartialPaginationCap || len(h.instance.arrived()) != before {
		t.Errorf("listDir under WithListPages(0) = (%+v, %v) after %v, want the same continuation, pagination_cap, nothing sent", got, err, h.instance.arrived()[before:])
	}
}

func TestGiteaRepositoryReadsTakeTheTreePageSizeTheSettingsState(t *testing.T) {
	settings := "GET /api/v1/settings/api"
	root, docs := gtAt+"git/trees/"+filesCommit+"?page=1&per_page=3", gtAt+"git/trees/"+filesDocs+"?page=1&per_page=3"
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
			replies[root] = gtTree(filesCommit, 1, 4, gtEntry(filesBlob, "top.txt", "100644", 5), gtEntry(filesDocs, "docs", "040000", 0), gtEntry(filesLink, "link", "120000", 6))
			replies[docs] = replies[gtDocs]
			h := giteaTargetHarness(t, replies)
			h.driver.treesPerPage = 0
			_, err := h.driver.readFile(t.Context(), giteaTestRef(), "main", "docs/a.txt")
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
			if _, err := h.driver.listDir(t.Context(), giteaTestRef(), "main", "docs"); err != nil {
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
		gtResolve: {body: `{"sha":"` + sha256Commit + `","parents":[]}`},
		gtAt + "git/trees/" + sha256Commit + "?page=1&per_page=1000": gtTree(sha256Commit, 1, 1, gtEntry(sha256Docs, "docs", "040000", 0)),
		gtAt + "git/trees/" + sha256Docs + "?page=1&per_page=1000":   gtTree(sha256Docs, 1, 1, gtEntry(sha256Blob, "hello.txt", "100644", 5)),
		gtAt + "raw/docs/hello.txt?ref=" + sha256Commit:              {body: "hello"},
	}
	h := giteaTargetHarness(t, replies)
	if got, err := h.driver.readFile(t.Context(), giteaTestRef(), "main", "docs/hello.txt"); err != nil || got.SHA != sha256Blob || string(got.Content) != "hello" {
		t.Errorf("readFile in a SHA-256 repository = (%+v, %v), want hello, blob %s", got, err, sha256Blob)
	}
}
