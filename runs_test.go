package forgeapi

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/gitlabwire"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// runTestSince is the since bound the run cases hold their lists to.
var runTestSince = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// runIDs is the ids of runs, in order.
func runIDs(runs []Run) []int64 {
	out := make([]int64, 0, len(runs))
	for i := range runs {
		out = append(out, runs[i].Ref.ID)
	}
	return out
}

// runCode is err's code, failing the test where err is no *Error.
func runCode(t *testing.T, err error) string {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) {
		t.Fatalf("error = %v, want an *Error", err)
	}
	return e.Code
}

// Every status GitLab declares (AVAILABLE_STATUSES,
// app/models/concerns/ci/has_status.rb:9-23 at v19.6.3-ee) in its RunState,
// a completed one's result by COMPLETED_STATUSES (:26).
func TestGitLabMapsEveryPipelineStatus(t *testing.T) {
	for _, test := range []struct {
		status  string
		state   RunState
		result  CheckState
		waiting WaitReason
	}{
		{status: "created", state: RunQueued},
		{status: "waiting_for_resource", state: RunQueued},
		{status: "preparing", state: RunQueued},
		{status: "pending", state: RunQueued},
		{status: "scheduled", state: RunQueued},
		{status: "running", state: RunInProgress},
		{status: "waiting_for_callback", state: RunInProgress},
		{status: "canceling", state: RunInProgress},
		{status: "manual", state: RunWaiting, waiting: WaitManualJob},
		{status: "success", state: RunCompleted, result: CheckPassing},
		{status: "failed", state: RunCompleted, result: CheckFailing},
		{status: "canceled", state: RunCompleted, result: CheckCancelled},
		{status: "skipped", state: RunCompleted, result: CheckSkipped},
	} {
		t.Run(test.status, func(t *testing.T) {
			h := gitlabNewHarness(t, nil)
			run := h.driver.normalizeRun(&gitlabwire.RestPipeline{ID: 1, Status: test.status}, gitlabTestRepo())
			if run.State != test.state || run.Conclusion != test.result || run.WaitingOn != test.waiting {
				t.Errorf("pipeline %s = %v, %v, %v, want %v, %v, %v", test.status, run.State, run.Conclusion, run.WaitingOn, test.state, test.result, test.waiting)
			}
		})
	}
}

// A merge train's pipeline runs on refs/merge-requests/<iid>/train
// (app/models/merge_request.rb:2303-2305 at v19.6.3-ee), with the source a
// merge request's pipeline holds.
func TestGitLabATrainPipelineReadsAsAMergeQueueRun(t *testing.T) {
	h := gitlabNewHarness(t, nil)
	for ref, want := range map[string]RunTrigger{
		"refs/merge-requests/12/train": TriggerMergeQueue,
		"refs/merge-requests/12/head":  TriggerPullRequest,
		"refs/merge-requests/x/train":  TriggerPullRequest,
	} {
		if got := h.driver.normalizeRun(&gitlabwire.RestPipeline{ID: 1, Source: "merge_request_event", Ref: ref}, gitlabTestRepo()).Trigger; got != want {
			t.Errorf("pipeline on %s = %v, want %v", ref, got, want)
		}
	}
}

// GitLab's status filter takes one value (lib/api/ci/pipelines.rb:44-46), so
// only the manual wait sends one; scope never, since none names a manual
// pipeline; created_after is strictly after
// (app/finders/concerns/created_at_filter.rb:6).
func TestGitLabListRunsSendsEachStatesQuery(t *testing.T) {
	const route = "GET /api/v4/projects/example%2Fexample/pipelines"
	for _, test := range []struct {
		name   string
		opts   []ListOption
		status string
		after  string
	}{
		{name: "every state"},
		{name: "queued", opts: []ListOption{WithRunState(RunQueued)}},
		{name: "in progress", opts: []ListOption{WithRunState(RunInProgress)}},
		{name: "waiting", opts: []ListOption{WithRunState(RunWaiting)}, status: "manual"},
		{name: "completed", opts: []ListOption{WithRunState(RunCompleted)}},
		{name: "since", opts: []ListOption{WithSince(runTestSince.Add(1500 * time.Millisecond))}, after: "2026-01-01T00:00:00Z"},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := gitlabNewHarness(t, map[string]string{route: `[]`})
			if _, err := h.client.ListRuns(t.Context(), gitlabTestRepo(), test.opts...); err != nil {
				t.Fatalf("ListRuns = %v", err)
			}
			q := h.instance.queries[route]
			if q.Get("order_by") != "id" || q.Get("sort") != "desc" || q.Has("scope") || q.Get("status") != test.status || q.Get("created_after") != test.after {
				t.Errorf("ListRuns sent %v, want order_by=id, sort=desc, no scope, status %q, created_after %q", q, test.status, test.after)
			}
		})
	}
}

