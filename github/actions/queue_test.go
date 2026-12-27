package actions_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/actions"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
)

// Expected values: GitHub's REST pages "Workflow runs", "Workflow jobs" and
// "Self-hosted runners" and the examples GitHub's REST description gives
// them (https://docs.github.com/en/rest/actions/workflow-runs,
// https://docs.github.com/en/rest/actions/workflow-jobs,
// https://docs.github.com/en/rest/actions/self-hosted-runners).

const (
	token    = "actions-test-token"
	runsPath = "GET /repos/octocat/Hello-World/actions/runs"
)

var helloWorld = forgeapi.RepoRef{Family: forgeapi.FamilyGitHub, Selector: "octocat/Hello-World"}

// dotCom is a github.com fake holding the tests' repositories and a
// client on it with opts.
func dotCom(t *testing.T, opts ...forgeapi.Option) (*forgeapi.Client, *githubtest.Fake) {
	t.Helper()
	f := holding(t, forgeapi.ProductGitHubCom)
	return f.Client(t, token, opts...), f
}

// heldRepos are the repositories the tests address: the fake answers a
// repository's routes only while it holds that repository.
var heldRepos = []githubtest.Repo{
	{ID: 1296269, Name: "Hello-World", Owner: forgeapi.Owner{ForgeID: 1, Login: "octocat", Kind: forgeapi.OwnerUser}, DefaultBranch: "master"},
	{ID: 1300192, Name: "octo-repo", Owner: forgeapi.Owner{ForgeID: 9919, Login: "octo-org", Kind: forgeapi.OwnerOrg}, DefaultBranch: "main"},
}

func holding(t *testing.T, p forgeapi.Product) *githubtest.Fake {
	t.Helper()
	f := githubtest.New(t, p)
	for i := range heldRepos {
		f.AddRepo(&heldRepos[i])
	}
	return f
}

func asError(t *testing.T, err error) *forgeapi.Error {
	t.Helper()
	e, ok := errors.AsType[*forgeapi.Error](err)
	if !ok {
		t.Fatalf("error = %v, want a *forgeapi.Error", err)
	}
	return e
}

// unknowns records each field an unmapped value was counted in.
type unknowns struct {
	fields []string
	mu     sync.Mutex
}

func (u *unknowns) counters() forgeapi.Counters {
	return forgeapi.Counters{UnknownEnumValue: func(_ forgeapi.Family, field string) {
		u.mu.Lock()
		defer u.mu.Unlock()
		u.fields = append(u.fields, field)
	}}
}

func (u *unknowns) seen() []string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return slices.Clone(u.fields)
}

// documented is the run of GitHub's "Get a workflow run" example.
func documented() *githubtest.WorkflowRun {
	at := time.Date(2020, 1, 22, 19, 33, 8, 0, time.UTC)
	return &githubtest.WorkflowRun{
		Repo: "octocat/Hello-World", RepoID: 1296269, ID: 30433642, RunNumber: 562, Name: "Build",
		DisplayTitle: "Update README.md", Path: ".github/workflows/build.yml@main", HeadBranch: "main",
		HeadSHA: "acb5820ced9479c074f688cc328bf03f341a511d", Event: "push", Status: "queued",
		CreatedAt: at, UpdatedAt: at, StartedAt: at,
		ReferencedWorkflows: []string{
			"octocat/Hello-World/.github/workflows/deploy.yml@main",
			"octo-org/octo-repo/.github/workflows/report.yml@v2",
			"octo-org/octo-repo/.github/workflows/secure.yml@1595d4b6de6a9e9751fb270a41019ce507d4099e",
		},
	}
}

func run(id int64, status, conclusion string) *githubtest.WorkflowRun {
	return &githubtest.WorkflowRun{Repo: "octocat/Hello-World", RepoID: 1296269, ID: id, Status: status, Conclusion: conclusion, Event: "push"}
}

// statuses is the status filter of each runs request sent, in order.
func statuses(f *githubtest.Fake) []string {
	var out []string
	for _, r := range f.Requests() {
		if r.Route == runsPath {
			q, _ := url.ParseQuery(r.Query)
			out = append(out, q.Get("status")+" per_page="+q.Get("per_page"))
		}
	}
	return out
}

