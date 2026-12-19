package giteatest_test

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/gitea/giteatest"
)

func TestTheFakeServesACommitsFilesToTheClient(t *testing.T) {
	for dir, p := range products {
		t.Run(dir, func(t *testing.T) {
			c := seeded(t, p).Client(t, "example-token")
			file, err := c.ReadFile(t.Context(), exampleRef, forgeapi.TreePath{Ref: "example-feature", Path: "docs/a.txt"})
			if err != nil || string(file.Content) != "hello" || file.Ref != "example-feature" || file.SHA != "b6fc4c620b67d95f953a5c1c1230aaab5db5a1b0" {
				t.Errorf("ReadFile on a branch = (%+v, %v), want hello held to its blob id, under the ref as asked", file, err)
			}
			page, err := c.ListDir(t.Context(), exampleRef, forgeapi.TreePath{Ref: "main"})
			if err != nil || len(page.Items) != 1 || page.Items[0].Path != "docs" || page.Items[0].Kind != forgeapi.EntryDir {
				t.Errorf("ListDir at the root = (%+v, %v), want the docs directory", page, err)
			}
		})
	}
}

// threeSHA is a commit whose root holds two files and a submodule; its
// tree pages are each product's GetTreeBySHA (gitea-src 1.27.3, forgejo-src
// 17.0.3 services/repository/files/tree.go and routers/api/v1/repo/tree.go).
const threeSHA = "4d5e6f708192a3b4c5d6e7f8091a2b3c4d5e6f70"

func addThree(f *giteatest.Fake) {
	f.Checks.AddCommit(repo, &giteatest.Commit{SHA: threeSHA, Branches: []string{"three"}, Files: map[string]giteatest.File{
		"a": {Content: []byte("1")}, "b": {Content: []byte("2")}, "lib": {Mode: "160000", Content: []byte(sha)},
	}})
}

type treeEntry struct {
	URL  *string `json:"url"`
	Path string  `json:"path"`
	Type string  `json:"type"`
	SHA  string  `json:"sha"`
	Size int64   `json:"size"`
}

type treePage struct {
	Truncated  *bool           `json:"truncated"`
	SHA        string          `json:"sha"`
	Tree       json.RawMessage `json:"tree"`
	Page       int             `json:"page"`
	TotalCount int             `json:"total_count"`
}

func readTreePage(t *testing.T, target string) (int, string, treePage, []treeEntry) {
	t.Helper()
	status, header, body := fetch(t, target)
	var page treePage
	var entries []treeEntry
	if status == http.StatusOK {
		if err := json.Unmarshal(body, &page); err != nil {
			t.Fatalf("GET %s = %s: %v", target, body, err)
		}
		if err := json.Unmarshal(page.Tree, &entries); err != nil {
			t.Fatalf("GET %s: tree %s: %v", target, page.Tree, err)
		}
	}
	return status, header.Get("X-Total-Count"), page, entries
}

