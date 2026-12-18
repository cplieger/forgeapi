package gitlabtest_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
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

func TestTheFakeListsATreeInKeysetPages(t *testing.T) {
	f := seeded(t)
	files := map[string]gitlabtest.File{"d/a": {Content: []byte("1")}, "d/b": {Content: []byte("1")}, "d/c": {Content: []byte("3")}}
	for i := range 101 {
		files[fmt.Sprintf("w/f%03d", i)] = gitlabtest.File{Content: []byte("x")}
	}
	f.Pipelines.AddCommit(projectID, &gitlabtest.Commit{SHA: "3c4d5e6f708192a3b4c5d6e7f8091a2b3c4d5e6f", Branches: []string{"wide"}, Files: files})
	tree := f.APIURL() + "/projects/example%2Fexample/repository/tree"
	target, seen := tree+"?ref=wide&path=d&pagination=keyset&per_page=1", []string{}
	for target != "" {
		status, next, rows := listed(t, target)
		if status != http.StatusOK || len(rows) != 1 || rows[0].Type != "blob" {
			t.Fatalf("keyset page %s = %d %v, want one blob row", target, status, rows)
		}
		seen = append(seen, rows[0].Path)
		if next != "" {
			u, err := url.Parse(next)
			if err != nil || u.Query().Get("ref") != "wide" || u.Query().Get("path") != "d" || u.Query().Get("per_page") != "1" || u.Query().Get("page_token") != path.Base(rows[0].Path) {
				t.Fatalf("next link %q, want the request's query and the page's last row's name as its token", next)
			}
		}
		target = next
	}
	if want := []string{"d/a", "d/b", "d/c"}; !slices.Equal(seen, want) {
		t.Errorf("keyset pages = %v, want %v once each, the two equal files at a page edge included", seen, want)
	}
	for query, want := range map[string]int{"pagination=keyset": 20, "pagination=keyset&per_page=500": 100} {
		if status, next, rows := listed(t, tree+"?ref=wide&path=w&"+query); status != http.StatusOK || len(rows) != want || next == "" {
			t.Errorf("%s = %d, %d rows, next %q, want %d rows and a next link", query, status, len(rows), next, want)
		}
	}
	if status, _, _ := listed(t, tree+"?ref=wide&path=d&pagination=keyset&page_token=nowhere"); status != http.StatusBadRequest {
		t.Errorf("a page token naming no row = %d, want 400", status)
	}
	if status, _, rows := listed(t, tree+"?ref=wide&path=d&per_page=2&page=2"); status != http.StatusOK || len(rows) != 1 || rows[0].Path != "d/c" {
		t.Errorf("second offset page = %d %v, want d/c alone", status, rows)
	}
	if status, _, rows := listed(t, tree+"?ref=wide&path=d&page=9223372036854775807"); status != http.StatusOK || len(rows) != 0 {
		t.Errorf("an offset page far past the end = %d %v, want no rows", status, rows)
	}
	if status, _, rows := listed(t, tree); status != http.StatusOK || len(rows) != 1 || rows[0].Path != "docs" || rows[0].Mode != "040000" || rows[0].Type != "tree" {
		t.Errorf("no ref and no path = %d %v, want the default branch's root", status, rows)
	}
	for name, query := range map[string]string{"a ref naming no commit": "?ref=nowhere", "a path naming nothing": "?ref=main&path=nowhere", "a path naming a file": "?ref=main&path=docs/a.txt"} {
		if status, _, _ := listed(t, tree+query); status != http.StatusNotFound {
			t.Errorf("%s = %d, want 404", name, status)
		}
	}
	if status, _, _ := listed(t, f.APIURL()+"/projects/example%2Fexample/repository/blobs/65829399355e5929e44741d637d52c614ac21bc3/raw"); status != http.StatusNotFound {
		t.Errorf("the raw blob of a tree's id = %d, want 404", status)
	}
}

type treeRow struct {
	Path string `json:"path"`
	Mode string `json:"mode"`
	Type string `json:"type"`
}

// nextLink is a Link field naming one next page, as the fake writes it.
var nextLink = regexp.MustCompile(`^<([^>]+)>; rel="next"$`)

// listed is a GET with the fake user's token: its status, its Link
// field's next target and its rows.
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
