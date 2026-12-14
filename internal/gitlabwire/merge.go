package gitlabwire

// The merge routes' wire shapes (lib/api/entities/merge_request_basic.rb,
// lib/api/entities/merge_request.rb, ee/lib/api/entities/merge_trains/car.rb
// at v19.6.3-ee).
type (
	// RestMergeTarget is the merge request record a merge, an arm and a
	// cancel read and the merge route answers: its state, head, target, squash
	// flags, auto-merge and the detailed merge status.
	RestMergeTarget struct { //nolint:govet // fieldalignment: the field order is the entity's own
		IID                 int       `json:"iid"`
		ProjectID           int64     `json:"project_id"`
		State               string    `json:"state"`
		SHA                 string    `json:"sha"`
		TargetBranch        string    `json:"target_branch"`
		WebURL              string    `json:"web_url"`
		DetailedMergeStatus string    `json:"detailed_merge_status"`
		MergeCommitSHA      *string   `json:"merge_commit_sha"`
		SquashCommitSHA     *string   `json:"squash_commit_sha"`
		MergeUser           *RestUser `json:"merge_user"`
		References          *RestRefs `json:"references"`
		AutoMerge           bool      `json:"merge_when_pipeline_succeeds"`
		Squash              bool      `json:"squash"`
		SquashOnMerge       bool      `json:"squash_on_merge"`
	}

	// RestRefs is a merge request's references; Full names its project.
	RestRefs struct {
		Full string `json:"full"`
	}

	// RestCar is one merge train car, of which a merge reads the status alone.
	RestCar struct {
		Status string `json:"status"`
		ID     int64  `json:"id"`
	}
)