func TestTheFakePagesATreeAsEachProductDoes(t *testing.T) {
	for dir, truncated := range map[string][3]bool{"gitea": {true, true, false}, "forgejo": {true, true, true}} {
		t.Run(dir, func(t *testing.T) {
			f := seeded(t, products[dir])
			addThree(f)
			at := f.APIURL() + "/repos/" + repo + "/git/"
			for i, name := range []string{"a", "b", "lib"} {
				status, total, page, entries := readTreePage(t, at+"trees/"+threeSHA+"?per_page=1&page="+strconv.Itoa(i+1))
				if status != http.StatusOK || total != "3" || page.SHA != threeSHA || page.Page != i+1 || page.TotalCount != 3 || page.Truncated == nil || *page.Truncated != truncated[i] ||
					len(entries) != 1 || entries[0].Path != name {
					t.Errorf("page %d of 3 at per_page=1 = %d, X-Total-Count %q, %+v %+v, want %s alone, truncated %v, 3 in all", i+1, status, total, page, entries, name, truncated[i])
				}
			}
			status, total, page, _ := readTreePage(t, at+"trees/"+threeSHA+"?per_page=1&page=4")
			if status != http.StatusOK || total != "3" || page.Page != 4 || page.TotalCount != 3 || page.Truncated == nil || *page.Truncated || string(page.Tree) != "null" {
				t.Errorf("the page past the end = %d, X-Total-Count %q, %+v, want no entry list (null), not truncated, 3 in all", status, total, page)
			}
			status, _, page, entries := readTreePage(t, at+"trees/"+strings.ToUpper(threeSHA)+"?per_page=5000")
			want := []treeEntry{
				{Path: "a", Type: "blob", Size: 1, SHA: "56a6051ca2b02b04ef92d5150c9ef600403cb1de", URL: new(at + "blobs/56a6051ca2b02b04ef92d5150c9ef600403cb1de")},
				{Path: "b", Type: "blob", Size: 1, SHA: "d8263ee9860594d2806b0dfd1bfd17528b0ba2a4", URL: new(at + "blobs/d8263ee9860594d2806b0dfd1bfd17528b0ba2a4")},
				{Path: "lib", Type: "commit", SHA: sha, URL: new("")},
			}
			if status != http.StatusOK || page.SHA != threeSHA || page.Page != 1 || page.Truncated == nil || *page.Truncated || !reflect.DeepEqual(entries, want) {
				t.Errorf("one page holding the tree, asked in upper case = %d %+v %+v, want %+v under the id in lower case, not truncated", status, page, entries, want)
			}
			wide := map[string]giteatest.File{}
			for i := range 1001 {
				wide[fmt.Sprintf("f%04d", i)] = giteatest.File{Content: []byte("x")}
			}
			const many = "5e6f708192a3b4c5d6e7f8091a2b3c4d5e6f7081"
			f.Checks.AddCommit(repo, &giteatest.Commit{SHA: many, Branches: []string{"many"}, Files: wide})
			status, total, page, entries = readTreePage(t, at+"trees/"+many+"?per_page=5000")
			if status != http.StatusOK || total != "1001" || len(entries) != 1000 || page.Truncated == nil || !*page.Truncated || page.TotalCount != 1001 {
				t.Errorf("per_page over the cap on 1001 entries = %d, X-Total-Count %q, %d entries, %+v, want 1000 of 1001, truncated", status, total, len(entries), page)
			}
			const none = "0123456789012345678901234567890123456789"
			if status, body := send(t, http.MethodGet, at+"trees/"+none, ""); status != http.StatusBadRequest || !strings.Contains(string(body), `"sha not found [`+none+`]"`) {
				t.Errorf("a tree id the repository lacks = %d %s, want 400 sha not found", status, body)
			}
		})
	}
	f := seeded(t, forgeapi.ProductGitea)
	addThree(f)
	status, _, page, _ := readTreePage(t, f.APIURL()+"/repos/"+repo+"/git/trees/"+threeSHA+"?page="+strconv.Itoa(math.MaxInt))
	if status != http.StatusOK || page.Page != math.MaxInt || page.TotalCount != 3 || page.Truncated == nil || *page.Truncated || string(page.Tree) != "null" {
		t.Errorf("Gitea's page far past the end = %d %+v, want that page, no entry list, 3 in all", status, page)
	}
}

func TestTheFakeServesRawFiles(t *testing.T) {
	f := seeded(t, forgeapi.ProductGitea)
	addThree(f)
	at := f.APIURL() + "/repos/" + repo
	if status, body := send(t, http.MethodGet, at+"/issues?page="+strconv.Itoa(math.MaxInt), ""); status != http.StatusOK || string(body) != "[]" {
		t.Errorf("a list page far past its end = %d %s, want no rows", status, body)
	}
	for name, target := range map[string]string{
		"a file at no ref":  at + "/raw/a",
		"a submodule":       at + "/raw/lib?ref=three",
		"a directory":       at + "/raw/docs?ref=main",
		"a ref naming none": at + "/raw/a?ref=nowhere",
	} {
		if status, body := send(t, http.MethodGet, target, ""); status != http.StatusNotFound {
			t.Errorf("%s = %d %s, want 404", name, status, body)
		}
	}
	if status, body := send(t, http.MethodGet, at+"/raw/docs/a.txt", ""); status != http.StatusOK || string(body) != "hello" {
		t.Errorf("a raw file at no ref = %d %s, want the default branch's bytes", status, body)
	}
}

func TestTheFakesNextLinkNamesThePageAtTheURLAsked(t *testing.T) {
	f := seeded(t, forgeapi.ProductGitea)
	f.Issues.AddLabel(repo, giteatest.Label{ID: 32, Name: "second", Color: "ededed"})
	_, header, _ := fetch(t, f.APIURL()+"/repos/"+repo+"/labels?limit=1")
	next, ok := strings.CutPrefix(header.Get("Link"), "<")
	next, _, _ = strings.Cut(next, ">")
	if !ok || !strings.HasPrefix(next, f.APIURL()+"/repos/"+repo+"/labels?") {
		t.Fatalf("the first page's Link = %q, want the next page at the URL asked", header.Get("Link"))
	}
	if status, _, body := fetch(t, next); status != http.StatusOK || !strings.Contains(string(body), `"second"`) {
		t.Errorf("GET the next link %s = %d %s, want the second label", next, status, body)
	}
}

func fetch(t *testing.T, target string) (int, http.Header, []byte) {
	t.Helper()
	r, err := http.NewRequestWithContext(t.Context(), http.MethodGet, target, http.NoBody)
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	r.Header.Set("Authorization", "token example-token")
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatalf("GET %s: %v", target, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, body
}