func TestListQueuedRunsAnswersEveryRunThatHasNotFinished(t *testing.T) {
	c, f := dotCom(t)
	f.Actions.AddRun(documented())
	for _, r := range []*githubtest.WorkflowRun{
		run(2, "in_progress", ""), run(3, "waiting", ""), run(4, "completed", "action_required"),
		run(5, "completed", "success"), run(6, "requested", ""), run(7, "pending", ""),
	} {
		f.Actions.AddRun(r)
	}
	page, err := actions.ListQueuedRuns(t.Context(), c, helloWorld)
	if err != nil {
		t.Fatalf("ListQueuedRuns = %v", err)
	}
	want := map[int64][2]any{
		30433642: {forgeapi.RunQueued, forgeapi.WaitUnknown},
		6:        {forgeapi.RunQueued, forgeapi.WaitUnknown},
		7:        {forgeapi.RunQueued, forgeapi.WaitUnknown},
		2:        {forgeapi.RunInProgress, forgeapi.WaitUnknown},
		3:        {forgeapi.RunWaiting, forgeapi.WaitApproval},
		4:        {forgeapi.RunWaiting, forgeapi.WaitForkApproval},
	}
	if len(page.Items) != len(want) || page.Next != "" || page.Partial != nil {
		t.Fatalf("ListQueuedRuns = %d rows, next %q, partial %+v; want %d rows, one whole page", len(page.Items), page.Next, page.Partial, len(want))
	}
	for _, r := range page.Items {
		if got := [2]any{r.Run.State, r.Run.WaitingOn}; got != want[r.Run.Ref.ID] {
			t.Errorf("run %d = %v, want %v", r.Run.Ref.ID, got, want[r.Run.Ref.ID])
		}
	}
	at := slices.IndexFunc(page.Items, func(r actions.QueuedRun) bool { return r.Run.Ref.ID == 30433642 })
	first := page.Items[at]
	if first.Run.Ref.ID != 30433642 || first.RepoID != 1296269 || first.Run.WorkflowPath != ".github/workflows/build.yml" ||
		!slices.Equal(first.ReferencedOwners, []string{"octocat", "octo-org"}) || first.Run.Repo.Selector != "octocat/Hello-World" {
		t.Errorf("the documented run = %+v, want its id, repository id, workflow path and the two referenced owners", first)
	}
	wantSent := []string{
		"requested per_page=100", "action_required per_page=100", "pending per_page=100",
		"queued per_page=100", "in_progress per_page=100", "waiting per_page=100",
	}
	if got := statuses(f); !slices.Equal(got, wantSent) {
		t.Errorf("sent %q, want one walk per unfinished status %q", got, wantSent)
	}
}

// A GitHub login is ASCII, so an owner spelled outside ASCII keeps those
// bytes rather than lowercasing onto the login it resembles.
func TestListQueuedRunsKeepsAReferencedOwnerOutsideASCIIApart(t *testing.T) {
	c, f := dotCom(t)
	w := run(1, "queued", "")
	w.ReferencedWorkflows = []string{
		"OCTO-\u0130NC/octo-repo/.github/workflows/a.yml@main",
		"\u212AUBE/octo-repo/.github/workflows/b.yml@main",
		"octo-inc/octo-repo/.github/workflows/c.yml@main",
	}
	f.Actions.AddRun(w)
	page, err := actions.ListQueuedRuns(t.Context(), c, helloWorld)
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("ListQueuedRuns = (%+v, %v), want one run", page.Items, err)
	}
	if got, want := page.Items[0].ReferencedOwners, []string{"octo-\u0130nc", "\u212Aube", "octo-inc"}; !slices.Equal(got, want) {
		t.Errorf("ReferencedOwners = %q, want %q", got, want)
	}
}

func TestListQueuedRunsAnswersARunEveryWalkMeetsOnce(t *testing.T) {
	body := func(status, conclusion string) string {
		return `{"total_count":1,"workflow_runs":[{"id":9,"status":"` + status + `","conclusion":` + conclusion +
			`,"event":"push","repository":{"id":1296269,"full_name":"octocat/Hello-World"}}]}`
	}
	t.Run("an_unfinished_run", func(t *testing.T) {
		c, f := dotCom(t)
		f.Answer(runsPath, http.StatusOK, nil, body("in_progress", "null"))
		page, err := actions.ListQueuedRuns(t.Context(), c, helloWorld)
		if err != nil || len(page.Items) != 1 || page.Items[0].Run.State != forgeapi.RunInProgress {
			t.Errorf("ListQueuedRuns = (%+v, %v), want the run once, in progress", page.Items, err)
		}
		if n := f.Sent(runsPath); n != 6 {
			t.Errorf("sent %d run reads, want 6", n)
		}
	})
	t.Run("an_unknown_status_counted", func(t *testing.T) {
		var u unknowns
		c, f := dotCom(t, forgeapi.WithCounters(u.counters()))
		f.Answer(runsPath, http.StatusOK, nil, body("brand_new", "null"))
		page, err := actions.ListQueuedRuns(t.Context(), c, helloWorld)
		if err != nil || len(page.Items) != 1 || page.Items[0].Run.State != forgeapi.RunUnknown {
			t.Errorf("ListQueuedRuns = (%+v, %v), want the run once, unknown", page.Items, err)
		}
		if got := u.seen(); len(got) == 0 || got[0] != "workflow run status (rest)" {
			t.Errorf("counted %q, want the run status field", got)
		}
	})
}

