package forgeapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// Expected values are GitLab's repositories API (doc/api/repositories.md):
// "List all repository trees in a project" answers id, name, type, path and
// mode for each entry and no size, takes path, ref and keyset pagination,
// and names a later page by the page_token its next link carries
// (lib/gitlab/pagination/gitaly_keyset_pager.rb); "Retrieve raw blob
// content" answers a blob's bytes by its id. The blob ids are git
// hash-object's, as the GitHub file tests write them.

const (
	glAt      = "GET /api/v4/projects/example%2Fexample/repository/"
	glResolve = glAt + "commits/main?stats=false"
	glRoot    = glAt + "tree?pagination=keyset&per_page=100&ref=" + filesCommit
	glDocs    = glAt + "tree?pagination=keyset&path=docs&per_page=100&ref=" + filesCommit
	glDocsTwo = glAt + "tree?page_token=tok2&pagination=keyset&path=docs&per_page=100&ref=" + filesCommit
	glBlob    = glAt + "blobs/" + filesBlob + "/raw"
	glNext    = `<http://forge.invalid/api/v4/projects/example%2Fexample/repository/tree?page_token=tok2>; rel="next"`
)

// gitlabReply is one answer of a target harness, its status 200 where zero.
type gitlabReply struct {
	header         http.Header
	link, location string
	body           string
	status         int
}

func gitlabTargetHarness(t *testing.T, replies map[string]gitlabReply, opts ...Option) *gitlabHarness {
	t.Helper()
	in := gitlabNewInstance()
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
		case reply.link != "":
			w.Header().Set("Link", reply.link)
		}
		maps.Copy(w.Header(), reply.header)
		if reply.status != 0 {
			w.WriteHeader(reply.status)
		}
		githubWrite(t, w, reply.body)
	}))
	t.Cleanup(in.server.Close)
	return gitlabNewHarnessOver(t, in, opts...)
}

// glRow is one entry a GitLab tree listing answers.
type glRow struct{ id, path, mode string }

func glEntry(row glRow) string {
	kind := map[string]string{"040000": "tree", "160000": "commit"}[row.mode]
	if kind == "" {
		kind = "blob"
	}
	return `{"id":"` + row.id + `","name":"` + row.path[strings.LastIndex(row.path, "/")+1:] + `","type":"` + kind + `","path":"` + row.path + `","mode":"` + row.mode + `"}`
}

func gitlabFiles() map[string]gitlabReply {
	return map[string]gitlabReply{
		glResolve: {body: `{"id":"` + filesCommit + `","parent_ids":[]}`},
		glRoot: {body: "[" + glEntry(glRow{id: filesBlob, path: "top.txt", mode: "100644"}) + "," + glEntry(glRow{id: filesDocs, path: "docs", mode: "040000"}) + "," +
			glEntry(glRow{id: filesLink, path: "link", mode: "120000"}) + "," + glEntry(glRow{id: filesPinned, path: "sub", mode: "160000"}) + "]"},
		glDocs: {body: "[" + glEntry(glRow{id: filesBlob, path: "docs/a.txt", mode: "100644"}) + "," + glEntry(glRow{id: filesScript, path: "docs/run.sh", mode: "100755"}) + "," +
			glEntry(glRow{id: filesImages, path: "docs/img", mode: "040000"}) + "]"},
		glBlob:                                 {body: "hello"},
		glAt + "blobs/" + filesScript + "/raw": {body: ""},
	}
}

func TestGitLabReadFileReadsTheBlobItsPathNames(t *testing.T) {
	for _, test := range []struct {
		path, sha, content string
		walk               []string
	}{
		{"docs/a.txt", filesBlob, "hello", []string{glResolve, glRoot, glDocs, glBlob}},
		{"docs/run.sh", filesScript, "", []string{glResolve, glRoot, glDocs, glAt + "blobs/" + filesScript + "/raw"}},
		{"top.txt", filesBlob, "hello", []string{glResolve, glRoot, glBlob}},
	} {
		t.Run(test.path, func(t *testing.T) {
			h := gitlabTargetHarness(t, gitlabFiles())
			got, err := h.driver.readFile(t.Context(), gitlabRepoRef("example/example"), TreePath{Ref: "main", Path: test.path})
			if err != nil || got.Path != test.path || got.Ref != "main" || got.SHA != test.sha || got.Size != int64(len(test.content)) || string(got.Content) != test.content {
				t.Errorf("readFile(%s) = (%+v, %v), want %q, blob %s", test.path, got, err, test.content, test.sha)
			}
			if sent := h.instance.arrived(); !slices.Equal(sent, test.walk) {
				t.Errorf("readFile(%s) sent %v, want %v: the resolve, one listing per component from the root, the blob", test.path, sent, test.walk)
			}
		})
	}
}

