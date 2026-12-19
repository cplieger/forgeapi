package gitlabtest_test

import (
	"fmt"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/gitlab/gitlabtest"
)

// The branch hist holds five commits, each a minute after the last and
// each changing hist.txt but the third.
func TestTheFakeListsACommitHistoryToTheClient(t *testing.T) {
	f := seeded(t)
	var parent string
	var ids []string
	for i := range 5 {
		id := fmt.Sprintf("%040x", 0xe0+i)
		files := map[string]gitlabtest.File{"hist.txt": {Content: []byte(fmt.Sprint(i))}}
		if i == 2 {
			files["hist.txt"] = gitlabtest.File{Content: []byte("1")}
		}
		c := &gitlabtest.Commit{
			SHA: id, Branches: []string{"hist"}, Message: "change", Title: "change", Author: "Example User",
			CommittedAt: time.Date(2026, 2, 1, 0, i, 0, 0, time.UTC), Files: files,
		}
		if parent != "" {
			c.Parents = []string{parent}
		}
		f.Pipelines.AddCommit(projectID, c)
		ids, parent = append([]string{id}, ids...), id
	}
	c := f.Client(t, "glpat-example")
	var got []string
	var after forgeapi.Cursor
	for range 3 {
		from := len(f.Requests())
		page, err := c.ListCommits(t.Context(), exampleRef, "hist", forgeapi.WithPageBound(2), forgeapi.WithPath("hist.txt"), forgeapi.WithAfter(after))
		if err != nil {
			t.Fatalf("ListCommits = %v", err)
		}
		for _, item := range page.Items {
			got = append(got, item.SHA)
		}
		for _, r := range f.Requests()[from:] {
			q, _ := url.ParseQuery(r.Query)
			if r.Route == "GET /projects/example%2Fexample/repository/commits" && (q.Get("follow") != "false" || q.Get("ref_name") != ids[0]) {
				t.Errorf("a page sent %s?%s, want follow=false and the pinned commit", r.Route, r.Query)
			}
			if after != "" && r.Route != "GET /projects/example%2Fexample/repository/commits" {
				t.Errorf("a resumed page sent %s, want the pinned history's page alone", r.Route)
			}
		}
		if page.Total != nil {
			t.Errorf("a page states Total %d, want none, as the route withholds its count", *page.Total)
		}
		if after = page.Next; after == "" {
			break
		}
	}
	if want := []string{ids[0], ids[1], ids[3], ids[4]}; !slices.Equal(got, want) || after != "" {
		t.Errorf("the walk answered %v, Next %q, want %v and its end", got, after, want)
	}
}
