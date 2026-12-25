package giteatest_test

import (
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/gitea/giteatest"
)

// writer is a client on f sending its writes with no gap between them.
func writer(t *testing.T, f *giteatest.Fake) *forgeapi.Client {
	t.Helper()
	return f.Client(t, "example-token", forgeapi.WithMutationInterval(0))
}

// forEach runs body on a seeded fake of each product.
func forEach(t *testing.T, body func(*testing.T, forgeapi.Product, *giteatest.Fake)) {
	t.Helper()
	for name, p := range products {
		t.Run(name, func(t *testing.T) { body(t, p, seeded(t, p)) })
	}
}

func TestFakeIsTheProductItAnswersAs(t *testing.T) {
	forEach(t, func(t *testing.T, p forgeapi.Product, f *giteatest.Fake) {
		if got := f.Client(t, "example-token").Caps().Product; got != p {
			t.Errorf("Caps().Product = %v, want %v, the product Open reads from the version and Forgejo's own version route", got, p)
		}
	})
}

// A fake whose version body names no product, as Gitea's never does and a
// Forgejo built with a version of its own does not, is named by Forgejo's own
// version route on its pinned connection: the release a Forgejo answers
// there, or the 404 a Gitea does. Open reads no API document.
func TestAFakeItsVersionDoesNotNameIsNamedByForgejosRoute(t *testing.T) {
	bare := map[forgeapi.Product]string{forgeapi.ProductGitea: "1.27.3", forgeapi.ProductForgejo: "17.0.3"}
	forEach(t, func(t *testing.T, p forgeapi.Product, f *giteatest.Fake) {
		f.SetVersion(bare[p])
		if got := f.Client(t, "example-token").Caps().Product; got != p {
			t.Errorf("Caps().Product = %v, want %v", got, p)
		}
		var routes []string
		for _, r := range f.Requests() {
			routes = append(routes, r.Route)
		}
		if want := []string{"GET /version", "GET /api/forgejo/v1/version"}; !slices.Equal(routes, want) {
			t.Errorf("Open sent %q, want %q and no API document", routes, want)
		}
	})
}

func TestFakeServesTheBaseReads(t *testing.T) {
	forEach(t, func(t *testing.T, _ forgeapi.Product, f *giteatest.Fake) {
		c, ctx := f.Client(t, "example-token"), t.Context()
		if a, err := c.Whoami(ctx); err != nil || a.Login != user.Login || a.ID != user.ID || !a.CreatedAt.Equal(user.CreatedAt) {
			t.Errorf("Whoami = (%+v, %v), want %s with its creation", a, err, user.Login)
		}
		r, err := c.ReadRepo(ctx, forgeapi.ByRef(exampleRef))
		if err != nil || r.ForgeID != example.ID || !slices.Equal(r.Topics, example.Topics) || !r.ArchivedAt.IsZero() {
			t.Errorf("ReadRepo = (%+v, %v), want the repository with its topic and no archive time", r, err)
		}
		if page, err := c.ListRepos(ctx); err != nil || len(page.Items) != 1 {
			t.Errorf("ListRepos = (%+v, %v), want the one repository", page, err)
		}
	})
}

func TestFakeServesTheIssueRoutes(t *testing.T) {
	forEach(t, func(t *testing.T, _ forgeapi.Product, f *giteatest.Fake) {
		c, ctx := writer(t, f), t.Context()
		if page, err := c.ListIssues(ctx, exampleRef, forgeapi.WithLabels("example-label")); err != nil || len(page.Items) != 1 {
			t.Errorf("ListIssues of the label = (%+v, %v), want the one issue", page, err)
		}
		if page, err := c.ListMyIssues(ctx); err != nil || len(page.Items) != 1 || page.Items[0].ForgeID != 11 {
			t.Errorf("ListMyIssues = (%+v, %v), want the user's own issue", page, err)
		}
		created, err := c.CreateIssue(ctx, exampleRef, forgeapi.NewIssue{Title: "Second", Labels: []string{"example-label"}})
		if err != nil || created.Ref.Number != 2 || len(created.Labels) != 1 {
			t.Fatalf("CreateIssue = (%+v, %v), want #2 with the label its name resolved to", created, err)
		}
		two := forgeapi.IssueRef{Number: 2}
		if closed, err := c.CloseIssue(ctx, exampleRef, two, forgeapi.IssueClose{}); err != nil || closed.State != forgeapi.IssueStateClosed || closed.ClosedAt.IsZero() {
			t.Errorf("CloseIssue = (%+v, %v), want closed with its time", closed, err)
		}
		if err := c.RemoveLabels(ctx, exampleRef, forgeapi.LabelTarget{Issue: two}, []string{"example-label"}); err != nil {
			t.Errorf("RemoveLabels = %v", err)
		}
		if held, _ := f.Issues.Issue(repo, 2); len(held.Labels) != 0 {
			t.Errorf("the issue's labels after RemoveLabels = %v, want none", held.Labels)
		}
	})
}