func TestGitLabReadFileRefusesAPathThatIsNoRegularFile(t *testing.T) {
	for _, test := range []struct {
		path, code string
		kind       ErrorKind
		walk       []string
	}{
		{"docs", CodePathKindRefused, KindUnknown, []string{glResolve, glRoot}},
		{"link", CodePathKindRefused, KindUnknown, []string{glResolve, glRoot}},
		{"sub", CodePathKindRefused, KindUnknown, []string{glResolve, glRoot}},
		{"link/x", CodePathKindRefused, KindUnknown, []string{glResolve, glRoot}},
		{"top.txt/x", CodePathKindRefused, KindUnknown, []string{glResolve, glRoot}},
		{"docs/a.txt/x", CodePathKindRefused, KindUnknown, []string{glResolve, glRoot, glDocs}},
		{"docs/img", CodePathKindRefused, KindUnknown, []string{glResolve, glRoot, glDocs}},
		{"docs/missing", "", KindNotFound, []string{glResolve, glRoot, glDocs}},
		{"missing/a.txt", "", KindNotFound, []string{glResolve, glRoot}},
	} {
		t.Run(test.path, func(t *testing.T) {
			h := gitlabTargetHarness(t, gitlabFiles())
			_, err := h.driver.readFile(t.Context(), gitlabRepoRef("example/example"), TreePath{Ref: "main", Path: test.path})
			if fe := asError(t, err); fe.Code != test.code || fe.Kind != test.kind {
				t.Errorf("readFile(%s) = %v (code %q, kind %v), want code %q, kind %v", test.path, err, fe.Code, fe.Kind, test.code, test.kind)
			}
			if position := len(test.walk) - 1; test.kind == KindNotFound && !strings.Contains(asError(t, err).Message, fmt.Sprintf("path component %d is not in its tree", position)) {
				t.Errorf("readFile(%s) = %v, want the message to name path component %d", test.path, err, position)
			}
			if sent := h.instance.arrived(); !slices.Equal(sent, test.walk) {
				t.Errorf("readFile(%s) sent %v, want %v and no blob read", test.path, sent, test.walk)
			}
		})
	}
}

func TestGitLabReadFileKeepsTheFamilysNotFoundForAProvenDirectoryAnswered404(t *testing.T) {
	replies := gitlabFiles()
	replies[glDocs] = gitlabReply{status: http.StatusNotFound, body: `{"message":"404 Tree Not Found"}`}
	h := gitlabTargetHarness(t, replies)
	_, err := h.driver.readFile(t.Context(), gitlabRepoRef("example/example"), TreePath{Ref: "main", Path: "docs/a.txt"})
	if fe := asError(t, err); fe.Kind != KindNotFound || fe.Code != CodeRepoOrPRNotVisible || fe.Status != http.StatusNotFound {
		t.Errorf("readFile with docs' listing answered 404 = %v, want %v, %s, 404", err, KindNotFound, CodeRepoOrPRNotVisible)
	}
	if sent, want := h.instance.arrived(), []string{glResolve, glRoot, glDocs}; !slices.Equal(sent, want) {
		t.Errorf("readFile sent %v, want %v", sent, want)
	}
}

func TestGitLabRepoReadsRefuseTheirInputsBeforeAnyRequest(t *testing.T) {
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
			h := gitlabTargetHarness(t, gitlabFiles())
			_, err := h.client.ReadFile(t.Context(), gitlabRepoRef("example/example"), TreePath{Ref: test.ref, Path: test.path}, test.opts...)
			if fe := asError(t, err); fe.Code != test.code {
				t.Errorf("ReadFile = %v, want %s", err, test.code)
			}
			if sent := h.instance.arrived(); len(sent) != 0 {
				t.Errorf("ReadFile sent %v, want nothing", sent)
			}
			if test.list == "" {
				return
			}
			_, err = h.client.ListDir(t.Context(), gitlabRepoRef("example/example"), TreePath{Ref: test.ref, Path: test.path})
			if fe := asError(t, err); fe.Code != test.list || len(h.instance.arrived()) != 0 {
				t.Errorf("ListDir = %v after %v, want %s with nothing sent", err, h.instance.arrived(), test.list)
			}
		})
	}
}

// pagedDocs is gitlabFiles with docs listed in two keyset pages, a.txt on
// the second: GitLab links a next page only from a full one.
func pagedDocs() map[string]gitlabReply {
	full := make([]string, 0, 100)
	for i := range 100 {
		full = append(full, glEntry(glRow{id: fmt.Sprintf("%040x", i+1), path: fmt.Sprintf("docs/f%03d", i), mode: "100644"}))
	}
	replies := gitlabFiles()
	replies[glDocs] = gitlabReply{link: glNext, body: "[" + strings.Join(full, ",") + "]"}
	replies[glDocsTwo] = gitlabReply{body: "[" + glEntry(glRow{id: filesBlob, path: "docs/a.txt", mode: "100644"}) + "]"}
	return replies
}

