package forgeapi

import (
	"crypto/fips140"
	"errors"
	"flag"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// Expected values are GitHub's git database routes at API version
// 2026-03-10: a tree's entries carry path, mode, type, sha and, for a blob,
// size, and truncated states a cut answer ("Get a tree"); the blob route's
// application/vnd.github.raw+json media type answers the blob's bytes ("Get
// a blob"); the modes 100644, 100755, 040000, 160000 and 120000 name a file,
// an executable, a directory, a submodule and a symlink. A blob's id is git's
// object hash of "blob <size>\0" and its bytes, written here as git
// hash-object gives it: SHA-1 in a SHA-1 repository, SHA-256 in a SHA-256 one.

const (
	filesCommit  = "0a1b2c3d4e5f60718293a4b5c6d7e8f901234567"
	filesRoot    = "1b2c3d4e5f60718293a4b5c6d7e8f9012345678a"
	filesDocs    = "2c3d4e5f60718293a4b5c6d7e8f9012345678ab1"
	filesBlob    = "b6fc4c620b67d95f953a5c1c1230aaab5db5a1b0" // git hash-object of "hello"
	filesScript  = "e69de29bb2d1d6434b8b29ae775ad8c2e48c5391" // git hash-object of the empty file
	filesLink    = "5f60718293a4b5c6d7e8f9012345678ab1c2d3e4"
	filesPinned  = "60718293a4b5c6d7e8f9012345678ab1c2d3e4f5"
	filesImages  = "718293a4b5c6d7e8f9012345678ab1c2d3e4f506"
	filesOdd     = "8293a4b5c6d7e8f9012345678ab1c2d3e4f50617"
	filesOld     = "9293a4b5c6d7e8f9012345678ab1c2d3e4f50617"
	filesPadded  = "a293a4b5c6d7e8f9012345678ab1c2d3e4f50617"
	filesPin     = "GET /api/v3/versions"
	filesAt      = "GET /api/v3/repos/example/example/"
	filesResolve = filesAt + "commits/main"
	filesObject  = filesAt + "git/commits/" + filesCommit
	filesRootGET = filesAt + "git/trees/" + filesRoot
	filesDocsGET = filesAt + "git/trees/" + filesDocs
	filesBlobGET = filesAt + "git/blobs/" + filesBlob
	filesImgGET  = filesAt + "git/trees/" + filesImages
	filesEmpty   = filesAt + "git/blobs/" + filesScript

	// The SHA-256 repository sha256Routes serves; sha256Blob is git
	// hash-object's id of "hello" there.
	sha256Commit = "0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a0a"
	sha256Root   = "1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b"
	sha256Docs   = "2c2c2c2c2c2c2c2c2c2c2c2c2c2c2c2c2c2c2c2c2c2c2c2c2c2c2c2c2c2c2c2c"
	sha256Blob   = "8aec4e4876f854f688d0ebfc8f37598f38e5fd6903cccc850ca36591175aeb60"
)

// filesRoutes is a repository whose root holds the directory docs, a
// symlink, a submodule and a directory of a non-canonical mode, docs holding
// a file, an empty executable and the directory img, img holding entries of
// non-canonical modes, one zero-padded as git's fsck warns of.
func filesRoutes() map[string]string {
	return map[string]string{
		filesPin:     githubServedVersions,
		filesResolve: filesCommit,
		filesObject:  `{"sha":"` + filesCommit + `","tree":{"sha":"` + filesRoot + `"},"parents":[]}`,
		filesRootGET: `{"sha":"` + filesRoot + `","truncated":false,"tree":[` +
			`{"path":"docs","mode":"040000","type":"tree","sha":"` + filesDocs + `"},` +
			`{"path":"link","mode":"120000","type":"blob","sha":"` + filesLink + `","size":4},` +
			`{"path":"sub","mode":"160000","type":"commit","sha":"` + filesPinned + `"},` +
			`{"path":"odd","mode":"040755","type":"tree","sha":"` + filesOdd + `"}]}`,
		filesDocsGET: `{"sha":"` + filesDocs + `","truncated":false,"tree":[` +
			`{"path":"a.txt","mode":"100644","type":"blob","sha":"` + filesBlob + `","size":5},` +
			`{"path":"run.sh","mode":"100755","type":"blob","sha":"` + filesScript + `","size":0},` +
			`{"path":"img","mode":"040000","type":"tree","sha":"` + filesImages + `","size":96}]}`,
		filesImgGET: `{"sha":"` + filesImages + `","truncated":false,"tree":[{"path":"old","mode":"040755","type":"tree","sha":"` + filesOld + `"},` +
			`{"path":"padded","mode":"0100644","type":"blob","sha":"` + filesPadded + `","size":3}]}`,
		filesBlobGET: "hello",
		filesEmpty:   "",
	}
}

// asError is err as this library's *Error. Any other error, nil included,
// is reported and answers a zero Error, so the case's later checks still run.
func asError(t *testing.T, err error) *Error {
	t.Helper()
	fe, ok := errors.AsType[*Error](errOf(err))
	if !ok {
		t.Errorf("error %v (%T), want this library's *Error", err, err)
		return &Error{}
	}
	return fe
}

// readsABlob reports whether any request read a blob.
func readsABlob(sent []string) bool {
	return slices.ContainsFunc(sent, func(r string) bool { return strings.Contains(r, "/git/blobs/") })
}

func TestGitHubReadFileReadsTheBlobItsPathNames(t *testing.T) {
	h := githubNewHarness(t, filesRoutes())
	got, err := h.driver.readFile(t.Context(), githubTestRef(), TreePath{Ref: "main", Path: "docs/a.txt"})
	if err != nil || got.Path != "docs/a.txt" || got.Ref != "main" || got.SHA != filesBlob || got.Size != 5 || string(got.Content) != "hello" {
		t.Errorf("readFile(docs/a.txt) = (%+v, %v), want hello, blob %s", got, err, filesBlob)
	}
	if sent := h.instance.arrived(); !slices.Equal(sent, []string{filesPin, filesResolve, filesObject, filesRootGET, filesDocsGET, filesBlobGET}) {
		t.Errorf("readFile sent %v, want the pin, the resolve, the commit, one tree per component and the blob", sent)
	}
	h = githubNewHarness(t, filesRoutes())
	if got, err := h.driver.readFile(t.Context(), githubTestRef(), TreePath{Ref: "main", Path: "docs/run.sh"}); err != nil || got.SHA != filesScript || got.Size != 0 || len(got.Content) != 0 {
		t.Errorf("readFile(docs/run.sh), an empty file = (%+v, %v), want no bytes, blob %s", got, err, filesScript)
	}
}

func TestGitHubRepositoryReadsSendNoQueryAndTheRawMediaTypeForTheBlob(t *testing.T) {
	routes := filesRoutes()
	var pinRead, blobRead atomic.Bool
	in := githubNewInstance()
	in.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Method + " " + r.URL.EscapedPath()
		if r.RequestURI != r.URL.EscapedPath() {
			t.Errorf("%s was sent as %q, want its path alone", key, r.RequestURI)
		}
		switch key {
		case filesPin:
			pinRead.Store(true)
		case filesBlobGET:
			blobRead.Store(true)
			if got := r.Header.Get("Accept"); got != "application/vnd.github.raw+json" {
				t.Errorf("the blob read sent Accept %q, want application/vnd.github.raw+json", got)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		githubWrite(t, w, routes[key])
	}))
	t.Cleanup(in.server.Close)
	h := githubNewHarnessOver(t, in)
	if _, err := h.driver.readFile(t.Context(), githubTestRef(), TreePath{Ref: "main", Path: "docs/a.txt"}); err != nil || !pinRead.Load() || !blobRead.Load() {
		t.Errorf("readFile = %v, pin read %v, blob read %v, want both read", err, pinRead.Load(), blobRead.Load())
	}
	if _, err := h.driver.listDir(t.Context(), githubTestRef(), TreePath{Ref: "main", Path: "docs"}); err != nil {
		t.Fatalf("listDir = %v", err)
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
		{"odd", CodePathKindRefused, KindUnknown, 3},
		{"odd/x", CodePathKindRefused, KindUnknown, 3},
		{"link/x", CodePathKindRefused, KindUnknown, 3},
		{"docs/a.txt/x", CodePathKindRefused, KindUnknown, 4},
		{"docs/missing", "", KindNotFound, 4},
		{"missing/a.txt", "", KindNotFound, 3},
		{"docs/img/old", CodePathKindRefused, KindUnknown, 5},
	} {
		t.Run(test.path, func(t *testing.T) {
			h := githubNewHarness(t, filesRoutes())
			_, err := h.driver.readFile(t.Context(), githubTestRef(), TreePath{Ref: "main", Path: test.path})
			if fe := asError(t, err); fe.Code != test.code || fe.Kind != test.kind {
				t.Errorf("readFile(%s) = %v (code %q, kind %v), want code %q, kind %v", test.path, err, fe.Code, fe.Kind, test.code, test.kind)
			}
			if sent := withoutPin(h.instance.arrived()); len(sent) != test.reads || readsABlob(sent) {
				t.Errorf("readFile(%s) sent %v, want %d reads and no blob read", test.path, sent, test.reads)
			}
		})
	}
}

