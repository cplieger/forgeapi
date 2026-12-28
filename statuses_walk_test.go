package forgeapi_test

import (
	"context"
	"fmt"
	"net/http"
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
		{ID: 1, PipelineID: 10, Name: "test", Status: "success"},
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
		// The last page of 100 is full, so no page past it is asked for.
		for _, contexts := range []int{60, 100} {
			t.Run(fmt.Sprintf("%s, %d contexts", product, contexts), func(t *testing.T) {
				f, touch := giteaStatuses(t, product, contexts)
				pages := func() int { return f.Sent("GET /repos/example/one/commits/" + headNow + "/status") }
				c := f.Client(t, "token", forgeapi.WithAttemptHook(forgeapi.AttemptHook{Before: func(_ context.Context, a forgeapi.Attempt) error {
					if a.Op == "CommitStatus" && pages() == 1 {
						// One from the page to come, and one read as passing.
						touch(1, "failure")
						touch(contexts-1, "failure")
					}
					return nil
				}}))
				got, err := c.CommitStatus(t.Context(), repoOne(t, "Gitea"), headNow)
				if err != nil || got.State != forgeapi.CheckFailing || got.Total != contexts || got.Failing != 2 || pages() != 3 {
					t.Errorf("CommitStatus = %v with %d checks and %d failing after %d pages, %v, want failing, %d and 2 after 3", got.State, got.Total, got.Failing, pages(), err, contexts)
				}
			})
		}
	}
}

// A page shorter than the instance once said it serves, with more stated than
// it holds, is not the whole list: an administrator can lower the page size
// while an app runs.
func TestAShortFirstPageIsNotTheWholeList(t *testing.T) {
	f, _ := giteaStatuses(t, forgeapi.ProductGitea, 1)
	f.Answer("GET /repos/example/one/commits/"+headNow+"/status", http.StatusOK, http.Header{"X-Total-Count": {"2"}},
		`{"sha":"`+headNow+`","statuses":[{"id":1,"context":"job 0","status":"success"}]}`)
	got, err := f.Client(t, "token").CommitStatus(t.Context(), repoOne(t, "Gitea"), headNow)
	if err != nil || got.State != forgeapi.CheckUnknown || got.Partial == nil {
		t.Errorf("CommitStatus = %v, partial %+v, %v, want no verdict, marked", got.State, got.Partial, err)
	}
}

// A check that is never on the page being read leaves no verdict, within the
// bound of pages.
func TestACheckThatIsNeverReadLeavesNoVerdict(t *testing.T) {
	f, touch := giteaStatuses(t, forgeapi.ProductGitea, 60)
	pages := func() int { return f.Sent("GET /repos/example/one/commits/" + headNow + "/status") }
	c := f.Client(t, "token", forgeapi.WithStatusPages(6), forgeapi.WithAttemptHook(forgeapi.AttemptHook{Before: func(_ context.Context, a forgeapi.Attempt) error {
		switch n := pages(); {
		case a.Op != "CommitStatus" || n == 0:
		case n%2 == 1:
			touch(1, "failure")
		default:
			for i := range 55 {
				touch(i+2, "success")
			}
		}
		return nil
	}}))
	got, err := c.CommitStatus(t.Context(), repoOne(t, "Gitea"), headNow)
	if err != nil || got.State != forgeapi.CheckUnknown || got.Total != 0 || got.Partial == nil || got.Partial.Reason != forgeapi.PartialPaginationCap || pages() != 6 {
		t.Errorf("CommitStatus = %v with %d checks, partial %+v, %v, after %d pages, want no verdict, marked, after 6", got.State, got.Total, got.Partial, err, pages())
	}
}

// giteaStatuses is a fake whose commit has contexts passing checks, "job 0"
// the one that changed longest ago, and a function that reports one anew.
func giteaStatuses(t *testing.T, product forgeapi.Product, contexts int) (f *giteatest.Fake, touch func(job int, state string)) {
	t.Helper()
	f = giteatest.New(t, product)
	f.SetUser(&giteatest.User{Login: "me", ID: 5})
	f.AddRepo(&giteatest.Repo{ID: 3, Name: "one", Owner: "example"})
	f.Checks.AddCommit("example/one", &giteatest.Commit{SHA: headNow, Branches: []string{"main"}})
	id := int64(0)
	touch = func(job int, state string) {
		id++
		f.Checks.AddStatus("example/one", headNow, &giteatest.Status{ID: id, Context: fmt.Sprintf("job %d", job), State: state})
	}
	for i := range contexts {
		touch(i, "success")
	}
	return f, touch
}
