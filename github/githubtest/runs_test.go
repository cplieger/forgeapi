package githubtest_test

import (
	"context"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
)

func TestTheRunListHoldsItsCreatedFilterAndReplacesARun(t *testing.T) {
	f := githubtest.New(t, forgeapi.ProductGitHubCom)
	f.AddRepo(&githubtest.Repo{ID: 1, Name: "Hello-World", Owner: forgeapi.Owner{Login: "octocat", ForgeID: 1, Kind: forgeapi.OwnerUser}, DefaultBranch: "main"})
	at := time.Date(2026, 1, 10, 12, 0, 0, 0, time.UTC)
	add := func(id int64, created time.Time, conclusion string) {
		f.Actions.AddRun(&githubtest.WorkflowRun{
			ID: id, RunNumber: id, Repo: "octocat/Hello-World", RepoID: 1, Name: "ci", Path: ".github/workflows/ci.yaml",
			HeadBranch: "main", Event: "push", Status: "completed", Conclusion: conclusion, CreatedAt: created, UpdatedAt: created, StartedAt: created,
		})
	}
	add(1, at.AddDate(0, 0, -5), "failure")
	add(2, at, "failure")
	add(2, at, "success")
	c := f.Client(t, "token")
	repo := forgeapi.RepoRef{Family: forgeapi.FamilyGitHub, Selector: "octocat/Hello-World"}
	runs, err := forgeapi.ListAll(t.Context(), func(ctx context.Context, opts ...forgeapi.ListOption) (forgeapi.Page[forgeapi.Run], error) {
		return c.ListRuns(ctx, repo, opts...)
	}, func(r forgeapi.Run) int64 { return r.Ref.ID }, forgeapi.WithSince(at.AddDate(0, 0, -1)))
	if err != nil || len(runs) != 1 || runs[0].Ref.ID != 2 || runs[0].Conclusion != forgeapi.CheckPassing {
		t.Errorf("the runs = %+v, %v, want run 2 alone, passed", runs, err)
	}
}
