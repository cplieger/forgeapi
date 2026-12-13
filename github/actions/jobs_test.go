package actions_test

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/actions"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
)

const jobsPath = "GET /repos/octo-org/octo-repo/actions/runs/29679449/jobs"

var octoRepo = forgeapi.RepoRef{Family: forgeapi.FamilyGitHub, Selector: "octo-org/octo-repo"}

// documentedJobs is GitHub's "Get a job for a workflow run" example as the
// one row of a job list, cut to its first two steps.
const documentedJobs = `{"total_count":1,"jobs":[{"id":399444496,"run_id":29679449,` +
	`"run_url":"https://api.github.com/repos/octo-org/octo-repo/actions/runs/29679449",` +
	`"node_id":"MDEyOldvcmtmbG93IEpvYjM5OTQ0NDQ5Ng==","head_sha":"f83a356604ae3c5d03e1b46ef4d1ca77d64a90b0",` +
	`"url":"https://api.github.com/repos/octo-org/octo-repo/actions/jobs/399444496",` +
	`"html_url":"https://github.com/octo-org/octo-repo/runs/29679449/jobs/399444496",` +
	`"status":"completed","conclusion":"success","started_at":"2020-01-20T17:42:40Z","completed_at":"2020-01-20T17:44:39Z",` +
	`"name":"build","steps":[` +
	`{"name":"Set up job","status":"completed","conclusion":"success","number":1,"started_at":"2020-01-20T09:42:40.000-08:00","completed_at":"2020-01-20T09:42:41.000-08:00"},` +
	`{"name":"Run actions/checkout@v2","status":"completed","conclusion":"success","number":2,"started_at":"2020-01-20T09:42:41.000-08:00","completed_at":"2020-01-20T09:42:45.000-08:00"}],` +
	`"check_run_url":"https://api.github.com/repos/octo-org/octo-repo/check-runs/399444496",` +
	`"labels":["self-hosted","foo","bar"],"runner_id":1,"runner_name":"my runner","runner_group_id":2,` +
	`"runner_group_name":"my runner group","workflow_name":"CI","head_branch":"main"}]}`

func utc(hour, minute, second int) time.Time {
	return time.Date(2020, 1, 20, hour, minute, second, 0, time.UTC)
}

func TestListJobsDecodesTheDocumentedJob(t *testing.T) {
	c, f := dotCom(t)
	f.Answer(jobsPath, http.StatusOK, nil, documentedJobs)
	page, err := actions.ListJobs(t.Context(), c, octoRepo, 29679449, actions.AttemptsLatest)
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("ListJobs = (%+v, %v), want the one job", page, err)
	}
	got := page.Items[0]
	if got.ID != 399444496 || got.RunID != 29679449 || got.Name != "build" || got.Status != actions.JobCompleted ||
		got.Conclusion != forgeapi.CheckPassing || got.HeadSHA != "f83a356604ae3c5d03e1b46ef4d1ca77d64a90b0" ||
		got.WebURL != "https://github.com/octo-org/octo-repo/runs/29679449/jobs/399444496" ||
		got.RunnerID != 1 || got.RunnerName != "my runner" || got.RunnerGroupID != 2 || got.RunnerGroupName != "my runner group" ||
		got.WorkflowName != "CI" || got.HeadBranch != "main" || !slices.Equal(got.Labels, []string{"self-hosted", "foo", "bar"}) {
		t.Errorf("job = %+v, want the documented job", got)
	}
	if !got.StartedAt.Equal(utc(17, 42, 40)) || !got.CompletedAt.Equal(utc(17, 44, 39)) || got.RunAttempt != 0 {
		t.Errorf("job times = (%v, %v), attempt %d; want 17:42:40 and 17:44:39 UTC, no attempt sent", got.StartedAt, got.CompletedAt, got.RunAttempt)
	}
	wantSteps := []actions.Step{
		{Name: "Set up job", Number: 1, Status: actions.JobCompleted, Conclusion: forgeapi.CheckPassing, StartedAt: utc(17, 42, 40), CompletedAt: utc(17, 42, 41)},
		{Name: "Run actions/checkout@v2", Number: 2, Status: actions.JobCompleted, Conclusion: forgeapi.CheckPassing, StartedAt: utc(17, 42, 41), CompletedAt: utc(17, 42, 45)},
	}
	if len(got.Steps) != len(wantSteps) {
		t.Fatalf("steps = %+v, want %d", got.Steps, len(wantSteps))
	}
	for i, s := range got.Steps {
		w := wantSteps[i]
		if s.Name != w.Name || s.Number != w.Number || s.Status != w.Status || s.Conclusion != w.Conclusion ||
			!s.StartedAt.Equal(w.StartedAt) || !s.CompletedAt.Equal(w.CompletedAt) {
			t.Errorf("step %d = %+v, want %+v", i, s, w)
		}
	}
	if q, _ := url.ParseQuery(f.Requests()[len(f.Requests())-1].Query); q.Get("filter") != "latest" {
		t.Errorf("sent filter %q, want latest", q.Get("filter"))
	}
}

