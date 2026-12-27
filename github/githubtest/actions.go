package githubtest

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// Actions is a [Fake]'s GitHub Actions state: workflow runs, their jobs,
// the self-hosted runners of repositories and organizations, organizations'
// runner groups and self-hosted runner policies, and the Actions inbound
// domains, in the shapes GitHub's REST pages document
// (https://docs.github.com/en/rest/actions).
type Actions struct {
	f          *Fake
	runners    map[string][]Runner
	groups     map[string][]RunnerGroup
	policies   map[string]*policy
	inbound    *inbound
	vars       map[string][]Variable
	flows      map[string][]Workflow
	runs       []WorkflowRun
	dispatches []Dispatch
	jobs       []Job
	pending    map[string][]PendingDeployment
	reviews    []DeploymentReview
	mu         sync.Mutex
	window     int
	labelID    int64
	runID      int64
}

// WorkflowRun is one workflow run an [Actions] serves.
type WorkflowRun struct {
	CreatedAt time.Time
	UpdatedAt time.Time
	StartedAt time.Time
	// CommittedAt is when the commit the run ran on was committed, its
	// head_commit's timestamp.
	CommittedAt time.Time
	// WebURL is the run's page, html_url.
	WebURL string
	// Repo is the run's repository, "owner/name".
	Repo         string
	Name         string
	DisplayTitle string
	Path         string
	HeadBranch   string
	HeadSHA      string
	Event        string
	Status       string
	// Conclusion is the run's conclusion, "" answered as null.
	Conclusion string
	// ReferencedWorkflows are the paths of the reusable workflows the run
	// calls, "owner/repo/path@ref".
	ReferencedWorkflows []string
	ID                  int64
	RunNumber           int64
	RepoID              int64
	// WorkflowID is the id of the workflow the run ran, which its
	// workflow's run list answers it under.
	WorkflowID int64
}

// Job is one job an [Actions] serves.
type Job struct {
	CreatedAt time.Time
	StartedAt time.Time
	// CompletedAt is when the job finished, the zero time answered as null.
	CompletedAt time.Time
	// Repo is the job's repository, "owner/name".
	Repo            string
	Name            string
	Status          string
	Conclusion      string
	RunnerName      string
	RunnerGroupName string
	WorkflowName    string
	HeadBranch      string
	HeadSHA         string
	Labels          []string
	Steps           []Step
	ID              int64
	RunID           int64
	RunnerID        int64
	RunnerGroupID   int64
	// RunAttempt is the attempt the job belongs to; filter=latest answers
	// the run's highest.
	RunAttempt int
}

// Step is one step of a [Job].
type Step struct {
	StartedAt   time.Time
	CompletedAt time.Time
	Name        string
	Status      string
	Conclusion  string
	Number      int
}

// Runner is one self-hosted runner an [Actions] serves.
type Runner struct {
	Name    string
	OS      string
	Status  string
	Version string
	Labels  []RunnerLabel
	ID      int64
	GroupID int64
	Busy    bool
	// Ephemeral is whether the runner takes one job.
	Ephemeral bool
}

// RunnerLabel is one label of a [Runner]; Type is "read-only" or
// "custom".
type RunnerLabel struct {
	Name string
	Type string
	ID   int64
}

const (
	customLabel       = "custom"
	keyPath           = "path"
	keyConclusion     = "conclusion"
	keyLabels         = "labels"
	keyComments       = "comments"
	docClosed         = "CLOSED"
	docOpen           = "OPEN"
	docConvertToDraft = "ConvertToDraft"
	docMarkReady      = "MarkReady"
	docUpdateBranch   = "UpdateBranch"
	keyDocData        = "data"
	keyTotal          = "total_count"
	keyStatus         = "status"
	valueCompleted    = "completed"
	valueQueued       = "queued"
)

// AddRun adds a copy of r, which the repository's run list answers where its
// filters take it: status names r's status or conclusion, and created holds
// r's creation.
// A run of the same repository and id is replaced where it stands, as a run
// that moves on is.
func (a *Actions) AddRun(r *WorkflowRun) {
	a.mu.Lock()
	defer a.mu.Unlock()
	held := *r
	held.ReferencedWorkflows = slices.Clone(r.ReferencedWorkflows)
	if at := slices.IndexFunc(a.runs, func(w WorkflowRun) bool { return w.Repo == r.Repo && w.ID == r.ID }); at >= 0 {
		a.runs[at] = held
		return
	}
	a.runs = append(a.runs, held)
}

