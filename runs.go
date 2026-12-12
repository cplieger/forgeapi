package forgeapi

import (
	"fmt"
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
	// CheckNeutral is a result that neither passed nor failed: neutral,
	// skipped, cancelled or stale.
	CheckNeutral
	// CheckPending is a check that has not finished: queued, running or
	// waiting. A run's [Run.Conclusion] never holds it.
	CheckPending
)

// String returns the member's spelling: "unknown", "passing", "failing",
// "neutral" or "pending".
func (c CheckState) String() string {
	return nameOf([]string{nameUnknown, "passing", "failing", memberNeutral, memberPending}, c)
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
	// rules, a required reviewer or a wait timer among them.
	WaitApproval
	// WaitForkApproval is a run from a fork waiting for a maintainer to
	// approve it.
	WaitForkApproval
)

// String returns the member's spelling: "unknown", "approval" or
// "fork_approval".
func (w WaitReason) String() string {
	return nameOf([]string{nameUnknown, "approval", "fork_approval"}, w)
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
	return nameOf([]string{nameUnknown, "push", "pull_request", "schedule", "manual", "other", "merge_queue"}, r)
}

var _ fmt.Stringer = RunTrigger(0)

// Run is one CI run of one repository, a GitHub Actions workflow run.
type Run struct { //nolint:govet // fieldalignment: field order is the reading order this type documents, addressing first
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

// WithRunState holds a run list to the runs in state s. A state outside
// [RunQueued], [RunInProgress], [RunWaiting] and [RunCompleted], or the option
// on a list of something other than runs, is refused with
// [CodeRequestInvalid] before any request; a continuation names its state
// ([WithAfter]).
//
// Default: every state.
func WithRunState(s RunState) ListOption {
	return listOptionFunc(func(ls *transport.ListSettings) {
		ls.RunState = transport.RunState(s)
		ls.RunStateSet = true
	})
}

// takesNoRunState refuses a run-state filter on list, a list of something
// other than runs.
func takesNoRunState(set *transport.ListSettings, list string) error {
	if set.RunStateSet {
		return localError(CodeRequestInvalid, list+" lists no runs and takes no WithRunState")
	}
	return nil
}