func TestFakeServesTheStatusAndRunRoutes(t *testing.T) {
	forEach(t, func(t *testing.T, p forgeapi.Product, f *giteatest.Fake) {
		c, ctx := writer(t, f), t.Context()
		if p == forgeapi.ProductGitea {
			// Gitea serves its run cancel from 28
			// (gitea-src v28.4.0 routers/api/v1/api.go:1427).
			if err := c.CancelRun(ctx, exampleRef, forgeapi.RunRef{ID: 32}, forgeapi.RunCancel{}); err == nil {
				t.Error("CancelRun on Gitea 1.27 = nil, want the 404 of a route it lacks")
			}
			f.SetVersion("28.4.0")
			c = writer(t, f)
		}
		f.Checks.AddStatus(repo, sha, &giteatest.Status{ID: 2, State: "failure", Context: "example/lint", CreatedAt: day.Add(time.Hour), UpdatedAt: day.Add(time.Hour)})
		f.Checks.AddStatus(repo, sha, &giteatest.Status{ID: 3, State: "pending", Context: "example/build", CreatedAt: day.Add(time.Hour), UpdatedAt: day.Add(time.Hour)})
		checks, err := c.CommitStatus(ctx, exampleRef, "main")
		if err != nil || checks.Total != 2 || checks.Failing != 1 || checks.Pending != 1 || checks.State != forgeapi.CheckFailing {
			t.Errorf("CommitStatus of main = (%+v, %v), want each context's newest, a failure and a pending, folding to failing", checks, err)
		}
		page, err := c.ListRuns(ctx, exampleRef)
		if err != nil || len(page.Items) != 2 || page.Items[0].Ref.ID != 32 {
			t.Fatalf("ListRuns = (%+v, %v), want both runs newest first", page, err)
		}
		if err := c.CancelRun(ctx, exampleRef, forgeapi.RunRef{ID: 32}, forgeapi.RunCancel{}); err != nil {
			t.Errorf("CancelRun = %v", err)
		}
		if held, _ := f.Checks.Run(repo, 32); held.Status != "cancelled" {
			t.Errorf("the run after CancelRun = %s, want cancelled", held.Status)
		}
		if err := c.RerunFailedRun(ctx, exampleRef, forgeapi.RunRef{ID: 31}); err != nil {
			t.Errorf("RerunFailedRun = %v", err)
		}
		if held, _ := f.Checks.Run(repo, 31); held.Status != "waiting" || held.Attempt != 2 {
			t.Errorf("the run after RerunFailedRun = %s attempt %d, want waiting at attempt 2", held.Status, held.Attempt)
		}
	})
}

func TestFakeServesTheReleaseAndTagRoutes(t *testing.T) {
	forEach(t, func(t *testing.T, _ forgeapi.Product, f *giteatest.Fake) {
		c, ctx := writer(t, f), t.Context()
		if latest, err := c.LatestRelease(ctx, exampleRef); err != nil || latest.TagName != "v1.0.0" {
			t.Errorf("LatestRelease = (%+v, %v), want v1.0.0", latest, err)
		}
		rel, err := c.CreateRelease(ctx, exampleRef, forgeapi.NewRelease{TagName: "v2.0.0", Name: "Two", Target: "main"})
		if err != nil || rel.TagName != "v2.0.0" || rel.PublishedAt.IsZero() {
			t.Fatalf("CreateRelease = (%+v, %v), want the published release", rel, err)
		}
		if !slices.ContainsFunc(f.Releases.Tags(repo), func(t giteatest.Tag) bool { return t.Name == "v2.0.0" && t.Commit == sha }) {
			t.Error("the release made no tag at main's commit, want the products to tag its target")
		}
	})
}

func TestEachFakeIsAnInstanceOfItsOwn(t *testing.T) {
	a, b := giteatest.New(t, forgeapi.ProductGitea), giteatest.New(t, forgeapi.ProductGitea)
	pathOf := func(f *giteatest.Fake) string {
		u, err := url.Parse(f.WebURL())
		if err != nil {
			t.Fatalf("Setup: %v", err)
		}
		return u.Path
	}
	if pathOf(a) == pathOf(b) || pathOf(a) == "" {
		t.Errorf("two fakes mount at %q and %q, want each its own mount", pathOf(a), pathOf(b))
	}
}
