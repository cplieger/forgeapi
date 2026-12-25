package giteawire

import "time"

// The issue routes' wire shapes: modules/structs/issue.go and
// issue_label.go at v1.27.3, the same keys at Forgejo v17.0.3.
type (
	// Label is a label record, its colour sent without a leading #
	// (services/convert/issue.go:264 on Gitea).
	Label struct {
		Name        string `json:"name"`
		Color       string `json:"color"`
		Description string `json:"description"`
		ID          int64  `json:"id"`
		Exclusive   bool   `json:"exclusive"`
		IsArchived  bool   `json:"is_archived"`
	}

	// Issue is an issue record of the issue routes, whose population is
	// issues and pull requests both.
	Issue struct { //nolint:govet // fieldalignment: the field order is the wire document's own, so a reader compares this type against the response it decodes
		ID        int64      `json:"id"`
		WebURL    string     `json:"html_url"`
		Number    int        `json:"number"`
		User      *User      `json:"user"`
		Title     string     `json:"title"`
		Body      string     `json:"body"`
		Labels    []Label    `json:"labels"`
		State     string     `json:"state"`
		IsLocked  bool       `json:"is_locked"`
		Comments  *int       `json:"comments"`
		CreatedAt time.Time  `json:"created_at"`
		UpdatedAt time.Time  `json:"updated_at"`
		ClosedAt  *time.Time `json:"closed_at"`
		DueDate   *time.Time `json:"due_date"`
		// PullRequest is the key that makes a record a pull request.
		PullRequest *PullMeta `json:"pull_request"`
		// Repository is the repository the record belongs to, which the
		// issue search's rows name (modules/structs/issue.go RepositoryMeta).
		Repository *RepositoryMeta `json:"repository"`
	}

	// Comment is an issue comment record (modules/structs/issue_comment.go).
	Comment struct {
		CreatedAt time.Time `json:"created_at"`
		UpdatedAt time.Time `json:"updated_at"`
		User      *User     `json:"user"`
		Body      string    `json:"body"`
		WebURL    string    `json:"html_url"`
		ID        int64     `json:"id"`
	}

	// PullMeta is what an issue record states of the pull request it is
	// (modules/structs/issue.go:31-37 PullRequestMeta).
	PullMeta struct {
		MergedAt *time.Time `json:"merged_at"`
		Merged   bool       `json:"merged"`
		Draft    bool       `json:"draft"`
	}

	// RepositoryMeta is the repository an issue record names.
	RepositoryMeta struct {
		FullName string `json:"full_name"`
		ID       int64  `json:"id"`
	}
)
