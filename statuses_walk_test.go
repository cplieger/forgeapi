package forgeapi_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/gitea/giteatest"
	"github.com/cplieger/forgeapi/v3/gitlab/gitlabtest"
)

// GitLab's list leaves out a job that was run again, and lists by id, so a job
// run again between two pages moves every later one up by a place
// (lib/api/commit_statuses.rb at v19.6.3-ee, `statuses.latest unless
// to_boolean(params[:all])`). The one failing status on the second page must
// not fall between the two, and the first job counts as its second attempt.
func TestAJobRunAgainBetweenTwoPagesHidesNoFailure(t *testing.T) {
	f := gitlabtest.New(t)
	f.Add(gitlabtest.Namespace{ID: 9, Path: "example", Name: "example", Kind: forgeapi.OwnerOrg})
	f.AddProject(&gitlabtest.Project{ID: 3, Path: "example/one", Name: "one", AccessLevel: 50})
	f.Pipelines.AddCommit(3, &gitlabtest.Commit{SHA: headNow})
	for i := range 101 {
		state := "success"
		if i == 0 || i == 100 {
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

// A job run again in an older pipeline does not speak for the newer one.
func TestAnOlderPipelinesRetryDecidesNothing(t *testing.T) {
	f := gitlabtest.New(t)
	f.Add(gitlabtest.Namespace{ID: 9, Path: "example", Name: "example", Kind: forgeapi.OwnerOrg})
	f.AddProject(&gitlabtest.Project{ID: 3, Path: "example/one", Name: "one", AccessLevel: 50})
	f.Pipelines.AddCommit(3, &gitlabtest.Commit{SHA: headNow})
	for _, st := range []gitlabtest.Status{
		{ID: 1, PipelineID: 10, Name: "test", Status: "failed"},
		{ID: 2, PipelineID: 20, Name: "test", Status: "failed"},
		{ID: 3, PipelineID: 10, Name: "test", Status: "success"},
	} {
		f.Pipelines.AddStatus(3, headNow, &st)
	}
	got, err := f.Client(t, "glpat-token").CommitStatus(t.Context(), repoOne(t, "GitLab"), headNow)
	if err != nil || got.State != forgeapi.CheckFailing || got.Total != 1 {
		t.Errorf("CommitStatus = %v with %d checks, %v, want the newer pipeline's failure alone", got.State, got.Total, err)
	}
}

// Gitea and Forgejo list the context that changed last first, so one that
// fails between two pages moves to the page already read.
func TestACheckFailingBetweenTwoPagesIsNotMissed(t *testing.T) {
	for _, product := range []forgeapi.Product{forgeapi.ProductGitea, forgeapi.ProductForgejo} {
		for name, always := range map[string]bool{"once": false, "between all pages": true} {
			t.Run(product.String()+", "+name, func(t *testing.T) {
				f := giteatest.New(t, product)
				f.SetUser(&giteatest.User{Login: "me", ID: 5})
				f.AddRepo(&giteatest.Repo{ID: 3, Name: "one", Owner: "example"})
				f.Checks.AddCommit("example/one", &giteatest.Commit{SHA: headNow, Branches: []string{"main"}})
				for i := range 60 {
					f.Checks.AddStatus("example/one", headNow, &giteatest.Status{ID: int64(i + 1), Context: fmt.Sprintf("job %d", i), State: "success"})
				}
				pages := func() int { return f.Sent("GET /repos/example/one/commits/" + headNow + "/status") }
				c := f.Client(t, "token", forgeapi.WithAttemptHook(forgeapi.AttemptHook{Before: func(_ context.Context, a forgeapi.Attempt) error {
					if n := pages(); a.Op == "CommitStatus" && (n == 1 || (always && n > 0)) {
						f.Checks.AddStatus("example/one", headNow, &giteatest.Status{ID: int64(100 + n), Context: fmt.Sprintf("job %d", n), State: "failure"})
					}
					return nil
				}}))
				got, err := c.CommitStatus(t.Context(), repoOne(t, "Gitea"), headNow)
				switch {
				case err != nil:
					t.Fatalf("CommitStatus = %v", err)
				case always && (got.State == forgeapi.CheckPassing || pages() > 5):
					t.Errorf("a list that never rests = %v after %d pages, want no passing and no more pages than the bound", got.State, pages())
				case !always && (got.State != forgeapi.CheckFailing || got.Total != 60 || got.Failing != 1):
					t.Errorf("CommitStatus = %v with %d checks and %d failing, want failing, 60 and 1", got.State, got.Total, got.Failing)
				}
			})
		}
	}
}
