package actions_test

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/actions"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
)

// Expected values: GitHub's REST pages "Workflows" and "Workflow runs" and
// the examples its REST description gives "Get a workflow", "List
// repository workflows", "Create a workflow dispatch event" and "Get
// workflow usage" (https://docs.github.com/en/rest/actions/workflows).

const (
	octoWorkflows = "/repos/octo-org/octo-repo/actions/workflows"
	// documentedWorkflow is "Get a workflow"'s example.
	documentedWorkflow = `{"id":161335,"node_id":"MDg6V29ya2Zsb3cxNjEzMzU=","name":"CI","path":".github/workflows/blank.yaml","state":"active","created_at":"2020-01-08T23:48:37.000-08:00","updated_at":"2020-01-08T23:50:21.000-08:00","url":"https://api.github.com/repos/octo-org/octo-repo/actions/workflows/161335","html_url":"https://github.com/octo-org/octo-repo/blob/master/.github/workflows/161335","badge_url":"https://github.com/octo-org/octo-repo/workflows/CI/badge.svg"}`
	helloRuns          = "/repos/octocat/Hello-World/actions/workflows/build.yml/runs"
)

func pacific(t *testing.T, s string) time.Time {
	t.Helper()
	at, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		t.Fatal(err)
	}
	return at
}

func TestReadWorkflowDecodesTheDocumentedWorkflow(t *testing.T) {
	client, f := dotCom(t)
	f.Answer("GET "+octoWorkflows+"/161335", http.StatusOK, nil, documentedWorkflow)
	got, err := actions.ReadWorkflow(t.Context(), client, octoRepo, "161335")
	want := actions.Workflow{
		CreatedAt: pacific(t, "2020-01-08T23:48:37.000-08:00"), UpdatedAt: pacific(t, "2020-01-08T23:50:21.000-08:00"),
		Name: "CI", Path: ".github/workflows/blank.yaml",
		WebURL:   "https://github.com/octo-org/octo-repo/blob/master/.github/workflows/161335",
		BadgeURL: "https://github.com/octo-org/octo-repo/workflows/CI/badge.svg",
		ID:       161335, State: actions.WorkflowActive,
	}
	if err != nil || !got.CreatedAt.Equal(want.CreatedAt) || !got.UpdatedAt.Equal(want.UpdatedAt) || !got.DeletedAt.IsZero() {
		t.Errorf("ReadWorkflow = (%+v, %v), want the documented times and no deletion", got, err)
	}
	got.CreatedAt, got.UpdatedAt, want.CreatedAt, want.UpdatedAt = time.Time{}, time.Time{}, time.Time{}, time.Time{}
	if got != want {
		t.Errorf("ReadWorkflow = %+v, want %+v", got, want)
	}
}

func TestReadWorkflowNamesAWorkflowByItsFile(t *testing.T) {
	client, f := dotCom(t)
	deleted := time.Date(2024, 5, 1, 12, 0, 0, 0, time.UTC)
	f.Actions.AddWorkflow("octo-org/octo-repo", &githubtest.Workflow{
		ID: 269289, Name: "Linter", Path: ".github/workflows/linter.yaml", State: "deleted", DeletedAt: deleted,
	})
	got, err := actions.ReadWorkflow(t.Context(), client, octoRepo, "linter.yaml")
	if err != nil || got.ID != 269289 || got.State != actions.WorkflowDeleted || !got.DeletedAt.Equal(deleted) {
		t.Errorf("ReadWorkflow = (%+v, %v), want the deleted linter", got, err)
	}
	if f.Sent("GET "+octoWorkflows+"/linter.yaml") != 1 {
		t.Errorf("sent %v, want the file name in the route", f.Requests())
	}
}

