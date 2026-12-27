package githubwire

import (
	"time"

	"github.com/cplieger/forgeapi/v3/internal/relay"
)

// The issue routes' wire shapes
// (https://docs.github.com/en/rest/issues/issues?apiVersion=2026-03-10).
type (
	// RestLabel is a label as the label and issue routes answer it.
	RestLabel struct {
		Name        string `json:"name"`
		Color       string `json:"color"`
		Description string `json:"description"`
		Default     bool   `json:"default"`
	}

	// RestIssueType is the issue type an organization defines.
	RestIssueType struct {
		Name string `json:"name"`
	}

	// RestIssue is an issue record of the issue routes, whose population is
	// issues and pull requests both.
	RestIssue struct {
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
		Assignees        []RestUser     `json:"assignees"`
		Comments         *int           `json:"comments"`
		Locked           bool           `json:"locked"`
		ActiveLockReason string         `json:"active_lock_reason"`
		Type             *RestIssueType `json:"type"`
		// PullRequest is the key that makes a record a pull request.
		PullRequest *struct{} `json:"pull_request"`
	}

	// RestComment is an issue comment record
	// (https://docs.github.com/en/rest/issues/comments?apiVersion=2026-03-10).
	RestComment struct {
		CreatedAt time.Time `json:"created_at"`
		UpdatedAt time.Time `json:"updated_at"`
		User      *RestUser `json:"user"`
		Body      string    `json:"body"`
		WebURL    string    `json:"html_url"`
		ID        int64     `json:"id"`
	}
)

// RepoLabels is one page of a repository's labels, decoded into
// [DocLabelsPayload], each with the times only the GraphQL Label carries.
var RepoLabels = Document{
	Name:    "RepoLabels",
	Absence: RepositoryRoot,
	Text: `query RepoLabels($owner: String!, $name: String!, $first: Int!, $after: String) {` + rateLimitSelection + `
  repository(owner: $owner, name: $name) {
    databaseId nameWithOwner
    labels(first: $first, after: $after) {
      totalCount
      pageInfo { hasNextPage endCursor }
      nodes { name color description isDefault createdAt updatedAt }
    }
  }
}
`,
}

type (
	// DocLabelsPayload is [RepoLabels]'s data.
	DocLabelsPayload struct {
		RateLimit  *DocRateLimit  `json:"rateLimit"`
		Repository *DocLabelsRepo `json:"repository"`
	}

	// DocLabelsRepo is the repository [RepoLabels] read, named as it is now.
	DocLabelsRepo struct {
		Labels        *DocLabelPage `json:"labels"`
		NameWithOwner string        `json:"nameWithOwner"`
		DatabaseID    int64         `json:"databaseId"`
	}

	// DocLabelPage is one page of a labels connection.
	DocLabelPage struct {
		PageInfo   relay.PageInfo `json:"pageInfo"`
		Nodes      []DocLabel     `json:"nodes"`
		TotalCount int            `json:"totalCount"`
	}

	// DocLabel is a GraphQL Label.
	DocLabel struct {
		CreatedAt   time.Time `json:"createdAt"`
		UpdatedAt   time.Time `json:"updatedAt"`
		Name        string    `json:"name"`
		Color       string    `json:"color"`
		Description string    `json:"description"`
		IsDefault   bool      `json:"isDefault"`
	}
)

// IssueMine is the cross-repository issue search, decoded into
// [DocIssuePayload]: one page of the search connection's issue rows, each
// carrying its own repository, since the call names none.
var IssueMine = Document{
	Name: "IssueMine",
	Text: `query IssueMine($q: String!, $first: Int!, $after: String, $lastWords: Boolean!) {` + rateLimitSelection + `
  search(query: $q, type: ISSUE, first: $first, after: $after) {
    issueCount
    pageInfo { hasNextPage endCursor }
    nodes {
      __typename
      ... on Issue {
        databaseId number title body url createdAt updatedAt closedAt lastEditedAt publishedAt
        state stateReason locked activeLockReason
        issueType { name }
        duplicateOf { number repository { databaseId } }
        author { __typename login }
        labels(first: 100) { nodes { name color description } }
        assignees(first: 10) { totalCount nodes { login } }
        comments { totalCount }
        lastComments: comments(last: 10) @include(if: $lastWords) { nodes { author { __typename login } createdAt } }
        repository { databaseId nameWithOwner }
      }
    }
  }
}
`,
}

