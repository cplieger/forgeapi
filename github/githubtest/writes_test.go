package githubtest_test

import (
	"slices"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
)

var exampleRef = forgeapi.RepoRef{Family: forgeapi.FamilyGitHub, Selector: "example/example"}

// writer is a client on f sending its writes with no gap between them.
func writer(t *testing.T, f *githubtest.Fake) *forgeapi.Client {
	t.Helper()
	return f.Client(t, "ghp_example", forgeapi.WithMutationInterval(0))
}

func TestFakeServesTheIssueWrites(t *testing.T) {
	f := seeded(t, forgeapi.ProductGitHubCom)
	c, ctx := writer(t, f), t.Context()
	created, err := c.CreateIssue(ctx, exampleRef, forgeapi.NewIssue{Title: "Second", Body: "Body.", Labels: []string{"example-label", "fresh-label"}})
	if err != nil || created.Ref.Number != 2 || created.State != forgeapi.IssueStateOpen || len(created.Labels) != 2 {
		t.Fatalf("CreateIssue = (%+v, %v), want issue #2, open, with both labels", created, err)
	}
	if !slices.ContainsFunc(f.Issues.Labels("example/example"), func(l githubtest.Label) bool { return l.Name == "fresh-label" }) {
		t.Error("the repository's labels lack fresh-label, want the issue route to add a label it names and the repository lacks")
	}
	two := forgeapi.IssueRef{Number: 2}
	closed, err := c.CloseIssue(ctx, exampleRef, two, forgeapi.IssueClose{Reason: forgeapi.CloseNotPlanned})
	if err != nil || closed.State != forgeapi.IssueStateClosed || closed.CloseReason != forgeapi.CloseNotPlanned || closed.ClosedAt.IsZero() {
		t.Errorf("CloseIssue = (%+v, %v), want closed as not planned with its closing time", closed, err)
	}
	reopened, err := c.ReopenIssue(ctx, exampleRef, two)
	if err != nil || reopened.State != forgeapi.IssueStateOpen || !reopened.ClosedAt.IsZero() {
		t.Errorf("ReopenIssue = (%+v, %v), want open with no closing time", reopened, err)
	}
	title := "Retitled"
	if edited, err := c.EditIssue(ctx, exampleRef, two, forgeapi.IssueEdit{Title: &title}); err != nil || edited.Title != title || edited.Body != "Body." {
		t.Errorf("EditIssue = (%+v, %v), want the new title and the body kept", edited, err)
	}
	if err := c.LockIssue(ctx, exampleRef, two, forgeapi.IssueLock{Reason: forgeapi.LockTooHeated}); err != nil {
		t.Errorf("LockIssue = %v", err)
	}
	if held, _ := f.Issues.Issue("example/example", 2); !held.Locked || held.LockReason != "too heated" {
		t.Errorf("the issue after LockIssue = locked %t reason %q, want locked too heated", held.Locked, held.LockReason)
	}
	if err := c.UnlockIssue(ctx, exampleRef, two); err != nil {
		t.Errorf("UnlockIssue = %v", err)
	}
	if held, _ := f.Issues.Issue("example/example", 2); held.Locked {
		t.Error("the issue after UnlockIssue is locked, want unlocked")
	}
	comment, err := c.AddComment(ctx, exampleRef, two, forgeapi.NewComment{Body: "A comment."})
	if err != nil || comment.Body != "A comment." || comment.Author != user.Login || comment.CreatedAt.IsZero() {
		t.Errorf("AddComment = (%+v, %v), want the comment by %s with its time", comment, err, user.Login)
	}
	if held, _ := f.Issues.Issue("example/example", 2); held.Comments != 1 {
		t.Errorf("the issue's comment count = %d, want 1", held.Comments)
	}
}