func TestGitHubRepoReadsRefuseTheirInputsBeforeAnyRequest(t *testing.T) {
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
		{"leading_separator", "main", "/docs/a.txt", CodeRequestInvalid, CodeRequestInvalid, nil},
		{"parent_segment", "main", "docs/../a.txt", CodeRequestInvalid, CodeRequestInvalid, nil},
		{"space", "main", "docs/a b.txt", CodeRequestInvalid, CodeRequestInvalid, nil},
		{"encoded_separator", "main", "docs%2Fa.txt", CodeRequestInvalid, CodeRequestInvalid, nil},
		{"ref", "../main", "docs/a.txt", CodeRefInvalid, CodeRefInvalid, nil},
		{"zero_cap", "main", "docs/a.txt", CodeRequestInvalid, "", []ReadOption{WithMaxBytes(0)}},
		{"reviews", "main", "docs/a.txt", CodeRequestInvalid, "", []ReadOption{WithReviews(true)}},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := githubNewHarness(t, filesRoutes())
			_, err := h.client.ReadFile(t.Context(), githubTestRef(), TreePath{Ref: test.ref, Path: test.path}, test.opts...)
			if fe := asError(t, err); fe.Code != test.code {
				t.Errorf("ReadFile = %v, want %s", err, test.code)
			}
			if sent := h.instance.arrived(); len(sent) != 0 {
				t.Errorf("ReadFile sent %v, want nothing", sent)
			}
			if test.list == "" {
				return
			}
			_, err = h.client.ListDir(t.Context(), githubTestRef(), TreePath{Ref: test.ref, Path: test.path})
			if fe := asError(t, err); fe.Code != test.list || len(h.instance.arrived()) != 0 {
				t.Errorf("ListDir = %v after %v, want %s with nothing sent", err, h.instance.arrived(), test.list)
			}
		})
	}
}

// bigBlobRoutes is filesRoutes with docs/a.txt holding size bytes of "a",
// whose blob id is id.
func bigBlobRoutes(size int, id string) map[string]string {
	content := strings.Repeat("a", size)
	routes := filesRoutes()
	routes[filesDocsGET] = strings.Replace(routes[filesDocsGET], filesBlob, id, 1)
	delete(routes, filesBlobGET)
	routes[filesAt+"git/blobs/"+id] = content
	return routes
}

