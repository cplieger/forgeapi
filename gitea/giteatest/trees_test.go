package giteatest_test

import (
	"encoding/json"
	"fmt"
	"net/http"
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

func TestTheFakePagesATreeAndServesRawFiles(t *testing.T) {
	f := seeded(t, forgeapi.ProductGitea)
	const two = "4d5e6f708192a3b4c5d6e7f8091a2b3c4d5e6f70"
	f.Checks.AddCommit(repo, &giteatest.Commit{SHA: two, Branches: []string{"two"}, Files: map[string]giteatest.File{
		"a": {Content: []byte("1")}, "b": {Content: []byte("2")}, "lib": {Mode: "160000", Content: []byte(sha)},
	}})
	at := f.APIURL() + "/repos/" + repo
	var page struct {
		SHA  string `json:"sha"`
		Tree []struct {
			Path string `json:"path"`
		} `json:"tree"`
		Truncated  bool `json:"truncated"`
		Page       int  `json:"page"`
		TotalCount int  `json:"total_count"`
	}
	status, body := send(t, http.MethodGet, at+"/git/trees/"+two+"?page=2&per_page=2", "")
	if status != http.StatusOK || json.Unmarshal(body, &page) != nil || page.SHA != two || !page.Truncated || page.Page != 2 || page.TotalCount != 3 ||
		len(page.Tree) != 1 || page.Tree[0].Path != "lib" {
		t.Errorf("the commit's root tree, page 2 of 2 = %d %s, want lib alone under the commit's id, truncated, 3 in all", status, body)
	}
	for query, want := range map[string][3]int{"?page=9223372036854775807": {9223372036854775807, 0, 3}, "?per_page=5000": {1, 3, 3}} {
		var p struct {
			Tree []struct {
				Type string `json:"type"`
				Size int64  `json:"size"`
			} `json:"tree"`
			Truncated  bool `json:"truncated"`
			Page       int  `json:"page"`
			TotalCount int  `json:"total_count"`
		}
		status, body := send(t, http.MethodGet, at+"/git/trees/"+two+query, "")
		if status != http.StatusOK || json.Unmarshal(body, &p) != nil || p.Page != want[0] || len(p.Tree) != want[1] || p.TotalCount != want[2] || p.Truncated {
			t.Errorf("%s = %d %s, want page %d holding %d of %d entries, not truncated", query, status, body, want[0], want[1], want[2])
		}
		if len(p.Tree) == 3 && (p.Tree[0].Type != "blob" || p.Tree[0].Size != 1 || p.Tree[2].Type != "commit" || p.Tree[2].Size != 0) {
			t.Errorf("%s entries = %+v, want blob a of 1 byte first and the lib submodule of no size last", query, p.Tree)
		}
	}
	wide := map[string]giteatest.File{}
	for i := range 1001 {
		wide[fmt.Sprintf("f%04d", i)] = giteatest.File{Content: []byte("x")}
	}
	const many = "5e6f708192a3b4c5d6e7f8091a2b3c4d5e6f7081"
	f.Checks.AddCommit(repo, &giteatest.Commit{SHA: many, Branches: []string{"many"}, Files: wide})
	status, body = send(t, http.MethodGet, at+"/git/trees/"+many+"?per_page=5000", "")
	if status != http.StatusOK || json.Unmarshal(body, &page) != nil || len(page.Tree) != 1000 || !page.Truncated || page.TotalCount != 1001 {
		t.Errorf("per_page over the cap on 1001 entries = %d, %d entries, truncated %v, total %d, want 1000 of 1001, truncated", status, len(page.Tree), page.Truncated, page.TotalCount)
	}
	if status, body := send(t, http.MethodGet, at+"/issues?page=9223372036854775807", ""); status != http.StatusOK || string(body) != "[]" {
		t.Errorf("a list page far past its end = %d %s, want no rows", status, body)
	}
	for name, target := range map[string]string{
		"a tree id naming none": at + "/git/trees/0123456789012345678901234567890123456789",
		"a file at no ref":      at + "/raw/a",
		"a submodule":           at + "/raw/lib?ref=two",
		"a directory":           at + "/raw/docs?ref=main",
		"a ref naming none":     at + "/raw/a?ref=nowhere",
	} {
		if status, body := send(t, http.MethodGet, target, ""); status != http.StatusNotFound {
			t.Errorf("%s = %d %s, want 404", name, status, body)
		}
	}
	if status, body := send(t, http.MethodGet, at+"/raw/docs/a.txt", ""); status != http.StatusOK || string(body) != "hello" {
		t.Errorf("a raw file at no ref = %d %s, want the default branch's bytes", status, body)
	}
}
