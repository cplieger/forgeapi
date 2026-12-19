package githubtest_test

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
)

// kindsSHA is a commit on branch kinds whose root holds an entry of each
// kind a tree lists.
const kindsSHA = "2b3c4d5e6f708192a3b4c5d6e7f8091a2b3c4d5e"

var kinds = &githubtest.Commit{SHA: kindsSHA, Branches: []string{"kinds"}, Files: map[string]githubtest.File{
	"bin/run": {Mode: "100755", Content: []byte("#!/bin/sh\n")},
	"lib":     {Mode: "160000", Content: []byte(sha)},
	"link":    {Mode: "120000", Content: []byte("bin/run")},
	"readme":  {Content: []byte("hello")},
}}

func TestTheFakeServesACommitsFilesToTheClient(t *testing.T) {
	f := seeded(t, forgeapi.ProductGHES)
	f.Commits.Add("example/example", kinds)
	c := f.Client(t, "ghp_example")
	ref := forgeapi.RepoRef{Family: forgeapi.FamilyGitHub, Selector: "example/example"}
	file, err := c.ReadFile(t.Context(), ref, forgeapi.TreePath{Ref: "example-feature", Path: "docs/a.txt"})
	if err != nil || string(file.Content) != "hello" || file.Ref != "example-feature" || file.SHA != "b6fc4c620b67d95f953a5c1c1230aaab5db5a1b0" {
		t.Errorf("ReadFile on a branch = (%+v, %v), want hello held to its blob id, under the ref as asked", file, err)
	}
	page, err := c.ListDir(t.Context(), ref, forgeapi.TreePath{Ref: "kinds"})
	got := map[string]forgeapi.EntryKind{}
	for _, e := range page.Items {
		got[e.Path] = e.Kind
	}
	want := map[string]forgeapi.EntryKind{"bin": forgeapi.EntryDir, "lib": forgeapi.EntrySubmodule, "link": forgeapi.EntrySymlink, "readme": forgeapi.EntryFile}
	if err != nil || len(got) != len(want) {
		t.Fatalf("ListDir at the root = (%+v, %v), want %v", page, err, want)
	}
	for path, kind := range want {
		if got[path] != kind {
			t.Errorf("ListDir at the root: %s is %v, want %v", path, got[path], kind)
		}
	}
	if run, err := c.ReadFile(t.Context(), ref, forgeapi.TreePath{Ref: "kinds", Path: "bin/run"}); err != nil || string(run.Content) != "#!/bin/sh\n" {
		t.Errorf("ReadFile of an executable = (%+v, %v), want its bytes", run, err)
	}
	status, body := fetch(t, f.APIURL()+"/repos/example/example/git/trees/8b9f2b1d71f3b70ee8ad9e32b29d7e7d5c8e4dfb", "")
	var tree struct {
		Tree []map[string]any `json:"tree"`
	}
	if status != http.StatusNotFound {
		t.Errorf("GET a tree no commit holds = %d %s, want 404", status, body)
	}
	status, body = fetch(t, f.APIURL()+"/repos/example/example/git/commits/"+kindsSHA, "")
	var commit struct {
		Tree struct {
			SHA string `json:"sha"`
		} `json:"tree"`
	}
	if status != http.StatusOK || json.Unmarshal(body, &commit) != nil {
		t.Fatalf("GET the kinds commit = %d %s", status, body)
	}
	status, body = fetch(t, f.APIURL()+"/repos/example/example/git/trees/"+commit.Tree.SHA, "")
	if status != http.StatusOK || json.Unmarshal(body, &tree) != nil || len(tree.Tree) != 4 {
		t.Fatalf("GET the kinds root tree = %d %s, want its four entries", status, body)
	}
	shapes := map[string][2]any{"bin": {"tree", nil}, "lib": {"commit", nil}, "link": {"blob", float64(7)}, "readme": {"blob", float64(5)}}
	for _, e := range tree.Tree {
		if w := shapes[e["path"].(string)]; e["type"] != w[0] || e["size"] != w[1] {
			t.Errorf("kinds root entry %v, want type %v and size %v", e, w[0], w[1])
		}
	}
}