func TestListJobsListsTheAttemptsNamed(t *testing.T) {
	c, f := dotCom(t)
	for _, j := range []*githubtest.Job{
		{Repo: "octo-org/octo-repo", RunID: 29679449, ID: 1, RunAttempt: 1, Status: "completed", Conclusion: "failure"},
		{Repo: "octo-org/octo-repo", RunID: 29679449, ID: 2, RunAttempt: 2, Status: "in_progress"},
	} {
		f.Actions.AddJob(j)
	}
	for _, c2 := range []struct {
		attempts actions.Attempts
		filter   string
		ids      []int64
	}{
		{actions.AttemptsLatest, "latest", []int64{2}},
		{actions.AttemptsAll, "all", []int64{1, 2}},
	} {
		t.Run(c2.filter, func(t *testing.T) {
			page, err := actions.ListJobs(t.Context(), c, octoRepo, 29679449, c2.attempts)
			var ids []int64
			for _, j := range page.Items {
				ids = append(ids, j.ID)
			}
			if err != nil || !slices.Equal(ids, c2.ids) {
				t.Errorf("ListJobs(%v) = (%v, %v), want jobs %v", c2.attempts, ids, err, c2.ids)
			}
			if q, _ := url.ParseQuery(f.Requests()[len(f.Requests())-1].Query); q.Get("filter") != c2.filter {
				t.Errorf("sent filter %q, want %q", q.Get("filter"), c2.filter)
			}
		})
	}
}

func TestListJobsMapsEveryDocumentedConclusion(t *testing.T) {
	want := map[string]forgeapi.CheckState{
		"success": forgeapi.CheckPassing, "failure": forgeapi.CheckFailing, "timed_out": forgeapi.CheckFailing,
		"action_required": forgeapi.CheckFailing, "neutral": forgeapi.CheckNeutral, "skipped": forgeapi.CheckSkipped,
		"cancelled": forgeapi.CheckCancelled, "": forgeapi.CheckUnknown,
	}
	var u unknowns
	c, f := dotCom(t, forgeapi.WithCounters(u.counters()))
	id := int64(0)
	for conclusion := range want {
		id++
		f.Actions.AddJob(&githubtest.Job{Repo: "octo-org/octo-repo", RunID: 29679449, ID: id, Status: "completed", Conclusion: conclusion})
	}
	page, err := actions.ListJobs(t.Context(), c, octoRepo, 29679449, actions.AttemptsAll)
	if err != nil || len(page.Items) != len(want) {
		t.Fatalf("ListJobs = (%d rows, %v), want %d", len(page.Items), err, len(want))
	}
	got := map[forgeapi.CheckState]int{}
	for _, j := range page.Items {
		got[j.Conclusion]++
	}
	wantCount := map[forgeapi.CheckState]int{}
	for _, s := range want {
		wantCount[s]++
	}
	for s, n := range wantCount {
		if got[s] != n {
			t.Errorf("%d jobs read %v, want %d", got[s], s, n)
		}
	}
	if seen := u.seen(); len(seen) != 0 {
		t.Errorf("counted %q, want nothing: every value is documented or null", seen)
	}
}

