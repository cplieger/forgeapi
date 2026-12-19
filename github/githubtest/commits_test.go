package githubtest_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
)

// A list whose walk reaches a parent the repository holds no commit of answers
// 500 naming it, and the fake answers the next list.
func TestTheFakeAnswers500ForAHistoryMissingAParent(t *testing.T) {
	f := seeded(t, forgeapi.ProductGHES)
	orphan, missing := fmt.Sprintf("%040x", 0xee), fmt.Sprintf("%040x", 0xef)
	f.Commits.Add("example/example", &githubtest.Commit{SHA: orphan, Parents: []string{missing}, CommittedAt: time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)})
	status, body := fetch(t, f.APIURL()+"/repos/example/example/commits?sha="+orphan)
	var answer map[string]any
	if want := "githubtest: commit " + orphan + " names parent " + missing + ", which the fake holds no commit of"; status != http.StatusInternalServerError || json.Unmarshal(body, &answer) != nil || answer["message"] != want {
		t.Errorf("the list of a history missing a parent = %d %s, want 500 with message %q", status, body, want)
	}
	ref := forgeapi.RepoRef{Family: forgeapi.FamilyGitHub, Selector: "example/example"}
	page, err := f.Client(t, "ghp_example").ListCommits(t.Context(), ref, "main")
	if want := []string{sha, "9e8d7c6b5a4f3e2d1c0b9a8f7e6d5c4b3a2f1e0d"}; err != nil || len(page.Items) != 2 || page.Items[0].SHA != want[0] || page.Items[1].SHA != want[1] {
		t.Errorf("ListCommits after the refused list = (%+v, %v), want %v", page.Items, err, want)
	}
}

// The branch hist holds five commits after the canonical one, each a
// minute later and each changing hist.txt but the third.
func TestTheFakeListsACommitHistoryToTheClient(t *testing.T) {
	f := seeded(t, forgeapi.ProductGHES)
	parent := sha
	var ids []string
	for i := range 5 {
		id := fmt.Sprintf("%040x", 0xe0+i)
		files := map[string]githubtest.File{"hist.txt": {Content: []byte(fmt.Sprint(i))}}
		if i == 2 {
			files["hist.txt"] = githubtest.File{Content: []byte("1")}
		}
		f.Commits.Add("example/example", &githubtest.Commit{
			SHA: id, Branches: []string{"hist"}, Parents: []string{parent}, Message: "change", Author: "Example User",
			CommittedAt: time.Date(2026, 2, 1, 0, i, 0, 0, time.UTC), Files: files,
		})
		ids, parent = append([]string{id}, ids...), id
	}
	c := f.Client(t, "ghp_example")
	ref := forgeapi.RepoRef{Family: forgeapi.FamilyGitHub, Selector: "example/example"}
	var got []string
	var after forgeapi.Cursor
	for range 3 {
		from := len(f.Requests())
		page, err := c.ListCommits(t.Context(), ref, "hist", forgeapi.WithPageBound(2), forgeapi.WithPath("hist.txt"), forgeapi.WithAfter(after))
		if err != nil {
			t.Fatalf("ListCommits = %v", err)
		}
		for _, item := range page.Items {
			got = append(got, item.SHA)
		}
		for _, r := range f.Requests()[from:] {
			if q, _ := url.ParseQuery(r.Query); after != "" && (r.Route != "GET /repos/example/example/commits" || q.Get("sha") != ids[0]) {
				t.Errorf("a resumed page sent %s?%s, want the pinned history's page alone", r.Route, r.Query)
			}
		}
		if after = page.Next; after == "" {
			break
		}
	}
	// The third commit leaves hist.txt as the second left it, and the
	// canonical commit holds no hist.txt.
	if want := []string{ids[0], ids[1], ids[3], ids[4]}; !slices.Equal(got, want) || after != "" {
		t.Errorf("the walk answered %v, Next %q, want %v and its end", got, after, want)
	}
}

// Commits added while the client resolves a seeded one leave each read
// whole: revisions copies the commits under the lock (the race detector
// sees a read that does not). The client resolves once before the adds
// start, so no lock its first reads take orders the adds before the reads.
func TestTheFakeResolvesACommitWhileCommitsAreAdded(t *testing.T) {
	f := seeded(t, forgeapi.ProductGHES)
	c := f.Client(t, "ghp_example")
	ref := forgeapi.RepoRef{Family: forgeapi.FamilyGitHub, Selector: "example/example"}
	if _, err := c.ResolveRef(t.Context(), ref, sha); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	added := make(chan struct{})
	go func() {
		defer close(added)
		for i := range 20 {
			f.Commits.Add("example/example", &githubtest.Commit{SHA: fmt.Sprintf("%040x", 0xa0+i), Parents: []string{sha}, CommittedAt: time.Date(2026, 2, 1, 0, i, 0, 0, time.UTC)})
		}
	}()
	for range 20 {
		if got, err := c.ResolveRef(t.Context(), ref, sha); err != nil || got.SHA != sha {
			t.Errorf("ResolveRef(%s) while commits are added = (%s, %v), want %s", sha, got.SHA, err, sha)
			break
		}
	}
	<-added
}