func TestListWorkflowsAnswersTheDocumentedPage(t *testing.T) {
	client, f := dotCom(t)
	second := `{"id":269289,"node_id":"MDE4OldvcmtmbG93IFNlY29uZGFyeTI2OTI4OQ==","name":"Linter","path":".github/workflows/linter.yaml","state":"active","created_at":"2020-01-08T23:48:37.000-08:00","updated_at":"2020-01-08T23:50:21.000-08:00","url":"https://api.github.com/repos/octo-org/octo-repo/actions/workflows/269289","html_url":"https://github.com/octo-org/octo-repo/blob/master/.github/workflows/269289","badge_url":"https://github.com/octo-org/octo-repo/workflows/Linter/badge.svg"}`
	f.Answer("GET "+octoWorkflows, http.StatusOK, nil, `{"total_count":2,"workflows":[`+documentedWorkflow+`,`+second+`]}`)
	page, err := actions.ListWorkflows(t.Context(), client, octoRepo)
	if err != nil || len(page.Items) != 2 || page.Total == nil || *page.Total != 2 {
		t.Fatalf("ListWorkflows = (%+v, %v), want the two documented workflows", page, err)
	}
	if a, b := page.Items[0], page.Items[1]; a.ID != 161335 || a.Name != "CI" || b.ID != 269289 || b.Path != ".github/workflows/linter.yaml" || b.State != actions.WorkflowActive {
		t.Errorf("rows = %+v, want CI then Linter", page.Items)
	}
}

// TestEveryDocumentedWorkflowStateMaps holds the state table against the
// workflow schema's state enumeration.
func TestEveryDocumentedWorkflowStateMaps(t *testing.T) {
	var u unknowns
	client, f := dotCom(t, forgeapi.WithCounters(u.counters()))
	want := map[string]actions.WorkflowState{
		"active": actions.WorkflowActive, "deleted": actions.WorkflowDeleted, "disabled_fork": actions.WorkflowDisabledFork,
		"disabled_inactivity": actions.WorkflowDisabledInactivity, "disabled_manually": actions.WorkflowDisabledManually,
		"archived": actions.WorkflowStateUnknown,
	}
	id := int64(0)
	for state := range want {
		id++
		f.Actions.AddWorkflow("octo-org/octo-repo", &githubtest.Workflow{ID: id, Name: state, Path: ".github/workflows/" + state + ".yaml", State: state})
	}
	page, err := actions.ListWorkflows(t.Context(), client, octoRepo)
	if err != nil || len(page.Items) != len(want) {
		t.Fatalf("ListWorkflows = (%+v, %v)", page, err)
	}
	for _, w := range page.Items {
		if w.State != want[w.Name] {
			t.Errorf("%s = %v, want %v", w.Name, w.State, want[w.Name])
		}
	}
	if got := u.seen(); !slices.Equal(got, []string{"workflow state (rest)"}) {
		t.Errorf("counted %v, want the one unlisted state", got)
	}
}

func TestEnableAndDisableWorkflowChangeItsState(t *testing.T) {
	client, f := dotCom(t)
	f.Actions.AddWorkflow("octo-org/octo-repo", &githubtest.Workflow{ID: 161335, Name: "CI", Path: ".github/workflows/blank.yaml", State: "active"})
	if err := actions.DisableWorkflow(t.Context(), client, octoRepo, "161335"); err != nil {
		t.Fatalf("DisableWorkflow = %v", err)
	}
	if wf, _ := f.Actions.Workflow("octo-org/octo-repo", 161335); wf.State != "disabled_manually" {
		t.Errorf("after disable = %q", wf.State)
	}
	if err := actions.EnableWorkflow(t.Context(), client, octoRepo, "blank.yaml"); err != nil {
		t.Fatalf("EnableWorkflow = %v", err)
	}
	if wf, _ := f.Actions.Workflow("octo-org/octo-repo", 161335); wf.State != "active" {
		t.Errorf("after enable = %q", wf.State)
	}
	if f.Sent("PUT "+octoWorkflows+"/161335/disable") != 1 || f.Sent("PUT "+octoWorkflows+"/blank.yaml/enable") != 1 {
		t.Errorf("sent %v, want one PUT each", f.Requests())
	}
}

