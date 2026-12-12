package forgeapi

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/githubwire"
)

// githubRunExample is the run the documentation's "Get a workflow run" example
// answers (https://docs.github.com/en/rest/actions/workflow-runs#get-a-workflow-run),
// cut to the members the decoder reads.
const githubRunExample = `{
  "id": 30433642,
  "name": "Build",
  "head_branch": "main",
  "head_sha": "acb5820ced9479c074f688cc328bf03f341a511d",
  "path": ".github/workflows/build.yml@main",
  "display_title": "Update README.md",
  "run_number": 562,
  "event": "push",
  "status": "queued",
  "conclusion": null,
  "workflow_id": 159038,
  "html_url": "https://github.com/octo-org/octo-repo/actions/runs/30433642",
  "created_at": "2020-01-22T19:33:08Z",
  "updated_at": "2020-01-22T19:33:08Z",
  "run_started_at": "2020-01-22T19:33:08Z",
  "referenced_workflows": [
    {"path": "octocat/Hello-World/.github/workflows/deploy.yml@main", "sha": "86e8bc9ecf7d38b1ed2d2cfb8eb87ba9b35b01db", "ref": "refs/heads/main"}
  ],
  "repository": {"id": 1296269, "full_name": "octocat/Hello-World"}
}`

func githubDecodeRun(t *testing.T, raw string) githubwire.WorkflowRun {
	t.Helper()
	var r githubwire.WorkflowRun
	if err := json.Unmarshal([]byte(raw), &r); err != nil {
		t.Fatalf("Setup: decoding the run: %v", err)
	}
	return r
}

func TestGitHubTheDocumentedRunDecodesEveryField(t *testing.T) {
	h := githubNewHarness(t, nil)
	r := githubDecodeRun(t, githubRunExample)
	repo := githubRepoRef("octocat/Hello-World")
	got := h.driver.normalizeRun(&r, repo)
	at := time.Date(2020, 1, 22, 19, 33, 8, 0, time.UTC)
	want := Run{
		Ref:          RunRef{ID: 30433642, Number: 562},
		Repo:         repo,
		Name:         "Build",
		Title:        "Update README.md",
		WorkflowPath: ".github/workflows/build.yml",
		Branch:       "main",
		HeadSHA:      "acb5820ced9479c074f688cc328bf03f341a511d",
		WebURL:       "https://github.com/octo-org/octo-repo/actions/runs/30433642",
		CreatedAt:    at,
		StartedAt:    at,
		UpdatedAt:    at,
		State:        RunQueued,
		Trigger:      TriggerPush,
	}
	if got != want {
		t.Errorf("normalizeRun(the documented run) =\n%+v\nwant\n%+v", got, want)
	}
	if r.Repository.ID != 1296269 || len(r.ReferencedWorkflows) != 1 || r.ReferencedWorkflows[0].Path != "octocat/Hello-World/.github/workflows/deploy.yml@main" {
		t.Errorf("the wire run = repository %d, referenced %+v, want 1296269 and the deploy workflow", r.Repository.ID, r.ReferencedWorkflows)
	}
	if n := h.spy.times("UnknownEnumValue:workflow run status (rest)"); n != 0 {
		t.Errorf("the documented run counted %d unknown statuses, want none", n)
	}
}

// The statuses and conclusions the runs route's status filter lists
// (https://docs.github.com/en/rest/actions/workflow-runs#list-workflow-runs-for-a-repository),
// with startup_failure from the check-suite conclusion enum
// (https://docs.github.com/en/rest/checks/suites#get-a-check-suite).
func TestGitHubEveryDocumentedRunStatusAndConclusionMaps(t *testing.T) {
	for _, test := range []struct {
		status, conclusion string
		state              RunState
		result             CheckState
		waiting            WaitReason
	}{
		{status: "queued", state: RunQueued},
		{status: "requested", state: RunQueued},
		{status: "pending", state: RunQueued},
		{status: "in_progress", state: RunInProgress},
		{status: "waiting", state: RunWaiting, waiting: WaitApproval},
		{status: "completed", conclusion: "success", state: RunCompleted, result: CheckPassing},
		{status: "completed", conclusion: "failure", state: RunCompleted, result: CheckFailing},
		{status: "completed", conclusion: "timed_out", state: RunCompleted, result: CheckFailing},
		{status: "completed", conclusion: "startup_failure", state: RunCompleted, result: CheckFailing},
		{status: "completed", conclusion: "neutral", state: RunCompleted, result: CheckNeutral},
		{status: "completed", conclusion: "skipped", state: RunCompleted, result: CheckSkipped},
		{status: "completed", conclusion: "cancelled", state: RunCompleted, result: CheckCancelled},
		{status: "completed", conclusion: "stale", state: RunCompleted, result: CheckNeutral},
		{status: "completed", conclusion: "action_required", state: RunWaiting, waiting: WaitForkApproval},
		{status: "completed", state: RunCompleted},
		{status: "IN_PROGRESS", state: RunInProgress},
	} {
		t.Run(test.status+"_"+test.conclusion, func(t *testing.T) {
			h := githubNewHarness(t, nil)
			state, result, waiting := h.driver.runState(test.status, test.conclusion)
			if state != test.state || result != test.result || waiting != test.waiting {
				t.Errorf("runState(%q, %q) = %v, %v, %v, want %v, %v, %v", test.status, test.conclusion, state, result, waiting, test.state, test.result, test.waiting)
			}
			if n := h.spy.times("UnknownEnumValue:workflow run status (rest)") + h.spy.times("UnknownEnumValue:workflow run conclusion (rest)"); n != 0 {
				t.Errorf("a documented value counted %d unknowns, want none", n)
			}
		})
	}
}