// A pipeline on page one that moves from created to pending, pushed onto
// page two by a newer pipeline, is answered once; the newer one, above the
// walk, is not answered.
func TestGitLabARunMetOnTwoPagesIsAnsweredOnce(t *testing.T) {
	in := gitlabNewInstance()
	in.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("page") == "1" {
			w.Header().Set("X-Next-Page", "2")
			_, _ = w.Write([]byte(`[{"id":10,"status":"created"},{"id":9,"status":"success"}]`))
			return
		}
		w.Header().Set("X-Next-Page", "")
		_, _ = w.Write([]byte(`[{"id":11,"status":"pending"},{"id":10,"status":"pending"},{"id":8,"status":"pending"}]`))
	}))
	t.Cleanup(in.server.Close)
	h := gitlabNewHarnessOver(t, in)
	first, err := h.client.ListRuns(t.Context(), gitlabTestRepo(), WithRunState(RunQueued))
	if err != nil || first.Next == "" {
		t.Fatalf("ListRuns = %v, next %q, want a first page and a continuation", err, first.Next)
	}
	second, err := h.client.ListRuns(t.Context(), gitlabTestRepo(), WithRunState(RunQueued), WithAfter(first.Next))
	if err != nil {
		t.Fatalf("ListRuns at the continuation = %v", err)
	}
	if got := append(runIDs(first.Items), runIDs(second.Items)...); !slices.Equal(got, []int64{10, 8}) {
		t.Errorf("ListRuns answered runs %v, want [10 8]", got)
	}
}

// The forge's next-page verdict decides the walk, never the rows a page
// held: a page that serves no pipeline and names the page after it is
// continued, and the pipeline there is answered.
func TestGitLabARunPageThatServesNoneAndNamesTheNextIsContinued(t *testing.T) {
	in := gitlabNewInstance()
	in.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("page") == "1" {
			w.Header().Set("X-Next-Page", "2")
			_, _ = w.Write([]byte(`[]`))
			return
		}
		w.Header().Set("X-Next-Page", "")
		_, _ = w.Write([]byte(`[{"id":4,"status":"success"}]`))
	}))
	t.Cleanup(in.server.Close)
	h := gitlabNewHarnessOver(t, in)
	first, err := h.client.ListRuns(t.Context(), gitlabTestRepo())
	if err != nil || len(first.Items) != 0 || first.Next == "" {
		t.Fatalf("ListRuns = %v, %v, next %q, want no run and a continuation", runIDs(first.Items), err, first.Next)
	}
	second, err := h.client.ListRuns(t.Context(), gitlabTestRepo(), WithAfter(first.Next))
	if err != nil || !slices.Equal(runIDs(second.Items), []int64{4}) || second.Next != "" {
		t.Errorf("ListRuns at the continuation = %v, %v, next %q, want run 4 and the end", runIDs(second.Items), err, second.Next)
	}
}

// Under a since bound a row created before it is dropped, and one with no
// creation time cannot be held to it.
func TestGitLabListRunsHeldToASinceBound(t *testing.T) {
	const route = "GET /api/v4/projects/example%2Fexample/pipelines"
	h := gitlabNewHarness(t, map[string]string{route: `[{"id":2,"status":"success","created_at":"2026-01-01T00:00:00Z"},{"id":1,"status":"success","created_at":"2025-12-31T23:59:59.5Z"}]`})
	page, err := h.client.ListRuns(t.Context(), gitlabTestRepo(), WithSince(runTestSince))
	if err != nil || !slices.Equal(runIDs(page.Items), []int64{2}) || page.Total != nil {
		t.Errorf("ListRuns = %v, %v, total %v, want run 2 alone and no total", runIDs(page.Items), err, page.Total)
	}
	h = gitlabNewHarness(t, map[string]string{route: `[{"id":2,"status":"success"}]`})
	if _, err := h.client.ListRuns(t.Context(), gitlabTestRepo(), WithSince(runTestSince)); runCode(t, err) != CodeRunUndated {
		t.Errorf("ListRuns over an undated row = %v, want %s", err, CodeRunUndated)
	}
}