func TestGitLabReadFileFindsAnEntryOnALaterPageWithinTheBudget(t *testing.T) {
	read := func(t *testing.T, replies map[string]gitlabReply) (*gitlabHarness, File, error) {
		t.Helper()
		h := gitlabTargetHarness(t, replies)
		got, err := h.driver.readFile(t.Context(), gitlabRepoRef("example/example"), TreePath{Ref: "main", Path: "docs/a.txt"})
		return h, got, err
	}
	third, toThird := strings.Replace(glDocsTwo, "tok2", "tok3", 1), strings.Replace(glNext, "tok2", "tok3", 1)
	entry := "[" + glEntry(glRow{id: filesBlob, path: "docs/a.txt", mode: "100644"}) + "]"
	t.Run("found_on_the_second_page", func(t *testing.T) {
		h, got, err := read(t, pagedDocs())
		if err != nil || string(got.Content) != "hello" {
			t.Fatalf("readFile(docs/a.txt) on docs' second page = (%+v, %v), want hello", got, err)
		}
		if sent, want := h.instance.arrived(), []string{glResolve, glRoot, glDocs, glDocsTwo, glBlob}; !slices.Equal(sent, want) {
			t.Errorf("readFile sent %v, want %v: the second page by the page token its next link names", sent, want)
		}
	})
	for _, test := range []struct {
		name    string
		replies map[string]gitlabReply
		sent    []string
	}{
		{"a_page_naming_its_own_token", map[string]gitlabReply{glDocsTwo: {link: glNext, body: "[]"}}, []string{glResolve, glRoot, glDocs, glDocsTwo}},
		{"a_cycle_through_a_later_page", map[string]gitlabReply{glDocsTwo: {link: toThird, body: "[]"}, third: {link: glNext, body: "[]"}}, []string{glResolve, glRoot, glDocs, glDocsTwo, third}},
		{"a_match_on_a_page_naming_a_token_read_before", map[string]gitlabReply{glDocsTwo: {link: toThird, body: "[]"}, third: {link: glNext, body: entry}}, []string{glResolve, glRoot, glDocs, glDocsTwo, third}},
	} {
		t.Run(test.name, func(t *testing.T) {
			replies := pagedDocs()
			maps.Copy(replies, test.replies)
			h, _, err := read(t, replies)
			if asError(t, err).Code != CodeAnswerMismatch {
				t.Errorf("readFile = %v, want %s", err, CodeAnswerMismatch)
			}
			if sent := h.instance.arrived(); !slices.Equal(sent, test.sent) {
				t.Errorf("readFile sent %v, want %v", sent, test.sent)
			}
		})
	}
	for _, test := range []struct {
		name  string
		pages int
		walk  []string
	}{
		{"one_page", 1, []string{glResolve, glRoot, glDocs}},
		{"no_page", 0, []string{glResolve}},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := gitlabTargetHarness(t, pagedDocs(), WithListPages(test.pages))
			_, err := h.driver.readFile(t.Context(), gitlabRepoRef("example/example"), TreePath{Ref: "main", Path: "docs/a.txt"})
			if fe := asError(t, err); fe.Code != CodeListIncomplete || fe.Kind != KindUpstream || fe.Retryable || fe.Status != 0 {
				t.Errorf("readFile under WithListPages(%d) = %v, want %s, upstream, not retryable, no status", test.pages, err, CodeListIncomplete)
			}
			if sent := h.instance.arrived(); !slices.Equal(sent, test.walk) {
				t.Errorf("readFile under WithListPages(%d) sent %v, want %v", test.pages, sent, test.walk)
			}
		})
	}
}

func TestGitLabReadFileRefusesAnAnswerItCannotTrust(t *testing.T) {
	docs := func(entries ...string) gitlabReply { return gitlabReply{body: "[" + strings.Join(entries, ",") + "]"} }
	for _, test := range []struct {
		name  string
		reply gitlabReply
	}{
		{"short_entry_id", docs(glEntry(glRow{id: "b6fc4c6", path: "docs/a.txt", mode: "100644"}))},
		{"id_of_the_other_width", docs(glEntry(glRow{id: sha256Blob, path: "docs/a.txt", mode: "100644"}))},
		{"all_zero_id", docs(glEntry(glRow{id: strings.Repeat("0", 40), path: "docs/a.txt", mode: "100644"}))},
		{"no_mode", docs(glEntry(glRow{id: filesBlob, path: "docs/a.txt", mode: ""}))},
		{"mode_not_octal", docs(glEntry(glRow{id: filesBlob, path: "docs/a.txt", mode: "10064x"}))},
		{"name_with_separator", docs(`{"id":"` + filesBlob + `","name":"a.txt/b","type":"blob","path":"docs/a.txt/b","mode":"100644"}`)},
		{"dot_dot_name", docs(`{"id":"` + filesBlob + `","name":"..","type":"blob","path":"docs/..","mode":"100644"}`)},
		{"a_row_of_another_directory", docs(`{"id":"` + filesBlob + `","name":"a.txt","type":"blob","path":"docs/other/a.txt","mode":"100644"}`)},
		{"duplicate_name", docs(glEntry(glRow{id: filesBlob, path: "docs/a.txt", mode: "100644"}), glEntry(glRow{id: filesScript, path: "docs/a.txt", mode: "100755"}))},
		{"no_entry_list", gitlabReply{body: "null"}},
		{"next_link_without_a_token", gitlabReply{link: `<http://forge.invalid/api/v4/projects/1/repository/tree?ref=x>; rel="next"`, body: "[]"}},
		{"next_link_without_a_target", gitlabReply{link: `rel="next"`, body: "[]"}},
		{"a_link_field_it_cannot_read", gitlabReply{link: `<http://forge.invalid/api/v4/projects/1/repository/tree?page_token=b>; rel="next"; title="open`, body: "[]"}},
		{"two_page_tokens", gitlabReply{link: `<http://forge.invalid/api/v4/projects/1/repository/tree?page_token=b&page_token=c>; rel="next"`, body: "[]"}},
		{"an_empty_page_token", gitlabReply{link: `<http://forge.invalid/api/v4/projects/1/repository/tree?page_token=>; rel="next"`, body: "[]"}},
		{"a_next_query_that_does_not_parse", gitlabReply{link: `<http://forge.invalid/api/v4/projects/1/repository/tree?page_token=b&x=%zz>; rel="next"`, body: "[]"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			replies := gitlabFiles()
			replies[glDocs] = test.reply
			h := gitlabTargetHarness(t, replies)
			_, err := h.driver.readFile(t.Context(), gitlabRepoRef("example/example"), TreePath{Ref: "main", Path: "docs/a.txt"})
			if fe := asError(t, err); fe.Code != CodeAnswerMismatch || fe.Kind != KindUpstream {
				t.Errorf("readFile = %v, want %s, %v", err, CodeAnswerMismatch, KindUpstream)
			}
			if sent, want := h.instance.arrived(), []string{glResolve, glRoot, glDocs}; !slices.Equal(sent, want) {
				t.Errorf("readFile sent %v, want %v, ending at the altered answer", sent, want)
			}
		})
	}
}

