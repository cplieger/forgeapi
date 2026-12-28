package forgeapi_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/gitlab/gitlabtest"
)

// GitLab's list leaves out a job that was run again, and lists by id, so a job
// run again between two pages moves every later one up by a place
// (lib/api/commit_statuses.rb at v19.6.3-ee, `statuses.latest unless
// to_boolean(params[:all])`). The one failing status on the second page must
// not fall between the two.
func TestAJobRunAgainBetweenTwoPagesHidesNoFailure(t *testing.T) {
	f := gitlabtest.New(t)
	f.Add(gitlabtest.Namespace{ID: 9, Path: "example", Name: "example", Kind: forgeapi.OwnerOrg})
	f.AddProject(&gitlabtest.Project{ID: 3, Path: "example/one", Name: "one", AccessLevel: 50})
	f.Pipelines.AddCommit(3, &gitlabtest.Commit{SHA: headNow})
	for i := range 101 {
		state := "success"
		if i == 100 {
			state = "failed"
		}
		f.Pipelines.AddStatus(3, headNow, &gitlabtest.Status{ID: int64(i + 1), Name: fmt.Sprintf("job %d", i), Status: state})
	}
	pages := 0
	c := f.Client(t, "glpat-token", forgeapi.WithAttemptHook(forgeapi.AttemptHook{Before: func(_ context.Context, a forgeapi.Attempt) error {
		if a.Op == "CommitStatus" {
			if pages++; pages == 2 {
				f.Pipelines.AddStatus(3, headNow, &gitlabtest.Status{ID: 500, Name: "job 0", Status: "success"})
			}
		}
		return nil
	}}))
	got, err := c.CommitStatus(t.Context(), repoOne(t, "GitLab"), headNow)
	if err != nil {
		t.Fatalf("CommitStatus = %v", err)
	}
	if got.State != forgeapi.CheckFailing || got.Total != 101 || got.Failing != 1 {
		t.Errorf("CommitStatus = %v with %d checks and %d failing, want failing, 101 and 1", got.State, got.Total, got.Failing)
	}
}