func TestDispatchWorkflowAnswersTheRunGitHubStarted(t *testing.T) {
	client, f := dotCom(t)
	f.Answer("POST "+octoWorkflows+"/161335/dispatches", http.StatusOK, nil,
		`{"workflow_run_id":1,"run_url":"https://api.github.com/repos/octo-org/octo-repo/actions/runs/1","html_url":"https://github.com/octo-org/octo-repo/actions/runs/1"}`)
	got, err := actions.DispatchWorkflow(t.Context(), client, octoRepo, "161335", &actions.Dispatch{
		Ref: "topic-branch", Inputs: map[string]string{"name": "Mona the Octocat", "home": "San Francisco, CA"},
	})
	if err != nil || got != (actions.Dispatched{RunID: 1, WebURL: "https://github.com/octo-org/octo-repo/actions/runs/1"}) {
		t.Errorf("DispatchWorkflow = (%+v, %v), want run 1", got, err)
	}
	want := `{"inputs":{"home":"San Francisco, CA","name":"Mona the Octocat"},"ref":"topic-branch","return_run_details":true}`
	if b := mustJSON(t, body(t, f, "POST "+octoWorkflows+"/161335/dispatches")); b != want {
		t.Errorf("body = %s, want %s", b, want)
	}
}

// TestDispatchWorkflowOnGHESAsksForNoRun: no GHES description's dispatch
// body takes return_run_details, and its answer is 204 alone.
func TestDispatchWorkflowOnGHESAsksForNoRun(t *testing.T) {
	f := holding(t, forgeapi.ProductGHES)
	f.Actions.AddWorkflow("octo-org/octo-repo", &githubtest.Workflow{ID: 161335, Name: "CI", Path: ".github/workflows/blank.yaml", State: "active"})
	got, err := actions.DispatchWorkflow(t.Context(), f.Client(t, token), octoRepo, "blank.yaml", &actions.Dispatch{Ref: "main"})
	if err != nil || got != (actions.Dispatched{}) {
		t.Errorf("DispatchWorkflow = (%+v, %v), want no run named", got, err)
	}
	if b := mustJSON(t, body(t, f, "POST "+octoWorkflows+"/blank.yaml/dispatches")); b != `{"ref":"main"}` {
		t.Errorf("body = %s, want the ref alone", b)
	}
	if d := f.Actions.Dispatches(); len(d) != 1 || d[0].Ref != "main" || d[0].WorkflowID != 161335 {
		t.Errorf("dispatches = %+v, want one on main", d)
	}
}

func TestTheWorkflowFunctionsRefuseAnInputTheyCannotSend(t *testing.T) {
	client, f := dotCom(t)
	many := map[string]string{}
	for i := range 26 {
		many["in"+strconv.Itoa(i)] = "x"
	}
	for name, call := range map[string]func() error{
		"no workflow": func() error { _, err := actions.ReadWorkflow(t.Context(), client, octoRepo, ""); return err },
		"no ref": func() error {
			_, err := actions.DispatchWorkflow(t.Context(), client, octoRepo, "1", &actions.Dispatch{})
			return err
		},
		"no dispatch": func() error {
			_, err := actions.DispatchWorkflow(t.Context(), client, octoRepo, "1", nil)
			return err
		},
		"26 inputs": func() error {
			_, err := actions.DispatchWorkflow(t.Context(), client, octoRepo, "1", &actions.Dispatch{Ref: "main", Inputs: many})
			return err
		},
		"enable no workflow": func() error { return actions.EnableWorkflow(t.Context(), client, octoRepo, "") },
		"runs after a staged state": func() error {
			_, err := actions.ListWorkflowRuns(t.Context(), client, helloWorld, "build.yml",
				forgeapi.WithRunState(forgeapi.RunQueued), forgeapi.WithAfter("x"))
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			if e := asError(t, call()); e.Code != forgeapi.CodeRequestInvalid {
				t.Errorf("code = %q, want %q", e.Code, forgeapi.CodeRequestInvalid)
			}
		})
	}
	if len(f.Requests()) != 0 {
		t.Errorf("sent %v, want nothing", f.Requests())
	}
}

// No extension list takes a since bound, which only the base's ListRuns
// reads, so a workflow's run list refuses one rather than answering every
// run.
func TestAWorkflowRunListRefusesASinceBound(t *testing.T) {
	client, f := dotCom(t)
	since := forgeapi.WithSince(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	for name, opts := range map[string][]forgeapi.ListOption{
		"one walk":    {since},
		"staged walk": {since, forgeapi.WithRunState(forgeapi.RunQueued)},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := actions.ListWorkflowRuns(t.Context(), client, helloWorld, "build.yml", opts...)
			if e := asError(t, err); e.Code != forgeapi.CodeListSinceInvalid {
				t.Errorf("code = %q, want %q", e.Code, forgeapi.CodeListSinceInvalid)
			}
		})
	}
	if len(f.Requests()) != 0 {
		t.Errorf("sent %v, want nothing", f.Requests())
	}
}