func TestGitLabReadFileHoldsTheBlobToItsIdAndCap(t *testing.T) {
	for _, test := range []struct {
		name, body, code string
		opts             []ReadOption
	}{
		{"another_blobs_bytes", "hellO", CodeAnswerMismatch, nil},
		{"over_the_cap", "hello", CodeResponseTooLarge, []ReadOption{WithMaxBytes(4)}},
	} {
		t.Run(test.name, func(t *testing.T) {
			replies := gitlabFiles()
			replies[glBlob] = gitlabReply{body: test.body}
			h := gitlabTargetHarness(t, replies)
			got, err := h.driver.readFile(t.Context(), gitlabRepoRef("example/example"), TreePath{Ref: "main", Path: "docs/a.txt"}, test.opts...)
			if fe := asError(t, err); fe.Code != test.code || got.Content != nil {
				t.Errorf("readFile = (%d bytes, %v), want %s and no bytes", len(got.Content), err, test.code)
			}
			if sent, want := h.instance.arrived(), []string{glResolve, glRoot, glDocs, glBlob}; !slices.Equal(sent, want) {
				t.Errorf("readFile sent %v, want %v", sent, want)
			}
		})
	}
	h := gitlabTargetHarness(t, gitlabFiles())
	if got, err := h.driver.readFile(t.Context(), gitlabRepoRef("example/example"), TreePath{Ref: "main", Path: "docs/a.txt"}, WithMaxBytes(5)); err != nil || string(got.Content) != "hello" {
		t.Errorf("readFile at exactly the cap = (%+v, %v), want hello", got, err)
	}
}

// GitLab answers a moved project's path with a 301 to its route by id
// (lib/api/helpers.rb:200-204), whose project one further read names; the
// read after the hop may answer, or refuse a ref or blob the new home lacks.
func TestGitLabRepositoryReadsRefuseAMoveMetOnAnyRead(t *testing.T) {
	home := gitlabReply{body: `{"id":9,"path_with_namespace":"example/renamed","namespace":{"id":7,"kind":"group","full_path":"example"}}`}
	readFile := func(h *gitlabHarness) error {
		_, err := h.driver.readFile(t.Context(), gitlabRepoRef("example/example"), TreePath{Ref: "main", Path: "docs/a.txt"})
		return err
	}
	for _, test := range []struct {
		name, at string
		read     func(h *gitlabHarness) error
		before   []string
	}{
		{"resolve_ref", glResolve, func(h *gitlabHarness) error {
			_, err := h.driver.resolveRef(t.Context(), gitlabRepoRef("example/example"), "main")
			return err
		}, nil},
		{"read_file_tree", glDocs, readFile, []string{glResolve, glRoot}},
		{"read_file_blob", glBlob, readFile, []string{glResolve, glRoot, glDocs}},
		{"list_dir_tree", glDocs, func(h *gitlabHarness) error {
			_, err := h.driver.listDir(t.Context(), gitlabRepoRef("example/example"), TreePath{Ref: "main", Path: "docs"})
			return err
		}, []string{glResolve, glRoot}},
	} {
		for _, after := range []struct {
			name  string
			reply func(answered gitlabReply) gitlabReply
		}{
			{"answered", func(answered gitlabReply) gitlabReply { return answered }},
			{"not_found", func(gitlabReply) gitlabReply {
				return gitlabReply{status: http.StatusNotFound, body: `{"message":"404 Not Found"}`}
			}},
		} {
			t.Run(test.name+"/"+after.name, func(t *testing.T) {
				replies := gitlabFiles()
				moved := strings.Replace(test.at, "/projects/example%2Fexample/", "/projects/9/", 1)
				replies[moved], replies[test.at] = after.reply(replies[test.at]), gitlabReply{location: strings.TrimPrefix(moved, "GET ")}
				replies["GET /api/v4/projects/9"] = home
				h := gitlabTargetHarness(t, replies)
				err := test.read(h)
				if fe := asError(t, err); fe.Code != CodeRepoRefStale || fe.Kind != KindMoved || fe.Moved == nil || fe.Moved.ForgeID != 9 ||
					fe.Moved.To == nil || fe.Moved.To.Ref.Selector != "example/renamed" {
					t.Errorf("a move met at %s = %v, want %s naming example/renamed", test.at, err, CodeRepoRefStale)
				}
				want := append(slices.Clone(test.before), test.at, moved, "GET /api/v4/projects/9")
				if sent := h.instance.arrived(); !slices.Equal(sent, want) {
					t.Errorf("sent %v, want %v: the hop and the new home's read after the reads before it", sent, want)
				}
			})
		}
	}
}

