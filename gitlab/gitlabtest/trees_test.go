package gitlabtest_test

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/gitlab/gitlabtest"
)

func TestTheFakeServesACommitsFilesToTheClient(t *testing.T) {
	f := seeded(t)
	c := f.Client(t, "glpat-example")
	file, err := c.ReadFile(t.Context(), exampleRef, forgeapi.TreePath{Ref: "example-feature", Path: "docs/a.txt"})
	if err != nil || string(file.Content) != "hello" || file.Ref != "example-feature" || file.SHA != "b6fc4c620b67d95f953a5c1c1230aaab5db5a1b0" {
		t.Errorf("ReadFile on a branch = (%+v, %v), want hello held to its blob id, under the ref as asked", file, err)
	}
	page, err := c.ListDir(t.Context(), exampleRef, forgeapi.TreePath{Ref: "main"})
	if err != nil || len(page.Items) != 1 || page.Items[0].Path != "docs" || page.Items[0].Kind != forgeapi.EntryDir {
		t.Errorf("ListDir at the root = (%+v, %v), want the docs directory", page, err)
	}
}

// dTree is git's id of directory d below: a and b the same one-byte blob,
// c another (`git mktree`).
const dTree = "2679cc52d4fabb04f4e1663e660a83fafd8828c4"

// oneBlob is git's id of the blob "1", which d/a and d/b hold.
const oneBlob = "56a6051ca2b02b04ef92d5150c9ef600403cb1de"

// gitalyRow is the row a Gitaly page token names: its path and the listed
// tree's id.
type gitalyRow struct{ file, tree string }

// gitalyToken is a page token as Gitaly mints one: standard base64 of the
// JSON of the row (gitaly-src 19.6.3
// internal/gitaly/service/commit/get_tree_entries.go, encodePageToken).
func gitalyToken(t *testing.T, row gitalyRow) string {
	t.Helper()
	b, err := json.Marshal(map[string]string{"file_name": row.file, "tree_oid": row.tree})
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	return base64.StdEncoding.EncodeToString(b)
}

