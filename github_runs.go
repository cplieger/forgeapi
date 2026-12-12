package forgeapi

import (
	"strings"

	"github.com/cplieger/forgeapi/v3/internal/githubwire"
)

// githubRunStatuses maps a workflow run's status, totally over the values the
// runs route's status filter lists as statuses
// (https://docs.github.com/en/rest/actions/workflow-runs#list-workflow-runs-for-a-repository).
// waiting is a run held on an environment's protection rules
// (https://docs.github.com/en/actions/how-tos/deploy/configure-and-manage-deployments/review-deployments).
var githubRunStatuses = map[string]RunState{
	memberQueued:     RunQueued,
	"requested":      RunQueued,
	memberPending:    RunQueued,
	memberInProgress: RunInProgress,
	memberWaiting:    RunWaiting,
	memberCompleted:  RunCompleted,
}

// githubConclusions maps a run's or a job's conclusion, totally over the
// conclusions the runs route's status filter lists, plus startup_failure, which
// the check-suite conclusion a run reports also takes
// (https://docs.github.com/en/rest/checks/suites#get-a-check-suite).
// action_required is absent: on a run it is the fork wait [githubClient.runState]
// reads, never a result.
var githubConclusions = map[string]CheckState{
	memberSuccess:     CheckPassing,
	memberFailure:     CheckFailing,
	"timed_out":       CheckFailing,
	"startup_failure": CheckFailing,
	memberNeutral:     CheckNeutral,
	memberSkipped:     CheckNeutral,
	"cancelled":       CheckNeutral,
	"stale":           CheckNeutral,
}

// githubForkWait is the conclusion of a completed run from a fork that waits
// for a maintainer's approval and ran no job
// (https://docs.github.com/en/actions/how-tos/manage-workflow-runs/approve-runs-from-forks).
const githubForkWait = "action_required"

// githubWorkflowEvents maps a workflow run's event onto its trigger, totally over the
// events https://docs.github.com/en/actions/reference/workflows-and-actions/events-that-trigger-workflows
// lists plus dynamic, the event GitHub-managed workflows report. issue_comment is
// other because it fires for issues and pull requests alike.
var githubWorkflowEvents = map[string]RunTrigger{
	"push":                        TriggerPush,
	"pull_request":                TriggerPullRequest,
	"pull_request_target":         TriggerPullRequest,
	"pull_request_review":         TriggerPullRequest,
	"pull_request_review_comment": TriggerPullRequest,
	"merge_group":                 TriggerMergeQueue,
	"schedule":                    TriggerSchedule,
	"workflow_dispatch":           TriggerManual,
	"repository_dispatch":         TriggerManual,
	"branch_protection_rule":      TriggerOther,
	"check_run":                   TriggerOther,
	"check_suite":                 TriggerOther,
	"create":                      TriggerOther,
	"delete":                      TriggerOther,
	"deployment":                  TriggerOther,
	"deployment_status":           TriggerOther,
	"discussion":                  TriggerOther,
	"discussion_comment":          TriggerOther,
	"fork":                        TriggerOther,
	"gollum":                      TriggerOther,
	"image_version":               TriggerOther,
	"issue_comment":               TriggerOther,
	memberIssues:                  TriggerOther,
	"label":                       TriggerOther,
	"milestone":                   TriggerOther,
	"page_build":                  TriggerOther,
	memberPublic:                  TriggerOther,
	"registry_package":            TriggerOther,
	"release":                     TriggerOther,
	"status":                      TriggerOther,
	"watch":                       TriggerOther,
	"workflow_call":               TriggerOther,
	"workflow_run":                TriggerOther,
	"dynamic":                     TriggerOther,
}

// normalizeRun is the workflow-run normalizer.
func (c *githubClient) normalizeRun(r *githubwire.WorkflowRun, repo RepoRef) Run {
	run := Run{
		Ref:          RunRef{ID: r.ID, Number: r.RunNumber},
		Repo:         repo,
		Name:         r.Name,
		Title:        r.DisplayTitle,
		WorkflowPath: githubDefinition(r),
		Branch:       r.HeadBranch,
		HeadSHA:      r.HeadSHA,
		WebURL:       r.WebURL,
		CreatedAt:    r.CreatedAt,
		StartedAt:    r.StartedAt,
		UpdatedAt:    r.UpdatedAt,
		Trigger:      c.runTrigger(r.Event),
	}
	run.State, run.Conclusion, run.WaitingOn = c.runState(r.Status, r.Conclusion)
	return run
}

// runState reads a run's status and conclusion as its state, its result and
// what it waits on. A value outside its table is counted; an absent one, which
// the schema allows as null, is unknown with nothing to count.
func (c *githubClient) runState(status, conclusion string) (RunState, CheckState, WaitReason) {
	state, ok := githubRunStatuses[githubMember(status)]
	switch {
	case !ok:
		if githubMember(status) != "" {
			c.unmapped("workflow run status (rest)", status)
		}
		return RunUnknown, CheckUnknown, WaitUnknown
	case state == RunWaiting:
		return RunWaiting, CheckUnknown, WaitApproval
	case state != RunCompleted:
		return state, CheckUnknown, WaitUnknown
	case githubMember(conclusion) == githubForkWait:
		return RunWaiting, CheckUnknown, WaitForkApproval
	}
	return RunCompleted, c.conclusion("workflow run conclusion (rest)", conclusion), WaitUnknown
}

// conclusion maps one conclusion read in field through [githubConclusions].
func (c *githubClient) conclusion(field, raw string) CheckState {
	if result, ok := githubConclusions[githubMember(raw)]; ok {
		return result
	}
	if githubMember(raw) != "" {
		c.unmapped(field, raw)
	}
	return CheckUnknown
}

// runTrigger maps one workflow run's event.
func (c *githubClient) runTrigger(raw string) RunTrigger {
	if trigger, ok := githubWorkflowEvents[githubMember(raw)]; ok {
		return trigger
	}
	if githubMember(raw) != "" {
		c.unmapped("workflow run event (rest)", raw)
	}
	return TriggerUnknown
}

// githubDefinition is the run's path without the ref the route's documented example
// appends after an @ (https://docs.github.com/en/rest/actions/workflow-runs#get-a-workflow-run),
// which is how the workflows listing names the definition. A workflow file's
// name may itself hold an @, so the ref is cut only where what precedes it is a
// .yml or .yaml file: the run's own branch or commit first, else the last such @.
func githubDefinition(r *githubwire.WorkflowRun) string {
	for _, ref := range []string{r.HeadBranch, r.HeadSHA} {
		if def, ok := strings.CutSuffix(r.Path, "@"+ref); ok && ref != "" && githubWorkflowFile(def) {
			return def
		}
	}
	if githubWorkflowFile(r.Path) {
		return r.Path
	}
	for at := strings.LastIndexByte(r.Path, '@'); at > 0; at = strings.LastIndexByte(r.Path[:at], '@') {
		if githubWorkflowFile(r.Path[:at]) {
			return r.Path[:at]
		}
	}
	return r.Path
}

// githubWorkflowFile reports whether path names a workflow file, which GitHub reads
// only with a .yml or .yaml extension
// (https://docs.github.com/en/actions/reference/workflows-and-actions/workflow-syntax).
func githubWorkflowFile(path string) bool {
	return strings.HasSuffix(path, ".yml") || strings.HasSuffix(path, ".yaml")
}