// GitLab's hop replaces only the project's path with its id (lib/api/helpers.rb
// url_with_project_id).
func TestGitLabResolveRefOfASlashRefOnAMovedProjectRefusesWithItsNewHome(t *testing.T) {
	const at = glAt + "commits/feature%2Fx?stats=false"
	moved := strings.Replace(at, "/projects/example%2Fexample/", "/projects/9/", 1)
	replies := gitlabFiles()
	replies[at], replies[moved] = gitlabReply{location: strings.TrimPrefix(moved, "GET ")}, replies[glResolve]
	replies["GET /api/v4/projects/9"] = gitlabReply{body: `{"id":9,"path_with_namespace":"example/renamed","namespace":{"id":7,"kind":"group","full_path":"example"}}`}
	h := gitlabTargetHarness(t, replies)
	_, err := h.driver.resolveRef(t.Context(), gitlabRepoRef("example/example"), "feature/x")
	if fe := asError(t, err); fe.Code != CodeRepoRefStale || fe.Moved == nil || fe.Moved.ForgeID != 9 ||
		fe.Moved.To == nil || fe.Moved.To.Ref.Selector != "example/renamed" {
		t.Errorf("ResolveRef(feature/x) on a moved project = %v, want %s naming example/renamed", err, CodeRepoRefStale)
	}
	if sent := h.instance.arrived(); !slices.Equal(sent, []string{at, moved, "GET /api/v4/projects/9"}) {
		t.Errorf("sent %v, want the hop, then the new home's read", sent)
	}
}

// cancelOnRead ends a context at the first read of the body of the answer
// to target, the moment a read after a hop can see the context end.
type cancelOnRead struct {
	base   http.RoundTripper
	cancel context.CancelFunc
	target string
}

func (c cancelOnRead) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := c.base.RoundTrip(r)
	if err == nil && r.Method+" "+r.URL.RequestURI() == c.target {
		resp.Body = cancelledBody{resp.Body, c.cancel}
	}
	return resp, err
}

type cancelledBody struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (b cancelledBody) Read([]byte) (int, error) {
	b.cancel()
	return 0, context.Canceled
}

// A context that ends while the answer after a hop is read answers the
// context's sentinel, never the moved refusal.
func TestGitLabRepositoryReadsAnswerTheContextsEndAfterAHop(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	moved := strings.Replace(glResolve, "/projects/example%2Fexample/", "/projects/9/", 1)
	replies := gitlabFiles()
	replies[moved], replies[glResolve] = replies[glResolve], gitlabReply{location: strings.TrimPrefix(moved, "GET ")}
	replies["GET /api/v4/projects/9"] = gitlabReply{body: `{"id":9,"path_with_namespace":"example/renamed","namespace":{"id":7,"kind":"group","full_path":"example"}}`}
	in := gitlabTargetHarness(t, replies).instance
	h := gitlabNewHarnessOver(t, in, WithWireTransport(cancelOnRead{base: in.server.Client().Transport, cancel: cancel, target: moved}))
	if _, err := h.driver.resolveRef(ctx, gitlabRepoRef("example/example"), "main"); !errors.Is(err, context.Canceled) {
		t.Errorf("resolveRef cancelled after a hop = %v, want %v", err, context.Canceled)
	}
	if sent := in.arrived(); !slices.Equal(sent, []string{glResolve, moved}) {
		t.Errorf("resolveRef cancelled after a hop sent %v, want the hop alone and no read of the new home", sent)
	}
}

// The transport answers a redirected answer whose body the context cut
// beside the context's error, so unmoved meets a hop and a context's end
// together: the context's end is the answer, and no new home is read.
func TestGitLabUnmovedAnswersAContextsEndBesideAHop(t *testing.T) {
	h := gitlabTargetHarness(t, gitlabFiles())
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	hop := &transport.Response{Status: http.StatusOK, Redirected: true, Ended: h.instance.server.URL + "/api/v4/projects/9/repository/commits/main"}
	if err := h.driver.unmoved(ctx, "ResolveRef", hop, context.Canceled); !errors.Is(err, context.Canceled) {
		t.Errorf("unmoved(a hop beside %v) = %v, want the context's error", context.Canceled, err)
	}
	if sent := h.instance.arrived(); len(sent) != 0 {
		t.Errorf("unmoved(a hop beside %v) sent %v, want nothing", context.Canceled, sent)
	}
}

