package actions_test

import (
	"context"
	"math"
	"os"
	"path"
	"strconv"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/actions"
	"github.com/cplieger/go/core/masked"
)

// The live lane's GitHub variables, the conformance suite's: the instance,
// a token that may write to the sandbox, the sandbox repository and the
// run's mark. Unset, every case skips, so the default run is offline.
const (
	liveURLVar     = "FORGEAPI_LIVE_GITHUB_URL"
	liveTokenVar   = "FORGEAPI_LIVE_GITHUB_TOKEN"
	liveSandboxVar = "FORGEAPI_LIVE_GITHUB_SANDBOX"
	liveRunVar     = "FORGEAPI_LIVE_RUN"
)

// livePrefix starts the name of every variable the lane sets, so a run
// removes what an aborted one left.
const livePrefix = "FORGEAPI_LIVE_"

// TestLiveActions reads the sandbox's workflows, their runs and jobs and its
// unfinished runs, tells a runner it does not hold from a scope it cannot
// see, and sets, reads and deletes one variable, leaving the sandbox as it
// found it.
func TestLiveActions(t *testing.T) {
	base, tok, sandbox := os.Getenv(liveURLVar), os.Getenv(liveTokenVar), os.Getenv(liveSandboxVar)
	if base == "" || tok == "" || sandbox == "" {
		t.Skipf("%s, %s or %s is unset, so no live sandbox is named", liveURLVar, liveTokenVar, liveSandboxVar)
	}
	conn := forgeapi.Connection{WebBaseURL: base, Family: forgeapi.FamilyGitHub}
	src, err := forgeapi.NewStaticSource(conn, masked.NewSecret(tok))
	if err != nil {
		t.Fatalf("Setup: NewStaticSource: %v", err)
	}
	conn.Credential = src
	c, err := forgeapi.Open(t.Context(), conn)
	if err != nil {
		t.Fatalf("Setup: Open: %v", err)
	}
	t.Cleanup(c.Close)
	repo := forgeapi.RepoRef{Family: forgeapi.FamilyGitHub, Selector: sandbox}

	t.Run("offered", func(t *testing.T) {
		for _, f := range []actions.Feature{actions.FeatureQueue, actions.FeatureRunners, actions.FeatureVariables, actions.FeatureWorkflows} {
			if s, ev := actions.Offered(c, f); s != forgeapi.SupportYes {
				t.Errorf("Offered(%d) = (%v, %+v), want yes", f, s, ev)
			}
		}
	})
	t.Run("workflows_runs_and_jobs", func(t *testing.T) { liveWorkflows(t, c, repo) })
	t.Run("unfinished_runs", func(t *testing.T) {
		page, err := actions.ListQueuedRuns(t.Context(), c, repo)
		if err != nil {
			t.Fatalf("ListQueuedRuns = %v", err)
		}
		for _, r := range page.Items {
			if r.Run.State == forgeapi.RunCompleted || r.Run.State == forgeapi.RunUnknown {
				t.Errorf("ListQueuedRuns answered run %d in state %v, want one not finished", r.Run.Ref.ID, r.Run.State)
			}
		}
	})
	t.Run("a_runner_the_repository_does_not_hold", func(t *testing.T) {
		// GitHub answers the single-runner read 200 for the hosted runners
		// that ran the repository's jobs, small sequential ids the runner list
		// never shows (measured 2026-12-13: ids 1, 2, 3 and 17), so only an id
		// GitHub never assigns is one the repository does not hold.
		_, err := actions.ReadRunner(t.Context(), c, actions.RepoScope(repo), math.MaxInt64)
		if e := asError(t, err); e.Kind != forgeapi.KindNotFound || e.Code != forgeapi.CodeGone {
			t.Errorf("ReadRunner(MaxInt64) = (%v, %q), want not found, %q", e.Kind, e.Code, forgeapi.CodeGone)
		}
	})
	t.Run("a_variable_set_read_and_deleted", func(t *testing.T) { liveVariable(t, c, repo) })
}

