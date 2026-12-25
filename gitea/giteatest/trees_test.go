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
	for _, test := range []struct {
		name, version string
		p             forgeapi.Product
	}{
		{"gitea", "", forgeapi.ProductGitea}, {"gitea_28", "28.0.0", forgeapi.ProductGitea}, {"forgejo", "", forgeapi.ProductForgejo},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := seeded(t, test.p)
			if test.version != "" {
				f.SetVersion(test.version)
			}
			c := f.Client(t, "example-token")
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
	Size *int64  `json:"size"`
	Path string  `json:"path"`
	Mode string  `json:"mode"`
	Type string  `json:"type"`
	SHA  string  `json:"sha"`
}

type treePage struct {
	Truncated  *bool           `json:"truncated"`
	SHA        string          `json:"sha"`
	URL        string          `json:"url"`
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

// The expected ids are each product's ToCommit and GetTreeBySHA (gitea-src
// v28.0.0 and v1.27.3, forgejo-src v17.0.3: services/convert/git_commit.go,
// services/repository/files/tree.go); root is git's own id of the canonical
// commit's root tree.
func TestTheFakeNamesTheRootTreeAsEachProductDoes(t *testing.T) {
	const root = "004f8d0572a4e127b9b60c7dec1da0ad0ea4f0c2"
	type tree struct {
		SHA     string `json:"sha"`
		URL     string `json:"url"`
		Created string `json:"created"`
	}
	type named struct {
		Commit struct {
			Tree tree `json:"tree"`
		} `json:"commit"`
	}
	for _, test := range []struct {
		name, version, named string
		p                    forgeapi.Product
	}{
		{"gitea_28", "28.0.0", root, forgeapi.ProductGitea},
		{"gitea_1.27", "1.27.3", sha, forgeapi.ProductGitea},
		{"forgejo_17", "17.0.3+gitea-1.22.0", sha, forgeapi.ProductForgejo},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := seeded(t, test.p)
			f.SetVersion(test.version)
			at := f.APIURL() + "/repos/" + repo + "/git/"
			want := tree{SHA: test.named, URL: at + "trees/" + test.named, Created: "2026-01-02T00:00:00Z"}
			t.Run("commit", func(t *testing.T) {
				status, _, body := fetch(t, at+"commits/"+sha)
				var one named
				if err := json.Unmarshal(body, &one); status != http.StatusOK || err != nil || one.Commit.Tree != want {
					t.Errorf("the commit = %d %s (%v), want its tree %+v", status, body, err, want)
				}
			})
			t.Run("commit_list", func(t *testing.T) {
				status, _, body := fetch(t, f.APIURL()+"/repos/"+repo+"/commits?sha="+sha)
				var rows []named
				if err := json.Unmarshal(body, &rows); status != http.StatusOK || err != nil || len(rows) == 0 || rows[0].Commit.Tree != want {
					t.Errorf("the commit list = %d %s (%v), want its first row's tree %+v", status, body, err, want)
				}
			})
			for _, read := range []struct{ name, asked, want string }{{"tree_by_commit", sha, test.named}, {"tree_by_id", root, root}} {
				t.Run(read.name, func(t *testing.T) {
					status, _, page, entries := readTreePage(t, at+"trees/"+read.asked)
					if status != http.StatusOK || page.SHA != read.want || page.URL != at+"trees/"+read.want || len(entries) != 1 || entries[0].Path != "docs" {
						t.Errorf("the tree asked by %s = %d %+v %+v, want the docs directory under %s", read.asked, status, page, entries, read.want)
					}
				})
			}
		})
	}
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
				{Path: "a", Mode: "100644", Type: "blob", Size: new(int64(1)), SHA: "56a6051ca2b02b04ef92d5150c9ef600403cb1de", URL: new(at + "blobs/56a6051ca2b02b04ef92d5150c9ef600403cb1de")},
				{Path: "b", Mode: "100644", Type: "blob", Size: new(int64(1)), SHA: "d8263ee9860594d2806b0dfd1bfd17528b0ba2a4", URL: new(at + "blobs/d8263ee9860594d2806b0dfd1bfd17528b0ba2a4")},
				{Path: "lib", Mode: "160000", Type: "commit", Size: new(int64(0)), SHA: sha, URL: new("")},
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