// SetRunWindow makes the run list serve a status or created filter through the
// first page reaching its nth row while total_count states every match, and
// answer the next page it still links with no row and a total_count of 0, as
// GitHub's 1,000-result window does; a list with neither filter serves every
// row, and 0 serves every row under any filter.
func (a *Actions) SetRunWindow(n int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.window = n
}

// AddJob adds a copy of j, which its run's job list answers.
func (a *Actions) AddJob(j *Job) {
	a.mu.Lock()
	defer a.mu.Unlock()
	held := *j
	held.Labels, held.Steps = slices.Clone(j.Labels), slices.Clone(j.Steps)
	a.jobs = append(a.jobs, held)
}

// AddRunner adds a copy of r to scope, "owner/name" for a repository and
// an organization's login otherwise. A scope no runner was ever added to
// answers its runner routes 404, as GitHub answers a token that cannot see
// it.
func (a *Actions) AddRunner(scope string, r *Runner) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.runners == nil {
		a.runners = map[string][]Runner{}
	}
	held := *r
	held.Labels = slices.Clone(r.Labels)
	a.runners[scope] = append(a.runners[scope], held)
}

// Runner is runner id of scope as the fake holds it now, false where it
// holds none.
func (a *Actions) Runner(scope string, id int64) (Runner, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if i := a.runnerAt(scope, id); i >= 0 {
		r := a.runners[scope][i]
		r.Labels = slices.Clone(r.Labels)
		return r, true
	}
	return Runner{}, false
}

func (a *Actions) runnerAt(scope string, id int64) int {
	return slices.IndexFunc(a.runners[scope], func(r Runner) bool { return r.ID == id })
}

func (a *Actions) routes(m *seam.Mux) {
	a.groupRoutes(m)
	a.policyRoutes(m)
	a.variableRoutes(m)
	a.workflowRoutes(m)
	a.runWriteRoutes(m)
	m.HandleFunc("GET /repos/{owner}/{repo}/actions/runs", authed(a.listRuns))
	m.HandleFunc("GET /repos/{owner}/{repo}/actions/runs/{run_id}", authed(a.readRun))
	m.HandleFunc("GET /repos/{owner}/{repo}/actions/runs/{run_id}/jobs", authed(a.listJobs))
	m.HandleFunc("POST /repos/{owner}/{repo}/actions/runs/{run_id}/cancel", writing(a.withRun(a.cancel)))
	m.HandleFunc("POST /repos/{owner}/{repo}/actions/runs/{run_id}/force-cancel", writing(a.withRun(a.cancel)))
	m.HandleFunc("POST /repos/{owner}/{repo}/actions/runs/{run_id}/rerun-failed-jobs", writing(a.withRun(a.rerunFailed)))
	for _, prefix := range []string{"/repos/{owner}/{repo}", "/orgs/{org}"} {
		runners := prefix + "/actions/runners"
		m.HandleFunc("GET "+runners, authed(a.listRunners))
		m.HandleFunc("GET "+runners+"/{runner_id}", authed(a.readRunner))
		m.HandleFunc("DELETE "+runners+"/{runner_id}", authed(a.deleteRunner))
		m.HandleFunc("POST "+runners+"/{runner_id}/labels", authed(a.labelWrite(a.addLabels)))
		m.HandleFunc("PUT "+runners+"/{runner_id}/labels", authed(a.labelWrite(func(names []string, held []RunnerLabel) []RunnerLabel {
			return a.addLabels(names, readOnly(held))
		})))
		m.HandleFunc("DELETE "+runners+"/{runner_id}/labels", authed(a.labelWrite(func(_ []string, held []RunnerLabel) []RunnerLabel { return readOnly(held) })))
		m.HandleFunc("DELETE "+runners+"/{runner_id}/labels/{name}", authed(a.removeLabel))
	}
}

func repoOf(r *http.Request) string { return r.PathValue("owner") + "/" + r.PathValue("repo") }

// scopeOf is the scope a runner route names.
func scopeOf(r *http.Request) string {
	if org := r.PathValue("org"); org != "" {
		return org
	}
	return repoOf(r)
}