// GitHub's run list states no order and its status filter takes one value
// (https://docs.github.com/en/rest/actions/workflow-runs#list-workflow-runs-for-a-repository),
// so a state spelled requested, pending and queued walks each, and a run two
// walks meet is answered once, as the later walk read it.
func TestGitHubARunTwoStatusWalksMeetIsAnsweredOnceAsTheLaterRead(t *testing.T) {
	var statuses []string
	h := githubServedHarness(t, func(w http.ResponseWriter, r *http.Request) {
		status := r.URL.Query().Get("status")
		statuses = append(statuses, status)
		switch status {
		case "requested":
			githubWrite(t, w, `{"total_count":1,"workflow_runs":[{"id":5,"status":"requested","display_title":"first read"}]}`)
		case "pending":
			githubWrite(t, w, `{"total_count":2,"workflow_runs":[{"id":5,"status":"pending","display_title":"later read"},{"id":6,"status":"pending"}]}`)
		default:
			githubWrite(t, w, `{"total_count":0,"workflow_runs":[]}`)
		}
	})
	page, err := h.client.ListRuns(t.Context(), githubTestRef(), WithRunState(RunQueued))
	if err != nil {
		t.Fatalf("ListRuns = %v", err)
	}
	if !slices.Equal(statuses, []string{"requested", "pending", "queued"}) {
		t.Errorf("ListRuns walked %v, want requested, pending, queued", statuses)
	}
	if !slices.Equal(runIDs(page.Items), []int64{5, 6}) || page.Items[0].Title != "later read" || page.Next != "" || page.Partial != nil {
		t.Errorf("ListRuns = %+v, want runs 5 (its later read) and 6 on one complete page", page)
	}
	if _, err := h.client.ListRuns(t.Context(), githubTestRef(), WithRunState(RunQueued), WithAfter("p2.30.example")); runCode(t, err) != CodeRequestInvalid {
		t.Errorf("ListRuns(RunQueued) at a continuation = %v, want %s", err, CodeRequestInvalid)
	}
}

// A one-value state sends that status once; a completed list drops the
// completed runs GitHub reads as a fork's wait (action_required,
// https://docs.github.com/en/actions/how-tos/manage-workflow-runs/approve-runs-from-forks).
func TestGitHubACompletedListLeavesOutAForksWait(t *testing.T) {
	var statuses []string
	h := githubServedHarness(t, func(w http.ResponseWriter, r *http.Request) {
		statuses = append(statuses, r.URL.Query().Get("status"))
		githubWrite(t, w, `{"total_count":2,"workflow_runs":[{"id":2,"status":"completed","conclusion":"action_required"},{"id":1,"status":"completed","conclusion":"cancelled"}]}`)
	})
	page, err := h.client.ListRuns(t.Context(), githubTestRef(), WithRunState(RunCompleted))
	if err != nil || !slices.Equal(statuses, []string{"completed"}) || !slices.Equal(runIDs(page.Items), []int64{1}) || page.Items[0].Conclusion != CheckCancelled {
		t.Errorf("ListRuns(RunCompleted) sent %v and answered %+v, %v, want one completed walk answering run 1 cancelled", statuses, page.Items, err)
	}
}

