package actions_test

import (
	"context"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/actions"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
)

// Expected values: GitHub's REST page "Workflow runs", its "Re-run a
// workflow", "Approve a workflow run for a fork pull request", "Get pending
// deployments for a workflow run" and "Review pending deployments for a
// workflow run" with their examples
// (https://docs.github.com/en/rest/actions/workflow-runs), and the
// environment's wait timer in minutes
// (https://docs.github.com/en/rest/deployments/environments).

const (
	helloRun = "/repos/octocat/Hello-World/actions/runs/30433642"
	// documentedPending is "Get pending deployments for a workflow run"'s
	// example, its account and team records cut to the members read.
	documentedPending = `[{"environment":{"id":161088068,"node_id":"MDExOkVudmlyb25tZW50MTYxMDg4MDY4","name":"staging","url":"https://api.github.com/repos/github/hello-world/environments/staging","html_url":"https://github.com/github/hello-world/deployments/activity_log?environments_filter=staging"},"wait_timer":30,"wait_timer_started_at":"2020-11-23T22:00:40Z","current_user_can_approve":true,"reviewers":[{"type":"User","reviewer":{"login":"octocat","id":1,"node_id":"MDQ6VXNlcjE=","type":"User","site_admin":false}},{"type":"Team","reviewer":{"id":1,"node_id":"MDQ6VGVhbTE=","html_url":"https://github.com/orgs/github/teams/justice-league","name":"Justice League","slug":"justice-league","privacy":"closed","permission":"admin","parent":null}}]}]`
)

// heldRun adds run 30433642 of octocat/Hello-World to f in status and
// conclusion.
func heldRun(f *githubtest.Fake, status, conclusion string) {
	f.Actions.AddRun(&githubtest.WorkflowRun{Repo: "octocat/Hello-World", ID: 30433642, Status: status, Conclusion: conclusion, HeadSHA: "acb5820ced9479c074f688cc328bf03f341a511d"})
}