func (a *Actions) readRun(w http.ResponseWriter, r *http.Request) {
	repo := repoOf(r)
	id, err := strconv.ParseInt(r.PathValue("run_id"), 10, 64)
	a.mu.Lock()
	defer a.mu.Unlock()
	for i := range a.runs {
		if err == nil && a.runs[i].Repo == repo && a.runs[i].ID == id {
			send(w, runRecord(&a.runs[i]))
			return
		}
	}
	raw(w, http.StatusNotFound, notFoundBody)
}

// Run is run id of repo, "owner/name", as the fake holds it now, false
// where it holds none.
func (a *Actions) Run(repo string, id int64) (WorkflowRun, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	i := slices.IndexFunc(a.runs, func(run WorkflowRun) bool { return run.Repo == repo && run.ID == id })
	if i < 0 {
		return WorkflowRun{}, false
	}
	out := a.runs[i]
	out.ReferencedWorkflows = slices.Clone(out.ReferencedWorkflows)
	return out, true
}

// withRun answers the route's run to next with a.mu held, and 404 where
// the repository holds none of that id.
func (a *Actions) withRun(next func(http.ResponseWriter, *WorkflowRun)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("run_id"), 10, 64)
		a.mu.Lock()
		defer a.mu.Unlock()
		i := slices.IndexFunc(a.runs, func(run WorkflowRun) bool { return run.Repo == repoOf(r) && run.ID == id })
		if err != nil || i < 0 {
			raw(w, http.StatusNotFound, notFoundBody)
			return
		}
		next(w, &a.runs[i])
	}
}

// cancel completes a run that has not completed as cancelled and answers
// 202, 409 for a completed one
// (https://docs.github.com/en/rest/actions/workflow-runs#cancel-a-workflow-run,
// #force-cancel-a-workflow-run).
func (a *Actions) cancel(w http.ResponseWriter, run *WorkflowRun) {
	if run.Status == valueCompleted {
		raw(w, http.StatusConflict, `{"message":"Cannot cancel a workflow run that is completed.","documentation_url":"https://docs.github.com/rest/actions/workflow-runs#cancel-a-workflow-run","status":"409"}`)
		return
	}
	run.Status, run.Conclusion, run.UpdatedAt = valueCompleted, "cancelled", a.f.now()
	sendAt(w, http.StatusAccepted, map[string]any{})
}

// rerunFailed queues a completed run again, and answers 201 whatever the
// run's state, the one answer GitHub documents
// (https://docs.github.com/en/rest/actions/workflow-runs#re-run-failed-jobs-from-a-workflow-run).
func (a *Actions) rerunFailed(w http.ResponseWriter, run *WorkflowRun) {
	if run.Status == valueCompleted {
		run.Status, run.Conclusion, run.UpdatedAt = valueQueued, "", a.f.now()
	}
	sendAt(w, http.StatusCreated, map[string]any{})
}

func (a *Actions) listRuns(w http.ResponseWriter, r *http.Request) {
	a.sendRuns(w, r, func(*WorkflowRun) bool { return true })
}

// sendRuns answers the run list of the route's repository, the runs of
// which holds that its status and branch filters name.
func (a *Actions) sendRuns(w http.ResponseWriter, r *http.Request, holds func(*WorkflowRun) bool) {
	repo, status, branch := repoOf(r), r.URL.Query().Get(keyStatus), r.URL.Query().Get("branch")
	filter := r.URL.Query().Get("created")
	from, to := createdRange(filter)
	a.mu.Lock()
	var rows []map[string]any
	for i := range a.runs {
		run := &a.runs[i]
		created := run.CreatedAt.Truncate(time.Second) // as the record states it
		if run.Repo == repo && holds(run) && run.is(status, branch) &&
			!created.Before(from) && (to.IsZero() || !created.After(to)) {
			rows = append(rows, runRecord(run))
		}
	}
	window := a.window
	a.mu.Unlock()
	if (status != "" || filter != "" || branch != "") && window > 0 && pageStart(r) >= window {
		rows = nil
	}
	send(w, map[string]any{keyTotal: len(rows), "workflow_runs": append([]map[string]any{}, paged(w, r, rows)...)})
}

