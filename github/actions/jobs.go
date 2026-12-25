package actions

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// JobStatus is where a job or one of its steps stands.
type JobStatus int

// The JobStatus members, the job status enumeration of GitHub's "List jobs
// for a workflow run"
// (https://docs.github.com/en/rest/actions/workflow-jobs#list-jobs-for-a-workflow-run).
const (
	// JobUnknown is the zero value: GitHub sent no status, or one outside
	// this table, which is counted and logged.
	JobUnknown JobStatus = iota
	// JobQueued is a job waiting for a runner.
	JobQueued
	// JobInProgress is a job a runner is running.
	JobInProgress
	// JobCompleted is a job that finished; its Conclusion is its result.
	JobCompleted
	// JobWaiting is a job held on its environment's protection rules.
	JobWaiting
	// JobRequested is a job GitHub has been asked to run and not queued yet.
	JobRequested
	// JobPending is a job waiting on a concurrency group.
	JobPending
)

// String returns the member's spelling: "unknown", "queued",
// "in_progress", "completed", "waiting", "requested" or "pending".
func (s JobStatus) String() string {
	names := []string{nameUnknown, queued, inProgress, completed, waiting, requested, pending}
	if s < 0 || int(s) >= len(names) {
		return nameUnknown
	}
	return names[s]
}

var _ fmt.Stringer = JobStatus(0)

// The spellings more than one table here shares.
const (
	nameUnknown = "unknown"
	queued      = "queued"
	requested   = "requested"
	pending     = "pending"
	inProgress  = "in_progress"
	waiting     = "waiting"
	completed   = "completed"
	// actionRequired is a run's conclusion while a fork's run waits for
	// approval, and a job's result that needs a person.
	actionRequired = "action_required"
)

var jobStatuses = map[string]JobStatus{
	queued: JobQueued, inProgress: JobInProgress, completed: JobCompleted,
	waiting: JobWaiting, requested: JobRequested, pending: JobPending,
}

// jobConclusions maps a job's or a step's conclusion, totally over the job
// conclusion enumeration GitHub lists: action_required is a result that
// needs a person, so it reads failing.
var jobConclusions = map[string]forgeapi.CheckState{
	"success":      forgeapi.CheckPassing,
	"failure":      forgeapi.CheckFailing,
	"timed_out":    forgeapi.CheckFailing,
	actionRequired: forgeapi.CheckFailing,
	"neutral":      forgeapi.CheckNeutral,
	"skipped":      forgeapi.CheckSkipped,
	"cancelled":    forgeapi.CheckCancelled,
}

// Attempts is which of a run's attempts [ListJobs] lists the jobs of.
type Attempts int

// The Attempts members.
const (
	// AttemptsUnknown is the zero value, which names no choice and is
	// refused [forgeapi.CodeRequestInvalid] before any request.
	AttemptsUnknown Attempts = iota
	// AttemptsLatest is the jobs of the run's latest attempt, GitHub's
	// filter=latest.
	AttemptsLatest
	// AttemptsAll is the jobs of every attempt, earlier runs of a re-run
	// included, GitHub's filter=all.
	AttemptsAll
)

// String returns the member's spelling: "unknown", "latest" or "all".
func (a Attempts) String() string {
	switch a {
	case AttemptsLatest:
		return "latest"
	case AttemptsAll:
		return spellAll
	case AttemptsUnknown:
	}
	return nameUnknown
}

var _ fmt.Stringer = Attempts(0)

// Job is one job of a workflow run.
type Job struct {
	// CreatedAt is when the job was created.
	CreatedAt time.Time
	// StartedAt is when the job started.
	StartedAt time.Time
	// CompletedAt is when the job finished, zero until it has.
	CompletedAt time.Time
	// Name is the job's name.
	Name string
	// RunnerName is the runner's name, empty until one takes the job.
	RunnerName string
	// RunnerGroupName is the runner's group's name, empty until a runner
	// takes the job.
	RunnerGroupName string
	// WorkflowName is the name of the workflow the run ran.
	WorkflowName string
	// HeadBranch is the branch the run ran for.
	HeadBranch string
	// HeadSHA is the commit the run ran on.
	HeadSHA string
	// WebURL is the job's page.
	WebURL string
	// Labels are the runner labels the job asks for.
	Labels []string
	// Steps are the job's steps in the order GitHub numbers them.
	Steps []Step
	// ID is the job's id.
	ID int64
	// RunID is the id of the run the job belongs to.
	RunID int64
	// RunnerID is the runner's id, 0 until one takes the job.
	RunnerID int64
	// RunnerGroupID is the runner's group's id, 0 until a runner takes the
	// job.
	RunnerGroupID int64
	// RunAttempt is the attempt of the run the job belongs to, 0 where
	// GitHub sends none.
	RunAttempt int
	// Status is where the job stands.
	Status JobStatus
	// Conclusion is the job's result, [forgeapi.CheckUnknown] until it
	// completes.
	Conclusion forgeapi.CheckState
}

// Step is one step of a job.
type Step struct {
	// StartedAt is when the step started, zero until it has.
	StartedAt time.Time
	// CompletedAt is when the step finished, zero until it has.
	CompletedAt time.Time
	// Name is the step's name.
	Name string
	// Number is the step's place in the job, as GitHub numbers it.
	Number int
	// Status is where the step stands: queued, in progress or completed.
	Status JobStatus
	// Conclusion is the step's result, [forgeapi.CheckUnknown] until it
	// completes.
	Conclusion forgeapi.CheckState
}