func TestGitHubReadFileHoldsTheBlobToItsCap(t *testing.T) {
	for _, test := range []struct {
		name, id string
		size     int
		opts     []ReadOption
		refused  bool
	}{
		{"exactly_the_cap", filesBlob, 5, []ReadOption{WithMaxBytes(5)}, false},
		{"over_the_cap", filesBlob, 5, []ReadOption{WithMaxBytes(4)}, true},
		{"exactly_the_body_bound", "c662dc3a5837a85f38529750ef0125b9b5c28ddf", 8 << 20, nil, false},
		{"over_the_body_bound", "8cb2ac40d9887cbeb9a86970b5ed6584ed653f91", 8<<20 + 1, nil, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			routes := filesRoutes()
			if test.size != 5 {
				routes = bigBlobRoutes(test.size, test.id)
			}
			h := githubNewHarness(t, routes)
			got, err := h.driver.readFile(t.Context(), githubTestRef(), TreePath{Ref: "main", Path: "docs/a.txt"}, test.opts...)
			if sent := h.instance.arrived(); len(sent) != 6 || sent[5] != filesAt+"git/blobs/"+test.id {
				t.Errorf("readFile sent %v, want the blob read last", sent)
			}
			switch {
			case test.refused && (asError(t, err).Code != CodeResponseTooLarge || got.Content != nil):
				t.Errorf("readFile of %d bytes = (%d bytes, %v), want response_too_large and no bytes", test.size, len(got.Content), err)
			case !test.refused && (err != nil || len(got.Content) != test.size || got.Size != int64(test.size)):
				t.Errorf("readFile of %d bytes = (%d bytes, %v), want every byte", test.size, len(got.Content), err)
			}
		})
	}
}

func TestGitHubReadFileRefusesBytesThatAreNotItsBlob(t *testing.T) {
	sha1Routes := filesRoutes()
	sha1Routes[filesBlobGET] = "hellO"
	sha256 := sha256Routes()
	sha256[filesAt+"git/blobs/"+sha256Blob] = "hellO"
	for _, test := range []struct {
		name, path string
		routes     map[string]string
		walk       []string
	}{
		{"sha1", "docs/a.txt", sha1Routes, []string{filesPin, filesResolve, filesObject, filesRootGET, filesDocsGET, filesBlobGET}},
		{"sha256", "docs/hello.txt", sha256, []string{
			filesPin, filesResolve, filesAt + "git/commits/" + sha256Commit, filesAt + "git/trees/" + sha256Root,
			filesAt + "git/trees/" + sha256Docs, filesAt + "git/blobs/" + sha256Blob,
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := githubNewHarness(t, test.routes)
			got, err := h.driver.readFile(t.Context(), githubTestRef(), TreePath{Ref: "main", Path: test.path})
			if fe := asError(t, err); fe.Code != CodeAnswerMismatch || fe.Kind != KindUpstream || got.Content != nil {
				t.Errorf("readFile answered bytes another blob names = (%+v, %v), want answer_mismatch, upstream, no bytes", got, err)
			}
			if sent := h.instance.arrived(); !slices.Equal(sent, test.walk) {
				t.Errorf("readFile sent %v, want the cold walk %v ending at the blob read", sent, test.walk)
			}
		})
	}
}

const fipsChild = "fips140-only-child"

// Go's FIPS 140-only mode refuses SHA-1 (crypto/sha1's writes fail and its Sum
// panics), so a SHA-1 repository's bytes cannot be held to their id there,
// while a SHA-256 repository's can. A build Go cannot run in that mode (a
// platform, purego, ASAN or boringcrypto) panics at init, naming why, and the
// parent skips it.
func TestGitHubReadFileRefusesASHA1RepositoryInFIPSOnlyMode(t *testing.T) {
	if slices.Contains(flag.Args(), fipsChild) {
		if !fips140.Enforced() {
			t.Fatal("Setup: the child runs outside FIPS 140-only mode")
		}
		h := githubNewHarness(t, filesRoutes())
		got, err := h.driver.readFile(t.Context(), githubTestRef(), TreePath{Ref: "main", Path: "docs/a.txt"})
		if fe := asError(t, err); fe.Code != "" || fe.Kind != KindUnsupported || fe.Retryable || fe.Status != 0 ||
			fe.Message != "the repository names its objects by SHA-1, which this process's FIPS 140-only mode refuses" || got.Content != nil {
			t.Errorf("readFile of a SHA-1 repository in FIPS 140-only mode = (%+v, %v), want unsupported, no code, no bytes", got, err)
		}
		if sent := h.instance.arrived(); !slices.Equal(sent, []string{filesPin, filesResolve}) {
			t.Errorf("readFile sent %v, want the pin and the ref's first read alone", sent)
		}
		h = githubNewHarness(t, sha256Routes())
		if got, err := h.driver.readFile(t.Context(), githubTestRef(), TreePath{Ref: "main", Path: "docs/hello.txt"}); err != nil || got.SHA != sha256Blob || string(got.Content) != "hello" {
			t.Errorf("readFile of a SHA-256 repository in FIPS 140-only mode = (%+v, %v), want hello, blob %s", got, err, sha256Blob)
		}
		gl := gitlabTargetHarness(t, gitlabFiles())
		got, err = gl.driver.readFile(t.Context(), gitlabRepoRef("example/example"), TreePath{Ref: "main", Path: "docs/a.txt"})
		if fe := asError(t, err); fe.Code != "" || fe.Kind != KindUnsupported || fe.Retryable || fe.Status != 0 || got.Content != nil {
			t.Errorf("GitLab readFile of a SHA-1 repository in FIPS 140-only mode = (%+v, %v), want unsupported, no code, no bytes", got, err)
		}
		if sent := gl.instance.arrived(); !slices.Equal(sent, []string{glResolve}) {
			t.Errorf("GitLab readFile sent %v, want the ref's first read alone", sent)
		}
		gt := giteaTargetHarness(t, giteaFiles())
		got, err = gt.driver.readFile(t.Context(), giteaTestRef(), TreePath{Ref: "main", Path: "docs/a.txt"})
		if fe := asError(t, err); fe.Code != "" || fe.Kind != KindUnsupported || fe.Retryable || fe.Status != 0 || got.Content != nil {
			t.Errorf("Gitea readFile of a SHA-1 repository in FIPS 140-only mode = (%+v, %v), want unsupported, no code, no bytes", got, err)
		}
		if sent := gt.instance.arrived(); !slices.Equal(sent, []string{gtResolve}) {
			t.Errorf("Gitea readFile sent %v, want the ref's first read alone", sent)
		}
		return
	}
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestGitHubReadFileRefusesASHA1RepositoryInFIPSOnlyMode$", "-test.count=1", "-test.v", "--", fipsChild)
	cmd.Env = append(os.Environ(), "GODEBUG=fips140=only")
	out, err := cmd.CombinedOutput()
	if _, why, ok := strings.Cut(string(out), "panic: fips140: FIPS 140-3 mode is "); ok && err != nil {
		why, _, _ = strings.Cut(why, "\n")
		t.Skip("this build cannot run FIPS 140-3 mode: it is " + why)
	}
	if err != nil || !strings.Contains(string(out), "--- PASS: TestGitHubReadFileRefusesASHA1RepositoryInFIPSOnlyMode") {
		t.Errorf("the FIPS 140-only run = %v:\n%s", err, out)
	}
}