func TestGitLabListDirListsADirectorysEntries(t *testing.T) {
	h := gitlabTargetHarness(t, gitlabFiles())
	page, err := h.driver.listDir(t.Context(), gitlabRepoRef("example/example"), TreePath{Ref: "main", Path: "docs"})
	want := []DirEntry{
		{Name: "a.txt", Path: "docs/a.txt", SHA: filesBlob, Kind: EntryFile, Size: CountUnknown},
		{Name: "run.sh", Path: "docs/run.sh", SHA: filesScript, Kind: EntryFile, Size: CountUnknown},
		{Name: "img", Path: "docs/img", SHA: filesImages, Kind: EntryDir, Size: CountUnknown},
	}
	if err != nil || !slices.Equal(page.Items, want) || page.Next != "" || page.Partial != nil {
		t.Fatalf("listDir(docs) = (%+v, %v), want %+v, complete", page, err, want)
	}
	if sent, walk := h.instance.arrived(), []string{glResolve, glRoot, glDocs}; !slices.Equal(sent, walk) {
		t.Errorf("listDir sent %v, want %v: the resolve, the root's listing finding docs, docs' own listing", sent, walk)
	}
	for _, test := range []struct {
		path, code string
		walk       []string
	}{
		{"docs/a.txt", CodePathKindRefused, []string{glResolve, glRoot, glDocs}},
		{"docs/missing", "", []string{glResolve, glRoot, glDocs}},
	} {
		h := gitlabTargetHarness(t, gitlabFiles())
		_, err := h.driver.listDir(t.Context(), gitlabRepoRef("example/example"), TreePath{Ref: "main", Path: test.path})
		if fe := asError(t, err); fe.Code != test.code {
			t.Errorf("listDir(%s) = %v, want code %q", test.path, err, test.code)
		}
		if sent := h.instance.arrived(); !slices.Equal(sent, test.walk) {
			t.Errorf("listDir(%s) sent %v, want %v", test.path, sent, test.walk)
		}
	}
}

func TestGitLabListDirListsTheRootForTheEmptyPath(t *testing.T) {
	first := glAt + "tree?pagination=keyset&per_page=2&ref=" + filesCommit
	second := glAt + "tree?page_token=tok2&pagination=keyset&per_page=2&ref=" + filesCommit
	replies := gitlabFiles()
	replies[first] = gitlabReply{link: glNext, body: "[" + glEntry(glRow{id: filesBlob, path: "top.txt", mode: "100644"}) + "," + glEntry(glRow{id: filesDocs, path: "docs", mode: "040000"}) + "]"}
	replies[second] = gitlabReply{body: "[" + glEntry(glRow{id: filesLink, path: "link", mode: "120000"}) + "," + glEntry(glRow{id: filesPinned, path: "sub", mode: "160000"}) + "]"}
	replies[glAt+"tree?pagination=keyset&path=docs&per_page=2&ref="+filesCommit] = gitlabReply{link: glNext, body: "[" + glEntry(glRow{id: filesBlob, path: "docs/a.txt", mode: "100644"}) + "," + glEntry(glRow{id: filesScript, path: "docs/run.sh", mode: "100755"}) + "]"}
	h := gitlabTargetHarness(t, replies)
	repo, root := gitlabRepoRef("example/example"), TreePath{Ref: "main"}
	page, err := h.client.ListDir(t.Context(), repo, root, WithPageBound(2))
	want := []DirEntry{
		{Name: "top.txt", Path: "top.txt", SHA: filesBlob, Kind: EntryFile, Size: CountUnknown},
		{Name: "docs", Path: "docs", SHA: filesDocs, Kind: EntryDir, Size: CountUnknown},
	}
	if err != nil || !slices.Equal(page.Items, want) || page.Next == "" {
		t.Fatalf("listDir(the root) at a bound of 2 = (%+v, %v), want %+v and a continuation", page, err, want)
	}
	if sent := h.instance.arrived(); !slices.Equal(sent, []string{glResolve, first}) {
		t.Errorf("ListDir(the root) sent %v, want the resolve and the root's listing", sent)
	}
	before := len(h.instance.arrived())
	rest, err := h.client.ListDir(t.Context(), repo, root, WithPageBound(2), WithAfter(page.Next))
	if want := []DirEntry{
		{Name: "link", Path: "link", SHA: filesLink, Kind: EntrySymlink, Size: CountUnknown},
		{Name: "sub", Path: "sub", SHA: filesPinned, Kind: EntrySubmodule, Size: CountUnknown},
	}; err != nil || !slices.Equal(rest.Items, want) || rest.Next != "" {
		t.Errorf("the root's second page = (%+v, %v), want %+v and no continuation", rest, err, want)
	}
	if sent := h.instance.arrived()[before:]; !slices.Equal(sent, []string{second}) {
		t.Errorf("the root's second page sent %v, want the pinned commit's root listing by the page token alone", sent)
	}
	docs, err := h.client.ListDir(t.Context(), repo, TreePath{Ref: "main", Path: "docs"}, WithPageBound(2))
	if err != nil || docs.Next == "" {
		t.Fatalf("listDir(docs) at a bound of 2 = (%+v, %v), want a continuation", docs, err)
	}
	for path, next := range map[string]Cursor{"docs": page.Next, "": docs.Next} {
		before := len(h.instance.arrived())
		_, err := h.client.ListDir(t.Context(), repo, TreePath{Ref: "main", Path: path}, WithPageBound(2), WithAfter(next))
		if fe := asError(t, err); fe.Code != CodeCursorInvalid || len(h.instance.arrived()) != before {
			t.Errorf("ListDir(%q) resumed with the other directory's continuation = %v, want %s with nothing sent", path, err, CodeCursorInvalid)
		}
	}
	replies[first] = gitlabReply{body: "[" + glEntry(glRow{id: filesBlob, path: "docs/top.txt", mode: "100644"}) + "]"}
	if got, err := gitlabTargetHarness(t, replies).client.ListDir(t.Context(), repo, root, WithPageBound(2)); asError(t, err).Code != CodeAnswerMismatch || len(got.Items) != 0 || got.Next != "" {
		t.Errorf("ListDir(the root) answered a row whose path is not its name = (%+v, %v), want %s and no page", got, err, CodeAnswerMismatch)
	}
}