// The job list's wire shapes.
type (
	wireJobs struct {
		Jobs       []wireJob `json:"jobs"`
		TotalCount int       `json:"total_count"`
	}
	wireJob struct {
		CreatedAt       time.Time  `json:"created_at"`
		StartedAt       time.Time  `json:"started_at"`
		CompletedAt     *time.Time `json:"completed_at"`
		Name            string     `json:"name"`
		Status          string     `json:"status"`
		Conclusion      string     `json:"conclusion"`
		RunnerName      string     `json:"runner_name"`
		RunnerGroupName string     `json:"runner_group_name"`
		WorkflowName    string     `json:"workflow_name"`
		HeadBranch      string     `json:"head_branch"`
		HeadSHA         string     `json:"head_sha"`
		WebURL          string     `json:"html_url"`
		Labels          []string   `json:"labels"`
		Steps           []wireStep `json:"steps"`
		ID              int64      `json:"id"`
		RunID           int64      `json:"run_id"`
		RunnerID        int64      `json:"runner_id"`
		RunnerGroupID   int64      `json:"runner_group_id"`
		RunAttempt      int        `json:"run_attempt"`
	}
	wireStep struct {
		StartedAt   *time.Time `json:"started_at"`
		CompletedAt *time.Time `json:"completed_at"`
		Name        string     `json:"name"`
		Status      string     `json:"status"`
		Conclusion  string     `json:"conclusion"`
		Number      int        `json:"number"`
	}
)

// ListJobs is one page of the jobs of run runID of repo, of the attempts
// attempts names. [forgeapi.WithPageBound] and [forgeapi.WithAfter] page it,
// and [forgeapi.ListAll] walks it.
//
// Per forge:
//
//	GitHub   GET /repos/{owner}/{repo}/actions/runs/{run_id}/jobs, filter=latest or filter=all; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests per page
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Attempt.Variant] names:
//
//	actions.ListJobs  GitHub core, estimate 1, 1 point
func ListJobs(ctx context.Context, c *forgeapi.Client, repo forgeapi.RepoRef, runID int64, attempts Attempts, opts ...forgeapi.ListOption) (_ forgeapi.Page[Job], err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	if attempts != AttemptsLatest && attempts != AttemptsAll {
		return forgeapi.Page[Job]{}, seam.Invalid(seam.Say("name the attempts to list: AttemptsLatest or AttemptsAll"))
	}
	segments, err := seam.RepoSegments(repo)
	if err != nil {
		return forgeapi.Page[Job]{}, err
	}
	run, err := seam.ID(runID)
	if err != nil {
		return forgeapi.Page[Job]{}, err
	}
	call := &seam.Call{Segments: append(segments, run), Query: url.Values{"filter": {attempts.String()}}}
	return seam.List(ctx, x, opListJobs, call, opts, func(_ seam.Answer, w *wireJobs) (seam.Rows[Job], error) {
		rows := make([]Job, 0, len(w.Jobs))
		for i := range w.Jobs {
			rows = append(rows, job(x, &w.Jobs[i]))
		}
		return seam.Rows[Job]{Items: rows, Answered: len(w.Jobs), Total: &w.TotalCount}, nil
	})
}

func job(x *seam.Conn, w *wireJob) Job {
	j := Job{
		CreatedAt: w.CreatedAt, StartedAt: w.StartedAt, CompletedAt: at(w.CompletedAt),
		Name: w.Name, RunnerName: w.RunnerName, RunnerGroupName: w.RunnerGroupName, WorkflowName: w.WorkflowName,
		HeadBranch: w.HeadBranch, HeadSHA: w.HeadSHA, WebURL: w.WebURL, Labels: w.Labels,
		ID: w.ID, RunID: w.RunID, RunnerID: w.RunnerID, RunnerGroupID: w.RunnerGroupID, RunAttempt: w.RunAttempt,
		Status:     status(x, seam.Say("job status (rest)"), w.Status),
		Conclusion: conclusion(x, seam.Say("job conclusion (rest)"), w.Conclusion),
	}
	for i := range w.Steps {
		s := &w.Steps[i]
		j.Steps = append(j.Steps, Step{
			StartedAt: at(s.StartedAt), CompletedAt: at(s.CompletedAt), Name: s.Name, Number: s.Number,
			Status:     status(x, seam.Say("job step status (rest)"), s.Status),
			Conclusion: conclusion(x, seam.Say("job step conclusion (rest)"), s.Conclusion),
		})
	}
	return j
}

// at is a null-or-time member, zero where GitHub sent null.
func at(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return *t
}

// status maps one status read in field; a value outside the table is
// counted, an absent one is unknown with nothing to count.
func status(x *seam.Conn, field seam.Words, raw string) JobStatus {
	if s, ok := jobStatuses[member(raw)]; ok {
		return s
	}
	if member(raw) != "" {
		x.Unmapped(field, raw)
	}
	return JobUnknown
}

// conclusion is [status] for a conclusion, null until the job or step
// completes.
func conclusion(x *seam.Conn, field seam.Words, raw string) forgeapi.CheckState {
	if s, ok := jobConclusions[member(raw)]; ok {
		return s
	}
	if member(raw) != "" {
		x.Unmapped(field, raw)
	}
	return forgeapi.CheckUnknown
}

// member folds an enumeration value onto the spelling the tables are keyed
// on. A member is an ASCII name, so only ASCII case folds: a value outside
// ASCII matches no member.
func member(raw string) string { return seam.FoldASCII(strings.TrimSpace(raw)) }