func TestWorkflowUsageAnswersTheDocumentedFigures(t *testing.T) {
	client, f := dotCom(t)
	f.Answer("GET "+octoWorkflows+"/161335/timing", http.StatusOK, nil,
		`{"billable":{"UBUNTU":{"total_ms":180000},"MACOS":{"total_ms":240000},"WINDOWS":{"total_ms":300000}}}`)
	got, err := actions.WorkflowUsage(t.Context(), client, octoRepo, "161335")
	want := map[string]time.Duration{"UBUNTU": 3 * time.Minute, "MACOS": 4 * time.Minute, "WINDOWS": 5 * time.Minute}
	if err != nil || len(got.Billable) != 3 || got.Billable["UBUNTU"] != want["UBUNTU"] || got.Billable["MACOS"] != want["MACOS"] || got.Billable["WINDOWS"] != want["WINDOWS"] {
		t.Errorf("WorkflowUsage = (%+v, %v), want %v", got, err, want)
	}
}

// TestWorkflowUsageIsServedOnGitHubComAlone: no GHES description lists the
// timing route (3.15 to 3.20).
func TestWorkflowUsageIsServedOnGitHubComAlone(t *testing.T) {
	f := holding(t, forgeapi.ProductGHES)
	client := f.Client(t, token)
	_, err := actions.WorkflowUsage(t.Context(), client, octoRepo, "161335")
	if e := asError(t, err); e.Kind != forgeapi.KindUnsupported || e.Code != forgeapi.CodeCapabilityUnsupported {
		t.Errorf("WorkflowUsage = (%v, %q), want unsupported", e.Kind, e.Code)
	}
	if len(f.Requests()) != 0 {
		t.Errorf("sent %v, want nothing", f.Requests())
	}
	if s, _ := actions.Offered(client, actions.FeatureWorkflowUsage); s != forgeapi.SupportNo {
		t.Errorf("Offered(usage) on GHES = %v, want no", s)
	}
	if _, err := actions.ListWorkflows(t.Context(), client, octoRepo); err != nil {
		t.Fatalf("ListWorkflows on GHES = %v", err)
	}
	if s, _ := actions.Offered(client, actions.FeatureWorkflows); s != forgeapi.SupportYes {
		t.Errorf("Offered(workflows) on GHES once its version is read = %v, want yes", s)
	}
	if s, _ := actions.Offered(client, actions.FeatureWorkflowUsage); s != forgeapi.SupportNo {
		t.Errorf("Offered(usage) on GHES once its version is read = %v, want no", s)
	}
	dotcom, _ := dotCom(t)
	if s, _ := actions.Offered(dotcom, actions.FeatureWorkflowUsage); s != forgeapi.SupportYes {
		t.Errorf("Offered(usage) on github.com = %v, want yes", s)
	}
}

// buildRuns is a workflow with a run in each status the runs route's
// filter names, and a run of another workflow.
func buildRuns(f *githubtest.Fake) {
	f.Actions.AddWorkflow("octocat/Hello-World", &githubtest.Workflow{ID: 7, Name: "Build", Path: ".github/workflows/build.yml", State: "active"})
	statuses := []string{"queued", "requested", "pending", "in_progress", "waiting", "completed", "completed", "completed"}
	conclusions := []string{"", "", "", "", "", "success", "action_required", "failure"}
	for i := range statuses {
		r := run(int64(100+i), statuses[i], conclusions[i])
		r.WorkflowID = 7
		f.Actions.AddRun(r)
	}
	other := run(200, "queued", "")
	other.WorkflowID = 8
	f.Actions.AddRun(other)
}

func runIDs(runs []forgeapi.Run) []int64 {
	out := make([]int64, 0, len(runs))
	for i := range runs {
		out = append(out, runs[i].Ref.ID)
	}
	slices.Sort(out)
	return out
}

