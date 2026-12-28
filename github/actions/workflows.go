package actions

import (
	"context"
	"fmt"
	"net/url"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// WorkflowState is whether a workflow runs.
type WorkflowState int

// The WorkflowState members, the workflow state enumeration of GitHub's
// "Get a workflow"
// (https://docs.github.com/en/rest/actions/workflows#get-a-workflow).
const (
	// WorkflowStateUnknown is the zero value: GitHub sent no state, or one
	// outside this table, which is counted and logged, so a state GitHub
	// adds fails no list.
	WorkflowStateUnknown WorkflowState = iota
	// WorkflowActive is a workflow that runs on its triggers.
	WorkflowActive
	// WorkflowDeleted is a workflow whose file was removed, kept for its
	// runs.
	WorkflowDeleted
	// WorkflowDisabledFork is a fork's workflow, which GitHub disables until
	// a person enables it.
	WorkflowDisabledFork
	// WorkflowDisabledInactivity is a scheduled workflow GitHub disabled
	// after the repository saw no activity.
	WorkflowDisabledInactivity
	// WorkflowDisabledManually is a workflow a person disabled.
	WorkflowDisabledManually
)

// String returns the member's spelling: "unknown", or GitHub's "active",
// "deleted", "disabled_fork", "disabled_inactivity" or
// "disabled_manually".
func (s WorkflowState) String() string {
	names := []string{nameUnknown, "active", "deleted", "disabled_fork", "disabled_inactivity", "disabled_manually"}
	if s < 0 || int(s) >= len(names) {
		return nameUnknown
	}
	return names[s]
}

var _ fmt.Stringer = WorkflowState(0)

// workflowState is raw as a WorkflowState, an unlisted value counted.
func workflowState(x *seam.Conn, raw string) WorkflowState {
	folded := member(raw)
	for s := WorkflowActive; s <= WorkflowDisabledManually; s++ {
		if s.String() == folded {
			return s
		}
	}
	if folded != "" {
		x.Unmapped(seam.Say("workflow state (rest)"), raw)
	}
	return WorkflowStateUnknown
}

// Workflow is one workflow of a repository.
type Workflow struct {
	// CreatedAt is when the workflow was created.
	CreatedAt time.Time
	// UpdatedAt is when the workflow last changed.
	UpdatedAt time.Time
	// DeletedAt is when the workflow's file was removed, zero where GitHub
	// sends none.
	DeletedAt time.Time
	// Name is the workflow's name.
	Name string
	// Path is the workflow's file, ".github/workflows/<file>".
	Path string
	// WebURL is the workflow file's page.
	WebURL string
	// BadgeURL is the workflow's status badge.
	BadgeURL string
	// ID is the workflow's id.
	ID int64
	// State is whether the workflow runs.
	State WorkflowState
}

type (
	wireWorkflow struct {
		CreatedAt time.Time  `json:"created_at"`
		UpdatedAt time.Time  `json:"updated_at"`
		DeletedAt *time.Time `json:"deleted_at"`
		Name      string     `json:"name"`
		Path      string     `json:"path"`
		State     string     `json:"state"`
		WebURL    string     `json:"html_url"`
		BadgeURL  string     `json:"badge_url"`
		ID        int64      `json:"id"`
	}
	wireWorkflows struct {
		Workflows  []wireWorkflow `json:"workflows"`
		TotalCount int            `json:"total_count"`
	}
)

func workflow(x *seam.Conn, w *wireWorkflow) Workflow {
	return Workflow{
		CreatedAt: w.CreatedAt, UpdatedAt: w.UpdatedAt, DeletedAt: at(w.DeletedAt),
		Name: w.Name, Path: w.Path, WebURL: w.WebURL, BadgeURL: w.BadgeURL, ID: w.ID,
		State: workflowState(x, w.State),
	}
}

// workflowCall is the call naming workflow idOrFile of repo.
func workflowCall(repo forgeapi.RepoRef, idOrFile string) (*seam.Call, error) {
	if idOrFile == "" {
		return nil, seam.Invalid(seam.Say("the call names no workflow"))
	}
	segments, err := seam.RepoSegments(repo)
	if err != nil {
		return nil, err
	}
	return &seam.Call{Segments: append(segments, idOrFile), Names: []int{len(segments)}}, nil
}

// ListWorkflows is one page of repo's workflows. [forgeapi.WithPageBound]
// and [forgeapi.WithAfter] page it, and [forgeapi.ListAll] walks it.
//
// Per forge:
//
//	GitHub   GET /repos/{owner}/{repo}/actions/workflows; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests per page
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	actions.ListWorkflows  GitHub core, estimate 1, 1 point
func ListWorkflows(ctx context.Context, c *forgeapi.Client, repo forgeapi.RepoRef, opts ...forgeapi.ListOption) (_ forgeapi.Page[Workflow], err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	segments, err := seam.RepoSegments(repo)
	if err != nil {
		return forgeapi.Page[Workflow]{}, err
	}
	return seam.List(ctx, x, opListWorkflows, &seam.Call{Segments: segments}, opts, func(_ seam.Answer, w *wireWorkflows) (seam.Rows[Workflow], error) {
		rows := make([]Workflow, 0, len(w.Workflows))
		for i := range w.Workflows {
			rows = append(rows, workflow(x, &w.Workflows[i]))
		}
		return seam.Rows[Workflow]{Items: rows, Answered: len(w.Workflows), Total: &w.TotalCount}, nil
	})
}

// ReadWorkflow is workflow idOrFile of repo, named by its id or its file
// name, "ci.yaml".
//
// Per forge:
//
//	GitHub   GET /repos/{owner}/{repo}/actions/workflows/{workflow_id}, the workflow named by its id or its file name; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	actions.ReadWorkflow  GitHub core, estimate 1, 1 point
func ReadWorkflow(ctx context.Context, c *forgeapi.Client, repo forgeapi.RepoRef, idOrFile string) (_ Workflow, err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	call, err := workflowCall(repo, idOrFile)
	if err != nil {
		return Workflow{}, err
	}
	var w wireWorkflow
	if _, err := x.Read(ctx, opReadWorkflow, call, &w); err != nil {
		return Workflow{}, err
	}
	return workflow(x, &w), nil
}

// EnableWorkflow makes workflow idOrFile of repo run on its triggers.
//
// Per forge:
//
//	GitHub   PUT /repos/{owner}/{repo}/actions/workflows/{workflow_id}/enable; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	actions.EnableWorkflow  GitHub core, estimate 1, 5 points
func EnableWorkflow(ctx context.Context, c *forgeapi.Client, repo forgeapi.RepoRef, idOrFile string) (err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	call, err := workflowCall(repo, idOrFile)
	if err != nil {
		return err
	}
	_, err = x.Write(ctx, opEnableWorkflow, call, nil)
	return err
}

// DisableWorkflow stops workflow idOrFile of repo running on its
// triggers, [WorkflowDisabledManually].
//
// Per forge:
//
//	GitHub   PUT /repos/{owner}/{repo}/actions/workflows/{workflow_id}/disable; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	actions.DisableWorkflow  GitHub core, estimate 1, 5 points
func DisableWorkflow(ctx context.Context, c *forgeapi.Client, repo forgeapi.RepoRef, idOrFile string) (err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	call, err := workflowCall(repo, idOrFile)
	if err != nil {
		return err
	}
	_, err = x.Write(ctx, opDisableWorkflow, call, nil)
	return err
}

// maxDispatchInputs is the most inputs one dispatch takes: the body's
// inputs has "maxProperties": 25
// (https://docs.github.com/en/rest/actions/workflows#create-a-workflow-dispatch-event).
const maxDispatchInputs = 25

// Dispatch is the run [DispatchWorkflow] asks for; a nil one is refused
// [forgeapi.CodeRequestInvalid] before any request.
type Dispatch struct {
	// Inputs are the workflow_dispatch inputs by name, at most 25; one the
	// workflow does not declare is refused by GitHub, and nil sends the
	// workflow's defaults.
	Inputs map[string]string
	// Ref is the branch or tag the run runs on; empty is refused
	// [forgeapi.CodeRequestInvalid] before any request.
	Ref string
}

// Dispatched is the run a dispatch started, as github.com names it; GHES
// names none, so both members are zero there.
type Dispatched struct {
	// WebURL is the run's page.
	WebURL string
	// RunID is the run's id.
	RunID int64
}

// DispatchWorkflow starts a run of workflow idOrFile of repo, which must
// declare the workflow_dispatch trigger. On github.com it answers the run
// GitHub started; GHES answers no run, so Dispatched is zero there.
//
// Per forge:
//
//	GitHub   POST /repos/{owner}/{repo}/actions/workflows/{workflow_id}/dispatches, asking github.com for the run it starts (return_run_details), which no GHES release takes; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	actions.DispatchWorkflow  GitHub core, estimate 1, 5 points
func DispatchWorkflow(ctx context.Context, c *forgeapi.Client, repo forgeapi.RepoRef, idOrFile string, d *Dispatch) (_ Dispatched, err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	switch {
	case d == nil:
		return Dispatched{}, seam.Invalid(seam.Say("the call names no dispatch"))
	case d.Ref == "":
		return Dispatched{}, seam.Invalid(seam.Say("the dispatch names no ref"))
	case len(d.Inputs) > maxDispatchInputs:
		return Dispatched{}, seam.Invalid(seam.Say("the dispatch names more than 25 inputs, GitHub's most"))
	}
	call, err := workflowCall(repo, idOrFile)
	if err != nil {
		return Dispatched{}, err
	}
	body := map[string]any{"ref": d.Ref}
	if d.Inputs != nil {
		body["inputs"] = d.Inputs
	}
	if !x.Hosted() {
		call.Body = body
		_, err := x.Write(ctx, opDispatchWorkflow, call, nil)
		return Dispatched{}, err
	}
	body["return_run_details"] = true
	call.Body = body
	var w struct {
		WebURL string `json:"html_url"`
		RunID  int64  `json:"workflow_run_id"`
	}
	if _, err := x.Write(ctx, opDispatchWorkflow, call, &w); err != nil {
		return Dispatched{}, err
	}
	return Dispatched{WebURL: w.WebURL, RunID: w.RunID}, nil
}

// Usage is a workflow's billable time in the current billing cycle.
type Usage struct {
	// Billable is the time by GitHub-hosted runner operating system, keyed
	// by GitHub's spelling ("UBUNTU", "MACOS", "WINDOWS"), an open set
	// GitHub may grow; compare the keys yourself. It is the time the jobs
	// ran, without the macOS and Windows multipliers.
	Billable map[string]time.Duration
}

// WorkflowUsage is workflow idOrFile of repo's billable time in the current
// billing cycle. github.com alone serves it, and GitHub is closing the
// route down for accounts on its newer billing platform
// (https://github.blog/changelog/2025-02-02-actions-get-workflow-usage-and-get-workflow-run-usage-endpoints-closing-down/);
// on GHES it is refused [forgeapi.CodeCapabilityUnsupported] before any
// request.
//
// Per forge:
//
//	GitHub   GET /repos/{owner}/{repo}/actions/workflows/{workflow_id}/timing, on github.com alone: no GHES release lists the route; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	actions.WorkflowUsage  GitHub core, estimate 1, 1 point
func WorkflowUsage(ctx context.Context, c *forgeapi.Client, repo forgeapi.RepoRef, idOrFile string) (_ Usage, err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	call, err := workflowCall(repo, idOrFile)
	if err != nil {
		return Usage{}, err
	}
	var w struct {
		Billable map[string]struct {
			TotalMS int64 `json:"total_ms"`
		} `json:"billable"`
	}
	if _, err := x.Read(ctx, opWorkflowUsage, call, &w); err != nil {
		return Usage{}, err
	}
	u := Usage{Billable: make(map[string]time.Duration, len(w.Billable))}
	for system, figure := range w.Billable {
		u.Billable[system] = time.Duration(figure.TotalMS) * time.Millisecond
	}
	return u, nil
}

// runStatuses is each run state's GitHub status filter values: the state's
// native values, each in the state its rows decode to, in the order a run goes
// through them
// (https://docs.github.com/en/rest/actions/workflow-runs#list-workflow-runs-for-a-workflow).
var runStatuses = map[forgeapi.RunState][]string{
	forgeapi.RunQueued:     {requested, pending, queued},
	forgeapi.RunInProgress: {inProgress},
	forgeapi.RunWaiting:    {actionRequired, waiting},
	forgeapi.RunCompleted:  {completed},
}

// ListWorkflowRuns is one page of the runs of workflow idOrFile of repo; it
// refuses [forgeapi.WithSince] with [forgeapi.CodeListSinceInvalid]. Under
// [forgeapi.WithRunState] it answers that state's runs with no Total, a completed
// list without the runs held for a fork's approval, and marks a walk GitHub's
// 1,000-run window stopped [forgeapi.PartialResultWindow]. A state GitHub spells
// several ways answers the union as [ListQueuedRuns] does and refuses a nonempty
// cursor [forgeapi.ValidateCursor] passes with [forgeapi.CodeRequestInvalid].
//
// Per forge:
//
//	GitHub   GET /repos/{owner}/{repo}/actions/workflows/{workflow_id}/runs, status sent as each GitHub status WithRunState's state holds: one walk where it holds one, and where it holds several (requested, pending, queued; action_required, waiting) one walk per status, every page after the first with created<=<the oldest second served>, each to its end, the union answered as one page; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests per page
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	actions.ListWorkflowRuns  GitHub core, estimate 1, 1 point
func ListWorkflowRuns(ctx context.Context, c *forgeapi.Client, repo forgeapi.RepoRef, idOrFile string, opts ...forgeapi.ListOption) (_ forgeapi.Page[forgeapi.Run], err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	call, err := workflowCall(repo, idOrFile)
	if err != nil {
		return forgeapi.Page[forgeapi.Run]{}, err
	}
	listing, err := seam.Resolve(opts)
	if err != nil {
		return forgeapi.Page[forgeapi.Run]{}, err
	}
	statuses := runStatuses[listing.State]
	if listing.StateSet && len(statuses) > 1 {
		return stagedRuns(ctx, x, call, &listing, statuses)
	}
	call.Runs = true
	if listing.StateSet {
		call.Query = url.Values{"status": statuses}
	}
	return seam.List(ctx, x, opListWorkflowRuns, call, opts, func(_ seam.Answer, w *seam.GitHubRuns) (seam.Rows[forgeapi.Run], error) {
		rows := make([]forgeapi.Run, 0, len(w.WorkflowRuns))
		for i := range w.WorkflowRuns {
			if run := x.DecodeGitHubRun(&w.WorkflowRuns[i]); !listing.StateSet || run.State == listing.State {
				rows = append(rows, run)
			}
		}
		got := seam.Rows[forgeapi.Run]{Items: rows, Answered: len(w.WorkflowRuns)}
		if listing.StateSet {
			got.Window = &w.TotalCount
		} else {
			got.Total = &w.TotalCount
		}
		return got, nil
	})
}

// stagedRuns is the one page of the runs call names in listing's state, a
// state spelled as several statuses.
func stagedRuns(ctx context.Context, x *seam.Conn, call *seam.Call, listing *seam.Listing, statuses []string) (forgeapi.Page[forgeapi.Run], error) {
	if listing.After != "" {
		return forgeapi.Page[forgeapi.Run]{}, seam.Invalid(seam.Say("a run state GitHub spells several ways answers one page, which no continuation resumes"))
	}
	u := union{keep: func(s forgeapi.RunState) bool { return s == listing.State }}
	src := runSource{segments: call.Segments, bound: listing.PageBound, workflow: true}
	if err := u.walkEach(ctx, x, &src, statuses); err != nil {
		return forgeapi.Page[forgeapi.Run]{}, err
	}
	kept := u.kept()
	rows := make([]forgeapi.Run, 0, len(kept))
	for i := range kept {
		rows = append(rows, kept[i].Run)
	}
	return forgeapi.Page[forgeapi.Run]{Items: rows, Partial: u.partial(x)}, nil
}