func TestFakeServesTheLabelWrites(t *testing.T) {
	f := seeded(t, forgeapi.ProductGHES)
	c, ctx := writer(t, f), t.Context()
	one := forgeapi.LabelTarget{Issue: forgeapi.IssueRef{Number: 1}}
	if _, err := c.CreateLabel(ctx, exampleRef, forgeapi.NewLabel{Name: "bug", Color: "#d73a4a", Description: "Broken."}); err != nil {
		t.Fatalf("CreateLabel = %v", err)
	}
	if err := c.AddLabels(ctx, exampleRef, one, []string{"bug"}); err != nil {
		t.Fatalf("AddLabels = %v", err)
	}
	renamed := "defect"
	if l, err := c.EditLabel(ctx, exampleRef, "bug", forgeapi.LabelEdit{Name: &renamed}); err != nil || l.Name != renamed || l.Color != "#d73a4a" {
		t.Errorf("EditLabel = (%+v, %v), want the new name and the colour kept", l, err)
	}
	if held, _ := f.Issues.Issue("example/example", 1); !slices.ContainsFunc(held.Labels, func(l githubtest.Label) bool { return l.Name == renamed }) {
		t.Errorf("the issue's labels = %+v, want the renamed label carried", held.Labels)
	}
	page, err := c.ListLabels(ctx, exampleRef)
	if err != nil || len(page.Items) != 2 || page.Items[1].Name != renamed || page.Items[1].CreatedAt.IsZero() {
		t.Errorf("ListLabels = (%+v, %v), want both labels, the created one with its time", page.Items, err)
	}
	if err := c.RemoveLabels(ctx, exampleRef, one, []string{renamed, "never-added"}); err != nil {
		t.Errorf("RemoveLabels = %v, want a name the issue lacks skipped", err)
	}
	if err := c.DeleteLabel(ctx, exampleRef, renamed); err != nil {
		t.Errorf("DeleteLabel = %v", err)
	}
	if len(f.Issues.Labels("example/example")) != 1 {
		t.Errorf("labels after DeleteLabel = %+v, want the canonical one alone", f.Issues.Labels("example/example"))
	}
}

func TestFakeServesTheStatusAndRunWrites(t *testing.T) {
	f := seeded(t, forgeapi.ProductGitHubCom)
	c, ctx := writer(t, f), t.Context()
	set, err := c.SetCommitStatus(ctx, exampleRef, sha, forgeapi.NewCommitStatus{Context: "example/lint", State: forgeapi.StatusFailure, Description: "Lint."})
	if err != nil || set.Name != "example/lint" || set.State != forgeapi.CheckFailing || set.CreatedAt.IsZero() {
		t.Errorf("SetCommitStatus = (%+v, %v), want the failing context with its time", set, err)
	}
	if _, err := c.SetCommitStatus(ctx, exampleRef, sha, forgeapi.NewCommitStatus{Context: "example/build", State: forgeapi.StatusPending}); err != nil {
		t.Fatalf("SetCommitStatus of the seeded context = %v", err)
	}
	if held := f.Commits.Statuses("example/example", sha); len(held) != 3 || held[1].Context != "example/lint" || held[1].State != "failure" {
		t.Errorf("the commit's statuses = %+v, want the two written after the seeded one", held)
	}
	// The rollup carries the newest status of each context
	// (https://docs.github.com/en/rest/commits/statuses#get-the-combined-status-for-a-specific-reference).
	checks, err := c.CommitStatus(ctx, exampleRef, "main")
	if err != nil || checks.Total != 2 || checks.Passing != 0 || checks.Pending != 1 || checks.Failing != 1 || checks.State != forgeapi.CheckFailing {
		t.Errorf("CommitStatus of main = (%+v, %v), want each context's newest, one pending and one failing", checks, err)
	}
	run := forgeapi.RunRef{ID: 31}
	if err := c.CancelRun(ctx, exampleRef, run, forgeapi.RunCancel{}); err != nil {
		t.Fatalf("CancelRun = %v", err)
	}
	if held, _ := f.Actions.Run("example/example", 31); held.Status != "completed" || held.Conclusion != "cancelled" {
		t.Errorf("the run after CancelRun = %s/%s, want completed/cancelled", held.Status, held.Conclusion)
	}
	if err := c.CancelRun(ctx, exampleRef, run, forgeapi.RunCancel{Force: true}); err == nil {
		t.Error("CancelRun of a completed run = nil, want GitHub's 409")
	}
	if err := c.RerunFailedRun(ctx, exampleRef, run); err != nil {
		t.Errorf("RerunFailedRun = %v", err)
	}
	if held, _ := f.Actions.Run("example/example", 31); held.Status != "queued" {
		t.Errorf("the run after RerunFailedRun = %s, want queued", held.Status)
	}
}

