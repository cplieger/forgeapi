package giteawire

import "time"

// The pull request routes' wire shapes: modules/structs/pull.go and
// pull_review.go at v1.27.3, the same keys at Forgejo v17.0.3.
type (
	// Pull is a pull request record.
	Pull struct { //nolint:govet // fieldalignment: the field order is the wire document's own, so a reader compares this type against the response it decodes
		ID             int64       `json:"id"`
		Number         int         `json:"number"`
		User           *User       `json:"user"`
		Title          string      `json:"title"`
		Body           string      `json:"body"`
		Labels         []Label     `json:"labels"`
		State          string      `json:"state"`
		Draft          bool        `json:"draft"`
		Comments       *int        `json:"comments"`
		ReviewComments *int        `json:"review_comments"`
		WebURL         string      `json:"html_url"`
		Mergeable      *bool       `json:"mergeable"`
		Merged         bool        `json:"merged"`
		Base           *PullBranch `json:"base"`
		Head           *PullBranch `json:"head"`
		CreatedAt      *time.Time  `json:"created_at"`
		UpdatedAt      *time.Time  `json:"updated_at"`
	}

	// PullBranch is one side of a pull request: its branch, head commit and
	// repository.
	PullBranch struct {
		Repo   *Repo  `json:"repo"`
		Ref    string `json:"ref"`
		SHA    string `json:"sha"`
		RepoID int64  `json:"repo_id"`
	}

	// Review is one pull request review record.
	Review struct {
		User      *User  `json:"user"`
		State     string `json:"state"`
		ID        int64  `json:"id"`
		Stale     bool   `json:"stale"`
		Dismissed bool   `json:"dismissed"`
	}
)
