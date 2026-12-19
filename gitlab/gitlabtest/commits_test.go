package gitlabtest_test

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/gitlab/gitlabtest"
)

// A list whose walk reaches a parent the project holds no commit of answers
// 500 naming it, and the fake answers the next list.
func TestTheFakeAnswers500ForAHistoryMissingAParent(t *testing.T) {
	f := seeded(t)
	orphan, missing := fmt.Sprintf("%040x", 0xee), fmt.Sprintf("%040x", 0xef)
	f.Pipelines.AddCommit(projectID, &gitlabtest.Commit{SHA: orphan, Parents: []string{missing}, CommittedAt: time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)})
	status, message := refusal(t, f.APIURL()+"/projects/example%2Fexample/repository/commits?ref_name="+orphan)
	if want := "gitlabtest: commit " + orphan + " names parent " + missing + ", which the fake holds no commit of"; status != http.StatusInternalServerError || message != want {
		t.Errorf("the list of a history missing a parent = %d %q, want 500 %q", status, message, want)
	}
	page, err := f.Client(t, "glpat-example").ListCommits(t.Context(), exampleRef, "main")
	if want := []string{sha, "9e8d7c6b5a4f3e2d1c0b9a8f7e6d5c4b3a2f1e0d"}; err != nil || len(page.Items) != 2 || page.Items[0].SHA != want[0] || page.Items[1].SHA != want[1] {
		t.Errorf("ListCommits after the refused list = (%+v, %v), want %v", page.Items, err, want)
	}
}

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

// Commits added while the client resolves a seeded one leave each read
// whole: revisions copies the commits under the lock (the race detector
// sees a read that does not). The client resolves once before the adds
// start, so no lock its first reads take orders the adds before the reads.
func TestTheFakeResolvesACommitWhileCommitsAreAdded(t *testing.T) {
	f := seeded(t)
	c := f.Client(t, "glpat-example")
	if _, err := c.ResolveRef(t.Context(), exampleRef, sha); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	added := make(chan struct{})
	go func() {
		defer close(added)
		for i := range 20 {
			f.Pipelines.AddCommit(projectID, &gitlabtest.Commit{SHA: fmt.Sprintf("%040x", 0xa0+i), Parents: []string{sha}, CommittedAt: time.Date(2026, 2, 1, 0, i, 0, 0, time.UTC)})
		}
	}()
	for range 20 {
		if got, err := c.ResolveRef(t.Context(), exampleRef, sha); err != nil || got.SHA != sha {
			t.Errorf("ResolveRef(%s) while commits are added = (%s, %v), want %s", sha, got.SHA, err, sha)
			break
		}
	}
	<-added
}