func TestFakeServesTheReleaseAndTagWrites(t *testing.T) {
	for _, p := range []forgeapi.Product{forgeapi.ProductGitHubCom, forgeapi.ProductGHES} {
		t.Run(p.String(), func(t *testing.T) {
			f := seeded(t, p)
			c, ctx := writer(t, f), t.Context()
			rel, err := c.CreateRelease(ctx, exampleRef, forgeapi.NewRelease{TagName: "v2.0.0", Name: "Two", Target: sha, MakeLatest: forgeapi.LatestYes})
			if err != nil || rel.TagName != "v2.0.0" || rel.PublishedAt.IsZero() {
				t.Fatalf("CreateRelease = (%+v, %v), want the published release", rel, err)
			}
			if latest, err := c.LatestRelease(ctx, exampleRef); err != nil || latest.TagName != "v2.0.0" {
				t.Errorf("LatestRelease = (%+v, %v), want the release marked latest", latest, err)
			}
			asset, err := c.AddReleaseAsset(ctx, exampleRef, "v2.0.0", forgeapi.NewAsset{Name: "two.tar.gz", Content: []byte("bytes"), ContentType: "application/gzip"})
			if err != nil || asset.Name != "two.tar.gz" || asset.Size != 5 {
				t.Fatalf("AddReleaseAsset = (%+v, %v), want the five-byte asset", asset, err)
			}
			if n := countUploads(f); n != 1 {
				t.Errorf("sent %d requests to the upload origin, want the asset's one", n)
			}
			if err := c.DeleteReleaseAsset(ctx, exampleRef, "v2.0.0", "two.tar.gz"); err != nil {
				t.Errorf("DeleteReleaseAsset = %v", err)
			}
			name := "Second"
			if edited, err := c.EditRelease(ctx, exampleRef, "v2.0.0", forgeapi.ReleaseEdit{Name: &name}); err != nil || edited.Name != name {
				t.Errorf("EditRelease = (%+v, %v), want the new name", edited, err)
			}
			if err := c.DeleteRelease(ctx, exampleRef, "v2.0.0"); err != nil {
				t.Errorf("DeleteRelease = %v", err)
			}
			if _, ok := f.Releases.Release("example/example", "v2.0.0"); ok {
				t.Error("the release after DeleteRelease is held, want it gone")
			}
			tag, err := c.CreateTag(ctx, exampleRef, forgeapi.NewTag{Name: "v3.0.0", Target: "main", Message: "Three."})
			if err != nil || tag.Commit != sha || tag.Message != "Three." {
				t.Errorf("CreateTag annotated on main = (%+v, %v), want main's commit and the message", tag, err)
			}
			if err := c.DeleteTag(ctx, exampleRef, "v3.0.0"); err != nil {
				t.Errorf("DeleteTag = %v", err)
			}
			if slices.ContainsFunc(f.Releases.Tags("example/example"), func(t githubtest.Tag) bool { return t.Name == "v3.0.0" }) {
				t.Error("the tag after DeleteTag is held, want it gone")
			}
		})
	}
}