// GitHub's status filter answers a run in the status it holds when the walk
// reads it
// (https://docs.github.com/en/rest/actions/workflow-runs#list-workflow-runs-for-a-repository),
// so a run that moves on after the queued walk is met again by a later walk,
// or by none.
func TestListQueuedRunsAnswersARunThatMovedOnBetweenWalks(t *testing.T) {
	for _, test := range []struct {
		name               string
		status, conclusion string
		want               forgeapi.RunState
	}{
		{name: "a_run_that_started", status: "in_progress", want: forgeapi.RunInProgress},
		{name: "a_run_that_finished", status: "completed", conclusion: "success", want: forgeapi.RunQueued},
	} {
		t.Run(test.name, func(t *testing.T) {
			var f *githubtest.Fake
			var moved sync.Once
			hook := forgeapi.AttemptHook{After: func(context.Context, forgeapi.Attempt, forgeapi.Answer) {
				if sent := statuses(f); len(sent) > 0 && sent[len(sent)-1] == "queued per_page=100" {
					moved.Do(func() { f.Actions.AddRun(run(9, test.status, test.conclusion)) })
				}
			}}
			c, fake := dotCom(t, forgeapi.WithAttemptHook(hook))
			f = fake
			f.Actions.AddRun(run(9, "queued", ""))
			page, err := actions.ListQueuedRuns(t.Context(), c, helloWorld)
			if err != nil || len(page.Items) != 1 || page.Items[0].Run.State != test.want {
				t.Errorf("ListQueuedRuns = (%+v, %v), want run 9 once, %v", page.Items, err, test.want)
			}
		})
	}
}

func TestListQueuedRunsMarksAWalkThatStoppedShort(t *testing.T) {
	t.Run("github's_result_window", func(t *testing.T) {
		c, f := dotCom(t)
		f.Actions.SetRunWindow(1)
		f.Actions.AddRun(run(1, "queued", ""))
		f.Actions.AddRun(run(2, "queued", ""))
		page, err := actions.ListQueuedRuns(t.Context(), c, helloWorld, forgeapi.WithPageBound(1))
		if err != nil || page.Partial == nil || page.Next != "" {
			t.Fatalf("ListQueuedRuns = (%+v, %v), want a partial page with no continuation", page, err)
		}
		if p := *page.Partial; p.Reason != forgeapi.PartialResultWindow || p.Fetched != 1 || p.OmittedAtLeast != 1 {
			t.Errorf("Partial = %+v, want the result window, 1 fetched, at least 1 omitted", p)
		}
	})
	t.Run("github's_result_window_counting_every_row_served", func(t *testing.T) {
		var f *githubtest.Fake
		var moved sync.Once
		hook := forgeapi.AttemptHook{After: func(context.Context, forgeapi.Attempt, forgeapi.Answer) {
			if sent := statuses(f); len(sent) > 0 && sent[len(sent)-1] == "queued per_page=2" {
				moved.Do(func() { f.Actions.AddRun(run(1, "in_progress", "")) })
			}
		}}
		c, fake := dotCom(t, forgeapi.WithAttemptHook(hook))
		f = fake
		f.Actions.SetRunWindow(2)
		for i := range int64(3) {
			f.Actions.AddRun(run(i+1, "queued", ""))
		}
		page, err := actions.ListQueuedRuns(t.Context(), c, helloWorld, forgeapi.WithPageBound(2))
		if err != nil || len(page.Items) != 2 || page.Partial == nil {
			t.Fatalf("ListQueuedRuns = (%+v, %v), want runs 1 and 2 on a partial page", page.Items, err)
		}
		if p := *page.Partial; p.Reason != forgeapi.PartialResultWindow || p.Fetched != 3 || p.OmittedAtLeast != 1 {
			t.Errorf("Partial = %+v, want the result window, 3 served, at least 1 omitted", p)
		}
	})
	t.Run("the_client's_page_bound", func(t *testing.T) {
		c, f := dotCom(t, forgeapi.WithListPages(1))
		for i := range int64(101) {
			f.Actions.AddRun(run(i+1, "queued", ""))
		}
		page, err := actions.ListQueuedRuns(t.Context(), c, helloWorld)
		if err != nil || page.Partial == nil || page.Next != "" {
			t.Fatalf("ListQueuedRuns = (%+v, %v), want a partial page with no continuation", page.Partial, err)
		}
		if p := *page.Partial; p.Reason != forgeapi.PartialBudget || p.Fetched != 100 {
			t.Errorf("Partial = %+v, want the budget, 100 fetched", p)
		}
	})
	t.Run("no_page_at_all", func(t *testing.T) {
		c, f := dotCom(t, forgeapi.WithListPages(0))
		f.Actions.AddRun(run(1, "queued", ""))
		page, err := actions.ListQueuedRuns(t.Context(), c, helloWorld)
		if err != nil || page.Partial == nil || page.Partial.Reason != forgeapi.PartialBudget || len(page.Items) != 0 {
			t.Errorf("ListQueuedRuns = (%+v, %v), want no rows marked the budget", page, err)
		}
		if n := f.Sent(runsPath); n != 0 {
			t.Errorf("sent %d run reads, want none", n)
		}
	})
}