func TestGitHubReadFileRefusesAnAnswerItCannotTrust(t *testing.T) {
	type treeRow struct{ name, extra string }
	entry := func(row treeRow) string {
		return `{"sha":"` + filesRoot + `","truncated":false,"tree":[{"path":"` + row.name + `","mode":"040000","sha":"` + filesDocs + `"` + row.extra + `}]}`
	}
	for _, test := range []struct {
		name, route, body, code string
		kind                    ErrorKind
	}{
		{"cut_tree", filesRootGET, `{"sha":"` + filesRoot + `","truncated":true,"tree":[]}`, CodeListIncomplete, KindUpstream},
		{"another_tree", filesRootGET, `{"sha":"` + filesDocs + `","truncated":false,"tree":[]}`, CodeAnswerMismatch, KindUpstream},
		{"short_entry_id", filesRootGET, `{"sha":"` + filesRoot + `","truncated":false,"tree":[{"path":"docs","mode":"040000","sha":"2c3d4e5"}]}`, CodeAnswerMismatch, KindUpstream},
		{"no_entries", filesRootGET, `{"sha":"` + filesRoot + `","truncated":false}`, CodeAnswerMismatch, KindUpstream},
		{"null_entries", filesRootGET, `{"sha":"` + filesRoot + `","truncated":false,"tree":null}`, CodeAnswerMismatch, KindUpstream},
		{"no_cut_flag", filesRootGET, `{"sha":"` + filesRoot + `","tree":[]}`, CodeAnswerMismatch, KindUpstream},
		{"name_with_separator", filesRootGET, entry(treeRow{name: "docs/x"}), CodeAnswerMismatch, KindUpstream},
		{"empty_name", filesRootGET, entry(treeRow{name: ""}), CodeAnswerMismatch, KindUpstream},
		{"dot_name", filesRootGET, entry(treeRow{name: "."}), CodeAnswerMismatch, KindUpstream},
		{"negative_size", filesRootGET, entry(treeRow{name: "docs", extra: `,"size":-1`}), CodeAnswerMismatch, KindUpstream},
		{"no_mode", filesRootGET, `{"sha":"` + filesRoot + `","truncated":false,"tree":[{"path":"docs","sha":"` + filesDocs + `"}]}`, CodeAnswerMismatch, KindUpstream},
		{"mode_not_octal", filesRootGET, `{"sha":"` + filesRoot + `","truncated":false,"tree":[{"path":"docs","mode":"04000x","sha":"` + filesDocs + `"}]}`, CodeAnswerMismatch, KindUpstream},
		{"all_zero_id", filesRootGET, `{"sha":"` + filesRoot + `","truncated":false,"tree":[{"path":"docs","mode":"040000","sha":"` + strings.Repeat("0", 40) + `"}]}`, CodeAnswerMismatch, KindUpstream},
		{"id_of_the_other_width", filesRootGET, `{"sha":"` + filesRoot + `","truncated":false,"tree":[{"path":"docs","mode":"040000","sha":"` + sha256Docs + `"}]}`, CodeAnswerMismatch, KindUpstream},
		{"duplicate_name", filesRootGET, `{"sha":"` + filesRoot + `","truncated":false,"tree":[{"path":"docs","mode":"040000","sha":"` + filesDocs + `"},{"path":"docs","mode":"100644","sha":"` + filesBlob + `"}]}`, CodeAnswerMismatch, KindUpstream},
		{"root_tree_of_the_other_width", filesObject, `{"sha":"` + filesCommit + `","tree":{"sha":"` + sha256Root + `"},"parents":[]}`, CodeAnswerMismatch, KindUpstream},
		{"no_root_tree", filesObject, `{"sha":"` + filesCommit + `","tree":{"sha":""},"parents":[]}`, CodeAnswerMismatch, KindUpstream},
		{"all_zero_root_tree", filesObject, `{"sha":"` + filesCommit + `","tree":{"sha":"` + strings.Repeat("0", 40) + `"},"parents":[]}`, CodeAnswerMismatch, KindUpstream},
	} {
		t.Run(test.name, func(t *testing.T) {
			routes := filesRoutes()
			routes[test.route] = test.body
			h := githubNewHarness(t, routes)
			_, err := h.driver.readFile(t.Context(), githubTestRef(), TreePath{Ref: "main", Path: "docs/a.txt"})
			if fe := asError(t, err); fe.Code != test.code || fe.Kind != test.kind {
				t.Errorf("readFile = %v, want %s, %v", err, test.code, test.kind)
			}
			cold := []string{filesPin, filesResolve, filesObject, filesRootGET}
			if want := cold[:slices.Index(cold, test.route)+1]; !slices.Equal(h.instance.arrived(), want) {
				t.Errorf("readFile sent %v, want %v, ending at the altered answer", h.instance.arrived(), want)
			}
		})
	}
}