func TestGitHubAnUnknownRunValueIsCountedAndAnAbsentOneIsNot(t *testing.T) {
	for _, test := range []struct {
		name, status, conclusion, counter string
		counted                           int
		state                             RunState
	}{
		{name: "new_status", status: "parked", counter: "workflow run status (rest)", counted: 1},
		{name: "null_status", counter: "workflow run status (rest)"},
		{name: "new_conclusion", status: "completed", conclusion: "vanished", counter: "workflow run conclusion (rest)", counted: 1, state: RunCompleted},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := githubNewHarness(t, nil)
			state, result, waiting := h.driver.runState(test.status, test.conclusion)
			if state != test.state || result != CheckUnknown || waiting != WaitUnknown {
				t.Errorf("runState(%q, %q) = %v, %v, %v, want %v, unknown, unknown", test.status, test.conclusion, state, result, waiting, test.state)
			}
			if n := h.spy.times("UnknownEnumValue:" + test.counter); n != test.counted {
				t.Errorf("%s counted %d times, want %d", test.counter, n, test.counted)
			}
		})
	}
}

// The events https://docs.github.com/en/actions/reference/workflows-and-actions/events-that-trigger-workflows
// lists, each with the trigger it reads as, plus dynamic, the event
// GitHub-managed workflows report.
func TestGitHubEveryDocumentedEventMapsToItsTrigger(t *testing.T) {
	want := map[string]RunTrigger{
		"push": TriggerPush, "pull_request": TriggerPullRequest, "pull_request_target": TriggerPullRequest,
		"pull_request_review": TriggerPullRequest, "pull_request_review_comment": TriggerPullRequest,
		"merge_group": TriggerMergeQueue, "schedule": TriggerSchedule,
		"workflow_dispatch": TriggerManual, "repository_dispatch": TriggerManual,
	}
	for _, event := range []string{
		"branch_protection_rule", "check_run", "check_suite", "create", "delete", "deployment", "deployment_status",
		"discussion", "discussion_comment", "fork", "gollum", "image_version", "issue_comment", "issues", "label",
		"milestone", "page_build", "public", "registry_package", "release", "status", "watch", "workflow_call",
		"workflow_run", "dynamic",
	} {
		want[event] = TriggerOther
	}
	h := githubNewHarness(t, nil)
	for event, trigger := range want {
		if got := h.driver.runTrigger(event); got != trigger {
			t.Errorf("runTrigger(%q) = %v, want %v", event, got, trigger)
		}
	}
	if n := h.spy.times("UnknownEnumValue:workflow run event (rest)"); n != 0 {
		t.Errorf("a documented event counted %d unknowns, want none", n)
	}
	if got := h.driver.runTrigger("telepathy"); got != TriggerUnknown || h.spy.times("UnknownEnumValue:workflow run event (rest)") != 1 {
		t.Errorf("runTrigger(an unlisted event) = %v, counted %d, want unknown, counted once", got, h.spy.times("UnknownEnumValue:workflow run event (rest)"))
	}
}

func TestGitHubARunsPathIsCutToItsWorkflowFile(t *testing.T) {
	for _, test := range []struct{ path, branch, sha, want string }{
		{path: ".github/workflows/build.yml@main", branch: "main", want: ".github/workflows/build.yml"},
		{path: ".github/workflows/ci.yaml", branch: "main", want: ".github/workflows/ci.yaml"},
		{path: ".github/workflows/a@b.yml@refs/pull/1/merge", branch: "feature", want: ".github/workflows/a@b.yml"},
		{path: ".github/workflows/ci.yml@acb5820", branch: "", sha: "acb5820", want: ".github/workflows/ci.yml"},
		{path: "dynamic/pages/pages-build-deployment", branch: "main", want: "dynamic/pages/pages-build-deployment"},
	} {
		r := githubwire.WorkflowRun{Path: test.path, HeadBranch: test.branch, HeadSHA: test.sha}
		if got := githubDefinition(&r); got != test.want {
			t.Errorf("githubDefinition(%q on %q) = %q, want %q", test.path, test.branch, got, test.want)
		}
	}
}

func TestTheRunEnumerationsSpellEachMember(t *testing.T) {
	for _, test := range []struct{ got, want string }{
		{RunUnknown.String(), "unknown"},
		{RunQueued.String(), "queued"},
		{RunInProgress.String(), "in_progress"},
		{RunWaiting.String(), "waiting"},
		{RunCompleted.String(), "completed"},
		{CheckUnknown.String(), "unknown"},
		{CheckPassing.String(), "passing"},
		{CheckFailing.String(), "failing"},
		{CheckNeutral.String(), "neutral"},
		{CheckPending.String(), "pending"},
		{CheckCancelled.String(), "cancelled"},
		{CheckSkipped.String(), "skipped"},
		{WaitUnknown.String(), "unknown"},
		{WaitApproval.String(), "approval"},
		{WaitForkApproval.String(), "fork_approval"},
		{WaitManualJob.String(), "manual_job"},
		{TriggerUnknown.String(), "unknown"},
		{TriggerPush.String(), "push"},
		{TriggerPullRequest.String(), "pull_request"},
		{TriggerSchedule.String(), "schedule"},
		{TriggerManual.String(), "manual"},
		{TriggerOther.String(), "other"},
		{TriggerMergeQueue.String(), "merge_queue"},
	} {
		if test.got != test.want {
			t.Errorf("String() = %q, want %q", test.got, test.want)
		}
	}
}
