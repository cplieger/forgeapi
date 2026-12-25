package actions_test

import (
	"net/http"
	"slices"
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

func TestTheWorkflowFunctionsRefuseAnInputTheyCannotSend(t *testing.T) {
	client, f := dotCom(t)
	for name, call := range map[string]func() error{
		"no workflow": func() error { _, err := actions.ReadWorkflow(t.Context(), client, octoRepo, ""); return err },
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
func TestAWorkflowListRefusesASinceBound(t *testing.T) {
	client, f := dotCom(t)
	since := forgeapi.WithSince(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	for name, opts := range map[string][]forgeapi.ListOption{
		"alone":             {since},
		"with a page bound": {since, forgeapi.WithPageBound(5)},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := actions.ListWorkflows(t.Context(), client, helloWorld, opts...)
			if e := asError(t, err); e.Code != forgeapi.CodeListSinceInvalid {
				t.Errorf("code = %q, want %q", e.Code, forgeapi.CodeListSinceInvalid)
			}
		})
	}
	if len(f.Requests()) != 0 {
		t.Errorf("sent %v, want nothing", f.Requests())
	}
}
