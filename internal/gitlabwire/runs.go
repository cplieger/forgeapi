package gitlabwire

import "time"

// RestPipeline is one pipeline: the list's PipelineBasicWithMetadata, or
// the single route's PipelineWithMetadata, which adds the run's times and
// figures (lib/api/entities/ci/pipeline_basic.rb, pipeline.rb at
// v19.6.3-ee). Durations are whole seconds, null until known.
type RestPipeline struct { //nolint:govet // fieldalignment: the field order is the wire document's own, so a reader compares this type against the response it decodes
	ID             int64      `json:"id"`
	IID            int64      `json:"iid"`
	ProjectID      int64      `json:"project_id"`
	SHA            string     `json:"sha"`
	Ref            string     `json:"ref"`
	Status         string     `json:"status"`
	Source         string     `json:"source"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
	WebURL         string     `json:"web_url"`
	Name           string     `json:"name"`
	StartedAt      *time.Time `json:"started_at"`
	FinishedAt     *time.Time `json:"finished_at"`
	CommittedAt    *time.Time `json:"committed_at"`
	Duration       *int64     `json:"duration"`
	QueuedDuration *int64     `json:"queued_duration"`
}