func TestGitLabListDirPagesByTheTokenItsNextLinkNames(t *testing.T) {
	first := glAt + "tree?pagination=keyset&path=docs&per_page=2&ref=" + filesCommit
	second := glAt + "tree?page_token=tok2&pagination=keyset&path=docs&per_page=2&ref=" + filesCommit
	replies := gitlabFiles()
	replies[first] = gitlabReply{link: glNext, body: "[" + glEntry(glRow{id: filesBlob, path: "docs/a.txt", mode: "100644"}) + "," + glEntry(glRow{id: filesScript, path: "docs/run.sh", mode: "100755"}) + "]"}
	replies[second] = gitlabReply{body: "[" + glEntry(glRow{id: filesImages, path: "docs/img", mode: "040000"}) + "]"}
	replies[strings.Replace(second, "per_page=2", "per_page=1", 1)] = replies[second]
	h := gitlabTargetHarness(t, replies)
	page, err := h.driver.listDir(t.Context(), gitlabRepoRef("example/example"), TreePath{Ref: "main", Path: "docs"}, WithPageBound(2))
	if err != nil || len(page.Items) != 2 || page.Next == "" {
		t.Fatalf("listDir page 1 = (%+v, %v), want two entries and a continuation", page, err)
	}
	before := len(h.instance.arrived())
	last, err := h.driver.listDir(t.Context(), gitlabRepoRef("example/example"), TreePath{Ref: "main", Path: "docs"}, WithPageBound(2), WithAfter(page.Next))
	if err != nil || len(last.Items) != 1 || last.Items[0].Path != "docs/img" || last.Next != "" {
		t.Errorf("listDir page 2 = (%+v, %v), want docs/img and no continuation", last, err)
	}
	if sent := h.instance.arrived()[before:]; !slices.Equal(sent, []string{second}) {
		t.Errorf("page 2 sent %v, want the pinned commit's listing by the page token alone", sent)
	}
	before = len(h.instance.arrived())
	full, err := h.driver.listDir(t.Context(), gitlabRepoRef("example/example"), TreePath{Ref: "main", Path: "docs"}, WithPageBound(1), WithAfter(page.Next))
	if err != nil || len(full.Items) != 1 || full.Next != "" {
		t.Errorf("listDir page 2 under bound 1, a full page with no next link = (%+v, %v), want docs/img and no continuation", full, err)
	}
	if sent := h.instance.arrived()[before:]; !slices.Equal(sent, []string{strings.Replace(second, "per_page=2", "per_page=1", 1)}) {
		t.Errorf("page 2 under bound 1 sent %v, want the listing at per_page=1", sent)
	}
	for _, test := range []struct {
		name, ref, path string
		opts            []ListOption
		code            string
	}{
		{"another_path", "main", "docs/img", []ListOption{WithPageBound(2), WithAfter(page.Next)}, CodeCursorInvalid},
		{"another_ref", "dev", "docs", []ListOption{WithPageBound(2), WithAfter(page.Next)}, CodeCursorInvalid},
		{"another_repository", "main", "docs", []ListOption{WithPageBound(2), WithAfter(page.Next)}, CodeCursorInvalid},
		{"not_minted", "main", "docs", []ListOption{WithAfter("t" + filesCommit + ".dG9rMg.x")}, CodeCursorInvalid},
		{"since", "main", "docs", []ListOption{WithSince(time.Unix(1, 0))}, CodeListSinceInvalid},
	} {
		t.Run(test.name, func(t *testing.T) {
			repo := gitlabRepoRef("example/example")
			if test.name == "another_repository" {
				repo = gitlabRepoRef("example/other")
			}
			from := len(h.instance.arrived())
			_, err := h.driver.listDir(t.Context(), repo, TreePath{Ref: test.ref, Path: test.path}, test.opts...)
			if fe := asError(t, err); fe.Code != test.code {
				t.Errorf("listDir = %v, want %s", err, test.code)
			}
			if sent := h.instance.arrived()[from:]; len(sent) != 0 {
				t.Errorf("listDir sent %v, want nothing", sent)
			}
		})
	}
	type listingCursor struct{ sha, token string }
	minted := func(at listingCursor) Cursor {
		return Cursor(h.driver.core.PageCall(transport.CallName{Op: "ListDir", Scope: gitlabRepoRef("example/example").Encode(), Ref: "main", Path: "docs"}, &transport.ListSettings{PageBound: 2}).MintPosition("t", at.sha, at.token))
	}
	for _, test := range []struct {
		name    string
		cursor  Cursor
		refused bool
	}{
		{"control", minted(listingCursor{sha: filesCommit, token: "dG9rMg"}), false},
		{"no_commit_id", minted(listingCursor{sha: "main", token: "dG9rMg"}), true},
		{"a_zero_commit_id", minted(listingCursor{sha: strings.Repeat("0", 40), token: "dG9rMg"}), true},
		{"no_token", minted(listingCursor{sha: filesCommit, token: ""}), true},
		{"token_not_base64url", minted(listingCursor{sha: filesCommit, token: "tok+2"}), true},
	} {
		t.Run(test.name, func(t *testing.T) {
			from := len(h.instance.arrived())
			_, err := h.driver.listDir(t.Context(), gitlabRepoRef("example/example"), TreePath{Ref: "main", Path: "docs"}, WithPageBound(2), WithAfter(test.cursor))
			sent := h.instance.arrived()[from:]
			switch {
			case !test.refused && (err != nil || !slices.Equal(sent, []string{second})):
				t.Errorf("listDir from a minted position = %v after %v, want page 2 read", err, sent)
			case test.refused && (asError(t, err).Code != CodeCursorInvalid || len(sent) != 0):
				t.Errorf("listDir from %q = %v after %v, want %s with nothing sent", test.cursor, err, sent, CodeCursorInvalid)
			}
		})
	}
	unpaged := gitlabNewHarnessOver(t, h.instance, WithListPages(0))
	before = len(h.instance.arrived())
	if got, err := unpaged.driver.listDir(t.Context(), gitlabRepoRef("example/example"), TreePath{Ref: "main", Path: "docs"}, WithPageBound(2), WithAfter(page.Next)); err != nil ||
		got.Next != page.Next || got.Partial == nil || got.Partial.Reason != PartialPaginationCap || len(h.instance.arrived()) != before {
		t.Errorf("listDir under WithListPages(0) = (%+v, %v) after %v, want the same continuation, pagination_cap, nothing sent", got, err, h.instance.arrived()[before:])
	}
}

