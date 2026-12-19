package githubtest_test

import (
	"fmt"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
)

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
