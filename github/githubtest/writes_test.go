package githubtest_test

import (
	"slices"
	"testing"
	"time"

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
}

func TestFakeServesTheStatusAndRunWrites(t *testing.T) {
	f := seeded(t, forgeapi.ProductGitHubCom)
	c, ctx := writer(t, f), t.Context()
	f.Commits.AddStatus("example/example", sha, &githubtest.Status{ID: 2, State: "failure", Context: "example/lint", CreatedAt: time.Unix(3, 0)})
	f.Commits.AddStatus("example/example", sha, &githubtest.Status{ID: 3, State: "pending", Context: "example/build", CreatedAt: time.Unix(3, 0)})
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

func TestFakeServesTheReleaseWrites(t *testing.T) {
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
			if !slices.ContainsFunc(f.Releases.Tags("example/example"), func(t githubtest.Tag) bool { return t.Name == "v2.0.0" && t.Commit == sha }) {
				t.Error("the release made no tag at its target, want v2.0.0 there")
			}
		})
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