// The refusal is the listing's answer refused: it carries that answer's status and
// budget figures, and the failure is logged as every failure is.
func TestGitLabListDirRefusesATokenNoContinuationCanCarry(t *testing.T) {
	replies := gitlabFiles()
	replies[glDocs] = gitlabReply{
		link:   `<http://forge.invalid/api/v4/projects/1/repository/tree?page_token=` + strings.Repeat("a", 3100) + `>; rel="next"`,
		header: http.Header{"Ratelimit-Name": {"throttle_authenticated_api"}, "Ratelimit-Remaining": {"1234"}, "Ratelimit-Reset": {"1790000000"}},
		body:   replies[glDocs].body,
	}
	var logged bytes.Buffer
	h := gitlabTargetHarness(t, replies, WithLogger(slog.New(slog.NewJSONHandler(&logged, &slog.HandlerOptions{Level: slog.LevelDebug}))))
	page, err := h.driver.listDir(t.Context(), gitlabRepoRef("example/example"), TreePath{Ref: "main", Path: "docs"})
	fe := asError(t, err)
	if fe.Code != CodeAnswerMismatch || fe.Kind != KindUpstream || fe.Status != http.StatusOK || page.Items != nil {
		t.Errorf("listDir with a 3,100-byte next page token = (%+v, %v), want %s on the listing's answer, status 200, and no entries", page, err, CodeAnswerMismatch)
	}
	if fe.Remaining != 1234 || fe.Pool != "throttle_authenticated_api" || !fe.Reset.Equal(time.Unix(1790000000, 0)) {
		t.Errorf("listDir's refusal = remaining %d pool %q reset %v, want the listing's own figures", fe.Remaining, fe.Pool, fe.Reset)
	}
	var warned []map[string]any
	for line := range bytes.Lines(logged.Bytes()) {
		var record map[string]any
		if err := json.Unmarshal(line, &record); err != nil {
			t.Fatalf("Setup: decoding a logged line %q: %v", line, err)
		}
		if record["level"] == "WARN" && record["op"] == "ListDir" {
			warned = append(warned, record)
		}
	}
	if len(warned) != 1 || warned[0]["code"] != CodeAnswerMismatch || warned[0]["status"] != float64(http.StatusOK) || fe.DiagID == "" || warned[0]["diag_id"] != fe.DiagID {
		t.Errorf("the logged WARN lines for ListDir = %v, want one, %s at status 200 with the error's diag_id %q", warned, CodeAnswerMismatch, fe.DiagID)
	}
}

func TestGitLabRepositoryReadsWalkASHA256Repository(t *testing.T) {
	at := glAt + "tree?pagination=keyset"
	replies := map[string]gitlabReply{
		glResolve:                                {body: `{"id":"` + sha256Commit + `","parent_ids":[]}`},
		at + "&per_page=100&ref=" + sha256Commit: {body: "[" + glEntry(glRow{id: sha256Docs, path: "docs", mode: "040000"}) + "]"},
		at + "&path=docs&per_page=100&ref=" + sha256Commit: {body: "[" + glEntry(glRow{id: sha256Blob, path: "docs/hello.txt", mode: "100644"}) + "]"},
		glAt + "blobs/" + sha256Blob + "/raw":              {body: "hello"},
	}
	h := gitlabTargetHarness(t, replies)
	if got, err := h.driver.readFile(t.Context(), gitlabRepoRef("example/example"), TreePath{Ref: "main", Path: "docs/hello.txt"}); err != nil || got.SHA != sha256Blob || string(got.Content) != "hello" {
		t.Errorf("readFile in a SHA-256 repository = (%+v, %v), want hello, blob %s", got, err, sha256Blob)
	}
}