// ids are the runs of items, sorted.
func ids(items []actions.QueuedRun) []int64 {
	var out []int64
	for i := range items {
		out = append(out, items[i].Run.Ref.ID)
	}
	slices.Sort(out)
	return out
}

// queuedAt is run id, queued at second s of the test's minute.
func queuedAt(id int64, s int) *githubtest.WorkflowRun {
	r := run(id, "queued", "")
	r.CreatedAt = time.Date(2026, 12, 27, 9, 0, s, 0, time.UTC)
	return r
}

func TestListQueuedRunsTakesAStateAndASinceBound(t *testing.T) {
	bound := time.Date(2026, 12, 27, 9, 0, 5, 700, time.UTC)
	for _, test := range []struct {
		name string
		opts []forgeapi.ListOption
		want []int64
		sent []string
	}{
		{name: "queued", opts: []forgeapi.ListOption{forgeapi.WithRunState(forgeapi.RunQueued)}, want: []int64{1, 2, 3, 4}, sent: []string{"queued", "requested", "pending"}},
		{name: "in_progress", opts: []forgeapi.ListOption{forgeapi.WithRunState(forgeapi.RunInProgress)}, want: []int64{5}, sent: []string{"in_progress"}},
		{name: "waiting", opts: []forgeapi.ListOption{forgeapi.WithRunState(forgeapi.RunWaiting)}, want: []int64{6}, sent: []string{"waiting", "action_required"}},
		{
			name: "queued since", opts: []forgeapi.ListOption{forgeapi.WithRunState(forgeapi.RunQueued), forgeapi.WithSince(bound)}, want: []int64{1, 2},
			sent: []string{"queued >=2026-12-27T09:00:05Z", "requested >=2026-12-27T09:00:05Z", "pending >=2026-12-27T09:00:05Z"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			c, f := dotCom(t)
			requested, pending := queuedAt(2, 5), queuedAt(4, 3)
			requested.Status, pending.Status = "requested", "pending"
			for _, r := range []*githubtest.WorkflowRun{queuedAt(1, 6), requested, queuedAt(3, 4), pending, run(5, "in_progress", ""), run(6, "completed", "action_required")} {
				f.Actions.AddRun(r)
			}
			page, err := actions.ListQueuedRuns(t.Context(), c, helloWorld, test.opts...)
			if err != nil || page.Partial != nil || !slices.Equal(ids(page.Items), test.want) {
				t.Errorf("ListQueuedRuns = runs %v, partial %+v, %v; want %v, whole", ids(page.Items), page.Partial, err, test.want)
			}
			if got := filters(f); !slices.Equal(got, test.sent) {
				t.Errorf("sent %q, want %q", got, test.sent)
			}
		})
	}
}