func TestRerunRunPostsTheRunsRerunRoute(t *testing.T) {
	for _, c := range []struct {
		name string
		body string
		r    actions.Rerun
	}{
		{name: "plain", body: ""},
		{name: "debug_logging", r: actions.Rerun{DebugLogging: true}, body: `{"enable_debug_logging":true}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			client, f := dotCom(t, forgeapi.WithMutationInterval(0))
			heldRun(f, "completed", "failure")
			if err := actions.RerunRun(t.Context(), client, helloWorld, 30433642, c.r); err != nil {
				t.Fatalf("RerunRun = %v", err)
			}
			var got []string
			for _, r := range f.Requests() {
				if r.Route == "POST "+helloRun+"/rerun" {
					got = append(got, r.Body)
				}
			}
			if !slices.Equal(got, []string{c.body}) {
				t.Errorf("rerun bodies = %q, want [%q]", got, c.body)
			}
			if run, _ := f.Actions.Run("octocat/Hello-World", 30433642); run.Status != "queued" {
				t.Errorf("the run's status = %q, want queued again", run.Status)
			}
		})
	}
}

func TestApproveRunQueuesARunAForksApprovalHolds(t *testing.T) {
	client, f := dotCom(t, forgeapi.WithMutationInterval(0))
	heldRun(f, "action_required", "action_required")
	if err := actions.ApproveRun(t.Context(), client, helloWorld, 30433642); err != nil {
		t.Fatalf("ApproveRun = %v", err)
	}
	if f.Sent("POST "+helloRun+"/approve") != 1 {
		t.Errorf("sent %v, want one approval", f.Requests())
	}
	if run, _ := f.Actions.Run("octocat/Hello-World", 30433642); run.Status != "queued" {
		t.Errorf("the run's status = %q, want queued", run.Status)
	}
}

func TestApproveRunIsRefusedOnGHESBeforeAnyRequest(t *testing.T) {
	f := githubtest.New(t, forgeapi.ProductGHES)
	f.SetInstalledVersion("3.20.0")
	client := f.Client(t, token)
	n := len(f.Requests())
	e := asError(t, actions.ApproveRun(t.Context(), client, helloWorld, 30433642))
	if e.Kind != forgeapi.KindUnsupported || e.Code != forgeapi.CodeCapabilityUnsupported {
		t.Errorf("ApproveRun on GHES = (%v, %q), want unsupported", e.Kind, e.Code)
	}
	if got := own(f, n); len(got) != 0 {
		t.Errorf("sent %v, want nothing", got)
	}
	if s, _ := actions.Offered(client, actions.FeatureApproveRun); s != forgeapi.SupportNo {
		t.Errorf("Offered(FeatureApproveRun) = %v, want no", s)
	}
}

func TestPendingDeploymentsDecodesTheDocumentedExample(t *testing.T) {
	client, f := dotCom(t)
	f.Answer("GET "+helloRun+"/pending_deployments", http.StatusOK, nil, documentedPending)
	got, err := actions.PendingDeployments(t.Context(), client, helloWorld, 30433642)
	if err != nil || len(got) != 1 {
		t.Fatalf("PendingDeployments = (%+v, %v), want one deployment", got, err)
	}
	d := got[0]
	if want := time.Date(2020, 11, 23, 22, 0, 40, 0, time.UTC); !d.WaitTimerStartedAt.Equal(want) {
		t.Errorf("WaitTimerStartedAt = %v, want %v", d.WaitTimerStartedAt, want)
	}
	if d.EnvironmentID != 161088068 || d.EnvironmentName != "staging" ||
		d.EnvironmentURL != "https://github.com/github/hello-world/deployments/activity_log?environments_filter=staging" {
		t.Errorf("environment = (%d, %q, %q), want the documented staging", d.EnvironmentID, d.EnvironmentName, d.EnvironmentURL)
	}
	if d.WaitTimer != 30*time.Minute || !d.CanApprove {
		t.Errorf("WaitTimer, CanApprove = (%v, %v), want (30m, true)", d.WaitTimer, d.CanApprove)
	}
	want := []actions.Reviewer{
		{Login: "octocat", ID: 1, Kind: actions.ReviewerUser},
		{Login: "justice-league", Name: "Justice League", ID: 1, Kind: actions.ReviewerTeam},
	}
	if !slices.Equal(d.Reviewers, want) {
		t.Errorf("Reviewers = %+v, want %+v", d.Reviewers, want)
	}
}

func TestPendingDeploymentsCountsAReviewerKindOutsideTheTable(t *testing.T) {
	seen := &unknowns{}
	client, f := dotCom(t, forgeapi.WithCounters(seen.counters()))
	f.Answer("GET "+helloRun+"/pending_deployments", http.StatusOK, nil, `[{"environment":{"id":1,"name":"prod"},"wait_timer":0,"wait_timer_started_at":null,"current_user_can_approve":false,"reviewers":[{"type":"Bot","reviewer":{"id":7}}]}]`)
	got, err := actions.PendingDeployments(t.Context(), client, helloWorld, 30433642)
	if err != nil || len(got) != 1 || len(got[0].Reviewers) != 1 || got[0].Reviewers[0] != (actions.Reviewer{ID: 7, Kind: actions.ReviewerUnknown}) {
		t.Fatalf("PendingDeployments = (%+v, %v), want one reviewer of unknown kind", got, err)
	}
	if !got[0].WaitTimerStartedAt.IsZero() {
		t.Errorf("WaitTimerStartedAt = %v, want zero for null", got[0].WaitTimerStartedAt)
	}
	if !slices.Contains(seen.seen(), "deployment reviewer type (rest)") {
		t.Errorf("counted %v, want the reviewer type", seen.seen())
	}
}

func TestReviewDeploymentsSendsTheDocumentedBody(t *testing.T) {
	client, f := dotCom(t, forgeapi.WithMutationInterval(0))
	heldRun(f, "waiting", "")
	for _, id := range []int64{161171787, 161171795} {
		f.Actions.AddPendingDeployment("octocat/Hello-World", 30433642, &githubtest.PendingDeployment{Environment: "staging", EnvironmentID: id, CanApprove: true})
	}
	pending, err := actions.PendingDeployments(t.Context(), client, helloWorld, 30433642)
	if err != nil || len(pending) != 2 {
		t.Fatalf("PendingDeployments = (%+v, %v), want the two held", pending, err)
	}
	review := &actions.DeploymentReview{Comment: "Ship it!", EnvironmentIDs: []int64{161171787, 161171795}, Verdict: actions.VerdictApproved}
	if err := actions.ReviewDeployments(t.Context(), client, helloWorld, 30433642, review); err != nil {
		t.Fatalf("ReviewDeployments = %v", err)
	}
	want := []githubtest.DeploymentReview{{State: "approved", Comment: "Ship it!", EnvironmentIDs: []int64{161171787, 161171795}, RunID: 30433642}}
	if got := f.Actions.Reviews(); len(got) != 1 || got[0].State != want[0].State || got[0].Comment != want[0].Comment ||
		!slices.Equal(got[0].EnvironmentIDs, want[0].EnvironmentIDs) || got[0].RunID != want[0].RunID {
		t.Errorf("Reviews = %+v, want %+v", got, want)
	}
	rejected := &actions.DeploymentReview{EnvironmentIDs: []int64{161171787}, Verdict: actions.VerdictRejected}
	f.Actions.AddPendingDeployment("octocat/Hello-World", 30433642, &githubtest.PendingDeployment{Environment: "staging", EnvironmentID: 161171787})
	if err := actions.ReviewDeployments(t.Context(), client, helloWorld, 30433642, rejected); err != nil {
		t.Fatalf("ReviewDeployments(rejected) = %v", err)
	}
	if got := f.Actions.Reviews(); len(got) != 2 || got[1].State != "rejected" || got[1].Comment != "" {
		t.Errorf("Reviews = %+v, want a rejection with an empty comment", got)
	}
}

func TestTheRunWritesRefuseAnInputTheyCannotSend(t *testing.T) {
	client, f := dotCom(t)
	approve := func(ids ...int64) *actions.DeploymentReview {
		return &actions.DeploymentReview{EnvironmentIDs: ids, Verdict: actions.VerdictApproved}
	}
	for _, c := range []struct {
		run  func(ctx context.Context) error
		name string
	}{
		{name: "rerun_run_id_zero", run: func(ctx context.Context) error { return actions.RerunRun(ctx, client, helloWorld, 0, actions.Rerun{}) }},
		{name: "approve_run_id_negative", run: func(ctx context.Context) error { return actions.ApproveRun(ctx, client, helloWorld, -1) }},
		{name: "pending_run_id_zero", run: func(ctx context.Context) error {
			_, err := actions.PendingDeployments(ctx, client, helloWorld, 0)
			return err
		}},
		{name: "review_nil", run: func(ctx context.Context) error { return actions.ReviewDeployments(ctx, client, helloWorld, 1, nil) }},
		{name: "review_no_verdict", run: func(ctx context.Context) error {
			return actions.ReviewDeployments(ctx, client, helloWorld, 1, &actions.DeploymentReview{EnvironmentIDs: []int64{1}, Verdict: actions.VerdictUnknown})
		}},
		{name: "review_no_environment", run: func(ctx context.Context) error {
			return actions.ReviewDeployments(ctx, client, helloWorld, 1, approve())
		}},
		{name: "review_environment_id_zero", run: func(ctx context.Context) error {
			return actions.ReviewDeployments(ctx, client, helloWorld, 1, approve(1, 0))
		}},
		{name: "review_run_id_zero", run: func(ctx context.Context) error {
			return actions.ReviewDeployments(ctx, client, helloWorld, 0, approve(1))
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if e := asError(t, c.run(t.Context())); e.Code != forgeapi.CodeRequestInvalid {
				t.Errorf("code = %q, want request_invalid", e.Code)
			}
		})
	}
	if n := len(f.Requests()); n != 0 {
		t.Errorf("sent %d requests, want none", n)
	}
}

func TestTheDeploymentReviewsAreRefusedBelowGHES32(t *testing.T) {
	f := githubtest.New(t, forgeapi.ProductGHES)
	f.SetInstalledVersion("3.1.0")
	client := f.Client(t, token, forgeapi.WithMutationInterval(0))
	heldRun(f, "completed", "failure")
	if err := actions.RerunRun(t.Context(), client, helloWorld, 30433642, actions.Rerun{}); err != nil {
		t.Errorf("RerunRun on 3.1 = %v, want it served", err)
	}
	n := len(f.Requests())
	_, err := actions.PendingDeployments(t.Context(), client, helloWorld, 30433642)
	if e := asError(t, err); e.Kind != forgeapi.KindUnsupported || e.Evidence.Floor != "3.2" {
		t.Errorf("PendingDeployments on 3.1 = (%v, floor %q), want unsupported below 3.2", e.Kind, e.Evidence.Floor)
	}
	if got := own(f, n); len(got) != 0 {
		t.Errorf("sent %v, want nothing of its own", got)
	}
	if s, _ := actions.Offered(client, actions.FeatureDeploymentReviews); s != forgeapi.SupportNo {
		t.Errorf("Offered(FeatureDeploymentReviews) = %v, want no", s)
	}
}

func TestReviewerKindSpellsEachMember(t *testing.T) {
	for k, want := range map[actions.ReviewerKind]string{
		actions.ReviewerUnknown: "unknown", actions.ReviewerUser: "user", actions.ReviewerTeam: "team", actions.ReviewerTeam + 1: "unknown",
	} {
		if got := k.String(); got != want {
			t.Errorf("ReviewerKind(%d).String() = %q, want %q", k, got, want)
		}
	}
}