// Gitea's status filter takes several values and reads queued and pending
// as every run not started, completed as every finished one, and misses a
// run being cancelled under in_progress (routers/api/v1/shared/action.go
// convertToInternal, v1.27.3 and v28.4.0); Forgejo's takes its status names
// (routers/api/v1/repo/action.go:941-948 at v17.0.3).
func TestGiteaListRunsSendsTheStatusesThatSelectTheState(t *testing.T) {
	const route = "GET /api/v1/repos/example/example/actions/runs"
	for _, test := range []struct {
		name    string
		state   RunState
		forgejo bool
		want    []string
	}{
		{name: "gitea queued", state: RunQueued, want: []string{"queued", "pending"}},
		{name: "gitea in progress", state: RunInProgress},
		{name: "gitea completed", state: RunCompleted, want: []string{"completed"}},
		{name: "forgejo queued", state: RunQueued, forgejo: true, want: []string{"waiting", "blocked"}},
		{name: "forgejo waiting", state: RunWaiting, forgejo: true, want: []string{"waiting", "blocked"}},
		{name: "forgejo in progress", state: RunInProgress, forgejo: true, want: []string{"running"}},
		{name: "forgejo completed", state: RunCompleted, forgejo: true, want: []string{"success", "failure", "cancelled", "skipped"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := giteaNewHarness(t, map[string]string{route: `{"total_count":0,"workflow_runs":[]}`})
			h.named(test.forgejo)
			if _, err := h.client.ListRuns(t.Context(), giteaTestRef(), WithRunState(test.state)); err != nil {
				t.Fatalf("ListRuns = %v", err)
			}
			if got := h.instance.queries[route]["status"]; !slices.Equal(got, test.want) {
				t.Errorf("ListRuns sent status %v, want %v", got, test.want)
			}
		})
	}
	h := giteaNewHarness(t, nil)
	h.named(false)
	if _, err := h.client.ListRuns(t.Context(), giteaTestRef(), WithRunState(RunWaiting)); runCode(t, err) != CodeRequestInvalid || len(h.instance.arrived()) != 0 {
		t.Errorf("ListRuns(RunWaiting) on Gitea = %v after %v, want %s with nothing sent", err, h.instance.arrived(), CodeRequestInvalid)
	}
}

// Every run status each product sends: Gitea's ToActionsStatus
// (services/convert/convert.go, v1.27.3:427-451, v28.4.0:445-471) and
// Forgejo's status names (models/actions/status.go:28-38 at v17.0.3), a
// Forgejo run awaiting approval read by its need_approval
// (modules/structs/action.go:98).
func TestGiteaMapsEveryRunStatus(t *testing.T) {
	for _, test := range []struct {
		body    string
		state   RunState
		result  CheckState
		waiting WaitReason
	}{
		{body: `"status":"queued"`, state: RunQueued},
		{body: `"status":"waiting"`, state: RunQueued},
		{body: `"status":"pending"`, state: RunQueued},
		{body: `"status":"requested"`, state: RunQueued},
		{body: `"status":"in_progress"`, state: RunInProgress},
		{body: `"status":"completed","conclusion":"success"`, state: RunCompleted, result: CheckPassing},
		{body: `"status":"completed","conclusion":"failure"`, state: RunCompleted, result: CheckFailing},
		{body: `"status":"completed","conclusion":"cancelled"`, state: RunCompleted, result: CheckCancelled},
		{body: `"status":"completed","conclusion":"skipped"`, state: RunCompleted, result: CheckSkipped},
		{body: `"status":"blocked"`, state: RunQueued},
		{body: `"status":"running"`, state: RunInProgress},
		{body: `"status":"success"`, state: RunCompleted, result: CheckPassing},
		{body: `"status":"failure"`, state: RunCompleted, result: CheckFailing},
		{body: `"status":"cancelled"`, state: RunCompleted, result: CheckCancelled},
		{body: `"status":"skipped"`, state: RunCompleted, result: CheckSkipped},
		{body: `"status":"unknown"`, state: RunUnknown},
		{body: `"status":"blocked","need_approval":true`, state: RunWaiting, waiting: WaitForkApproval},
		{body: `"status":"success","need_approval":true`, state: RunCompleted, result: CheckPassing},
	} {
		t.Run(test.body, func(t *testing.T) {
			h := giteaNewHarness(t, map[string]string{"GET /api/v1/repos/example/example/actions/runs/1": `{"id":1,` + test.body + `}`})
			run, err := h.client.ReadRun(t.Context(), giteaTestRef(), RunRef{ID: 1})
			if err != nil || run.State != test.state || run.Conclusion != test.result || run.WaitingOn != test.waiting {
				t.Errorf("ReadRun = %v, %v, %v, %v, want %v, %v, %v", run.State, run.Conclusion, run.WaitingOn, err, test.state, test.result, test.waiting)
			}
			if h.spy.times("UnknownEnumValue:actions run status") != 0 {
				t.Errorf("ReadRun counted %s as unmapped", test.body)
			}
		})
	}
}