func TestTheFakeListsATreeInKeysetPages(t *testing.T) {
	f := seeded(t)
	files := map[string]gitlabtest.File{"d/a": {Content: []byte("1")}, "d/b": {Content: []byte("1")}, "d/c": {Content: []byte("3")}}
	for i := range 101 {
		files[fmt.Sprintf("w/f%03d", i)] = gitlabtest.File{Content: []byte("x")}
	}
	f.Pipelines.AddCommit(projectID, &gitlabtest.Commit{SHA: "3c4d5e6f708192a3b4c5d6e7f8091a2b3c4d5e6f", Branches: []string{"wide"}, Files: files})
	tree := f.APIURL() + "/projects/example%2Fexample/repository/tree"
	target, seen := tree+"?ref=wide&path=d&pagination=keyset&per_page=1", []string{}
	for range 4 {
		status, next, rows := listed(t, target)
		if status != http.StatusOK || len(rows) != 1 || rows[0].Type != "blob" {
			t.Fatalf("keyset page %s = %d %v, want one blob row", target, status, rows)
		}
		seen = append(seen, rows[0].Path)
		if next == "" {
			break
		}
		u, err := url.Parse(next)
		if err != nil || u.Query().Get("ref") != "wide" || u.Query().Get("path") != "d" || u.Query().Get("per_page") != "1" || u.Query().Get("page_token") != gitalyToken(t, gitalyRow{file: rows[0].Path, tree: dTree}) {
			t.Fatalf("next link %q, want the request's query and Gitaly's token for %s in tree %s", next, rows[0].Path, dTree)
		}
		target = next
	}
	if want := []string{"d/a", "d/b", "d/c"}; !slices.Equal(seen, want) {
		t.Errorf("keyset pages = %v, want %v once each and no next link after the last, the two equal files at a page edge included", seen, want)
	}
	for name, query := range map[string]string{
		"an object id at the listed ref":              "ref=wide&page_token=" + oneBlob,
		"a minted position at a ref lacking the tree": "ref=main&page_token=" + url.QueryEscape(gitalyToken(t, gitalyRow{file: "d/a", tree: dTree})),
	} {
		if status, _, rows := listed(t, tree+"?path=d&pagination=keyset&per_page=1&"+query); status != http.StatusOK || len(rows) != 1 || rows[0].Path != "d/b" {
			t.Errorf("%s = %d %v, want d/b, the row after the first the token names", name, status, rows)
		}
	}
	for query, want := range map[string]int{"pagination=keyset": 20, "pagination=keyset&per_page=500": 100} {
		if status, next, rows := listed(t, tree+"?ref=wide&path=w&"+query); status != http.StatusOK || len(rows) != want || next == "" {
			t.Errorf("%s = %d, %d rows, next %q, want %d rows and a next link", query, status, len(rows), next, want)
		}
	}
	if status, _, rows := listed(t, tree+"?ref=wide&path=d&pagination=keyset&per_page=1&page_token="+url.QueryEscape(gitalyToken(t, gitalyRow{file: "", tree: dTree}))); status != http.StatusOK || len(rows) != 1 || rows[0].Path != "d/a" {
		t.Errorf("a position naming no row's path = %d %v, want the tree's first row", status, rows)
	}
	for name, token := range map[string]string{"a token naming no row": "nowhere", "a position naming no row": gitalyToken(t, gitalyRow{file: "d/z", tree: dTree})} {
		if status, message := refusal(t, tree+"?ref=wide&path=d&pagination=keyset&page_token="+url.QueryEscape(token)); status != http.StatusInternalServerError || message != "500 Internal Server Error" {
			t.Errorf("%s = %d %q, want GitLab's 500", name, status, message)
		}
	}
	status, next, rows := listed(t, tree+"?ref=wide&path=d&per_page=2")
	if status != http.StatusOK || len(rows) != 2 || !strings.HasPrefix(next, f.APIURL()+"/projects/example%2Fexample/repository/tree?") {
		t.Fatalf("first offset page = %d %v, next %q, want two rows and the next page at the URL asked", status, rows, next)
	}
	if status, _, rows := listed(t, next); status != http.StatusOK || len(rows) != 1 || rows[0].Path != "d/c" {
		t.Errorf("the next offset page = %d %v, want d/c alone", status, rows)
	}
	if status, _, rows := listed(t, tree+"?ref=wide&path=d&page="+strconv.Itoa(math.MaxInt)); status != http.StatusOK || rows == nil || len(rows) != 0 {
		t.Errorf("an offset page far past the end = %d %v, want [], no rows", status, rows)
	}
	for _, root := range []string{"", "?path=/", "?path=.", "?path=%20"} {
		if status, _, rows := listed(t, tree+root); status != http.StatusOK || len(rows) != 1 || rows[0].Path != "docs" || rows[0].Mode != "040000" || rows[0].Type != "tree" {
			t.Errorf("no ref and path %q = %d %v, want the default branch's root", root, status, rows)
		}
	}
	for name, want := range map[string][2]string{
		"a ref naming no commit":        {"?ref=nowhere", "404 Tree Not Found"},
		"a path naming nothing":         {"?ref=main&path=nowhere", "404 invalid revision or path Not Found"},
		"a path naming a file":          {"?ref=main&path=docs/a.txt", "404 path not treeish Not Found"},
		"a position in a tree it lacks": {"?ref=wide&path=d&pagination=keyset&page_token=" + url.QueryEscape(gitalyToken(t, gitalyRow{file: "d/a", tree: "0123456789012345678901234567890123456789"})), "404 invalid revision or path Not Found"},
	} {
		if status, message := refusal(t, tree+want[0]); status != http.StatusNotFound || message != want[1] {
			t.Errorf("%s = %d %q, want 404 %q", name, status, message, want[1])
		}
	}
	if status, _, _ := listed(t, f.APIURL()+"/projects/example%2Fexample/repository/blobs/65829399355e5929e44741d637d52c614ac21bc3/raw"); status != http.StatusNotFound {
		t.Errorf("the raw blob of a tree's id = %d, want 404", status)
	}
}

