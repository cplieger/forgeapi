package githubtest_test

import (
	"testing"

	"github.com/cplieger/forgeapi/v3"
)

func TestFakeServesTheIssueRoutes(t *testing.T) {
	f := seeded(t, forgeapi.ProductGHES)
	closed := issue
	closed.ID, closed.Number, closed.State, closed.Labels = 12, 2, "closed", nil
	pull := issue
	pull.ID, pull.Number, pull.PullRequest = 13, 3, true
	f.Issues.Add("example/example", &closed)
	f.Issues.Add("example/example", &pull)
	c := f.Client(t, "ghp_example")
	ref := forgeapi.RepoRef{Family: forgeapi.FamilyGitHub, Selector: "example/example"}
	if page, err := c.ListIssues(t.Context(), ref); err != nil || len(page.Items) != 1 || page.Items[0].Ref.Number != 1 {
		t.Errorf("ListIssues = (%+v, %v), want the open issue alone, the pull request dropped", page.Items, err)
	}
	if page, err := c.ListIssues(t.Context(), ref, forgeapi.WithState(forgeapi.ListStateAll), forgeapi.WithLabels("example-label")); err != nil || len(page.Items) != 1 {
		t.Errorf("ListIssues of the label = (%+v, %v), want the one issue carrying it", page.Items, err)
	}
	got, err := c.ReadIssue(t.Context(), ref, forgeapi.IssueRef{Number: 2})
	if err != nil || got.State != forgeapi.IssueStateClosed || got.ForgeID != 12 {
		t.Errorf("ReadIssue #2 = (%+v, %v), want the closed issue", got, err)
	}
	if _, ok := f.Issues.Issue("example/example", 9); ok {
		t.Error("Issue(9) = found, want none held")
	}
}