// filters is the status and created filter of each runs request sent.
func filters(f *githubtest.Fake) []string {
	var out []string
	for _, r := range f.Requests() {
		if r.Route == runsPath {
			q, _ := url.ParseQuery(r.Query)
			out = append(out, strings.TrimSpace(q.Get("status")+" "+q.Get("created")))
		}
	}
	return out
}

// GitHub serves the newest 1,000 runs of a filter and states the count of all,
// up to 2,500, then links one page more, which holds no run and states 0 (read
// from github.com on 27 December 2026)
// (https://docs.github.com/en/rest/actions/workflow-runs#list-workflow-runs-for-a-repository).
func TestListQueuedRunsReadsPastTheResultWindow(t *testing.T) {
	queuedOnly := forgeapi.WithRunState(forgeapi.RunQueued)
	since := forgeapi.WithSince(time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC))
	for _, test := range []struct {
		name    string
		seconds []int
		opts    []forgeapi.ListOption
		window  int
		want    []int64
		omitted int
	}{
		{name: "a run a second", seconds: []int{8, 7, 6, 5, 4, 3, 2, 1}, window: 3, want: []int64{1, 2, 3, 4, 5, 6, 7, 8}},
		{name: "under a since bound", seconds: []int{8, 7, 6, 5, 4, 3, 2, 1}, opts: []forgeapi.ListOption{since}, window: 3, want: []int64{1, 2, 3, 4, 5, 6, 7, 8}},
		{name: "a second split by the window", seconds: []int{8, 7, 7, 6, 5}, window: 3, want: []int64{1, 2, 3, 4, 5}},
		{name: "a second fuller than the window", seconds: []int{8, 7, 7, 7, 6}, window: 2, want: []int64{1, 2, 3}, omitted: 2},
		{name: "the bound's own second fuller than the window", seconds: []int{0, 0, 0}, opts: []forgeapi.ListOption{since}, window: 2, want: []int64{1, 2}, omitted: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			c, f := dotCom(t)
			f.Actions.SetRunWindow(test.window)
			for i, s := range test.seconds {
				f.Actions.AddRun(queuedAt(int64(i+1), s))
			}
			page, err := actions.ListQueuedRuns(t.Context(), c, helloWorld, append(test.opts, queuedOnly, forgeapi.WithPageBound(test.window))...)
			if err != nil || !slices.Equal(ids(page.Items), test.want) {
				t.Fatalf("ListQueuedRuns = runs %v, %v; want %v", ids(page.Items), err, test.want)
			}
			switch {
			case test.omitted == 0 && page.Partial != nil:
				t.Errorf("Partial = %+v, want a whole page", page.Partial)
			case test.omitted > 0 && (page.Partial == nil || page.Partial.Reason != forgeapi.PartialResultWindow || page.Partial.OmittedAtLeast != test.omitted):
				t.Errorf("Partial = %+v, want the result window and %d omitted", page.Partial, test.omitted)
			}
		})
	}
}

func TestListQueuedRunsRefusesWhatOnePageCannotAnswer(t *testing.T) {
	c, f := dotCom(t)
	for name, opt := range map[string]forgeapi.ListOption{
		"a completed state": forgeapi.WithRunState(forgeapi.RunCompleted),
		"a continuation":    forgeapi.WithAfter("eA"),
		"a tag prefix":      forgeapi.WithTagPrefix("v"),
	} {
		if _, err := actions.ListQueuedRuns(t.Context(), c, helloWorld, opt); asError(t, err).Kind == forgeapi.KindTransient || err == nil {
			t.Errorf("%s = %v, want a refusal", name, err)
		}
	}
	if n := f.Sent(runsPath); n != 0 {
		t.Errorf("sent %d run reads, want none", n)
	}
}

func TestListQueuedRunsRefusesAReferenceThatIsNoGitHubRepository(t *testing.T) {
	c, f := dotCom(t)
	for _, repo := range []forgeapi.RepoRef{{Selector: "a/b/c"}, {Family: forgeapi.FamilyGitLab, Selector: "a/b"}, {}} {
		_, err := actions.ListQueuedRuns(t.Context(), c, repo)
		if e := asError(t, err); e.Code != forgeapi.CodeRepoRefInvalid {
			t.Errorf("ListQueuedRuns(%+v) = %q, want %q", repo, e.Code, forgeapi.CodeRepoRefInvalid)
		}
	}
	if n := len(f.Requests()); n != 0 {
		t.Errorf("sent %d requests, want none", n)
	}
}