// sentStatuses is the status filter of each run request sent, in order.
func sentStatuses(f *githubtest.Fake) []string {
	var out []string
	for _, r := range f.Requests() {
		if r.Route == "GET "+helloRuns {
			q, _ := url.ParseQuery(r.Query)
			out = append(out, q.Get("status"))
		}
	}
	return out
}

func TestListWorkflowRunsSendsEachStatusAStateHolds(t *testing.T) {
	for _, c := range []struct {
		name     string
		opts     []forgeapi.ListOption
		want     []int64
		statuses []string
		total    bool
	}{
		{"every state", nil, []int64{100, 101, 102, 103, 104, 105, 106, 107}, []string{""}, true},
		{"queued", []forgeapi.ListOption{forgeapi.WithRunState(forgeapi.RunQueued)}, []int64{100, 101, 102}, []string{"queued", "requested", "pending"}, false},
		{"in progress", []forgeapi.ListOption{forgeapi.WithRunState(forgeapi.RunInProgress)}, []int64{103}, []string{"in_progress"}, false},
		{"waiting", []forgeapi.ListOption{forgeapi.WithRunState(forgeapi.RunWaiting)}, []int64{104, 106}, []string{"waiting", "action_required"}, false},
		{"completed", []forgeapi.ListOption{forgeapi.WithRunState(forgeapi.RunCompleted)}, []int64{105, 107}, []string{"completed"}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			client, f := dotCom(t)
			buildRuns(f)
			page, err := actions.ListWorkflowRuns(t.Context(), client, helloWorld, "build.yml", c.opts...)
			if err != nil || !slices.Equal(runIDs(page.Items), c.want) || page.Next != "" {
				t.Errorf("ListWorkflowRuns = (%v, next %q, %v), want %v", runIDs(page.Items), page.Next, err, c.want)
			}
			if (page.Total != nil) != c.total || page.Partial != nil {
				t.Errorf("Total = %v, Partial = %+v, want stated %v and no marker", page.Total, page.Partial, c.total)
			}
			if got := sentStatuses(f); !slices.Equal(got, c.statuses) {
				t.Errorf("statuses sent %q, want %q", got, c.statuses)
			}
		})
	}
}

// GitHub serves at most 1,000 runs under a status filter while total_count
// states every match
// (https://docs.github.com/en/rest/actions/workflow-runs#list-workflow-runs-for-a-workflow);
// the fake's window of 4 stands for it. The page past the window holds no run
// and states a count of 0, so the marker cannot say how many it hid.
func TestListWorkflowRunsMarksAStateWalkGitHubsWindowStopped(t *testing.T) {
	client, f := dotCom(t)
	buildRuns(f)
	for i := range int64(3) {
		r := run(300+i, "completed", "success")
		r.WorkflowID = 7
		f.Actions.AddRun(r)
	}
	f.Actions.SetRunWindow(4)
	completed := func(ctx context.Context, opts ...forgeapi.ListOption) (forgeapi.Page[forgeapi.Run], error) {
		return actions.ListWorkflowRuns(ctx, client, helloWorld, "build.yml", append(opts, forgeapi.WithRunState(forgeapi.RunCompleted), forgeapi.WithPageBound(2))...)
	}
	first, err := completed(t.Context())
	if err != nil || first.Next == "" || first.Partial != nil {
		t.Fatalf("the first page = (%+v, %v), want a continuation and no marker", first, err)
	}
	second, err := completed(t.Context(), forgeapi.WithAfter(first.Next))
	if err != nil || len(second.Items) != 2 || second.Next == "" {
		t.Fatalf("the second page = (%+v, %v), want two runs and a continuation", second, err)
	}
	last, err := completed(t.Context(), forgeapi.WithAfter(second.Next))
	if err != nil || last.Next != "" || last.Partial == nil {
		t.Fatalf("the last page = (%+v, %v), want a marker and no continuation", last, err)
	}
	if p := *last.Partial; p.Reason != forgeapi.PartialResultWindow || p.Fetched != 4 || p.OmittedAtLeast != 1 {
		t.Errorf("Partial = %+v, want the result window, 4 served, at least 1 omitted", p)
	}
	if _, err := forgeapi.ListAll(t.Context(), completed, func(r forgeapi.Run) int64 { return r.Ref.ID }); asError(t, err).Code != forgeapi.CodeListIncomplete {
		t.Errorf("ListAll = %v, want %q", err, forgeapi.CodeListIncomplete)
	}
	every, err := actions.ListWorkflowRuns(t.Context(), client, helloWorld, "build.yml")
	if err != nil || len(every.Items) != 11 || every.Partial != nil {
		t.Errorf("the unfiltered list = (%d rows, %+v, %v), want all 11 runs unmarked: GitHub's window binds a filter", len(every.Items), every.Partial, err)
	}
}

