package gitlabtest_test

import (
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/gitlab/gitlabtest"
)

// GitLab's page token holds the path of the page's last row (gitaly-src
// 19.6.3 get_tree_entries.go, encodePageToken), so a directory whose rows'
// paths pass 184 bytes makes continuations past the 512 bytes a path value
// may hold; one name carries "&", which Go's JSON writes as six bytes.
func TestTheClientListsALongPathDirectoryAcrossThreePages(t *testing.T) {
	const longSHA = "6f708192a3b4c5d6e7f8091a2b3c4d5e6f708192"
	dir := strings.Repeat("d", 120) + "/" + strings.Repeat("e", 60)
	names := []string{strings.Repeat("a", 40), strings.Repeat("b", 40) + "&x", strings.Repeat("c", 40), strings.Repeat("f", 40), strings.Repeat("g", 40)}
	files := map[string]gitlabtest.File{}
	for _, name := range names {
		files[dir+"/"+name] = gitlabtest.File{Content: []byte(name)}
	}
	f := seeded(t)
	f.Pipelines.AddCommit(projectID, &gitlabtest.Commit{SHA: longSHA, Branches: []string{"long"}, Files: files})
	c := f.Client(t, "glpat-example")
	var got []string
	var cursors []forgeapi.Cursor
	after := forgeapi.Cursor("")
	for range 3 {
		page, err := c.ListDir(t.Context(), exampleRef, forgeapi.TreePath{Ref: "long", Path: dir}, forgeapi.WithPageBound(2), forgeapi.WithAfter(after))
		if err != nil {
			t.Fatalf("ListDir after %d entries = %v, want the next page", len(got), err)
		}
		for _, e := range page.Items {
			got = append(got, strings.TrimPrefix(e.Path, dir+"/"))
		}
		if after = page.Next; after == "" {
			break
		}
		if len(after) <= 512 || forgeapi.ValidateCursor(after) != nil {
			t.Errorf("a continuation of %d bytes: ValidateCursor = %v, want a valid one past 512 bytes", len(after), forgeapi.ValidateCursor(after))
		}
		if back, err := url.QueryUnescape(url.QueryEscape(string(after))); err != nil || back != string(after) {
			t.Errorf("a continuation through a URL query = (%q, %v), want it unchanged", back, err)
		}
		cursors = append(cursors, after)
	}
	if !slices.Equal(got, names) || len(cursors) != 2 || after != "" {
		t.Errorf("ListDir over three pages = %q with %d continuations, last %q, want %q once each in order, two continuations, none after page three", got, len(cursors), after, names)
	}
	var sent []url.Values
	for _, r := range f.Requests() {
		if q, _ := url.ParseQuery(r.Query); strings.HasSuffix(r.Route, "/repository/tree") && q.Get("path") == dir {
			sent = append(sent, q)
		}
	}
	if len(sent) != 3 {
		t.Fatalf("the directory's listings sent = %v, want three", sent)
	}
	for i, q := range sent {
		if q.Get("ref") != longSHA || (i > 0) != (q.Get("page_token") != "") {
			t.Errorf("listing %d of the directory sent %v, want the pinned commit id, and the forge's token after the first", i+1, q)
		}
	}
	for i, q := range sent[:2] {
		_, link, _ := listed(t, f.APIURL()+"/projects/example%2Fexample/repository/tree?"+q.Encode())
		u, err := url.Parse(link)
		if err != nil || u.Query().Get("page_token") != sent[i+1].Get("page_token") {
			t.Errorf("listing %d sent page_token %q, want the one listing %d's next link names, byte for byte (%q)", i+2, sent[i+1].Get("page_token"), i+1, link)
		}
	}
}
