package gitlabtest_test

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/gitlab/gitlabtest"
)

// GitLab's page token holds the path of the page's last row (gitaly-src
// 19.6.3 get_tree_entries.go, encodePageToken), so a directory of long paths
// makes continuations past the 512 bytes a path value may hold; one name
// carries "&", which Go's JSON writes as six bytes. The branch moves after
// page one, and the walk stays on the commit it began on.
func TestTheClientListsALongPathDirectoryAcrossThreePages(t *testing.T) {
	const longSHA, movedSHA = "6f708192a3b4c5d6e7f8091a2b3c4d5e6f708192", "7a8192a3b4c5d6e7f8091a2b3c4d5e6f708192a3"
	dir := strings.Repeat("d", 120) + "/" + strings.Repeat("e", 60)
	names := []string{strings.Repeat("a", 40), strings.Repeat("b", 40) + "&x", strings.Repeat("c", 40), strings.Repeat("f", 40), strings.Repeat("g", 40)}
	files := map[string]gitlabtest.File{}
	for _, name := range names {
		files[dir+"/"+name] = gitlabtest.File{Content: []byte(name)}
	}
	f := seeded(t)
	f.Pipelines.AddCommit(projectID, &gitlabtest.Commit{SHA: longSHA, Branches: []string{"long"}, Files: files})
	rt := new(http.Transport)
	t.Cleanup(rt.CloseIdleConnections)
	answers := &treeAnswers{rt: rt}
	c := f.Client(t, "glpat-example", forgeapi.WithWireTransport(answers))
	var got []string
	var cursors []forgeapi.Cursor
	after := forgeapi.Cursor("")
	for i := range 3 {
		page, err := c.ListDir(t.Context(), exampleRef, forgeapi.TreePath{Ref: "long", Path: dir}, forgeapi.WithPageBound(2), forgeapi.WithAfter(after))
		if err != nil {
			t.Fatalf("ListDir after %d entries = %v, want the next page", len(got), err)
		}
		for _, e := range page.Items {
			got = append(got, strings.TrimPrefix(e.Path, dir+"/"))
		}
		if i == 0 {
			f.Pipelines.AddCommit(projectID, &gitlabtest.Commit{SHA: movedSHA, Branches: []string{"long"}, Files: map[string]gitlabtest.File{"moved": {Content: []byte("moved")}}})
			if at, err := c.ResolveRef(t.Context(), exampleRef, "long"); err != nil || at.SHA != movedSHA {
				t.Fatalf("ResolveRef(long) after the move = %q, %v, want %s", at.SHA, err, movedSHA)
			}
		}
		if after = page.Next; after == "" {
			break
		}
		if len(after) <= 512 || forgeapi.ValidateCursor(after) != nil {
			t.Errorf("a continuation of %d bytes: ValidateCursor = %v, want a valid one past 512 bytes", len(after), forgeapi.ValidateCursor(after))
		}
		q, err := url.ParseQuery(url.Values{"after": {string(after)}}.Encode())
		if after = forgeapi.Cursor(q.Get("after")); err != nil || after != page.Next {
			t.Errorf("a continuation through a URL query = (%q, %v), want it unchanged", after, err)
		}
		cursors = append(cursors, after)
	}
	if !slices.Equal(got, names) || len(cursors) != 2 || after != "" {
		t.Errorf("ListDir over three pages = %q with %d continuations, last %q, want %q once each in order, two continuations, none after page three", got, len(cursors), after, names)
	}
	var listings []treeAnswer
	for _, a := range answers.seen {
		if a.query.Get("path") == dir {
			listings = append(listings, a)
		}
	}
	if len(listings) != 3 {
		t.Fatalf("the directory's listings sent = %v, want three", listings)
	}
	for i, a := range listings {
		if a.query.Get("ref") != longSHA || (i > 0) != (a.query.Get("page_token") != "") {
			t.Errorf("listing %d of the directory sent %v, want the commit the walk began on, and the forge's token after the first", i+1, a.query)
		}
		if i == 0 {
			continue
		}
		m := nextLink.FindStringSubmatch(listings[i-1].link)
		if m == nil {
			t.Errorf("listing %d's answer = Link %q, want a next link", i, listings[i-1].link)
			continue
		}
		if u, err := url.Parse(m[1]); err != nil || u.Query().Get("page_token") != a.query.Get("page_token") {
			t.Errorf("listing %d sent page_token %q, want the one listing %d's answer named, byte for byte (Link %q)", i+1, a.query.Get("page_token"), i, listings[i-1].link)
		}
	}
}

// treeAnswers is a wire recording, for every tree listing a client sends,
// its query and the Link field of the answer it receives.
type treeAnswers struct {
	rt   http.RoundTripper
	seen []treeAnswer
}

type treeAnswer struct {
	query url.Values
	link  string
}

func (a *treeAnswers) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := a.rt.RoundTrip(r)
	if err == nil && strings.HasSuffix(r.URL.Path, "/repository/tree") {
		a.seen = append(a.seen, treeAnswer{query: r.URL.Query(), link: resp.Header.Get("Link")})
	}
	return resp, err
}
