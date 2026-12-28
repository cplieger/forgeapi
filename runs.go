package forgeapi

import (
	"context"
	"fmt"
	"math"
	"path"
	"strings"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// RunRef identifies one CI run within its repository.
type RunRef struct {
	// ID is the identifier the product's own run routes take. A re-run keeps
	// it on the products that count re-runs as attempts of one run.
	ID int64
	// Number is the run's place in the repository's own sequence, never
	// negative, and zero where the product sends none.
	Number int64
}

// RunState is where one CI run stands. A completed run's result is its
// [Run.Conclusion].
type RunState int

// The RunState members.
const (
	// RunUnknown is the zero value: the product sent no status, or one
	// outside its mapping table, which is counted and logged.
	RunUnknown RunState = iota
	// RunQueued is a run that has not started.
	RunQueued
	// RunInProgress is a run that has started and not finished.
	RunInProgress
	// RunWaiting is a run held until a person or a protection rule lets it
	// go on; [Run.WaitingOn] says on what.
	RunWaiting
	// RunCompleted is a run that finished, whatever its result.
	RunCompleted
)

// String returns the member's spelling: "unknown", "queued", "in_progress",
// "waiting" or "completed".
func (s RunState) String() string {
	return nameOf([]string{nameUnknown, memberQueued, memberInProgress, memberWaiting, memberCompleted}, s)
}

var _ fmt.Stringer = RunState(0)

// CheckState is the result a finished run or job reports, and the state of
// one check on a commit and of their fold ([CommitChecks]).
type CheckState int

// The CheckState members.
const (
	// CheckUnknown is the zero value: no result was read, because the run has
	// not finished, no check reported, or the product sent a result outside
	// its mapping table, which is counted and logged.
	CheckUnknown CheckState = iota
	// CheckPassing is a success.
	CheckPassing
	// CheckFailing is a result that needs attention: a failure, a timeout or
	// a startup failure.
	CheckFailing
	// CheckNeutral is a result that neither passed nor failed and is neither
	// cancelled nor skipped: GitHub's neutral and stale, Gitea's warning, a
	// GitLab manual job not played.
	CheckNeutral
	// CheckPending is a check that has not finished: queued, running or
	// waiting. A run's [Run.Conclusion] never holds it.
	CheckPending
	// CheckCancelled is a run or a check stopped before it finished.
	CheckCancelled
	// CheckSkipped is a run or a check the forge decided not to run.
	CheckSkipped
)

// String returns the member's spelling: "unknown", "passing", "failing",
// "neutral", "pending", "cancelled" or "skipped".
func (c CheckState) String() string {
	return nameOf([]string{nameUnknown, "passing", "failing", memberNeutral, memberPending, memberCancelled, memberSkipped}, c)
}

var _ fmt.Stringer = CheckState(0)

// WaitReason is what a [RunWaiting] run waits on.
type WaitReason int

// The WaitReason members.
const (
	// WaitUnknown is the zero value, which every run not in [RunWaiting]
	// holds.
	WaitUnknown WaitReason = iota
	// WaitApproval is a deployment waiting on its environment's protection
	// rules, a required reviewer or a wait timer among them; under
	// [WithWaitReasons] one a timer alone holds is WaitTimer.
	WaitApproval
	// WaitForkApproval is a run from a fork waiting for a maintainer to
	// approve it.
	WaitForkApproval
	// WaitManualJob is a GitLab pipeline held on a manual job someone must
	// play.
	WaitManualJob
	// WaitTimer is a deployment that waits for its environment's timer to run
	// out and for nobody. A list reads it only under [WithWaitReasons].
	WaitTimer
)

// String returns the member's spelling: "unknown", "approval",
// "fork_approval", "manual_job" or "timer".
func (w WaitReason) String() string {
	return nameOf([]string{nameUnknown, "approval", "fork_approval", "manual_job", "timer"}, w)
}

var _ fmt.Stringer = WaitReason(0)

// RunTrigger is what started one CI run.
type RunTrigger int

// The RunTrigger members.
const (
	// TriggerUnknown is the zero value: the product sent no trigger, or one
	// outside its mapping table, which is counted and logged.
	TriggerUnknown RunTrigger = iota
	// TriggerPush is a push of a branch or a tag.
	TriggerPush
	// TriggerPullRequest is an event on a pull request.
	TriggerPullRequest
	// TriggerSchedule is the product's own schedule.
	TriggerSchedule
	// TriggerManual is a run started on demand, through the product's pages
	// or its API.
	TriggerManual
	// TriggerOther is a trigger the product names that no other member
	// describes. It is a mapped member, so it is never counted as unknown.
	TriggerOther
	// TriggerMergeQueue is a merge queue's run for the pull requests it
	// holds.
	TriggerMergeQueue
)

// String returns the member's spelling: "unknown", "push", "pull_request",
// "schedule", "manual", "other" or "merge_queue".
func (r RunTrigger) String() string {
	return nameOf([]string{nameUnknown, memberPush, memberPull, memberSchedule, memberManual, memberOther, "merge_queue"}, r)
}

var _ fmt.Stringer = RunTrigger(0)

// Run is one CI run of one repository: a GitHub Actions workflow run, a
// GitLab pipeline, a Gitea or Forgejo Actions run.
type Run struct {
	// Ref identifies the run within Repo.
	Ref RunRef
	// Repo is the repository the run belongs to.
	Repo RepoRef
	// Name is the name of the workflow the run ran, as the run reports it.
	// It is no identity, since a workflow can be renamed: [Run.WorkflowPath]
	// is.
	Name string
	// Title is the run's display title: the run-name the workflow sets
	// (https://docs.github.com/en/actions/reference/workflows-and-actions/workflow-syntax#run-name),
	// which may differ on every run, or where it sets none GitHub's
	// event-specific text, such as the commit message.
	Title string
	// WorkflowPath identifies the workflow definition the run ran, the same
	// on every run of it: its path in the repository, such as
	// .github/workflows/ci.yaml, or dynamic/<name> for a workflow GitHub
	// defines itself. It is empty where the product names no definition.
	WorkflowPath string
	// Branch is the branch the run ran for, as the product spells the ref.
	Branch string
	// HeadSHA is the commit the run ran on.
	HeadSHA string
	// WebURL is the run's page on the instance.
	WebURL string
	// CreatedAt is when the run was created.
	CreatedAt time.Time
	// StartedAt is when the run's current attempt started, zero where the
	// product sends none.
	StartedAt time.Time
	// UpdatedAt is when the run last changed.
	UpdatedAt time.Time
	// FinishedAt is when the run finished, zero until it has and where the
	// product sends none.
	FinishedAt time.Time
	// CommittedAt is when the commit the run ran on was committed, zero
	// where the product sends none.
	CommittedAt time.Time
	// Duration is how long the run ran, zero where the product sends none.
	Duration time.Duration
	// QueuedDuration is how long the run waited to start; only GitLab sends
	// it.
	QueuedDuration time.Duration
	// State is where the run stands.
	State RunState
	// Conclusion is the run's result, read only where State is
	// [RunCompleted]; every other run holds [CheckUnknown].
	Conclusion CheckState
	// WaitingOn is what the run waits on, read only where State is
	// [RunWaiting]; every other run holds [WaitUnknown].
	WaitingOn WaitReason
	// Trigger is what started the run, mapped from the product's own
	// vocabulary.
	Trigger RunTrigger
}

// WithRunState holds a run list to the runs in state s, one of [RunQueued],
// [RunInProgress], [RunWaiting] and [RunCompleted]; another value is refused
// with [CodeRequestInvalid]. A run list that takes it, such as
// [Client.ListRuns], names how each forge applies it; every other list refuses
// the option with [CodeRequestInvalid].
//
// Default: every state.
func WithRunState(s RunState) ListOption {
	return listOptionFunc(func(ls *transport.ListSettings) {
		ls.RunState = transport.RunState(s)
		ls.RunStateSet = true
	})
}

// WithSince holds a run list to the runs created at or after the start of
// t's UTC second. A run list that takes it, such as [Client.ListRuns], names
// how each forge applies it and what it refuses; every other list refuses the
// option with [CodeListSinceInvalid].
//
// Default: no bound.
func WithSince(t time.Time) ListOption {
	return listOptionFunc(func(ls *transport.ListSettings) {
		ls.Since = t.UTC().Truncate(time.Second)
		ls.SinceSet = true
	})
}

// WithBranch holds [Client.ListRuns] to the runs whose [Run.Branch] is name. On
// GitHub that includes a run for a pull request from a fork whose branch has
// the same name, and on GitLab a pipeline of a tag of that name; Gitea and
// Forgejo answer the branch's runs alone. A name
// [ValidateRef] refuses is refused with its code; every other list refuses the
// option with [CodeRequestInvalid].
//
// Default: every branch.
func WithBranch(name string) ListOption {
	return listOptionFunc(func(ls *transport.ListSettings) {
		ls.Branch, ls.BranchSet = name, true
	})
}

// WithWorkflow holds [Client.ListRuns] to the runs of the workflow file, named
// as [Run.WorkflowPath] names it or by its file name alone. A name that ends
// in neither .yml nor .yaml, or that lies in no folder forges read workflows
// from, is refused with [CodeRequestInvalid], the dynamic/ path of a run
// GitHub makes itself among them, as the option is on
// GitLab, which has no workflows, and on every other list. For a file it has
// no workflow of, GitHub answers [CodeRepoOrPRNotVisible], as for a repository
// the credential cannot see, and Gitea and Forgejo answer no run.
//
// Default: every workflow.
func WithWorkflow(file string) ListOption {
	switch dir, name := path.Split(file); dir {
	case ".github/workflows/", ".gitea/workflows/", ".forgejo/workflows/":
		file = name
	}
	return listOptionFunc(func(ls *transport.ListSettings) {
		ls.Workflow, ls.WorkflowSet = file, true
	})
}

// WithWaitReasons sets whether [Client.ListRuns] asks what each run held on an
// environment's protection rules waits for, one more request for each such run
// on GitHub, so [WaitTimer] is told from [WaitApproval]. A run whose own
// request is refused stays [WaitApproval]. No other forge needs it, and every
// other list refuses it with [CodeRequestInvalid].
//
// Default: false.
func WithWaitReasons(read bool) ListOption {
	return listOptionFunc(func(ls *transport.ListSettings) {
		ls.WaitReasons, ls.WaitReasonsSet = read, true
	})
}

// checkRunFilters refuses a run state outside [WithRunState]'s, a since bound
// of the zero time, and a branch or workflow no request may carry.
func checkRunFilters(s *transport.ListSettings) error {
	switch {
	case s.RunStateSet && (s.RunState < transport.RunQueued || s.RunState > transport.RunCompleted):
		return localError(CodeRequestInvalid, "run state is none of queued, in progress, waiting or completed")
	case s.SinceSet && s.Since.IsZero():
		return localError(CodeListSinceInvalid, "since bound is the zero time")
	case s.UpdatedSinceSet && s.UpdatedSince.IsZero():
		return localError(CodeListSinceInvalid, "the time of the last update is the zero time")
	case s.WorkflowSet && (!githubWorkflowFile(s.Workflow) || strings.Contains(s.Workflow, "/") || transport.CheckFilePath(s.Workflow) != nil):
		return localError(CodeRequestInvalid, "the workflow names no .yml or .yaml file of a workflow folder")
	case s.BranchSet:
		return ValidateRef(s.Branch)
	}
	return nil
}

// takesNoRunFilter refuses a run filter on list, a list of something
// other than runs.
func takesNoRunFilter(set *transport.ListSettings, list string) error {
	switch {
	case set.RunStateSet:
		return localError(CodeRequestInvalid, list+" lists no runs and takes no WithRunState")
	case set.SinceSet:
		return localError(CodeListSinceInvalid, list+" lists no runs and takes no WithSince")
	}
	return takesNoRunPlace(set, list)
}

// takesNoRunPlace refuses a branch, a workflow and the wait reasons on list,
// which only [Client.ListRuns] takes.
func takesNoRunPlace(set *transport.ListSettings, list string) error {
	switch {
	case set.BranchSet:
		return localError(CodeRequestInvalid, list+" takes no WithBranch")
	case set.WorkflowSet:
		return localError(CodeRequestInvalid, list+" takes no WithWorkflow")
	case set.WaitReasonsSet:
		return localError(CodeRequestInvalid, list+" takes no WithWaitReasons")
	}
	return nil
}

// runListing resolves one run list's options: an owner scope, a visibility,
// a state and labels refused before any request.
func runListing(set *transport.ListSettings, list string) error {
	switch {
	case set.OwnerSet:
		return localError(CodeRequestInvalid, list+" lists one repository's runs and takes no WithOwner")
	case set.VisibilitySet:
		return localError(CodeRequestInvalid, list+" takes no WithVisibility")
	}
	return takesNoItemFilter(set, list)
}

// checkRunRef refuses a run id no forge assigns.
func checkRunRef(run RunRef) error {
	if run.ID <= 0 {
		return localError(CodeRepoRefInvalid, "the run id is not positive")
	}
	return nil
}

// runAnswers reports whether a decoded run answers a list held to set's state,
// branch, workflow and since bound.
func runAnswers(set *transport.ListSettings, run *Run) bool {
	return runSelected(set, run) && (!set.SinceSet || !run.CreatedAt.Before(set.Since))
}

// runSelected is runAnswers without the since bound. A forge that does not know
// one of the filters answers every run, so each row is held to them here too.
func runSelected(set *transport.ListSettings, run *Run) bool {
	return (!set.RunStateSet || run.State == RunState(set.RunState)) &&
		(!set.BranchSet || run.Branch == set.Branch) &&
		(!set.WorkflowSet || path.Base(run.WorkflowPath) == set.Workflow)
}

// runCursorPrefix opens the continuation of a run list that walks its
// forge's pages newest id first.
const runCursorPrefix = "r"

// runWalk is where a run list walking its forge's pages newest id first
// stands: the page it reads, the rows the pages before it were served, the
// limit every page is sent at (zero where the forge takes the page bound as
// it is, or no page has fixed it yet), and the lowest run id the walk
// answered, zero before any. A row whose id is not below it is one the walk
// answered already, pushed down a page by a newer run, or one newer than the
// walk, so it is never answered.
type runWalk struct {
	call   transport.PageCall
	page   int
	served int
	limit  int
	below  int64
}

// runWalkAt is the walk c continues, a new one where c is empty, refusing a
// position no walk mints: a lowest id before any row was served, rows on
// page 1, and a later page that followed only empty ones unless passEmpty,
// a walk that goes on past an empty page naming its next (GitLab's).
func runWalkAt(call transport.PageCall, c Cursor, passEmpty bool) (runWalk, error) {
	if c == "" {
		return runWalk{call: call, page: 1}, nil
	}
	if err := ValidateCursor(c); err != nil {
		return runWalk{}, err
	}
	p, err := call.ResumeWide(transport.Cursor(c), runCursorPrefix, 4)
	if err != nil {
		return runWalk{}, err
	}
	page, served, limit, below := p[0], p[1], p[2], p[3]
	if page < 1 || page > transport.MaxPosition || served < 0 || served > transport.MaxPosition || limit < 0 || limit > math.MaxInt32 || below < 0 {
		return runWalk{}, transport.Local(CodeCursorInvalid, "continuation names no page of a run walk")
	}
	w := runWalk{call: call, page: int(page), served: int(served), limit: int(limit), below: below}
	if !w.minted(passEmpty) {
		return runWalk{}, transport.Local(CodeCursorInvalid, "continuation names no page of a run walk")
	}
	return w, nil
}

// minted reports whether a walk can have minted w's position. A later page
// with nothing served comes only from a walk that goes on past an empty
// page (passEmpty: GitLab names a next page after an empty one).
func (w *runWalk) minted(passEmpty bool) bool {
	switch {
	case w.page == 1:
		return w.served == 0 && w.below == 0
	case w.served == 0:
		return w.below == 0 && passEmpty
	}
	return true
}

// here is the continuation naming the page the walk stands at.
func (w *runWalk) here() Cursor {
	return Cursor(w.call.MintWide(runCursorPrefix, int64(w.page), int64(w.served), int64(w.limit), w.below))
}

// keep answers the runs of one page the walk answers under set, and moves
// the walk's lowest answered id past them.
func (w *runWalk) keep(set *transport.ListSettings, runs []Run) []Run {
	out := make([]Run, 0, len(runs))
	for i := range runs {
		if (w.below > 0 && runs[i].Ref.ID >= w.below) || !runAnswers(set, &runs[i]) {
			continue
		}
		out = append(out, runs[i])
		if w.below == 0 || runs[i].Ref.ID < w.below {
			w.below = runs[i].Ref.ID
		}
	}
	return out
}

// after is the continuation of the page after this one, which served rows
// more; the caller decides whether there is one.
func (w *runWalk) after(rows int) Cursor {
	next := runWalk{call: w.call, page: w.page + 1, served: w.served + rows, limit: w.limit, below: w.below}
	return next.here()
}

// ListRuns lists one page of repo's runs, every commit's. Under
// [WithRunState] it answers only the runs in that state, a run the walk
// meets twice answered once; under [WithSince] only the runs created at or
// after the bound, the walk ending once no later page can hold one, a bound
// in the zero time's own second refused [CodeListSinceInvalid] and a run row
// with no creation time [CodeRunUndated] ([FieldRunCreatedAt]). [WithOwner],
// [WithVisibility], [WithState] and [WithLabels] are refused before any request.
//
// Per forge:
//
//	GitHub   GET /repos/{owner}/{repo}/actions/runs with the page bound as its page size; under WithRunState the state's one status value, or for a state GitHub spells several ways (requested, pending and queued; action_required and waiting) one walk per value, each page after its first asking for created up to the oldest second served, or for the next page number inside a second that fills a page, so each walk goes to its end past the 1,000 runs GitHub serves for one filter, but for a second that holds more, the union answered as one page, which takes no continuation, a nonempty one that ValidateCursor passes refused request_invalid even under a zero page budget, the page keeping the first marker a walk's page carried other than pagination_cap, else marked budget where the list page budget cut one of its walks, else result_window where a walk ended with total_count unserved, Fetched the rows the walks read and OmittedAtLeast the unserved sum; under one status value and no WithSince, a last page carrying no other marker that leaves total_count unserved marked result_window, Fetched the walk's rows counted from the page number and size and OmittedAtLeast the rest, the walk ending at the 1,000-run window whatever page GitHub links past it; under WithSince created>=<bound> at whole seconds first, and on a walk of at most one status value closed created ranges after it, since GitHub serves a created filter through its 1,000-run window: created=<bound>..<a second the walk reached>, that second alone, or <bound>..<the second before it>; under WithBranch branch, which a run for a pull request from a fork whose branch has the same name also answers, and the total left out, as GitHub serves at most 1,000 of such a filter; under WithWorkflow GET /repos/{owner}/{repo}/actions/workflows/{workflow_id}/runs by the file name in its place; under WithWaitReasons GET /repos/{owner}/{repo}/actions/runs/{run_id}/pending_deployments for each run of the page held on an environment, WaitTimer where every environment it waits for has a timer and no reviewer; where the repository moved, the redirect it answers, followed, then GET /repositories/{id} once to read its new home; on the connection's first REST request, GET /versions first, which decides the API version pin, 0 to 3 requests per page plus up to one per row
//	GitLab   GET /api/v4/projects/{id}/pipelines with order_by=id and sort=desc, the page bound as its page size, the next page while the answer names the page after it, in x-next-page or the link field's next relation, an answer naming another page, naming one twice, naming two pages in its two fields or stating neither a next page nor the end refused answer_mismatch, a row whose id is not below the lowest the walk answered dropped; never scope, which names no pipeline held on a manual job; under WithRunState(RunWaiting) status=manual, and under any other state no status, GitLab's filter taking one value, the rows of other states dropped; under WithSince created_after one second before the bound, the filter being strictly after (app/finders/concerns/created_at_filter.rb:6), the rows created before the bound dropped; under WithBranch ref, which names no merge request's pipeline; WithWorkflow refused request_invalid before any request; where the project moved, the 301 its old path answers, followed, then GET /api/v4/projects/{id} once to read its new home, 0 to 2 requests per page
//	Gitea    GET /api/v1/repos/{owner}/{repo}/actions/runs, served from 1.25, newest id first, page by page at the smaller of the page bound and the instance's max_response_items until total_count is served, a page serving no row while total_count says more ending the walk marked result_window, a row whose id is not below the lowest the walk answered dropped; under WithRunState the status values that select every run of the state, where some do, and the rows of other states dropped, and RunWaiting refused request_invalid before any request where the client holds the product as Gitea, whose run record names no run waiting; under WithSince no time filter, the route declaring none, the rows created before the bound dropped, and a page whose every run was created more than a minute before the bound ends the walk; under WithBranch and WithWorkflow branch, and no filter for the workflow, so a page can hold fewer rows than its bound, every row held to them here too and the total left out; GET /api/v1/settings/api first where the client read no max_response_items within the last minute; where the repository moved, the 301 its read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once to read its new home, 0 to 3 requests per page
//	Forgejo  GET /api/v1/repos/{owner}/{repo}/actions/runs, served from 12, newest id first, page by page at the smaller of the page bound and the instance's max_response_items until total_count is served, a page serving no row while total_count says more ending the walk marked result_window, a row whose id is not below the lowest the walk answered dropped; under WithRunState the status values that select every run of the state, where some do, and the rows of other states dropped; under WithSince no time filter, the route declaring none, the rows created before the bound dropped, and a page whose every run was created more than a minute before the bound ends the walk; under WithBranch and WithWorkflow ref and workflow_id, served from 15, every row held to them here too and the total left out; GET /api/v1/settings/api first where the client read no max_response_items within the last minute; where the repository moved, the 301 its read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once to read its new home, 0 to 3 requests per page
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	ListRuns  GitHub core, estimate 1, 1 point; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1
//
// GitHub departs from the normalized contract:
//
//	Items[].Ref.Number         differs in shape  run_number, numbered per workflow rather than per repository, so two runs of one repository can share it
//	Items[].FinishedAt         cannot supply     zero: the run record carries no finish time
//	Items[].Duration           cannot supply     zero: the run record carries no duration, which the run's timing route holds
//	Items[].QueuedDuration     cannot supply     zero: the run record carries no queue time
//	Next, under a since bound  differs in shape  the route serves a created-filtered listing through the first whole page that reaches its 1,000th run (https://docs.github.com/en/rest/actions/workflow-runs#list-workflow-runs-for-a-repository), so a walk goes on below the oldest second that page served; where runs of a second remain that neither the walk nor that second's own range served, the walk's last page carries result_window, its Fetched the runs the walk answered before the WithRunState filter and its OmittedAtLeast summing those runs over every such second
//
// GitLab departs from the normalized contract:
//
//	Items[].Branch                                                                           differs in spelling  ref string: a branch, or a refs/ path on the pipelines a merge request or a merge train runs
//	Items[].Title                                                                            cannot supply        empty: a pipeline carries no display title; Name is its own
//	Items[].WorkflowPath                                                                     cannot supply        empty: a pipeline names no configuration file, every pipeline of a project running its one configuration
//	Items[].StartedAt, Items[].FinishedAt, Items[].CommittedAt, Items[].Duration and 1 more  cannot supply        zero: the list row is a PipelineBasic, which carries created_at and updated_at alone (lib/api/entities/ci/pipeline_basic.rb:48-51); ReadRun carries it
//
// Gitea departs from the normalized contract:
//
//	Items[].Name                  differs in spelling  path string, the workflow file without its extension: the run record carries no workflow name
//	Items[].WorkflowPath          differs in shape     the workflow file's name, path string before its ref with no directory
//	Items[].WaitingOn             cannot supply        WaitUnknown: the run record tells a run held for approval from one held by a concurrency group nowhere, so such a run reads RunQueued (services/convert/convert.go ToActionsStatus)
//	Items[].CommittedAt           cannot supply        zero: the run record carries no commit time (modules/structs/repo_actions.go)
//	Items[].Duration              cannot supply        zero: the run record carries no duration (modules/structs/repo_actions.go)
//	Items[].QueuedDuration        cannot supply        zero: the run record carries no queue time
//	Items[].CreatedAt, before 28  cannot supply        zero: the run record carries no created_at before 28 (modules/structs/repo_actions.go at v1.27.3)
//	Items[].UpdatedAt, before 28  cannot supply        zero: the run record carries no updated_at before 28 (modules/structs/repo_actions.go at v1.27.3)
//
// Forgejo departs from the normalized contract:
//
//	Items[].Name            differs in spelling  workflow_id string, the workflow file without its extension: the run record carries no workflow name
//	Items[].WorkflowPath    differs in shape     workflow_id string, the workflow file's name with no directory
//	Items[].Branch          differs in spelling  prettyref string: the branch on a push run and a pull request's number on a pull-request run
//	Items[].CommittedAt     cannot supply        zero: the run record carries no commit time (modules/structs/action.go)
//	Items[].QueuedDuration  cannot supply        zero: the run record carries no queue time (modules/structs/action.go)
func (c *Client) ListRuns(ctx context.Context, repo RepoRef, opts ...ListOption) (Page[Run], error) {
	v, err := c.d.listRuns(ctx, repo, opts...)
	return v, c.errOf(err)
}

// ReadRun reads one run of repo by the [RunRef.ID] a list answered, with
// every time and figure its forge sends on the run's own route, which
// GitLab's list row leaves out. An id that is not positive is refused
// [CodeRepoRefInvalid] before any request; a repository that moved is
// refused [CodeRepoRefStale] naming its new home.
//
// Per forge:
//
//	GitHub   GET /repos/{owner}/{repo}/actions/runs/{run}; where the repository moved, the redirect it answers, followed, then GET /repositories/{id} once to read the new home the stale refusal carries; on the connection's first REST request, GET /versions first, which decides the API version pin, 0 to 3 requests
//	GitLab   GET /api/v4/projects/{id}/pipelines/{run}, the PipelineWithMetadata carrying started_at, finished_at, committed_at, duration and queued_duration (lib/api/entities/ci/pipeline.rb:12-20); where the project moved, the 301 its old path answers, followed, then GET /api/v4/projects/{id} once to read the new home the stale refusal carries, 1 to 2 requests
//	Gitea    GET /api/v1/repos/{owner}/{repo}/actions/runs/{run}, served from 1.25; where the repository moved, the 301 its read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once to read its new home, which the stale refusal carries, 1 to 2 requests
//	Forgejo  GET /api/v1/repos/{owner}/{repo}/actions/runs/{run}, served from 12; where the repository moved, the 301 its read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once to read its new home, which the stale refusal carries, 1 to 2 requests
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	ReadRun  GitHub core, estimate 1, 1 point; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1
//
// GitHub departs from the normalized contract:
//
//	Ref.Number      differs in shape  run_number, numbered per workflow rather than per repository, so two runs of one repository can share it
//	FinishedAt      cannot supply     zero: the run record carries no finish time
//	Duration        cannot supply     zero: the run record carries no duration, which the run's timing route holds
//	QueuedDuration  cannot supply     zero: the run record carries no queue time
//
// GitLab departs from the normalized contract:
//
//	Branch        differs in spelling  ref string: a branch, or a refs/ path on the pipelines a merge request or a merge train runs
//	Title         cannot supply        empty: a pipeline carries no display title; Name is its own
//	WorkflowPath  cannot supply        empty: a pipeline names no configuration file, every pipeline of a project running its one configuration
//
// Gitea departs from the normalized contract:
//
//	Name                  differs in spelling  path string, the workflow file without its extension: the run record carries no workflow name
//	WorkflowPath          differs in shape     the workflow file's name, path string before its ref with no directory
//	WaitingOn             cannot supply        WaitUnknown: the run record tells a run held for approval from one held by a concurrency group nowhere, so such a run reads RunQueued (services/convert/convert.go ToActionsStatus)
//	CommittedAt           cannot supply        zero: the run record carries no commit time (modules/structs/repo_actions.go)
//	Duration              cannot supply        zero: the run record carries no duration (modules/structs/repo_actions.go)
//	QueuedDuration        cannot supply        zero: the run record carries no queue time
//	CreatedAt, before 28  cannot supply        zero: the run record carries no created_at before 28 (modules/structs/repo_actions.go at v1.27.3)
//	UpdatedAt, before 28  cannot supply        zero: the run record carries no updated_at before 28 (modules/structs/repo_actions.go at v1.27.3)
//
// Forgejo departs from the normalized contract:
//
//	Name            differs in spelling  workflow_id string, the workflow file without its extension: the run record carries no workflow name
//	WorkflowPath    differs in shape     workflow_id string, the workflow file's name with no directory
//	Branch          differs in spelling  prettyref string: the branch on a push run and a pull request's number on a pull-request run
//	CommittedAt     cannot supply        zero: the run record carries no commit time (modules/structs/action.go)
//	QueuedDuration  cannot supply        zero: the run record carries no queue time (modules/structs/action.go)
func (c *Client) ReadRun(ctx context.Context, repo RepoRef, run RunRef) (Run, error) {
	v, err := c.d.readRun(ctx, repo, run)
	return v, c.errOf(err)
}

// RerunFailedRun starts again what failed on one finished run, by the
// [RunRef.ID] a list answered; [ConnectionCaps.RerunScope] says what that is.
// A [CapRerunChecks] verdict short of yes is refused [CodeCapabilityUnsupported]
// and an id that is not positive [CodeRepoRefInvalid], with no request of their
// own; a run that neither failed nor was cancelled is refused [CodeRunNotFailed]
// before any write where the forge would start it again.
//
// Per forge:
//
//	GitHub   POST /repos/{owner}/{repo}/actions/runs/{run}/rerun-failed-jobs; a repository that moved answers its redirect, which a write never follows, so nothing is written; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   POST /api/v4/projects/{id}/pipelines/{run}/retry; a project that moved answers its old path 405, refused repo_ref_stale with nothing written, 1 request; needs rerun_checks
//	Gitea    POST /api/v1/repos/{owner}/{repo}/actions/runs/{run}/rerun-failed-jobs, served from 1.26 as the version answers, a recognized build past a release's tag checked against that release; refused before any request where the connection holds no version or one it cannot place, such as an unreleased build of that release; GET /api/v1/version is read first where the connection holds no version answer or its answer has lapsed, a version after a day and a refusal or failure after 10 minutes; a run with no failed job answers 400 (routers/api/v1/repo/action.go:1507-1510 at v1.27.3); a repository that moved answers its 301, which a write never follows, so nothing is written, 1 to 2 requests; needs rerun_checks
//	Forgejo  GET /api/v1/repos/{owner}/{repo}/actions/runs/{run}, since this product's whole-run re-run starts any finished run again, so a run that neither failed nor was cancelled is refused run_not_failed before any write, then POST /api/v1/repos/{owner}/{repo}/actions/runs/{run}/rerun, served from 17 as the version answers, a recognized build past a release's tag checked against that release; refused before any request where the connection holds no version or one it cannot place, such as an unreleased build of that release; GET /api/v1/version is read first where the connection holds no version answer or its answer has lapsed, a version after a day and a refusal or failure after 10 minutes; where the repository moved, the 301 the run read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once, refused repo_ref_stale with its new home and nothing written, 2 to 4 requests; needs rerun_checks
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	RerunFailedRun  GitHub core, estimate 1, 5 points; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1
//
// GitHub departs from the normalized contract:
//
//	jobs re-run  differs in shape  the failed jobs and their dependent jobs, as the route documents (https://docs.github.com/en/rest/actions/workflow-runs#re-run-failed-jobs-from-a-workflow-run)
//
// GitLab departs from the normalized contract:
//
//	jobs re-run  differs in shape  failed or canceled jobs, as the route documents; a retry of a pipeline whose retry is in flight answers 409, read as KindConflict, from 19.6 (doc/api/pipelines.md:602-619)
//
// Forgejo departs from the normalized contract:
//
//	jobs re-run                    differs in shape  the whole finished run starts again, its passed jobs included: this product has no failed-jobs route, and its per-job route cannot be aimed at the failed roots alone, because a job's needs name workflow job keys the job list does not carry beside the integer id
//	error, verb absent, before 17  cannot supply     no re-run verb before Forgejo 17, which its version settles
func (c *Client) RerunFailedRun(ctx context.Context, repo RepoRef, run RunRef) error {
	return c.errOf(c.d.rerunFailedRun(ctx, repo, run))
}

// RunCancel is how [Client.CancelRun] cancels.
type RunCancel struct {
	// Force cancels at once, without waiting for the run's runners to
	// acknowledge it, so a job's always() step does not run. Only GitHub and
	// Gitea take it; on GitLab and Forgejo it is refused [CodeRequestInvalid]
	// before any request.
	Force bool
}

// CancelRun cancels one run that has not finished, addressed by the
// [RunRef.ID] a list answered. An id that is not positive is refused
// [CodeRepoRefInvalid] before any request. What a cancel of a finished run
// answers is each forge's own, as its block below states.
//
// Per forge:
//
//	GitHub   POST /repos/{owner}/{repo}/actions/runs/{run}/cancel, or under Force its force-cancel route beside it, which skips the conditions that would let a job go on, such as always(); a run that has finished answers 409, read as KindConflict; a repository that moved answers its redirect, which a write never follows, so nothing is written; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   POST /api/v4/projects/{id}/pipelines/{run}/cancel, which answers success whatever the pipeline's state, a finished one left as it was (doc/api/pipelines.md:684-686); Force refused request_invalid before any request, the route taking none; a project that moved answers its old path 405, refused repo_ref_stale with nothing written, 1 request
//	Gitea    POST /api/v1/repos/{owner}/{repo}/actions/runs/{run}/cancel, or under Force its force-cancel route beside it, which marks the jobs cancelled without waiting for the runners, both served from 28, an older release answering 404; a run that has finished answers 409, read as KindConflict (routers/api/v1/repo/actions_run.go:135-145 at v28.4.0); a repository that moved answers its 301, which a write never follows, so nothing is written, 1 request
//	Forgejo  POST /api/v1/repos/{owner}/{repo}/actions/runs/{run}/cancel, served from 16, which answers 204 whatever the run's state, a finished one left as it was (routers/api/v1/repo/action.go:1106-1163 at v17.0.3); Force refused request_invalid before any request, the route declaring none; a repository that moved answers its 301, which a write never follows, so nothing is written, 1 request
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	CancelRun:cancel  GitHub core, estimate 1, 5 points; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1 (with Force false)
//	CancelRun:force-cancel  GitHub core, estimate 1, 5 points; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1 (with Force)
func (c *Client) CancelRun(ctx context.Context, repo RepoRef, run RunRef, req RunCancel) error {
	return c.errOf(c.d.cancelRun(ctx, repo, run, req))
}