func TestGitHubReadFileReadsAComponentATruncatedTreeHolds(t *testing.T) {
	routes := filesRoutes()
	routes[filesRootGET] = strings.Replace(routes[filesRootGET], `"truncated":false`, `"truncated":true`, 1)
	h := githubNewHarness(t, routes)
	if got, err := h.driver.readFile(t.Context(), githubTestRef(), TreePath{Ref: "main", Path: "docs/a.txt"}); err != nil || string(got.Content) != "hello" {
		t.Errorf("readFile through a truncated tree that holds docs = (%+v, %v), want hello", got, err)
	}
}

// movedHarness answers routes, except that at redirects to the repository's
// route by its id, as GitHub answers a renamed repository, and the id names
// the new home.
func movedHarness(t *testing.T, routes map[string]string, at string) *githubHarness {
	t.Helper()
	moved := strings.Replace(at, "/repos/example/example/", "/repositories/77/", 1)
	return githubServedHarness(t, func(w http.ResponseWriter, r *http.Request) {
		switch key := r.Method + " " + r.URL.EscapedPath(); key {
		case at:
			http.Redirect(w, r, strings.TrimPrefix(moved, "GET "), http.StatusMovedPermanently)
		case moved:
			githubWrite(t, w, routes[at])
		case "GET /api/v3/repositories/77":
			githubWrite(t, w, `{"id":77,"full_name":"example/renamed","owner":{"login":"example","id":7,"type":"Organization"}}`)
		default:
			body, ok := routes[key]
			if !ok {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			githubWrite(t, w, body)
		}
	})
}

func TestGitHubRepositoryReadsRefuseAMoveMetOnATreeOrBlobRead(t *testing.T) {
	for _, test := range []struct {
		name, at string
		read     func(h *githubHarness) error
		before   []string
	}{
		{"read_file_tree", filesRootGET, func(h *githubHarness) error {
			_, err := h.driver.readFile(t.Context(), githubTestRef(), TreePath{Ref: "main", Path: "docs/a.txt"})
			return err
		}, []string{filesResolve, filesObject}},
		{"read_file_blob", filesBlobGET, func(h *githubHarness) error {
			_, err := h.driver.readFile(t.Context(), githubTestRef(), TreePath{Ref: "main", Path: "docs/a.txt"})
			return err
		}, []string{filesResolve, filesObject, filesRootGET, filesDocsGET}},
		{"list_dir_tree", filesDocsGET, func(h *githubHarness) error {
			_, err := h.driver.listDir(t.Context(), githubTestRef(), TreePath{Ref: "main", Path: "docs"})
			return err
		}, []string{filesResolve, filesObject, filesRootGET}},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := movedHarness(t, filesRoutes(), test.at)
			err := test.read(h)
			if fe := asError(t, err); fe.Code != CodeRepoRefStale || fe.Kind != KindMoved || fe.Moved == nil || fe.Moved.ForgeID != 77 ||
				fe.Moved.To == nil || fe.Moved.To.Ref.Selector != "example/renamed" {
				t.Errorf("a move met at %s = %v, want %s naming example/renamed", test.at, err, CodeRepoRefStale)
			}
			want := append(append([]string{filesPin}, test.before...), test.at, strings.Replace(test.at, "/repos/example/example/", "/repositories/77/", 1), "GET /api/v3/repositories/77")
			if sent := h.instance.arrived(); !slices.Equal(sent, want) {
				t.Errorf("sent %v, want %v: the hop and the new home's read after the reads before it", sent, want)
			}
		})
	}
}

func TestGitHubListDirListsADirectorysEntries(t *testing.T) {
	h := githubNewHarness(t, filesRoutes())
	page, err := h.driver.listDir(t.Context(), githubTestRef(), TreePath{Ref: "main", Path: "docs"})
	want := []DirEntry{
		{Name: "a.txt", Path: "docs/a.txt", SHA: filesBlob, Kind: EntryFile, Size: 5},
		{Name: "run.sh", Path: "docs/run.sh", SHA: filesScript, Kind: EntryFile, Size: 0},
		{Name: "img", Path: "docs/img", SHA: filesImages, Kind: EntryDir, Size: CountUnknown},
	}
	if err != nil || !slices.Equal(page.Items, want) || page.Next != "" || page.Partial != nil {
		t.Errorf("listDir(docs) = (%+v, %v), want %+v, complete", page, err, want)
	}
	if sent := h.instance.arrived(); !slices.Equal(sent, []string{filesPin, filesResolve, filesObject, filesRootGET, filesDocsGET}) {
		t.Errorf("listDir sent %v, want the pin, the resolve, the commit, the root tree and docs' tree", sent)
	}
	h = githubNewHarness(t, filesRoutes())
	img, err := h.driver.listDir(t.Context(), githubTestRef(), TreePath{Ref: "main", Path: "docs/img"})
	if want := []DirEntry{
		{Name: "old", Path: "docs/img/old", SHA: filesOld, Kind: EntryKindUnknown, Size: CountUnknown},
		{Name: "padded", Path: "docs/img/padded", SHA: filesPadded, Kind: EntryKindUnknown, Size: CountUnknown},
	}; err != nil || !slices.Equal(img.Items, want) {
		t.Errorf("listDir(docs/img) = (%+v, %v), want %+v, modes no kind names", img, err, want)
	}
	for _, path := range []string{"docs/a.txt", "odd", "sub"} {
		h = githubNewHarness(t, filesRoutes())
		if _, err := h.driver.listDir(t.Context(), githubTestRef(), TreePath{Ref: "main", Path: path}); asError(t, err).Code != CodePathKindRefused {
			t.Errorf("listDir(%s) = %v, want path_kind_refused", path, err)
		}
	}
}

