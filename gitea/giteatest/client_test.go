package giteatest_test

import (
	"net/url"
	"slices"
	"testing"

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
		if o, err := c.ResolveOwner(ctx, "example"); err != nil || o.ForgeID != org.ID || o.Kind != forgeapi.OwnerOrg {
			t.Errorf("ResolveOwner = (%+v, %v), want the organization", o, err)
		}
		r, err := c.ReadRepo(ctx, forgeapi.ByRef(exampleRef))
		if err != nil || r.ForgeID != example.ID || !slices.Equal(r.Topics, example.Topics) || !r.ArchivedAt.IsZero() {
			t.Errorf("ReadRepo = (%+v, %v), want the repository with its topic and no archive time", r, err)
		}
		if page, err := c.ListRepos(ctx); err != nil || len(page.Items) != 1 {
			t.Errorf("ListRepos = (%+v, %v), want the one repository", page, err)
		}
		if page, err := c.ListOwners(ctx); err != nil || len(page.Items) != 2 {
			t.Errorf("ListOwners = (%+v, %v), want the user then the organization", page, err)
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
		due := day.AddDate(0, 2, 0)
		if edited, err := c.EditIssue(ctx, exampleRef, two, forgeapi.IssueEdit{DueDate: &due}); err != nil || !edited.DueDate.Equal(due) {
			t.Errorf("EditIssue of the due date = (%+v, %v), want %v", edited, err, due)
		}
		// Forgejo's lock requires a reason (forgejo-src modules/structs/issue_lock.go).
		if err := c.LockIssue(ctx, exampleRef, two, forgeapi.IssueLock{Reason: forgeapi.LockResolved}); err != nil {
			t.Errorf("LockIssue = %v", err)
		}
		if held, _ := f.Issues.Issue(repo, 2); !held.Locked {
			t.Error("the issue after LockIssue is not locked")
		}
		if comment, err := c.AddComment(ctx, exampleRef, two, forgeapi.NewComment{Body: "A comment."}); err != nil || comment.Author != user.Login {
			t.Errorf("AddComment = (%+v, %v), want the comment by %s", comment, err, user.Login)
		}
		if err := c.RemoveLabels(ctx, exampleRef, forgeapi.LabelTarget{Issue: two}, []string{"example-label"}); err != nil {
			t.Errorf("RemoveLabels = %v", err)
		}
		if held, _ := f.Issues.Issue(repo, 2); len(held.Labels) != 0 {
			t.Errorf("the issue's labels after RemoveLabels = %v, want none", held.Labels)
		}
	})
}

func TestFakeServesTheLabelWrites(t *testing.T) {
	forEach(t, func(t *testing.T, _ forgeapi.Product, f *giteatest.Fake) {
		c, ctx := writer(t, f), t.Context()
		if l, err := c.CreateLabel(ctx, exampleRef, forgeapi.NewLabel{Name: "bug", Color: "#d73a4a", Exclusive: true}); err != nil || l.Color != "#d73a4a" || !l.Exclusive {
			t.Fatalf("CreateLabel = (%+v, %v), want the exclusive label with its colour", l, err)
		}
		renamed := "defect"
		if l, err := c.EditLabel(ctx, exampleRef, "bug", forgeapi.LabelEdit{Name: &renamed}); err != nil || l.Name != renamed {
			t.Errorf("EditLabel = (%+v, %v), want the new name", l, err)
		}
		if err := c.DeleteLabel(ctx, exampleRef, renamed); err != nil {
			t.Errorf("DeleteLabel = %v", err)
		}
		if got := f.Issues.Labels(repo); len(got) != 1 {
			t.Errorf("labels after DeleteLabel = %+v, want the canonical one alone", got)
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
		for _, st := range []forgeapi.NewCommitStatus{{Context: "example/lint", State: forgeapi.StatusFailure}, {Context: "example/build", State: forgeapi.StatusPending}} {
			if _, err := c.SetCommitStatus(ctx, exampleRef, sha, st); err != nil {
				t.Fatalf("SetCommitStatus = %v", err)
			}
		}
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
		asset, err := c.AddReleaseAsset(ctx, exampleRef, "v2.0.0", forgeapi.NewAsset{Name: "two.tar.gz", Content: []byte("bytes")})
		if err != nil || asset.Name != "two.tar.gz" || asset.Size != 5 {
			t.Fatalf("AddReleaseAsset = (%+v, %v), want the five-byte attachment", asset, err)
		}
		if err := c.DeleteReleaseAsset(ctx, exampleRef, "v2.0.0", "two.tar.gz"); err != nil {
			t.Errorf("DeleteReleaseAsset = %v", err)
		}
		if err := c.DeleteTag(ctx, exampleRef, "v2.0.0"); err == nil {
			t.Error("DeleteTag of a released tag = nil, want the products' 409")
		}
		if err := c.DeleteRelease(ctx, exampleRef, "v2.0.0"); err != nil {
			t.Errorf("DeleteRelease = %v", err)
		}
		if err := c.DeleteTag(ctx, exampleRef, "v2.0.0"); err != nil {
			t.Errorf("DeleteTag once its release is gone = %v", err)
		}
		if tag, err := c.CreateTag(ctx, exampleRef, forgeapi.NewTag{Name: "v3.0.0", Target: "main", Message: "Three."}); err != nil || tag.Commit != sha || tag.Message != "Three." {
			t.Errorf("CreateTag = (%+v, %v), want main's commit and the message", tag, err)
		}
	})
}

func TestFakeServesTheRepositoryWrites(t *testing.T) {
	forEach(t, func(t *testing.T, _ forgeapi.Product, f *giteatest.Fake) {
		c, ctx := writer(t, f), t.Context()
		description, topics := "Edited.", []string{"Go"}
		if got, err := c.EditRepo(ctx, exampleRef, forgeapi.RepoEdit{Description: &description, Topics: &topics}); err != nil ||
			got.Description != description || !slices.Equal(got.Topics, []string{"go"}) {
			t.Errorf("EditRepo = (%+v, %v), want the description and the topic lower case", got, err)
		}
		archived, err := c.ArchiveRepo(ctx, exampleRef)
		if err != nil || !archived.Archived || archived.ArchivedAt.IsZero() {
			t.Fatalf("ArchiveRepo = (%+v, %v), want archived with its time", archived, err)
		}
		_, err = c.CreateIssue(ctx, exampleRef, forgeapi.NewIssue{Title: "Refused"})
		if e := asError(t, err); e.Code != forgeapi.CodeRepoArchived {
			t.Errorf("CreateIssue on the archived repository = %q, want %q", e.Code, forgeapi.CodeRepoArchived)
		}
		if unarchived, err := c.UnarchiveRepo(ctx, exampleRef); err != nil || unarchived.Archived || !unarchived.ArchivedAt.IsZero() {
			t.Errorf("UnarchiveRepo = (%+v, %v), want unarchived with no archive time", unarchived, err)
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