func liveWorkflows(t *testing.T, c *forgeapi.Client, repo forgeapi.RepoRef) {
	t.Helper()
	flows, err := actions.ListWorkflows(t.Context(), c, repo)
	if err != nil || len(flows.Items) == 0 {
		t.Fatalf("ListWorkflows = (%d workflows, %v), want the sandbox's CI", len(flows.Items), err)
	}
	wf := flows.Items[0]
	for _, name := range []string{strconv.FormatInt(wf.ID, 10), path.Base(wf.Path)} {
		got, err := actions.ReadWorkflow(t.Context(), c, repo, name)
		if err != nil || got.ID != wf.ID || got.Path != wf.Path {
			t.Errorf("ReadWorkflow(%q) = (%+v, %v), want workflow %d", name, got, err, wf.ID)
		}
	}
	runs, err := actions.ListWorkflowRuns(t.Context(), c, repo, strconv.FormatInt(wf.ID, 10), forgeapi.WithPageBound(5))
	if err != nil {
		t.Fatalf("ListWorkflowRuns = %v", err)
	}
	for _, r := range runs.Items {
		if r.Repo.Selector != repo.Selector || r.State == forgeapi.RunUnknown {
			t.Errorf("ListWorkflowRuns answered run %d of %q in state %v", r.Ref.ID, r.Repo.Selector, r.State)
		}
	}
	if len(runs.Items) == 0 {
		return
	}
	run := runs.Items[0]
	jobs, err := actions.ListJobs(t.Context(), c, repo, run.Ref.ID, actions.AttemptsAll)
	if err != nil {
		t.Fatalf("ListJobs(%d) = %v", run.Ref.ID, err)
	}
	for _, j := range jobs.Items {
		if j.RunID != run.Ref.ID || j.RunAttempt < 1 {
			t.Errorf("ListJobs(%d) answered job %d of run %d, attempt %d", run.Ref.ID, j.ID, j.RunID, j.RunAttempt)
		}
	}
}

func liveVariable(t *testing.T, c *forgeapi.Client, repo forgeapi.RepoRef) {
	t.Helper()
	scope := actions.RepoVariables(repo)
	sweep(t, c, &scope)
	name := livePrefix + strings.NewReplacer("-", "_").Replace(strings.ToUpper(os.Getenv(liveRunVar)))
	if name == livePrefix {
		name += "LOCAL"
	}
	t.Cleanup(func() {
		if err := actions.DeleteVariable(context.WithoutCancel(t.Context()), c, &scope, name); err != nil {
			t.Errorf("Cleanup: DeleteVariable(%s) = %v", name, err)
		}
	})
	read := func(want string) {
		t.Helper()
		v, found, err := actions.ReadVariable(t.Context(), c, &scope, name)
		if err != nil || found != (want != "") || v.Value != want {
			t.Errorf("ReadVariable(%s) = (%q, %t, %v), want %q", name, v.Value, found, err, want)
		}
	}
	read("")
	for _, value := range []string{"created", "updated"} {
		if err := actions.SetVariable(t.Context(), c, &scope, &actions.VariableValue{Name: name, Value: value}); err != nil {
			t.Fatalf("SetVariable(%s=%s) = %v", name, value, err)
		}
		read(value)
	}
	if err := actions.DeleteVariable(t.Context(), c, &scope, name); err != nil {
		t.Fatalf("DeleteVariable(%s) = %v", name, err)
	}
	read("")
}

// sweep deletes every variable of scope an earlier run of the lane left.
func sweep(t *testing.T, c *forgeapi.Client, scope *actions.VariableScope) {
	t.Helper()
	all, err := forgeapi.ListAll(t.Context(), func(ctx context.Context, opts ...forgeapi.ListOption) (forgeapi.Page[actions.Variable], error) {
		return actions.ListVariables(ctx, c, scope, opts...)
	}, func(v actions.Variable) string { return v.Name })
	if err != nil {
		t.Fatalf("Setup: ListVariables = %v", err)
	}
	for _, v := range all {
		if strings.HasPrefix(v.Name, livePrefix) {
			if err := actions.DeleteVariable(t.Context(), c, scope, v.Name); err != nil {
				t.Fatalf("Setup: DeleteVariable(%s) = %v", v.Name, err)
			}
		}
	}
}
