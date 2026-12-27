package githubwire

import "time"

// The workflow-run wire shapes
// (https://docs.github.com/en/rest/actions/workflow-runs#get-a-workflow-run).
type (
	// WorkflowRun is one workflow run.
	WorkflowRun struct {
		ID                  int64                `json:"id"`
		Name                string               `json:"name"`
		HeadBranch          string               `json:"head_branch"`
		HeadSHA             string               `json:"head_sha"`
		Path                string               `json:"path"`
		DisplayTitle        string               `json:"display_title"`
		RunNumber           int64                `json:"run_number"`
		ReferencedWorkflows []ReferencedWorkflow `json:"referenced_workflows"`
		Event               string               `json:"event"`
		Status              string               `json:"status"`
		Conclusion          string               `json:"conclusion"`
		WebURL              string               `json:"html_url"`
		CreatedAt           time.Time            `json:"created_at"`
		UpdatedAt           time.Time            `json:"updated_at"`
		StartedAt           time.Time            `json:"run_started_at"`
		HeadCommit          *RunCommit           `json:"head_commit"`
		Repository          RunRepository        `json:"repository"`
	}

	// RunCommit is the part of the commit a run ran on the decoder reads.
	RunCommit struct {
		Timestamp time.Time `json:"timestamp"`
	}

	// ReferencedWorkflow is one reusable workflow a run calls, its path in
	// the form owner/repo/path@ref.
	ReferencedWorkflow struct {
		Path string `json:"path"`
	}

	// RunRepository is the part of a run's repository the decoder reads.
	RunRepository struct {
		FullName string `json:"full_name"`
		ID       int64  `json:"id"`
	}

	// PendingDeployment is an environment a run waits for: its timer's minutes,
	// 0 for none, and who may approve it
	// (https://docs.github.com/en/rest/actions/workflow-runs#get-pending-deployments-for-a-workflow-run).
	PendingDeployment struct {
		Reviewers []struct {
			Type string `json:"type"`
		} `json:"reviewers"`
		WaitTimer int `json:"wait_timer"`
	}

	// WorkflowRuns is one page of a run list.
	WorkflowRuns struct {
		WorkflowRuns []WorkflowRun `json:"workflow_runs"`
		TotalCount   int           `json:"total_count"`
	}
)