func TestListJobsCountsAValueOutsideItsTable(t *testing.T) {
	var u unknowns
	c, f := dotCom(t, forgeapi.WithCounters(u.counters()))
	f.Actions.AddJob(&githubtest.Job{
		Repo: "octo-org/octo-repo", RunID: 29679449, ID: 1, Status: "brand_new", Conclusion: "brand_new",
		Steps: []githubtest.Step{{Name: "s", Number: 1, Status: "brand_new", Conclusion: "brand_new"}},
	})
	page, err := actions.ListJobs(t.Context(), c, octoRepo, 29679449, actions.AttemptsLatest)
	if err != nil || len(page.Items) != 1 || page.Items[0].Status != actions.JobUnknown || page.Items[0].Conclusion != forgeapi.CheckUnknown {
		t.Fatalf("ListJobs = (%+v, %v), want one job, unknown", page.Items, err)
	}
	want := []string{"job status (rest)", "job conclusion (rest)", "job step status (rest)", "job step conclusion (rest)"}
	if got := u.seen(); !slices.Equal(got, want) {
		t.Errorf("counted %q, want %q", got, want)
	}
}

// A member is an ASCII name, so a value outside ASCII is counted as unmapped
// however it lowercases.
func TestListJobsCountsAValueOutsideASCII(t *testing.T) {
	var u unknowns
	c, f := dotCom(t, forgeapi.WithCounters(u.counters()))
	f.Actions.AddJob(&githubtest.Job{
		Repo: "octo-org/octo-repo", RunID: 29679449, ID: 1, Status: "\u0130n_progress", Conclusion: "fa\u0130lure",
		Steps: []githubtest.Step{{Name: "s", Number: 1, Status: "\u0130N_PROGRESS", Conclusion: "SK\u0130PPED"}},
	})
	page, err := actions.ListJobs(t.Context(), c, octoRepo, 29679449, actions.AttemptsLatest)
	if err != nil || len(page.Items) != 1 || page.Items[0].Status != actions.JobUnknown || page.Items[0].Conclusion != forgeapi.CheckUnknown {
		t.Fatalf("ListJobs = (%+v, %v), want one job, unknown", page.Items, err)
	}
	want := []string{"job status (rest)", "job conclusion (rest)", "job step status (rest)", "job step conclusion (rest)"}
	if got := u.seen(); !slices.Equal(got, want) {
		t.Errorf("counted %q, want %q", got, want)
	}
}

func TestListJobsRefusesAnInputItCannotSend(t *testing.T) {
	c, f := dotCom(t)
	for name, call := range map[string]func() error{
		"no_attempts_named": func() error {
			_, err := actions.ListJobs(t.Context(), c, octoRepo, 29679449, actions.AttemptsUnknown)
			return err
		},
		"a_run_id_not_positive": func() error {
			_, err := actions.ListJobs(t.Context(), c, octoRepo, 0, actions.AttemptsLatest)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			if e := asError(t, call()); e.Code != forgeapi.CodeRequestInvalid {
				t.Errorf("ListJobs = %q, want %q", e.Code, forgeapi.CodeRequestInvalid)
			}
		})
	}
	if n := len(f.Requests()); n != 0 {
		t.Errorf("sent %d requests, want none", n)
	}
}

func TestListJobsPagesUnderTheBasesContinuation(t *testing.T) {
	c, f := dotCom(t)
	for id := range int64(3) {
		f.Actions.AddJob(&githubtest.Job{Repo: "octo-org/octo-repo", RunID: 29679449, ID: id + 1, Status: "queued"})
	}
	all, err := forgeapi.ListAll(t.Context(), func(ctx context.Context, opts ...forgeapi.ListOption) (forgeapi.Page[actions.Job], error) {
		return actions.ListJobs(ctx, c, octoRepo, 29679449, actions.AttemptsLatest, opts...)
	}, func(j actions.Job) int64 { return j.ID }, forgeapi.WithPageBound(2))
	if err != nil || len(all) != 3 {
		t.Errorf("ListAll = (%d jobs, %v), want 3", len(all), err)
	}
	if n := f.Sent(jobsPath); n != 2 {
		t.Errorf("sent %d job reads, want 2 pages", n)
	}
}
