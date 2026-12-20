package githubtest

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// PendingDeployment is one environment a run's deployment waits on in an
// [Actions]
// (https://docs.github.com/en/rest/actions/workflow-runs#get-pending-deployments-for-a-workflow-run).
type PendingDeployment struct {
	// WaitTimerStartedAt is the zero time answered as null.
	WaitTimerStartedAt time.Time
	Environment        string
	// Users and Teams are the reviewers' logins and team slugs.
	Users         []string
	Teams         []string
	EnvironmentID int64
	// WaitTimer is in minutes, as GitHub sends it.
	WaitTimer  int64
	CanApprove bool
}

// DeploymentReview is one review of a run's pending deployments an
// [Actions] received.
type DeploymentReview struct {
	State          string
	Comment        string
	EnvironmentIDs []int64
	RunID          int64
}

// AddPendingDeployment adds a copy of d to run runID of repo, "owner/name".
func (a *Actions) AddPendingDeployment(repo string, runID int64, d *PendingDeployment) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.pending == nil {
		a.pending = map[string][]PendingDeployment{}
	}
	held := *d
	held.Users, held.Teams = slices.Clone(d.Users), slices.Clone(d.Teams)
	key := repo + "#" + strconv.FormatInt(runID, 10)
	a.pending[key] = append(a.pending[key], held)
}

// Reviews is every deployment review the fake received, in order.
func (a *Actions) Reviews() []DeploymentReview {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.reviews)
}

func (a *Actions) runWriteRoutes(m *seam.Mux) {
	run := "/repos/{owner}/{repo}/actions/runs/{run_id}"
	m.HandleFunc("POST "+run+"/rerun", a.f.writing(a.withRun(a.rerun)))
	m.HandleFunc("POST "+run+"/approve", a.f.writing(a.withRun(a.approve)))
	m.HandleFunc("GET "+run+"/pending_deployments", authed(a.withRunAt(a.listPending)))
	m.HandleFunc("POST "+run+"/pending_deployments", a.f.writing(a.withRunAt(a.review)))
}

// withRunAt is [Actions.withRun] passing the request and the run's key in
// the pending deployments too.
func (a *Actions) withRunAt(next func(http.ResponseWriter, *http.Request, string, *WorkflowRun)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		a.withRun(func(w http.ResponseWriter, run *WorkflowRun) {
			next(w, r, run.Repo+"#"+strconv.FormatInt(run.ID, 10), run)
		})(w, r)
	}
}

// rerun queues a completed run again and answers 201
// (https://docs.github.com/en/rest/actions/workflow-runs#re-run-a-workflow).
func (a *Actions) rerun(w http.ResponseWriter, run *WorkflowRun) {
	if run.Status == valueCompleted {
		run.Status, run.Conclusion, run.UpdatedAt = valueQueued, "", a.f.now()
	}
	sendAt(w, http.StatusCreated, map[string]any{})
}

// approve queues a run a fork's approval holds and answers 201; GHES lists
// no such route, so it answers 404 there
// (https://docs.github.com/en/rest/actions/workflow-runs#approve-a-workflow-run-for-a-fork-pull-request).
func (a *Actions) approve(w http.ResponseWriter, run *WorkflowRun) {
	if a.f.product != forgeapi.ProductGitHubCom {
		raw(w, http.StatusNotFound, notFoundBody)
		return
	}
	if run.Status == forkWait || run.Conclusion == forkWait {
		run.Status, run.Conclusion, run.UpdatedAt = valueQueued, "", a.f.now()
	}
	sendAt(w, http.StatusCreated, map[string]any{})
}

// forkWait is the status and conclusion of a run a fork's approval holds.
const forkWait = "action_required"

func (a *Actions) listPending(w http.ResponseWriter, _ *http.Request, key string, run *WorkflowRun) {
	rows := make([]map[string]any, 0, len(a.pending[key]))
	for _, d := range a.pending[key] {
		reviewers := []map[string]any{}
		for _, login := range d.Users {
			reviewers = append(reviewers, map[string]any{keyType: "User", "reviewer": map[string]any{"login": login, keyID: len(reviewers) + 1}})
		}
		for _, slug := range d.Teams {
			reviewers = append(reviewers, map[string]any{keyType: "Team", "reviewer": map[string]any{"slug": slug, keyName: slug, keyID: len(reviewers) + 1}})
		}
		var started any
		if !d.WaitTimerStartedAt.IsZero() {
			started = d.WaitTimerStartedAt
		}
		rows = append(rows, map[string]any{
			"environment": map[string]any{
				keyID: d.EnvironmentID, keyName: d.Environment,
				"html_url": "https://github.com/" + run.Repo + "/deployments/activity_log?environments_filter=" + d.Environment,
			},
			"wait_timer": d.WaitTimer, "wait_timer_started_at": started,
			"current_user_can_approve": d.CanApprove, "reviewers": reviewers,
		})
	}
	send(w, rows)
}

// review records a review of the pending deployments it names and answers
// 200 with a deployment per environment; a body missing a required member,
// a state other than approved or rejected, or an environment the run does
// not wait on answers 422
// (https://docs.github.com/en/rest/actions/workflow-runs#review-pending-deployments-for-a-workflow-run).
// reviewInvalid is GitHub's validation refusal
// (https://docs.github.com/en/rest/using-the-rest-api/troubleshooting-the-rest-api#validation-failed).
const reviewInvalid = `{"message":"Validation Failed","documentation_url":"https://docs.github.com/rest/actions/workflow-runs#review-pending-deployments-for-a-workflow-run","status":"422"}`

func (a *Actions) review(w http.ResponseWriter, r *http.Request, key string, run *WorkflowRun) {
	var body struct {
		Comment        *string `json:"comment"`
		State          string  `json:"state"`
		EnvironmentIDs []int64 `json:"environment_ids"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Comment == nil || len(body.EnvironmentIDs) == 0 ||
		(body.State != "approved" && body.State != "rejected") {
		raw(w, http.StatusUnprocessableEntity, reviewInvalid)
		return
	}
	held := a.pending[key]
	for _, id := range body.EnvironmentIDs {
		if !slices.ContainsFunc(held, func(d PendingDeployment) bool { return d.EnvironmentID == id }) {
			raw(w, http.StatusUnprocessableEntity, reviewInvalid)
			return
		}
	}
	a.reviews = append(a.reviews, DeploymentReview{State: body.State, Comment: *body.Comment, EnvironmentIDs: slices.Clone(body.EnvironmentIDs), RunID: run.ID})
	rows := []map[string]any{}
	a.pending[key] = slices.DeleteFunc(held, func(d PendingDeployment) bool {
		if slices.Contains(body.EnvironmentIDs, d.EnvironmentID) {
			rows = append(rows, map[string]any{keyID: len(rows) + 1, "environment": d.Environment, "sha": run.HeadSHA})
			return true
		}
		return false
	})
	send(w, rows)
}