// is reports whether run holds the status filter's value, a status or a
// conclusion, and ran on the branch filter's, each empty for any.
func (run *WorkflowRun) is(status, branch string) bool {
	return (status == "" || run.Status == status || run.Conclusion == status) && (branch == "" || run.HeadBranch == branch)
}

// createdRange reads the created filter in the three forms the client sends,
// ">=time", "<=time" and "time..time"
// (https://docs.github.com/en/search-github/getting-started-with-searching-on-github/understanding-the-search-syntax#query-for-dates).
// A bound it does not hold is the zero time.
func createdRange(filter string) (from, to time.Time) {
	if at, err := time.Parse(">="+time.RFC3339, filter); err == nil {
		return at, time.Time{}
	}
	if at, err := time.Parse("<="+time.RFC3339, filter); err == nil {
		return time.Time{}, at
	}
	if half := (len(filter) - len("..")) / 2; half > 0 {
		from, _ = time.Parse(time.RFC3339, filter[:half])
		to, _ = time.Parse(time.RFC3339, filter[len(filter)-half:])
	}
	return from, to
}

func runRecord(run *WorkflowRun) map[string]any {
	refs := make([]map[string]any, 0, len(run.ReferencedWorkflows))
	for _, p := range run.ReferencedWorkflows {
		refs = append(refs, map[string]any{keyPath: p})
	}
	return map[string]any{
		keyID: run.ID, keyName: run.Name, "display_title": run.DisplayTitle, keyPath: run.Path,
		"head_branch": run.HeadBranch, "head_sha": run.HeadSHA, "run_number": run.RunNumber,
		"event": run.Event, keyStatus: run.Status, keyConclusion: nullable(run.Conclusion),
		keyCreatedAt: stamp(run.CreatedAt), keyUpdatedAt: stamp(run.UpdatedAt), "run_started_at": stamp(run.StartedAt),
		"referenced_workflows": refs, "workflow_id": run.WorkflowID, keyWebURL: run.WebURL,
		"head_commit": map[string]any{"id": run.HeadSHA, "timestamp": stamp(run.CommittedAt)},
		keyRepository: map[string]any{keyID: run.RepoID, keyFullName: run.Repo},
	}
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func stamp(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.UTC().Format(time.RFC3339)
}

func (a *Actions) listJobs(w http.ResponseWriter, r *http.Request) {
	repo := repoOf(r)
	runID, err := strconv.ParseInt(r.PathValue("run_id"), 10, 64)
	all := r.URL.Query().Get("filter") == valueAll
	a.mu.Lock()
	latest := 0
	for i := range a.jobs {
		if a.jobs[i].Repo == repo && a.jobs[i].RunID == runID {
			latest = max(latest, a.jobs[i].RunAttempt)
		}
	}
	var rows []map[string]any
	for i := range a.jobs {
		j := &a.jobs[i]
		if err == nil && j.Repo == repo && j.RunID == runID && (all || j.RunAttempt == latest) {
			rows = append(rows, jobRecord(j))
		}
	}
	a.mu.Unlock()
	send(w, map[string]any{keyTotal: len(rows), "jobs": append([]map[string]any{}, paged(w, r, rows)...)})
}

func jobRecord(j *Job) map[string]any {
	steps := make([]map[string]any, 0, len(j.Steps))
	for _, s := range j.Steps {
		steps = append(steps, map[string]any{
			keyName: s.Name, keyStatus: s.Status, keyConclusion: nullable(s.Conclusion), keyNumber: s.Number,
			"started_at": stamp(s.StartedAt), "completed_at": stamp(s.CompletedAt),
		})
	}
	return map[string]any{
		keyID: j.ID, "run_id": j.RunID, "run_attempt": j.RunAttempt, keyName: j.Name, keyStatus: j.Status,
		keyConclusion: nullable(j.Conclusion), keyCreatedAt: stamp(j.CreatedAt), "started_at": stamp(j.StartedAt),
		"completed_at": stamp(j.CompletedAt), "runner_name": nullable(j.RunnerName),
		"runner_group_name": nullable(j.RunnerGroupName), "workflow_name": nullable(j.WorkflowName),
		"head_branch": nullable(j.HeadBranch), "head_sha": j.HeadSHA, keyLabels: append([]string{}, j.Labels...),
		"runner_id": j.RunnerID, "runner_group_id": j.RunnerGroupID, "steps": steps,
	}
}

func runnerRecord(x *Runner) map[string]any {
	return map[string]any{
		keyID: x.ID, keyName: x.Name, "os": x.OS, keyStatus: x.Status, "busy": x.Busy, "ephemeral": x.Ephemeral,
		"version": nullable(x.Version), "runner_group_id": x.GroupID, keyLabels: labelRecords(x.Labels),
	}
}

func labelRecords(labels []RunnerLabel) []map[string]any {
	out := make([]map[string]any, 0, len(labels))
	for _, l := range labels {
		out = append(out, map[string]any{keyID: l.ID, keyName: l.Name, keyType: l.Type})
	}
	return out
}

func (a *Actions) listRunners(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	held, ok := a.runners[scopeOf(r)]
	rows := make([]map[string]any, 0, len(held))
	for i := range held {
		rows = append(rows, runnerRecord(&held[i]))
	}
	a.mu.Unlock()
	if !ok {
		raw(w, http.StatusNotFound, notFoundBody)
		return
	}
	send(w, map[string]any{keyTotal: len(rows), "runners": append([]map[string]any{}, paged(w, r, rows)...)})
}

// withRunner runs do on the runner the route names under the lock,
// answering 404 where the fake holds none.
func (a *Actions) withRunner(w http.ResponseWriter, r *http.Request, do func(scope string, i int)) {
	id, err := strconv.ParseInt(r.PathValue("runner_id"), 10, 64)
	scope := scopeOf(r)
	a.mu.Lock()
	defer a.mu.Unlock()
	i := a.runnerAt(scope, id)
	if err != nil || i < 0 {
		raw(w, http.StatusNotFound, notFoundBody)
		return
	}
	do(scope, i)
}

func (a *Actions) readRunner(w http.ResponseWriter, r *http.Request) {
	a.withRunner(w, r, func(scope string, i int) { send(w, runnerRecord(&a.runners[scope][i])) })
}

func (a *Actions) deleteRunner(w http.ResponseWriter, r *http.Request) {
	a.withRunner(w, r, func(scope string, i int) {
		a.runners[scope] = slices.Delete(a.runners[scope], i, i+1)
		w.WriteHeader(http.StatusNoContent)
	})
}

// labelWrite answers a label route: edit's labels from the request body's
// names and the runner's labels, as GitHub's label list.
func (a *Actions) labelWrite(edit func(names []string, held []RunnerLabel) []RunnerLabel) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Labels []string `json:"labels"`
		}
		if r.Method == http.MethodPost || r.Method == http.MethodPut {
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Labels == nil {
				raw(w, http.StatusUnprocessableEntity, errorBody(http.StatusUnprocessableEntity))
				return
			}
		}
		a.withRunner(w, r, func(scope string, i int) {
			x := &a.runners[scope][i]
			x.Labels = edit(body.Labels, x.Labels)
			sendLabels(w, x.Labels)
		})
	}
}