func TestTheFakeAnswersTreesAndBlobsByWholeID(t *testing.T) {
	f := seeded(t, forgeapi.ProductGHES)
	at := f.APIURL() + "/repos/example/example/git/"
	status, body := fetch(t, at+"trees/004F8D0572A4E127B9B60C7DEC1DA0AD0EA4F0C2", "")
	var tree struct {
		SHA  string `json:"sha"`
		Tree []struct {
			Path string `json:"path"`
			Mode string `json:"mode"`
			Type string `json:"type"`
			SHA  string `json:"sha"`
		} `json:"tree"`
		Truncated bool `json:"truncated"`
	}
	if status != http.StatusOK || json.Unmarshal(body, &tree) != nil || tree.SHA != "004f8d0572a4e127b9b60c7dec1da0ad0ea4f0c2" || tree.Truncated ||
		len(tree.Tree) != 1 || tree.Tree[0].Path != "docs" || tree.Tree[0].Mode != "040000" || tree.Tree[0].Type != "tree" || tree.Tree[0].SHA != "65829399355e5929e44741d637d52c614ac21bc3" {
		t.Errorf("GET the root tree in upper case = %d %s, want the docs directory under the id, lower case", status, body)
	}
	status, body = fetch(t, at+"blobs/b6fc4c620b67d95f953a5c1c1230aaab5db5a1b0", "")
	var blob struct {
		Content  string `json:"content"`
		Encoding string `json:"encoding"`
		Size     int    `json:"size"`
	}
	if status != http.StatusOK || json.Unmarshal(body, &blob) != nil || blob.Encoding != "base64" || blob.Size != 5 || blob.Content != "aGVsbG8=\n" {
		t.Errorf("GET the blob as JSON = %d %s, want its base64 content ended by a newline", status, body)
	}
	f.Commits.Add("example/example", &githubtest.Commit{SHA: "3c4d5e6f708192a3b4c5d6e7f8091a2b3c4d5e6f", Branches: []string{"long"}, Files: map[string]githubtest.File{"long": {Content: []byte(strings.Repeat("a", 46))}}})
	var long struct {
		Content string `json:"content"`
	}
	if status, body := fetch(t, at+"blobs/50b3bbe915fe104dbbb6786fdcfa310bcfc25d4e", ""); status != http.StatusOK || json.Unmarshal(body, &long) != nil ||
		long.Content != "YWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFh\nYQ==\n" {
		t.Errorf("GET a 46-byte blob as JSON = %d %s, want its base64 in a line of 60 and one of 4, each ended by a newline", status, body)
	}
	for _, raw := range []string{"application/vnd.github.raw+json", "application/vnd.github.v3.raw", "application/json, application/vnd.github.raw+json"} {
		status, header, body := fetchAs(t, at+"blobs/b6fc4c620b67d95f953a5c1c1230aaab5db5a1b0", raw)
		if status != http.StatusOK || string(body) != "hello" || header.Get("Content-Type") != "text/plain; charset=utf-8" {
			t.Errorf("GET the blob under %s = %d %q %s, want its bytes as plain text", raw, status, header.Get("Content-Type"), body)
		}
	}
	var html struct {
		Encoding string `json:"encoding"`
	}
	if status, body := fetch(t, at+"blobs/b6fc4c620b67d95f953a5c1c1230aaab5db5a1b0", "application/vnd.github.html+json"); status != http.StatusOK || json.Unmarshal(body, &html) != nil || html.Encoding != "base64" {
		t.Errorf("GET the blob under another GitHub media type = %d %s, want the JSON form", status, body)
	}
	after := base64.StdEncoding.EncodeToString([]byte("cursor:" + strconv.Itoa(math.MaxInt)))
	if status, body := fetch(t, f.APIURL()+"/repos/example/example/dependabot/alerts?after="+url.QueryEscape(after), ""); status != http.StatusOK || string(body) != "[]" {
		t.Errorf("GET a Dependabot page far past its end = %d %s, want no rows", status, body)
	}
	if status, body := fetch(t, f.APIURL()+"/repos/example/example/issues?page="+strconv.Itoa(math.MaxInt), ""); status != http.StatusOK || string(body) != "[]" {
		t.Errorf("GET a list page far past its end = %d %s, want no rows", status, body)
	}
	for _, path := range []string{"trees/65829399355e5929e44741d637d52c614ac21bc3a", "trees/b6fc4c620b67d95f953a5c1c1230aaab5db5a1b0", "blobs/65829399355e5929e44741d637d52c614ac21bc3", "trees/main"} {
		if status, body := fetch(t, at+path, ""); status != http.StatusNotFound {
			t.Errorf("GET %s = %d %s, want 404", path, status, body)
		}
	}
}

func TestTheFakesNextLinkNamesThePageAtTheURLAsked(t *testing.T) {
	f := seeded(t, forgeapi.ProductGHES)
	f.Issues.AddLabel("example/example", &githubtest.Label{ID: 32, Name: "second", Color: "ededed"})
	_, header, _ := fetchAs(t, f.APIURL()+"/repos/example/example/labels?per_page=1", "")
	next, ok := strings.CutPrefix(header.Get("Link"), "<")
	next, _, _ = strings.Cut(next, ">")
	if !ok || !strings.HasPrefix(next, f.APIURL()+"/repos/example/example/labels?") {
		t.Fatalf("the first page's Link = %q, want the next page at the URL asked", header.Get("Link"))
	}
	if status, body := fetch(t, next, ""); status != http.StatusOK || !strings.Contains(string(body), `"second"`) {
		t.Errorf("GET the next link %s = %d %s, want the second label", next, status, body)
	}
}

func fetch(t *testing.T, target, accept string) (int, []byte) {
	t.Helper()
	status, _, body := fetchAs(t, target, accept)
	return status, body
}

func fetchAs(t *testing.T, target, accept string) (int, http.Header, []byte) {
	t.Helper()
	r, err := http.NewRequestWithContext(t.Context(), http.MethodGet, target, strings.NewReader(""))
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	r.Header.Set("Authorization", "Bearer ghp_example")
	if accept != "" {
		r.Header.Set("Accept", accept)
	}
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatalf("GET %s: %v", target, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, b
}