// Gitea writes an unset run time as the Unix epoch
// (modules/timeutil/timestamp.go:63-65 at v1.27.3), read as no time.
func TestGiteaAnUnsetRunTimeIsZero(t *testing.T) {
	h := giteaNewHarness(t, map[string]string{"GET /api/v1/repos/example/example/actions/runs/1": `{"id":1,"status":"queued","started_at":"1970-01-01T00:00:00Z","completed_at":"1970-01-01T00:00:00Z"}`})
	run, err := h.client.ReadRun(t.Context(), giteaTestRef(), RunRef{ID: 1})
	if err != nil || !run.StartedAt.IsZero() || !run.FinishedAt.IsZero() {
		t.Errorf("ReadRun = started %v, finished %v, %v, want both zero", run.StartedAt, run.FinishedAt, err)
	}
}

// Gitea before 28 sends no created_at (modules/structs/repo_actions.go at
// v1.27.3), so a page held to a since bound is refused; a page whose every
// run predates the bound by more than a minute ends the walk, the products
// stamping a run's creation once, newest id first.
func TestGiteaListRunsHeldToASinceBound(t *testing.T) {
	const route = "GET /api/v1/repos/example/example/actions/runs"
	h := giteaNewHarness(t, map[string]string{route: `{"total_count":9,"workflow_runs":[{"id":9,"status":"queued"}]}`})
	if _, err := h.client.ListRuns(t.Context(), giteaTestRef(), WithSince(runTestSince)); runCode(t, err) != CodeRunUndated {
		t.Errorf("ListRuns over a run with no created_at = %v, want %s", err, CodeRunUndated)
	}
	h = giteaNewHarness(t, map[string]string{route: `{"total_count":9,"workflow_runs":[{"id":9,"status":"queued","created_at":"2025-12-31T23:58:00Z"}]}`})
	page, err := h.client.ListRuns(t.Context(), giteaTestRef(), WithSince(runTestSince))
	if err != nil || len(page.Items) != 0 || page.Next != "" || page.Partial != nil {
		t.Errorf("ListRuns over a page before the bound = %+v, %v, want an empty complete page", page, err)
	}
	h = giteaNewHarness(t, map[string]string{route: `{"total_count":9,"workflow_runs":[{"id":9,"status":"queued","created_at":"2025-12-31T23:59:30Z"}]}`})
	if page, err := h.client.ListRuns(t.Context(), giteaTestRef(), WithSince(runTestSince)); err != nil || page.Next == "" {
		t.Errorf("ListRuns over a page inside the clock's step = %+v, %v, want a continuation", page, err)
	}
}

// A since bound is a run list's alone, and never the zero time.
func TestASinceBoundIsARunListsAlone(t *testing.T) {
	h := githubNewHarness(t, nil)
	if _, err := h.client.ListIssues(t.Context(), githubTestRef(), WithSince(runTestSince)); runCode(t, err) != CodeListSinceInvalid {
		t.Errorf("ListIssues(WithSince) = %v, want %s", err, CodeListSinceInvalid)
	}
	if _, err := h.client.ListRuns(t.Context(), githubTestRef(), WithSince(time.Time{})); runCode(t, err) != CodeListSinceInvalid {
		t.Errorf("ListRuns(WithSince(zero)) = %v, want %s", err, CodeListSinceInvalid)
	}
	if _, err := h.client.ReadRun(t.Context(), githubTestRef(), RunRef{}); runCode(t, err) != CodeRepoRefInvalid {
		t.Errorf("ReadRun(no id) = %v, want %s", err, CodeRepoRefInvalid)
	}
	if n := h.instance.count(); n != 0 {
		t.Errorf("the refusals sent %d requests, want none", n)
	}
}