func (a *Actions) removeLabel(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	a.withRunner(w, r, func(scope string, i int) {
		x := &a.runners[scope][i]
		at := slices.IndexFunc(x.Labels, func(l RunnerLabel) bool { return l.Name == name && l.Type == customLabel })
		if at < 0 {
			raw(w, http.StatusNotFound, notFoundBody)
			return
		}
		x.Labels = slices.Delete(x.Labels, at, at+1)
		sendLabels(w, x.Labels)
	})
}

func sendLabels(w http.ResponseWriter, labels []RunnerLabel) {
	send(w, map[string]any{keyTotal: len(labels), keyLabels: labelRecords(labels)})
}

// addLabels is held with each name it lacks added as a custom label; the
// caller holds the lock.
func (a *Actions) addLabels(names []string, held []RunnerLabel) []RunnerLabel {
	out := slices.Clone(held)
	for _, name := range names {
		if slices.ContainsFunc(out, func(l RunnerLabel) bool { return l.Name == name }) {
			continue
		}
		a.labelID++
		out = append(out, RunnerLabel{Name: name, Type: customLabel, ID: 1000 + a.labelID})
	}
	return out
}

func readOnly(held []RunnerLabel) []RunnerLabel {
	return slices.DeleteFunc(slices.Clone(held), func(l RunnerLabel) bool { return l.Type == customLabel })
}