func TestGitHubListDirListsTheRootForTheEmptyPath(t *testing.T) {
	h := githubNewHarness(t, filesRoutes())
	root := TreePath{Ref: "main"}
	first, err := h.client.ListDir(t.Context(), githubTestRef(), root, WithPageBound(2))
	want := []DirEntry{
		{Name: "docs", Path: "docs", SHA: filesDocs, Kind: EntryDir, Size: CountUnknown},
		{Name: "link", Path: "link", SHA: filesLink, Kind: EntrySymlink, Size: 4},
	}
	if err != nil || !slices.Equal(first.Items, want) || first.Next == "" || first.Partial != nil {
		t.Fatalf("listDir(the root) at a bound of 2 = (%+v, %v), want %+v and a continuation", first, err, want)
	}
	if sent := h.instance.arrived(); !slices.Equal(sent, []string{filesPin, filesResolve, filesObject, filesRootGET}) {
		t.Errorf("ListDir(the root) sent %v, want the pin, the resolve, the commit and the root tree", sent)
	}
	before := len(h.instance.arrived())
	rest, err := h.client.ListDir(t.Context(), githubTestRef(), root, WithPageBound(2), WithAfter(first.Next))
	if want := []DirEntry{
		{Name: "sub", Path: "sub", SHA: filesPinned, Kind: EntrySubmodule, Size: CountUnknown},
		{Name: "odd", Path: "odd", SHA: filesOdd, Kind: EntryKindUnknown, Size: CountUnknown},
	}; err != nil || !slices.Equal(rest.Items, want) || rest.Next != "" {
		t.Errorf("the root's second page = (%+v, %v), want %+v and no continuation", rest, err, want)
	}
	if sent := h.instance.arrived()[before:]; !slices.Equal(sent, []string{filesRootGET}) {
		t.Errorf("the root's second page sent %v, want the pinned root tree's read alone", sent)
	}
	docs, err := h.client.ListDir(t.Context(), githubTestRef(), TreePath{Ref: "main", Path: "docs"}, WithPageBound(2))
	if err != nil || docs.Next == "" {
		t.Fatalf("listDir(docs) at a bound of 2 = (%+v, %v), want a continuation", docs, err)
	}
	for path, next := range map[string]Cursor{"docs": first.Next, "": docs.Next} {
		before := len(h.instance.arrived())
		_, err := h.client.ListDir(t.Context(), githubTestRef(), TreePath{Ref: "main", Path: path}, WithPageBound(2), WithAfter(next))
		if fe := asError(t, err); fe.Code != CodeCursorInvalid || len(h.instance.arrived()) != before {
			t.Errorf("ListDir(%q) resumed with the other directory's continuation = %v, want %s with nothing sent", path, err, CodeCursorInvalid)
		}
	}
}

func TestGitHubListDirPagesAtItsBoundFromThePinnedTree(t *testing.T) {
	h := githubNewHarness(t, filesRoutes())
	first, err := h.driver.listDir(t.Context(), githubTestRef(), TreePath{Ref: "main", Path: "docs"}, WithPageBound(2))
	if err != nil || len(first.Items) != 2 || first.Items[0].Name != "a.txt" || first.Items[1].Name != "run.sh" || first.Next == "" || first.Partial != nil {
		t.Fatalf("listDir(docs) at a bound of 2 = (%+v, %v), want a.txt, run.sh and a continuation", first, err)
	}
	for name, bound := range map[string]int{"the same bound": 2, "another bound": 5, "the largest bound": math.MaxInt} {
		before := len(h.instance.arrived())
		second, err := h.driver.listDir(t.Context(), githubTestRef(), TreePath{Ref: "main", Path: "docs"}, WithPageBound(bound), WithAfter(first.Next))
		if err != nil || len(second.Items) != 1 || second.Items[0] != (DirEntry{Name: "img", Path: "docs/img", SHA: filesImages, Kind: EntryDir, Size: CountUnknown}) || second.Next != "" {
			t.Errorf("the second page at %s = (%+v, %v), want img and no continuation", name, second, err)
		}
		if sent := h.instance.arrived()[before:]; !slices.Equal(sent, []string{filesDocsGET}) {
			t.Errorf("the second page at %s sent %v, want the pinned tree's read alone", name, sent)
		}
	}
	for _, other := range []struct {
		repo            RepoRef
		ref, path, code string
	}{
		{githubTestRef(), "main", "doc", CodeCursorInvalid},
		{githubTestRef(), "next", "docs", CodeCursorInvalid},
		{githubRepoRef("example/other"), "main", "docs", CodeCursorInvalid},
		{githubTestRef(), "../main", "docs", CodeRefInvalid},
	} {
		before := len(h.instance.arrived())
		_, err := h.driver.listDir(t.Context(), other.repo, TreePath{Ref: other.ref, Path: other.path}, WithPageBound(2), WithAfter(first.Next))
		if fe := asError(t, err); fe.Code != other.code || len(h.instance.arrived()) != before {
			t.Errorf("listDir(%s, %s at %s) resumed with docs' continuation = %v, want %s with nothing sent", other.repo.Selector, other.path, other.ref, err, other.code)
		}
	}
}

