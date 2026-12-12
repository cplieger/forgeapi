package githubwire

import "time"

// The issue routes' wire shapes
// (https://docs.github.com/en/rest/issues/issues?apiVersion=2026-03-10).
type (
	// RestLabel is a label as the label and issue routes answer it.
	RestLabel struct {
		Name        string `json:"name"`
		Color       string `json:"color"`
		Description string `json:"description"`
	}

	// RestIssueType is the issue type an organization defines.
	RestIssueType struct {
		Name string `json:"name"`
	}

	// RestIssue is an issue record of the issue routes, whose population is
	// issues and pull requests both.
	RestIssue struct { //nolint:govet // fieldalignment: the field order is the wire document's own, so a reader compares this type against the response it decodes
		ID               int64          `json:"id"`
		Number           int            `json:"number"`
		State            string         `json:"state"`
		StateReason      string         `json:"state_reason"`
		Title            string         `json:"title"`
		Body             string         `json:"body"`
		User             *RestUser      `json:"user"`
		WebURL           string         `json:"html_url"`
		CreatedAt        time.Time      `json:"created_at"`
		UpdatedAt        time.Time      `json:"updated_at"`
		ClosedAt         *time.Time     `json:"closed_at"`
		Labels           []RestLabel    `json:"labels"`
		Comments         *int           `json:"comments"`
		Locked           bool           `json:"locked"`
		ActiveLockReason string         `json:"active_lock_reason"`
		Type             *RestIssueType `json:"type"`
		// PullRequest is the key that makes a record a pull request.
		PullRequest *struct{} `json:"pull_request"`
	}
)
