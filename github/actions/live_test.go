package actions_test

import (
	"math"
	"os"
	"path"
	"strconv"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/actions"
	"github.com/cplieger/go/core/masked"
)

// The live lane's GitHub variables, the conformance suite's: the instance,
// a token and the sandbox repository. Unset, every case skips, so the default run is offline.
const (
	liveURLVar     = "FORGEAPI_LIVE_GITHUB_URL"
	liveTokenVar   = "FORGEAPI_LIVE_GITHUB_TOKEN"
	liveSandboxVar = "FORGEAPI_LIVE_GITHUB_SANDBOX"
)

// TestLiveActions reads the sandbox's workflows, their runs and jobs and its
// unfinished runs, and tells a runner it does not hold from a scope it cannot
// see.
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
		for _, f := range []actions.Feature{actions.FeatureQueue, actions.FeatureRunners, actions.FeatureWorkflows} {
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
	runs, err := c.ListRuns(t.Context(), repo, forgeapi.WithPageBound(5))
	if err != nil {
		t.Fatalf("ListRuns = %v", err)
	}
	for _, r := range runs.Items {
		if r.Repo.Selector != repo.Selector || r.State == forgeapi.RunUnknown {
			t.Errorf("ListRuns answered run %d of %q in state %v", r.Ref.ID, r.Repo.Selector, r.State)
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