func TestGitHubListDirResumesALongRefAndPathWithinTheCursorCap(t *testing.T) {
	ref := strings.Repeat("r", 512)
	outer, inner := "d"+strings.Repeat("x", 254), strings.Repeat("y", 256)
	path := outer + "/" + inner
	const outerTree, innerTree = "9293a4b5c6d7e8f9012345678ab1c2d3e4f50617", "a293a4b5c6d7e8f9012345678ab1c2d3e4f50617"
	routes := filesRoutes()
	routes[filesAt+"commits/"+ref] = filesCommit
	routes[filesRootGET] = `{"sha":"` + filesRoot + `","truncated":false,"tree":[{"path":"` + outer + `","mode":"040000","sha":"` + outerTree + `"}]}`
	routes[filesAt+"git/trees/"+outerTree] = `{"sha":"` + outerTree + `","truncated":false,"tree":[{"path":"` + inner + `","mode":"040000","sha":"` + innerTree + `"}]}`
	routes[filesAt+"git/trees/"+innerTree] = strings.Replace(routes[filesDocsGET], filesDocs, innerTree, 1)
	h := githubNewHarness(t, routes)
	first, err := h.driver.listDir(t.Context(), githubTestRef(), TreePath{Ref: ref, Path: path}, WithPageBound(2))
	if err != nil || len(first.Items) != 2 || first.Next == "" || ValidateCursor(first.Next) != nil {
		t.Fatalf("listDir at a %d-byte ref and a %d-byte path = (%+v, %v), want two entries and a valid continuation", len(ref), len(path), first, err)
	}
	second, err := h.driver.listDir(t.Context(), githubTestRef(), TreePath{Ref: ref, Path: path}, WithPageBound(2), WithAfter(first.Next))
	if err != nil || len(second.Items) != 1 || second.Items[0].Path != path+"/img" {
		t.Errorf("the second page = (%+v, %v), want %s/img", second, err, path)
	}
}

func TestGitHubListDirRefusesAContinuationPastItsTreesLastEntry(t *testing.T) {
	set, err := githubListOptions([]ListOption{WithPageBound(2)})
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	resume := func(t *testing.T, tree, offset string) (*githubHarness, error) {
		t.Helper()
		h := githubNewHarness(t, filesRoutes())
		at := Cursor(h.driver.core.PageCall(transport.CallName{Op: "ListDir", Scope: githubTestRef().Encode(), Ref: "main", Path: "docs"}, &set).MintPosition(githubDirPrefix, tree, offset))
		_, err := h.driver.listDir(t.Context(), githubTestRef(), TreePath{Ref: "main", Path: "docs"}, WithPageBound(2), WithAfter(at))
		return h, err
	}
	for _, offset := range []string{"3", "4"} {
		t.Run("entry_"+offset, func(t *testing.T) {
			h, err := resume(t, filesDocs, offset)
			if codeOf(err) != CodeCursorInvalid {
				t.Errorf("listDir resumed at entry %s of docs' 3 = %v, want cursor_invalid", offset, err)
			}
			if sent := withoutPin(h.instance.arrived()); !slices.Equal(sent, []string{filesDocsGET}) {
				t.Errorf("listDir resumed at entry %s sent %v, want the pinned tree's read alone", offset, sent)
			}
		})
	}
	t.Run("the_zero_tree_id", func(t *testing.T) {
		h, err := resume(t, strings.Repeat("0", 40), "2")
		if sent := h.instance.arrived(); codeOf(err) != CodeCursorInvalid || len(sent) != 0 {
			t.Errorf("listDir resumed at the zero tree id = %v after %v, want %s and nothing sent", err, sent, CodeCursorInvalid)
		}
	})
}

func TestGitHubListDirMarksATruncatedTreesLastPagePartial(t *testing.T) {
	routes := filesRoutes()
	routes[filesDocsGET] = strings.Replace(routes[filesDocsGET], `"truncated":false`, `"truncated":true`, 1)
	h := githubNewHarness(t, routes)
	page, err := h.driver.listDir(t.Context(), githubTestRef(), TreePath{Ref: "main", Path: "docs"})
	want := Partial{Reason: PartialResultWindow, Fetched: 3, OmittedAtLeast: 1}
	if err != nil || len(page.Items) != 3 || page.Next != "" || page.Partial == nil || *page.Partial != want {
		t.Errorf("listDir of a truncated tree = (%+v, %v), want its 3 entries marked %+v, no continuation", page, err, want)
	}
	first, err := h.driver.listDir(t.Context(), githubTestRef(), TreePath{Ref: "main", Path: "docs"}, WithPageBound(2))
	if err != nil || len(first.Items) != 2 || first.Next == "" || first.Partial != nil {
		t.Fatalf("the first of two pages = (%+v, %v), want 2 entries, a continuation and no mark", first, err)
	}
	last, err := h.driver.listDir(t.Context(), githubTestRef(), TreePath{Ref: "main", Path: "docs"}, WithPageBound(2), WithAfter(first.Next))
	if err != nil || len(last.Items) != 1 || last.Next != "" || last.Partial == nil || *last.Partial != want {
		t.Errorf("the last of two pages = (%+v, %v), want 1 entry marked %+v, no continuation", last, err, want)
	}
}