// Gitea's run record carries created_at from 28 (modules/structs/
// repo_actions.go at v28.4.0, absent at v1.27.3), and no approval flag at
// either pin; Forgejo's carries both.
func TestTheRunFieldsFollowTheProductAndItsVersion(t *testing.T) {
	for _, test := range []struct {
		caps             ConnectionCaps
		created, waiting Support
		floor            string
	}{
		{caps: ConnectionCaps{Product: ProductGitea, Version: "1.27.3", VersionState: VersionRead}, created: SupportNo, waiting: SupportNo, floor: "28"},
		{caps: ConnectionCaps{Product: ProductGitea, Version: "28.4.0", VersionState: VersionRead}, created: SupportYes, waiting: SupportNo},
		{caps: ConnectionCaps{Product: ProductGitea}, created: SupportUnknown, waiting: SupportNo},
		{caps: ConnectionCaps{Product: ProductForgejo, Version: "17.0.3", VersionState: VersionRead}, created: SupportYes, waiting: SupportYes},
		{caps: ConnectionCaps{Product: ProductGitLab}, created: SupportYes, waiting: SupportYes},
		{caps: ConnectionCaps{Product: ProductGitHubCom}, created: SupportYes, waiting: SupportYes},
	} {
		t.Run(test.caps.Product.String()+test.caps.Version, func(t *testing.T) {
			withFields(&test.caps)
			created, ev := test.caps.Field(FieldRunCreatedAt)
			waiting, _ := test.caps.Field(FieldRunWaitingOn)
			if created != test.created || waiting != test.waiting || ev.Floor != test.floor {
				t.Errorf("Field(created) = %v floor %q, Field(waiting) = %v, want %v floor %q, %v", created, ev.Floor, waiting, test.created, test.floor, test.waiting)
			}
		})
	}
}

// The fold reads cancelled and skipped checks as their own members, below
// a pass: a commit whose checks passed or were skipped passed.
func TestTheCheckFoldCountsCancelledAndSkippedApart(t *testing.T) {
	for _, test := range []struct {
		states []CheckState
		want   CheckState
	}{
		{states: []CheckState{CheckPassing, CheckSkipped, CheckCancelled}, want: CheckPassing},
		{states: []CheckState{CheckSkipped, CheckNeutral, CheckCancelled}, want: CheckCancelled},
		{states: []CheckState{CheckSkipped, CheckNeutral}, want: CheckNeutral},
		{states: []CheckState{CheckSkipped}, want: CheckSkipped},
	} {
		var cc CommitChecks
		for _, s := range test.states {
			cc.Contexts = append(cc.Contexts, CheckContext{State: s})
		}
		cc.countContexts()
		if cc.State != test.want || cc.Cancelled+cc.Skipped+cc.Neutral+cc.Passing != len(test.states) {
			t.Errorf("fold of %v = %v with %+v, want %v", test.states, cc.State, cc, test.want)
		}
	}
}

// A run continuation holds only a position a walk mints ([runWalk.after]):
// page 1 served nothing and answered no id, an answered id follows a served
// row, and only a walk that goes on past an empty page stands on a later
// page having served none.
func TestARunContinuationNamesOnlyAPositionAWalkMints(t *testing.T) {
	h := gitlabNewHarness(t, nil)
	call := h.driver.core.PageCall(transport.CallName{Op: "ListRuns", Scope: gitlabTestRepo().Encode()}, &transport.ListSettings{PageBound: 20})
	for name, test := range map[string]struct {
		position  []int64
		passEmpty bool
		ok        bool
	}{
		"page_one":                             {position: []int64{1, 0, 0, 0}, ok: true},
		"page_one_having_served_rows":          {position: []int64{1, 3, 0, 0}, passEmpty: true},
		"page_one_below_an_id":                 {position: []int64{1, 0, 0, 7}, passEmpty: true},
		"a_later_page":                         {position: []int64{3, 4, 50, 7}, ok: true},
		"a_later_page_after_empty_pages":       {position: []int64{3, 0, 50, 0}, passEmpty: true, ok: true},
		"empty_pages_on_a_walk_that_ends_them": {position: []int64{3, 0, 50, 0}},
		"an_id_with_no_row_served":             {position: []int64{3, 0, 50, 7}, passEmpty: true},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := runWalkAt(call, Cursor(call.MintWide(runCursorPrefix, test.position...)), test.passEmpty)
			var fe *transport.Failure
			switch {
			case test.ok && err != nil:
				t.Errorf("runWalkAt(%v, passEmpty %t) = %v, want the walk", test.position, test.passEmpty, err)
			case !test.ok && (!errors.As(err, &fe) || fe.Code != CodeCursorInvalid):
				t.Errorf("runWalkAt(%v, passEmpty %t) = %v, want %s", test.position, test.passEmpty, err, CodeCursorInvalid)
			}
		})
	}
}