// The search document's wire shapes.
type (
	// DocIssuePayload is the decoded `data` of [IssueMine]. Search is a
	// pointer because a document error can null it.
	DocIssuePayload struct {
		RateLimit *DocRateLimit   `json:"rateLimit"`
		Search    *DocIssueSearch `json:"search"`
	}

	// DocIssueSearch is one page of the search connection.
	DocIssueSearch struct {
		PageInfo   relay.PageInfo    `json:"pageInfo"`
		Nodes      []*DocSearchIssue `json:"nodes"`
		IssueCount int               `json:"issueCount"`
	}

	// DocActor is an Actor as a document selects it.
	DocActor struct {
		Typename string `json:"__typename"`
		Login    string `json:"login"`
	}

	// DocRepoRef is a repository a row names.
	DocRepoRef struct {
		NameWithOwner string `json:"nameWithOwner"`
		DatabaseID    int64  `json:"databaseId"`
	}

	// DocLinkedIssue is an issue another names, by its number and repository.
	DocLinkedIssue struct {
		Repository *DocRepoRef `json:"repository"`
		Number     int         `json:"number"`
	}

	// DocCount is a connection selected for its total alone.
	DocCount struct {
		TotalCount int `json:"totalCount"`
	}

	// DocLabels is a labels connection.
	DocLabels struct {
		Nodes []RestLabel `json:"nodes"`
	}

	// DocWords is the newest of an item's comments or reviews, nil where the
	// document left it out.
	DocWords struct {
		Nodes []DocWord `json:"nodes"`
	}

	// DocWord is one comment's author and creation, or one review's author and
	// submission.
	DocWord struct {
		Author      *DocActor  `json:"author"`
		CreatedAt   *time.Time `json:"createdAt"`
		SubmittedAt *time.Time `json:"submittedAt"`
	}

	// DocAssignees is an item's first assignees.
	DocAssignees struct {
		Nodes      []DocActor `json:"nodes"`
		TotalCount int        `json:"totalCount"`
	}

	// DocSearchIssue is one search row: an Issue by its typename, or a
	// member of another type the issue fragment selects nothing of.
	DocSearchIssue struct {
		Typename         string          `json:"__typename"`
		DatabaseID       int64           `json:"databaseId"`
		Number           int             `json:"number"`
		Title            string          `json:"title"`
		Body             string          `json:"body"`
		URL              string          `json:"url"`
		CreatedAt        time.Time       `json:"createdAt"`
		UpdatedAt        time.Time       `json:"updatedAt"`
		ClosedAt         *time.Time      `json:"closedAt"`
		LastEditedAt     *time.Time      `json:"lastEditedAt"`
		PublishedAt      *time.Time      `json:"publishedAt"`
		State            string          `json:"state"`
		StateReason      string          `json:"stateReason"`
		Locked           bool            `json:"locked"`
		ActiveLockReason string          `json:"activeLockReason"`
		IssueType        *RestIssueType  `json:"issueType"`
		DuplicateOf      *DocLinkedIssue `json:"duplicateOf"`
		Author           *DocActor       `json:"author"`
		Labels           *DocLabels      `json:"labels"`
		Assignees        *DocAssignees   `json:"assignees"`
		Comments         *DocCount       `json:"comments"`
		LastComments     *DocWords       `json:"lastComments"`
		Repository       *DocRepoRef     `json:"repository"`
	}
)

// Cost is what the endpoint charged for the document.
func (p *DocLabelsPayload) Cost() int {
	return p.RateLimit.charged()
}

// Cost is the points the search charged, as its rate-limit block states.
func (p *DocIssuePayload) Cost() int {
	return p.RateLimit.charged()
}
