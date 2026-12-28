package gitlabwire

import "time"

// The commit status wire shapes (lib/api/entities/commit_status.rb at
// v19.6.3-ee).
type (
	// RestStatus is one commit status.
	RestStatus struct {
		CreatedAt   time.Time  `json:"created_at"`
		StartedAt   *time.Time `json:"started_at"`
		FinishedAt  *time.Time `json:"finished_at"`
		Name        string     `json:"name"`
		Description string     `json:"description"`
		TargetURL   string     `json:"target_url"`
		Status      string     `json:"status"`
		ID          int64      `json:"id"`
		PipelineID  int64      `json:"pipeline_id"`
	}

	// RestCommitID is the part of a commit record the status read takes.
	RestCommitID struct {
		ID string `json:"id"`
	}
)