// TestListWorkflowRunsAnswersARunTwoWalksMeetOnce: run 101 moved from
// requested to pending between the two walks, so both answer it.
func TestListWorkflowRunsAnswersARunTwoWalksMeetOnce(t *testing.T) {
	client, f := dotCom(t)
	buildRuns(f)
	moved := run(101, "pending", "")
	moved.WorkflowID = 7
	f.Actions.AddRun(moved)
	page, err := actions.ListWorkflowRuns(t.Context(), client, helloWorld, "build.yml", forgeapi.WithRunState(forgeapi.RunQueued))
	if err != nil || len(page.Items) != 3 || !slices.Equal(runIDs(page.Items), []int64{100, 101, 102}) {
		t.Errorf("ListWorkflowRuns = (%v, %v), want each run once", runIDs(page.Items), err)
	}
}

// TestListWorkflowRunsLeavesOutARunAnsweredInAnotherState: every walk
// answers run 9 finished, so no queued run is left to answer.
func TestListWorkflowRunsLeavesOutARunAnsweredInAnotherState(t *testing.T) {
	for _, state := range []forgeapi.RunState{forgeapi.RunQueued, forgeapi.RunInProgress} {
		t.Run(state.String(), func(t *testing.T) {
			client, f := dotCom(t)
			f.Answer("GET "+helloRuns, http.StatusOK, nil, `{"total_count":1,"workflow_runs":[{"id":9,"status":"completed","conclusion":"success",`+
				`"event":"push","repository":{"id":1296269,"full_name":"octocat/Hello-World"}}]}`)
			page, err := actions.ListWorkflowRuns(t.Context(), client, helloWorld, "build.yml", forgeapi.WithRunState(state))
			if err != nil || len(page.Items) != 0 {
				t.Errorf("ListWorkflowRuns = (%v, %v), want no row", runIDs(page.Items), err)
			}
		})
	}
}

// TestListWorkflowRunsBindsItsContinuationToItsState: a cursor minted under
// one state names no position under another.
func TestListWorkflowRunsBindsItsContinuationToItsState(t *testing.T) {
	client, f := dotCom(t)
	buildRuns(f)
	page, err := actions.ListWorkflowRuns(t.Context(), client, helloWorld, "build.yml",
		forgeapi.WithRunState(forgeapi.RunCompleted), forgeapi.WithPageBound(1))
	if err != nil || page.Next == "" {
		t.Fatalf("ListWorkflowRuns = (%+v, %v), want a continuation", page, err)
	}
	sent := len(f.Requests())
	_, err = actions.ListWorkflowRuns(t.Context(), client, helloWorld, "build.yml",
		forgeapi.WithRunState(forgeapi.RunInProgress), forgeapi.WithAfter(page.Next))
	if e := asError(t, err); e.Code != forgeapi.CodeCursorInvalid {
		t.Errorf("code = %q, want %q", e.Code, forgeapi.CodeCursorInvalid)
	}
	if len(f.Requests()) != sent {
		t.Errorf("sent %v after the refusal, want nothing", f.Requests()[sent:])
	}
	all, err := forgeapi.ListAll(t.Context(), func(ctx context.Context, opts ...forgeapi.ListOption) (forgeapi.Page[forgeapi.Run], error) {
		return actions.ListWorkflowRuns(ctx, client, helloWorld, "build.yml", append(opts, forgeapi.WithRunState(forgeapi.RunCompleted), forgeapi.WithPageBound(1))...)
	}, func(r forgeapi.Run) int64 { return r.Ref.ID })
	if err != nil || !slices.Equal(runIDs(all), []int64{105, 107}) {
		t.Errorf("ListAll = (%v, %v), want the two completed runs", runIDs(all), err)
	}
}
