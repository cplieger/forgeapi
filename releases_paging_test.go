package forgeapi_test

import (
	"context"
	"net/url"
	"strconv"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
)

// githubReleaseRoute is the release list's route below the API root.
const githubReleaseRoute = "GET /repos/example/example/releases"

// releasesFake is a GitHub holding n releases of one repository, v1 the
// oldest, and the tags v1 and release/v2, the second annotated.
func releasesFake(t *testing.T, n int) (*githubtest.Fake, forgeapi.RepoRef) {
	t.Helper()
	f := githubtest.New(t, forgeapi.ProductGHES)
	f.AddRepo(&githubtest.Repo{ID: 3, Name: "example", Owner: forgeapi.Owner{ForgeID: 7, Login: "example", Kind: forgeapi.OwnerOrg}, DefaultBranch: "main"})
	for i := 1; i <= n; i++ {
		f.Releases.Add("example/example", &githubtest.Release{
			ID: int64(i), TagName: "v" + strconv.Itoa(i), Author: "example-user",
			CreatedAt: time.Unix(int64(i), 0), PublishedAt: time.Unix(int64(i), 0),
		})
	}
	f.Releases.AddTag("example/example", githubtest.Tag{Name: "v1", Commit: "1111111111111111111111111111111111111111"})
	f.Releases.AddTag("example/example", githubtest.Tag{Name: "release/v2", Commit: "2222222222222222222222222222222222222222", Annotated: true})
	return f, forgeapi.RepoRef{Family: forgeapi.FamilyGitHub, Selector: "example/example"}
}

func TestAGitHubReleasePageHoldsAtMostTwentyFive(t *testing.T) {
	f, ref := releasesFake(t, 60)
	c := f.Client(t, "ghp_example")
	page, err := c.ListReleases(t.Context(), ref, forgeapi.WithPageBound(100))
	if err != nil || len(page.Items) != 25 || page.Next == "" {
		t.Fatalf("ListReleases(WithPageBound(100)) = (%d rows, next %q, %v), want 25 rows and a continuation", len(page.Items), page.Next, err)
	}
	for _, r := range f.Requests() {
		if r.Route != githubReleaseRoute {
			continue
		}
		if q, err := url.ParseQuery(r.Query); err != nil || q.Get("per_page") != "25" || q.Get("page") != "1" {
			t.Errorf("the release read sent %q, want page=1 and per_page=25", r.Query)
		}
	}
	next, err := c.ListReleases(t.Context(), ref, forgeapi.WithPageBound(100), forgeapi.WithAfter(page.Next))
	if err != nil || len(next.Items) != 25 || next.Items[0].TagName != "v35" {
		t.Errorf("the second page = (%d rows, %v), want 25 rows from v35", len(next.Items), err)
	}
}

func TestAWalkOfSixtyGitHubReleasesSendsThreeReads(t *testing.T) {
	f, ref := releasesFake(t, 60)
	c := f.Client(t, "ghp_example")
	rows, err := forgeapi.ListAll(t.Context(), func(ctx context.Context, opts ...forgeapi.ListOption) (forgeapi.Page[forgeapi.Release], error) {
		return c.ListReleases(ctx, ref, opts...)
	}, func(r forgeapi.Release) string { return r.TagName }, forgeapi.WithPageBound(100))
	if err != nil || len(rows) != 60 {
		t.Fatalf("ListAll(ListReleases) = (%d rows, %v), want all 60", len(rows), err)
	}
	if n := f.Sent(githubReleaseRoute); n != 3 {
		t.Errorf("ListAll over 60 releases sent %d release reads, want 3 of 25", n)
	}
}

func TestEveryGitHubReleaseAndTagReadIsServedAnonymously(t *testing.T) {
	f, ref := releasesFake(t, 2)
	c := f.Client(t, "")
	ctx := t.Context()
	if page, err := c.ListReleases(ctx, ref); err != nil || len(page.Items) != 2 {
		t.Errorf("anonymous ListReleases = (%+v, %v), want both releases", page.Items, err)
	}
	if r, err := c.LatestRelease(ctx, ref); err != nil || r.TagName != "v2" {
		t.Errorf("anonymous LatestRelease = (%+v, %v), want v2, the newest", r, err)
	}
	if r, err := c.ReleaseByTag(ctx, ref, "v1"); err != nil || r.TagName != "v1" || r.Author != "example-user" {
		t.Errorf("anonymous ReleaseByTag = (%+v, %v), want v1", r, err)
	}
	if page, err := c.ListTags(ctx, ref); err != nil || len(page.Items) != 2 || page.Items[1].Commit == "" {
		t.Errorf("anonymous ListTags = (%+v, %v), want both tags with their commits", page.Items, err)
	}
	page, err := c.ListTags(ctx, ref, forgeapi.WithTagPrefix("release/"))
	if err != nil || len(page.Items) != 1 || page.Items[0].Name != "release/v2" || page.Items[0].Commit != "" {
		t.Errorf("anonymous ListTags(WithTagPrefix(release/)) = (%+v, %v), want release/v2 with no commit, an annotated tag's ref naming its tag object", page.Items, err)
	}
	for _, r := range f.Requests() {
		if r.Authorized {
			t.Errorf("an anonymous read sent %s with an Authorization header", r.Route)
		}
	}
}
