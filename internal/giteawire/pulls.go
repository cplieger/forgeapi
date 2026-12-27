package giteawire

import "time"

// The pull request routes' wire shapes: modules/structs/pull.go and
// pull_review.go at v1.27.3, the same keys at Forgejo v17.0.3.
type (
	// Pull is a pull request record.
	Pull struct {
		ID             int64       `json:"id"`
		Number         int         `json:"number"`
		User           *User       `json:"user"`
		Title          string      `json:"title"`
		Body           string      `json:"body"`
		Labels         []Label     `json:"labels"`
		Assignees      []User      `json:"assignees"`
		State          string      `json:"state"`
		Draft          bool        `json:"draft"`
		Comments       *int        `json:"comments"`
		ReviewComments *int        `json:"review_comments"`
		WebURL         string      `json:"html_url"`
		Mergeable      *bool       `json:"mergeable"`
		Merged         bool        `json:"merged"`
		MergedAt       *time.Time  `json:"merged_at"`
		MergeCommitSHA *string     `json:"merge_commit_sha"`
		MergedBy       *User       `json:"merged_by"`
		Base           *PullBranch `json:"base"`
		Head           *PullBranch `json:"head"`
		MergeBase      string      `json:"merge_base"`
		DueDate        *time.Time  `json:"due_date"`
		CreatedAt      *time.Time  `json:"created_at"`
		UpdatedAt      *time.Time  `json:"updated_at"`
		ClosedAt       *time.Time  `json:"closed_at"`
		// RequestedReviewers are the users asked to review it whose request
		// stands (services/convert/pull.go:121-132 at v1.27.3).
		RequestedReviewers []User `json:"requested_reviewers"`
	}

	// PullBranch is one side of a pull request: its branch, head commit and
	// repository.
	PullBranch struct {
		Repo   *Repo  `json:"repo"`
		Ref    string `json:"ref"`
		SHA    string `json:"sha"`
		RepoID int64  `json:"repo_id"`
	}

	// Review is one pull request review record. CommitID is the head commit it
	// was given for (services/convert/pull_review.go:29 at v1.27.3). Official marks the latest
	// approving or rejecting review of a reviewer the target branch's
	// protection counts, and a review request of one.
	Review struct {
		// SubmittedAt is when the review was begun, and UpdatedAt when it was
		// submitted or, later, dismissed (services/convert/pull_review.go).
		SubmittedAt *time.Time `json:"submitted_at"`
		UpdatedAt   *time.Time `json:"updated_at"`
		User        *User      `json:"user"`
		State       string     `json:"state"`
		CommitID    string     `json:"commit_id"`
		ID          int64      `json:"id"`
		// Comments counts those on lines of code, replies included.
		Comments  int  `json:"comments_count"`
		Stale     bool `json:"stale"`
		Official  bool `json:"official"`
		Dismissed bool `json:"dismissed"`
	}

	// Branch is a branch record as GET /repos/{owner}/{repo}/branches/{branch}
	// answers it to any reader (modules/structs/repo_branch.go:11-30,
	// services/convert/convert.go:65-119 at v1.27.3).
	Branch struct {
		StatusCheckContexts []string `json:"status_check_contexts"`
		RequiredApprovals   int64    `json:"required_approvals"`
		Protected           bool     `json:"protected"`
		EnableStatusCheck   bool     `json:"enable_status_check"`
	}
)