// GitLab lists trees first, then blobs, then submodules, each by name,
// where git's own order sorts a directory as its name and a slash (Gitaly
// TREES_FIRST_FILESYSTEM; gitlab-src 19.6.3 app/models/tree.rb).
func TestTheFakeListsATreeInGitLabsOrder(t *testing.T) {
	f := seeded(t)
	f.Pipelines.AddCommit(projectID, &gitlabtest.Commit{SHA: "4d5e6f708192a3b4c5d6e7f8091a2b3c4d5e6f70", Branches: []string{"mixed"}, Files: map[string]gitlabtest.File{
		"a.txt": {Content: []byte("1")}, "b": {Content: []byte("2")}, "0lib": {Mode: "160000", Content: []byte("0123456789012345678901234567890123456789")},
		"z/x": {Content: []byte("3")}, "z-a/x": {Content: []byte("4")},
	}})
	tree := f.APIURL() + "/projects/example%2Fexample/repository/tree?ref=mixed"
	want := []string{"z", "z-a", "a.txt", "b", "0lib"}
	target, seen := tree+"&pagination=keyset&per_page=1", []string{}
	for range len(want) + 1 {
		status, next, rows := listed(t, target)
		if status != http.StatusOK || len(rows) != 1 {
			t.Fatalf("keyset page %s = %d %v, want one row", target, status, rows)
		}
		seen = append(seen, rows[0].Path)
		if next == "" {
			break
		}
		target = next
	}
	if !slices.Equal(seen, want) {
		t.Errorf("keyset pages at per_page=1 = %v, want %v", seen, want)
	}
	for page, want := range map[string][]string{"2": {"a.txt", "b"}, "3": {"0lib"}} {
		status, _, rows := listed(t, tree+"&per_page=2&page="+page)
		got := []string{}
		for _, row := range rows {
			got = append(got, row.Path)
		}
		if status != http.StatusOK || !slices.Equal(got, want) {
			t.Errorf("offset page %s of 2 = %d %v, want %v", page, status, got, want)
		}
	}
	f.Pipelines.AddCommit(projectID, &gitlabtest.Commit{SHA: "5e6f708192a3b4c5d6e7f8091a2b3c4d5e6f7081", Branches: []string{"held"}, Files: map[string]gitlabtest.File{
		"held": {Mode: "160000", Content: []byte("1f0e7b3c9a5d84620ef1c3b7a6d5948e2f0b1c3d")},
	}})
	for name, want := range map[string][2]string{
		"a submodule pinning a commit the project lacks": {"?ref=mixed&path=0lib", "404 revision doesn't exist Not Found"},
		"a submodule pinning one it holds":               {"?ref=held&path=held", "404 path not treeish Not Found"},
	} {
		if status, message := refusal(t, f.APIURL()+"/projects/example%2Fexample/repository/tree"+want[0]); status != http.StatusNotFound || message != want[1] {
			t.Errorf("%s = %d %q, want 404 %q", name, status, message, want[1])
		}
	}
}

type treeRow struct {
	Path string `json:"path"`
	Mode string `json:"mode"`
	Type string `json:"type"`
}

func refusal(t *testing.T, target string) (int, string) {
	t.Helper()
	r, err := http.NewRequestWithContext(t.Context(), http.MethodGet, target, http.NoBody)
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	r.Header.Set("PRIVATE-TOKEN", "glpat-example")
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatalf("GET %s: %v", target, err)
	}
	defer resp.Body.Close()
	var body struct {
		Message string `json:"message"`
	}
	b, _ := io.ReadAll(resp.Body)
	if err := json.Unmarshal(b, &body); err != nil {
		t.Fatalf("GET %s = %d %s: %v", target, resp.StatusCode, b, err)
	}
	return resp.StatusCode, body.Message
}

// nextLink is a Link field naming one next page, as the fake writes it.
var nextLink = regexp.MustCompile(`^<([^>]+)>; rel="next"$`)

func listed(t *testing.T, target string) (int, string, []treeRow) {
	t.Helper()
	r, err := http.NewRequestWithContext(t.Context(), http.MethodGet, target, http.NoBody)
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	r.Header.Set("PRIVATE-TOKEN", "glpat-example")
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatalf("GET %s: %v", target, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	var rows []treeRow
	if resp.StatusCode == http.StatusOK {
		if err := json.Unmarshal(b, &rows); err != nil {
			t.Fatalf("GET %s = %s: %v", target, b, err)
		}
	}
	next := ""
	if link := resp.Header.Get("Link"); link != "" {
		m := nextLink.FindStringSubmatch(link)
		if m == nil {
			t.Fatalf("GET %s: Link %q names no next page", target, link)
		}
		next = m[1]
	}
	return resp.StatusCode, next, rows
}
