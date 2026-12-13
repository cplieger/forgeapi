package giteawire

import "time"

// Run is one Actions run in both products' spellings at once: Gitea answers
// its ActionWorkflowRun (modules/structs/repo_actions.go at v1.27.3 and
// v28.4.0) and Forgejo its ActionRun (modules/structs/action.go at
// v17.0.3), which share only the id, the status and the page URL, so of
// each pair below one member arrives from either product.
type Run struct { //nolint:govet // fieldalignment: the field order is the wire document's own, so a reader compares this type against the response it decodes
	ID           int64  `json:"id"`
	RunNumber    int64  `json:"run_number"`
	IndexInRepo  int64  `json:"index_in_repo"`
	Event        string `json:"event"`
	TriggerEvent string `json:"trigger_event"`
	HeadSHA      string `json:"head_sha"`
	CommitSHA    string `json:"commit_sha"`
	Status       string `json:"status"`
	Conclusion   string `json:"conclusion"`
	Path         string `json:"path"`
	WorkflowID   string `json:"workflow_id"`
	HeadBranch   string `json:"head_branch"`
	PrettyRef    string `json:"prettyref"`
	DisplayTitle string `json:"display_title"`
	Title        string `json:"title"`
	WebURL       string `json:"html_url"`
	// NeedApproval is Forgejo's: the run waits for a maintainer's approval
	// until one approves it.
	NeedApproval bool       `json:"need_approval"`
	CreatedAt    time.Time  `json:"created_at"`
	Created      time.Time  `json:"created"`
	StartedAt    time.Time  `json:"started_at"`
	Started      *time.Time `json:"started"`
	UpdatedAt    time.Time  `json:"updated_at"`
	Updated      time.Time  `json:"updated"`
	CompletedAt  time.Time  `json:"completed_at"`
	Stopped      *time.Time `json:"stopped"`
	// Duration is Forgejo's, in nanoseconds: a Go time.Duration encoded as
	// a number.
	Duration int64 `json:"duration"`
}

// Runs is the run list's envelope. Its total is a pointer because an
// envelope that omits it states no total, and the total decides the walk's
// continuation.
type Runs struct {
	TotalCount   *int  `json:"total_count"`
	WorkflowRuns []Run `json:"workflow_runs"`
}