// GitHub's by-tag read serves a published release alone, so a draft's
// writes find it on the release list
// (https://docs.github.com/en/rest/releases/releases?apiVersion=2026-03-10#get-a-release-by-tag-name).
func TestFakeServesADraftsUploadThenItsPublication(t *testing.T) {
	f := seeded(t, forgeapi.ProductGitHubCom)
	c, ctx := writer(t, f), t.Context()
	if _, err := c.CreateRelease(ctx, exampleRef, forgeapi.NewRelease{TagName: "v2.0.0", Target: sha, Draft: true}); err != nil {
		t.Fatalf("CreateRelease of a draft = %v", err)
	}
	if _, err := c.ReleaseByTag(ctx, exampleRef, "v2.0.0"); asError(t, err).Kind != forgeapi.KindNotFound {
		t.Errorf("ReleaseByTag of the draft = %v, want not found as GitHub answers a draft", err)
	}
	if _, err := c.AddReleaseAsset(ctx, exampleRef, "v2.0.0", forgeapi.NewAsset{Name: "two.tar.gz", Content: []byte("bytes"), ContentType: "application/gzip"}); err != nil {
		t.Fatalf("AddReleaseAsset to the draft = %v", err)
	}
	published := false
	rel, err := c.EditRelease(ctx, exampleRef, "v2.0.0", forgeapi.ReleaseEdit{Draft: &published})
	if err != nil || rel.Draft || len(rel.Assets) != 1 || rel.PublishedAt.IsZero() {
		t.Fatalf("EditRelease publishing the draft = (%+v, %v), want it published with its asset", rel, err)
	}
	if got, err := c.ReleaseByTag(ctx, exampleRef, "v2.0.0"); err != nil || got.TagName != "v2.0.0" || got.Draft || len(got.Assets) != 1 {
		t.Errorf("ReleaseByTag after publication = (%+v, %v), want the release", got, err)
	}
	for range 2 {
		if _, err := c.CreateRelease(ctx, exampleRef, forgeapi.NewRelease{TagName: "v4.0.0", Target: sha, Draft: true}); err != nil {
			t.Fatalf("CreateRelease of a draft sharing a tag = %v, want it made as GitHub makes it", err)
		}
	}
	if err := c.DeleteRelease(ctx, exampleRef, "v4.0.0"); asError(t, err).Code != forgeapi.CodeRequestInvalid {
		t.Errorf("DeleteRelease of a tag two drafts carry = %v, want %s", err, forgeapi.CodeRequestInvalid)
	}
}

// countUploads is how many requests f answered at its upload origin.
func countUploads(f *githubtest.Fake) int {
	n := 0
	for _, r := range f.Requests() {
		if r.Upload {
			n++
		}
	}
	return n
}

func TestFakeServesTheRepositoryWrites(t *testing.T) {
	f := seeded(t, forgeapi.ProductGitHubCom)
	c, ctx := writer(t, f), t.Context()
	description, topics, private := "Edited.", []string{"Go", "forge"}, forgeapi.VisibilityPrivate
	got, err := c.EditRepo(ctx, exampleRef, forgeapi.RepoEdit{Description: &description, Topics: &topics, Visibility: &private})
	if err != nil || got.Description != description || got.Visibility != forgeapi.VisibilityPrivate || !slices.Equal(got.Topics, []string{"go", "forge"}) {
		t.Errorf("EditRepo = (%+v, %v), want the description, private, and the topics lower case as GitHub saves them", got, err)
	}
	if held, _ := f.Repo("example", "example"); !held.Private || held.Internal || !slices.Equal(held.Topics, []string{"go", "forge"}) {
		t.Errorf("the repository after EditRepo = private %t internal %t topics %q, want private with the lower-case topics", held.Private, held.Internal, held.Topics)
	}
	if archived, err := c.ArchiveRepo(ctx, exampleRef); err != nil || !archived.Archived {
		t.Fatalf("ArchiveRepo = (%+v, %v), want archived", archived, err)
	}
	_, err = c.CreateIssue(ctx, exampleRef, forgeapi.NewIssue{Title: "Refused"})
	if e := asError(t, err); e.Code != forgeapi.CodeRepoArchived {
		t.Errorf("CreateIssue on the archived repository = %q, want %q", e.Code, forgeapi.CodeRepoArchived)
	}
	_, err = c.EditRepo(ctx, exampleRef, forgeapi.RepoEdit{Description: &description})
	if e := asError(t, err); e.Code != forgeapi.CodeRepoArchived {
		t.Errorf("EditRepo on the archived repository = %q, want %q", e.Code, forgeapi.CodeRepoArchived)
	}
	if unarchived, err := c.UnarchiveRepo(ctx, exampleRef); err != nil || unarchived.Archived {
		t.Errorf("UnarchiveRepo = (%+v, %v), want unarchived", unarchived, err)
	}
}

func TestFakeServesTheIssueSearch(t *testing.T) {
	f := seeded(t, forgeapi.ProductGitHubCom)
	other := issue
	other.ID, other.Number, other.Author = 12, 2, "someone-else"
	f.Issues.Add("example/example", &other)
	page, err := f.Client(t, "ghp_example").ListMyIssues(t.Context())
	if err != nil || len(page.Items) != 1 || page.Items[0].ForgeID != issue.ID || !page.Indexed {
		t.Errorf("ListMyIssues = (%+v, %v), want the account's own issue alone, indexed", page, err)
	}
}
