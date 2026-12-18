package forgeapi

import (
	"encoding/base64"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

// Expected values are GitHub's git database routes at API version
// 2026-03-10: a tree's entries carry path, mode, type, sha and, for a blob,
// size, and truncated states a cut answer ("Get a tree"); the blob route's
// application/vnd.github.raw+json media type answers the blob's bytes ("Get
// a blob"); the modes 100644, 100755, 040000, 160000 and 120000 name a file,
// an executable, a directory, a submodule and a symlink.

const (
	filesCommit  = "0a1b2c3d4e5f60718293a4b5c6d7e8f901234567"
	filesRoot    = "1b2c3d4e5f60718293a4b5c6d7e8f9012345678a"
	filesDocs    = "2c3d4e5f60718293a4b5c6d7e8f9012345678ab1"
	filesBlob    = "3d4e5f60718293a4b5c6d7e8f9012345678ab1c2"
	filesScript  = "4e5f60718293a4b5c6d7e8f9012345678ab1c2d3"
	filesLink    = "5f60718293a4b5c6d7e8f9012345678ab1c2d3e4"
	filesPinned  = "60718293a4b5c6d7e8f9012345678ab1c2d3e4f5"
	filesImages  = "718293a4b5c6d7e8f9012345678ab1c2d3e4f506"
	filesAt      = "GET /api/v3/repos/example/example/"
	filesResolve = filesAt + "commits/main"
	filesObject  = filesAt + "git/commits/" + filesCommit
	filesRootGET = filesAt + "git/trees/" + filesRoot
	filesDocsGET = filesAt + "git/trees/" + filesDocs
	filesBlobGET = filesAt + "git/blobs/" + filesBlob
)

// filesRoutes is a repository whose root holds the directory docs, a
// symlink and a submodule, docs holding a file, an executable and a
// directory.
func filesRoutes() map[string]string {
	return map[string]string{
		filesResolve: filesCommit,
		filesObject:  `{"sha":"` + filesCommit + `","tree":{"sha":"` + filesRoot + `"},"parents":[]}`,
		filesRootGET: `{"sha":"` + filesRoot + `","truncated":false,"tree":[` +
			`{"path":"docs","mode":"040000","type":"tree","sha":"` + filesDocs + `"},` +
			`{"path":"link","mode":"120000","type":"blob","sha":"` + filesLink + `","size":4},` +
			`{"path":"sub","mode":"160000","type":"commit","sha":"` + filesPinned + `"}]}`,
		filesDocsGET: `{"sha":"` + filesDocs + `","truncated":false,"tree":[` +
			`{"path":"a.txt","mode":"100644","type":"blob","sha":"` + filesBlob + `","size":5},` +
			`{"path":"run.sh","mode":"100755","type":"blob","sha":"` + filesScript + `","size":0},` +
			`{"path":"img","mode":"040000","type":"tree","sha":"` + filesImages + `"}]}`,
		filesBlobGET: "hello",
	}
}

func asError(t *testing.T, err error) *Error {
	t.Helper()
	fe, ok := errors.AsType[*Error](errOf(err))
	if !ok {
		t.Fatalf("error %v (%T), want this library's *Error", err, err)
	}
	return fe
}

func TestGitHubReadFileReadsTheBlobItsPathNames(t *testing.T) {
	h := githubNewHarness(t, filesRoutes())
	got, err := h.driver.readFile(t.Context(), githubTestRef(), "main", "docs/a.txt")
	if err != nil || got.Path != "docs/a.txt" || got.Ref != "main" || got.SHA != filesBlob || got.Size != 5 || string(got.Content) != "hello" {
		t.Fatalf("readFile(docs/a.txt) = (%+v, %v), want hello, blob %s", got, err, filesBlob)
	}
	if sent := withoutPin(h.instance.arrived()); !slices.Equal(sent, []string{filesResolve, filesObject, filesRootGET, filesDocsGET, filesBlobGET}) {
		t.Errorf("readFile sent %v, want the resolve, the commit, one tree per component and the blob", sent)
	}
}

func TestGitHubReadFileSendsTheRawMediaTypeForTheBlob(t *testing.T) {
	routes := filesRoutes()
	accepted := map[string]string{}
	h := githubServedHarness(t, func(w http.ResponseWriter, r *http.Request) {
		key := r.Method + " " + r.URL.EscapedPath()
		accepted[key] = r.Header.Get("Accept")
		_, _ = w.Write([]byte(routes[key]))
	})
	if _, err := h.driver.readFile(t.Context(), githubTestRef(), "main", "docs/a.txt"); err != nil {
		t.Fatalf("readFile = %v", err)
	}
	if got := accepted[filesBlobGET]; got != githubRawMedia {
		t.Errorf("the blob read sent Accept %q, want %q", got, githubRawMedia)
	}
}

func TestGitHubReadFileRefusesAPathThatIsNoRegularFile(t *testing.T) {
	for _, test := range []struct {
		path, code string
		kind       ErrorKind
		reads      int
	}{
		{"docs", CodePathKindRefused, KindUnknown, 3},
		{"link", CodePathKindRefused, KindUnknown, 3},
		{"sub", CodePathKindRefused, KindUnknown, 3},
		{"link/x", CodePathKindRefused, KindUnknown, 3},
		{"docs/a.txt/x", CodePathKindRefused, KindUnknown, 4},
		{"docs/missing", "", KindNotFound, 4},
		{"missing/a.txt", "", KindNotFound, 3},
	} {
		h := githubNewHarness(t, filesRoutes())
		_, err := h.driver.readFile(t.Context(), githubTestRef(), "main", test.path)
		if fe := asError(t, err); fe.Code != test.code || fe.Kind != test.kind {
			t.Errorf("readFile(%s) = %v (code %q, kind %v), want code %q, kind %v", test.path, err, fe.Code, fe.Kind, test.code, test.kind)
		}
		if sent := withoutPin(h.instance.arrived()); len(sent) != test.reads || slices.Contains(sent, filesBlobGET) {
			t.Errorf("readFile(%s) sent %v, want %d reads and no blob read", test.path, sent, test.reads)
		}
	}
}

func TestGitHubReadFileRefusesItsInputsBeforeAnyRequest(t *testing.T) {
	for _, test := range []struct {
		name, ref, path, code string
		opts                  []ReadOption
	}{
		{"empty_path", "main", "", CodeRequestInvalid, nil},
		{"leading_separator", "main", "/docs/a.txt", CodeRequestInvalid, nil},
		{"parent_segment", "main", "docs/../a.txt", CodeRequestInvalid, nil},
		{"space", "main", "docs/a b.txt", CodeRequestInvalid, nil},
		{"encoded_separator", "main", "docs%2Fa.txt", CodeRequestInvalid, nil},
		{"ref", "../main", "docs/a.txt", CodeRefInvalid, nil},
		{"zero_cap", "main", "docs/a.txt", CodeRequestInvalid, []ReadOption{WithMaxBytes(0)}},
		{"reviews", "main", "docs/a.txt", CodeRequestInvalid, []ReadOption{WithReviews(true)}},
	} {
		h := githubNewHarness(t, filesRoutes())
		_, err := h.driver.readFile(t.Context(), githubTestRef(), test.ref, test.path, test.opts...)
		if fe := asError(t, err); fe.Code != test.code {
			t.Errorf("%s: readFile = %v, want %s", test.name, err, test.code)
		}
		if sent := h.instance.arrived(); len(sent) != 0 {
			t.Errorf("%s: readFile sent %v, want nothing", test.name, sent)
		}
	}
}

func TestGitHubReadFileHoldsTheBlobToItsCap(t *testing.T) {
	h := githubNewHarness(t, filesRoutes())
	if got, err := h.driver.readFile(t.Context(), githubTestRef(), "main", "docs/a.txt", WithMaxBytes(5)); err != nil || string(got.Content) != "hello" {
		t.Errorf("readFile at a cap of exactly its 5 bytes = (%+v, %v), want hello", got, err)
	}
	h = githubNewHarness(t, filesRoutes())
	got, err := h.driver.readFile(t.Context(), githubTestRef(), "main", "docs/a.txt", WithMaxBytes(4))
	if fe := asError(t, err); fe.Code != CodeResponseTooLarge || got.Content != nil {
		t.Errorf("readFile of 5 bytes at a cap of 4 = (%+v, %v), want response_too_large and no bytes", got, err)
	}
}

func TestGitHubReadFileRefusesAnAnswerItCannotTrust(t *testing.T) {
	for _, test := range []struct {
		name, route, body, code string
		kind                    ErrorKind
	}{
		{"cut_tree", filesRootGET, `{"sha":"` + filesRoot + `","truncated":true,"tree":[]}`, CodeListIncomplete, KindUpstream},
		{"another_tree", filesRootGET, `{"sha":"` + filesDocs + `","truncated":false,"tree":[]}`, CodeAnswerMismatch, KindUpstream},
		{"short_entry_id", filesRootGET, `{"sha":"` + filesRoot + `","tree":[{"path":"docs","mode":"040000","sha":"2c3d4e5"}]}`, CodeAnswerMismatch, KindUpstream},
		{"no_root_tree", filesObject, `{"sha":"` + filesCommit + `","tree":{"sha":""},"parents":[]}`, CodeAnswerMismatch, KindUpstream},
	} {
		routes := filesRoutes()
		routes[test.route] = test.body
		h := githubNewHarness(t, routes)
		_, err := h.driver.readFile(t.Context(), githubTestRef(), "main", "docs/a.txt")
		if fe := asError(t, err); fe.Code != test.code || fe.Kind != test.kind {
			t.Errorf("%s: readFile = %v, want %s, %v", test.name, err, test.code, test.kind)
		}
		if slices.Contains(h.instance.arrived(), filesBlobGET) {
			t.Errorf("%s: readFile read the blob", test.name)
		}
	}
}

func TestGitHubListDirListsADirectorysEntries(t *testing.T) {
	h := githubNewHarness(t, filesRoutes())
	page, err := h.driver.listDir(t.Context(), githubTestRef(), "main", "docs")
	want := []DirEntry{
		{Name: "a.txt", Path: "docs/a.txt", SHA: filesBlob, Kind: EntryFile, Size: 5},
		{Name: "run.sh", Path: "docs/run.sh", SHA: filesScript, Kind: EntryFile, Size: 0},
		{Name: "img", Path: "docs/img", SHA: filesImages, Kind: EntryDir, Size: CountUnknown},
	}
	if err != nil || !slices.Equal(page.Items, want) || page.Next != "" || page.Partial != nil {
		t.Fatalf("listDir(docs) = (%+v, %v), want %+v, complete", page, err, want)
	}
	if sent := withoutPin(h.instance.arrived()); !slices.Equal(sent, []string{filesResolve, filesObject, filesRootGET, filesDocsGET}) {
		t.Errorf("listDir sent %v, want the resolve, the commit, the root tree and docs' tree", sent)
	}
	h = githubNewHarness(t, filesRoutes())
	if _, err := h.driver.listDir(t.Context(), githubTestRef(), "main", "docs/a.txt"); asError(t, err).Code != CodePathKindRefused {
		t.Errorf("listDir of a file = %v, want path_kind_refused", err)
	}
}

func TestGitHubListDirPagesAtItsBoundFromThePinnedTree(t *testing.T) {
	h := githubNewHarness(t, filesRoutes())
	first, err := h.driver.listDir(t.Context(), githubTestRef(), "main", "docs", WithPageBound(2))
	if err != nil || len(first.Items) != 2 || first.Items[0].Name != "a.txt" || first.Items[1].Name != "run.sh" || first.Next == "" {
		t.Fatalf("listDir(docs) at a bound of 2 = (%+v, %v), want a.txt, run.sh and a continuation", first, err)
	}
	before := len(h.instance.arrived())
	second, err := h.driver.listDir(t.Context(), githubTestRef(), "main", "docs", WithPageBound(2), WithAfter(first.Next))
	if err != nil || len(second.Items) != 1 || second.Items[0].Name != "img" || second.Next != "" {
		t.Fatalf("the second page = (%+v, %v), want img and no continuation", second, err)
	}
	if sent := h.instance.arrived()[before:]; !slices.Equal(sent, []string{filesDocsGET}) {
		t.Errorf("the second page sent %v, want the pinned tree's read alone", sent)
	}
	for _, other := range []struct{ ref, path, code string }{{"main", "doc", CodeCursorInvalid}, {"next", "docs", CodeCursorInvalid}, {"../main", "docs", CodeRefInvalid}} {
		before := len(h.instance.arrived())
		_, err := h.driver.listDir(t.Context(), githubTestRef(), other.ref, other.path, WithPageBound(2), WithAfter(first.Next))
		if fe := asError(t, err); fe.Code != other.code || len(h.instance.arrived()) != before {
			t.Errorf("listDir(%s at %s) resumed with docs' continuation = %v, want %s with nothing sent", other.path, other.ref, err, other.code)
		}
	}
}

func TestGitHubListDirRefusesAContinuationPastItsTreesEnd(t *testing.T) {
	h := githubNewHarness(t, filesRoutes())
	set, err := githubListOptions([]ListOption{WithPageBound(2)})
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	asked := base64.RawURLEncoding.EncodeToString([]byte("main\ndocs"))
	past := Cursor(h.driver.core.PageCall("ListDir", githubTestRef().Encode(), &set).MintPosition(githubDirPrefix, filesDocs, "4", asked))
	_, err = h.driver.listDir(t.Context(), githubTestRef(), "main", "docs", WithPageBound(2), WithAfter(past))
	if fe := asError(t, err); fe.Code != CodeCursorInvalid {
		t.Errorf("listDir resumed at entry 4 of docs' 3 = %v, want cursor_invalid", err)
	}
}

func TestGitHubListDirMarksATruncatedTreePartial(t *testing.T) {
	routes := filesRoutes()
	routes[filesDocsGET] = strings.Replace(routes[filesDocsGET], `"truncated":false`, `"truncated":true`, 1)
	h := githubNewHarness(t, routes)
	page, err := h.driver.listDir(t.Context(), githubTestRef(), "main", "docs")
	if err != nil || len(page.Items) != 3 || page.Next != "" || page.Partial == nil ||
		*page.Partial != (Partial{Reason: PartialResultWindow, Fetched: 3, OmittedAtLeast: 1}) {
		t.Errorf("listDir of a truncated tree = (%+v, %v), want its 3 entries marked partial_result_window, no continuation", page, err)
	}
}

func TestGitHubListDirTakesNoFilter(t *testing.T) {
	h := githubNewHarness(t, filesRoutes())
	_, err := h.driver.listDir(t.Context(), githubTestRef(), "main", "docs", WithSince(time.Unix(1, 0)))
	if fe := asError(t, err); fe.Code != CodeListSinceInvalid || len(h.instance.arrived()) != 0 {
		t.Errorf("listDir WithSince = %v after %v, want list_since_invalid with nothing sent", err, h.instance.arrived())
	}
}