func TestGitHubListDirTraversesNoPageUnderAZeroPageBudget(t *testing.T) {
	h := githubNewHarness(t, filesRoutes())
	first, err := h.driver.listDir(t.Context(), githubTestRef(), TreePath{Ref: "main", Path: "docs"}, WithPageBound(2))
	if err != nil || first.Next == "" {
		t.Fatalf("Setup: listDir = (%+v, %v)", first, err)
	}
	zero := githubNewHarnessOver(t, h.instance, WithListPages(0))
	before := len(h.instance.arrived())
	for _, after := range []Cursor{"", first.Next} {
		page, err := zero.driver.listDir(t.Context(), githubTestRef(), TreePath{Ref: "main", Path: "docs"}, WithPageBound(2), WithAfter(after))
		if err != nil || len(page.Items) != 0 || page.Next != after || page.Partial == nil ||
			*page.Partial != (Partial{Reason: PartialPaginationCap, OmittedAtLeast: 1}) {
			t.Errorf("listDir after %q under WithListPages(0) = (%+v, %v), want no entries, the same continuation, pagination_cap", after, page, err)
		}
	}
	set, err := githubListOptions([]ListOption{WithPageBound(2)})
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	foreign := Cursor(h.driver.core.PageCall(transport.CallName{Op: "ListDir", Scope: githubRepoRef("example/other").Encode(), Ref: "main", Path: "docs"}, &set).MintPosition(githubDirPrefix, filesDocs, "2"))
	for name, test := range map[string]struct {
		code string
		opts []ListOption
	}{
		"another_repositorys_continuation": {CodeCursorInvalid, []ListOption{WithPageBound(2), WithAfter(foreign)}},
		"a_filter":                         {CodeListSinceInvalid, []ListOption{WithSince(time.Unix(1, 0))}},
	} {
		if _, err := zero.driver.listDir(t.Context(), githubTestRef(), TreePath{Ref: "main", Path: "docs"}, test.opts...); asError(t, err).Code != test.code {
			t.Errorf("listDir with %s under WithListPages(0) = %v, want %s", name, err, test.code)
		}
	}
	if sent := h.instance.arrived()[before:]; len(sent) != 0 {
		t.Errorf("listDir under WithListPages(0) sent %v, want nothing", sent)
	}
}

func TestGitHubListDirTakesNoFilter(t *testing.T) {
	for _, test := range []struct {
		name, code string
		opt        ListOption
	}{
		{"since", CodeListSinceInvalid, WithSince(time.Unix(1, 0))},
		{"path", CodeRequestInvalid, WithPath("docs")},
		{"state", CodeRequestInvalid, WithState(ListStateOpen)},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := githubNewHarness(t, filesRoutes())
			_, err := h.driver.listDir(t.Context(), githubTestRef(), TreePath{Ref: "main", Path: "docs"}, test.opt)
			if fe := asError(t, err); fe.Code != test.code || len(h.instance.arrived()) != 0 {
				t.Errorf("listDir = %v after %v, want %s with nothing sent", err, h.instance.arrived(), test.code)
			}
		})
	}
}

// sha256Routes is a SHA-256 repository whose root holds docs, docs holding
// hello.txt and two more entries.
func sha256Routes() map[string]string {
	at := filesAt + "git/"
	return map[string]string{
		filesPin:                       githubServedVersions,
		filesResolve:                   sha256Commit,
		at + "commits/" + sha256Commit: `{"sha":"` + sha256Commit + `","tree":{"sha":"` + sha256Root + `"},"parents":[]}`,
		at + "trees/" + sha256Root:     `{"sha":"` + sha256Root + `","truncated":false,"tree":[{"path":"docs","mode":"040000","sha":"` + sha256Docs + `"}]}`,
		at + "trees/" + sha256Docs: `{"sha":"` + sha256Docs + `","truncated":false,"tree":[` +
			`{"path":"hello.txt","mode":"100644","sha":"` + sha256Blob + `","size":5},` +
			`{"path":"b","mode":"040000","sha":"` + strings.Repeat("3d", 32) + `"},` +
			`{"path":"c","mode":"160000","sha":"` + strings.Repeat("4e", 32) + `"}]}`,
		at + "blobs/" + sha256Blob: "hello",
	}
}

func TestGitHubRepositoryReadsWalkASHA256Repository(t *testing.T) {
	h := githubNewHarness(t, sha256Routes())
	if got, err := h.driver.readFile(t.Context(), githubTestRef(), TreePath{Ref: "main", Path: "docs/hello.txt"}); err != nil || got.SHA != sha256Blob || string(got.Content) != "hello" {
		t.Errorf("readFile in a SHA-256 repository = (%+v, %v), want hello, blob %s", got, err, sha256Blob)
	}
	first, err := h.driver.listDir(t.Context(), githubTestRef(), TreePath{Ref: "main", Path: "docs"}, WithPageBound(2))
	if err != nil || len(first.Items) != 2 || first.Next == "" {
		t.Fatalf("listDir in a SHA-256 repository = (%+v, %v), want two entries and a continuation", first, err)
	}
	before := len(h.instance.arrived())
	last, err := h.driver.listDir(t.Context(), githubTestRef(), TreePath{Ref: "main", Path: "docs"}, WithPageBound(2), WithAfter(first.Next))
	if err != nil || len(last.Items) != 1 || last.Items[0].Kind != EntrySubmodule || last.Next != "" {
		t.Errorf("the second page = (%+v, %v), want the submodule c and no continuation", last, err)
	}
	if sent := h.instance.arrived()[before:]; !slices.Equal(sent, []string{filesAt + "git/trees/" + sha256Docs}) {
		t.Errorf("the second page sent %v, want the pinned 64-digit tree's read alone", sent)
	}
}
