package gitlabwire

import "time"

// mergeRequestFields is the merge request selection both documents share,
// its merge state behind gate. reviewers' max page size is
// Issuable::MAX_NUMBER_OF_ASSIGNEES_OR_REVIEWERS, 100
// (app/graphql/types/merge_request_type.rb:292-297 at v19.6.3-ee).
func mergeRequestFields(gate string) string {
	return `
      iid projectId title description webUrl createdAt updatedAt state draft
      author { username bot }
      sourceBranch sourceProject { fullPath } targetBranch diffHeadSha
      mergeable` + gate + `
      detailedMergeStatus` + gate + `
      autoMergeEnabled
      labels(first: 100) { count pageInfo { hasNextPage } nodes { title color description } }
      userNotesCount
      approvedBy @include(if: $reviews) { count }
      reviewers(first: 100) @include(if: $reviews) { pageInfo { hasNextPage } nodes { mergeRequestInteraction { reviewState } } }
      headPipeline { status }`
}

// PRList is one page of a project's merge requests, decoded into
// [ProjectPullsPayload], newest update first.
var PRList = Document{
	Name: "PRList",
	Text: `query PRList($fullPath: ID!, $state: MergeRequestState, $first: Int!, $after: String, $mergeState: Boolean!, $reviews: Boolean!) {
  project(fullPath: $fullPath) {
    id fullPath
    mergeRequests(state: $state, first: $first, after: $after, sort: UPDATED_DESC) {
      pageInfo { hasNextPage endCursor }
      nodes {` + mergeRequestFields(" @include(if: $mergeState)") + `
      }
    }
  }
  queryComplexity { score limit }
}
`,
}

// PRRead is one merge request by its iid, decoded into
// [ProjectPullPayload].
var PRRead = Document{
	Name: "PRRead",
	Text: `query PRRead($fullPath: ID!, $iid: String!, $reviews: Boolean!) {
  project(fullPath: $fullPath) {
    id fullPath
    mergeRequest(iid: $iid) {` + mergeRequestFields("") + `
    }
  }
  queryComplexity { score limit }
}
`,
}

// The merge request documents' wire shapes.
type (
	// ProjectPullsPayload is [PRList]'s data.
	ProjectPullsPayload struct {
		Project *PullsProject `json:"project"`
	}

	// PullsProject is the project [PRList] answered.
	PullsProject struct {
		Pulls    *PullPage `json:"mergeRequests"`
		ID       string    `json:"id"`
		FullPath string    `json:"fullPath"`
	}

	// PullPage is one page of a project's merge requests.
	PullPage struct {
		PageInfo PageInfo  `json:"pageInfo"`
		Nodes    []DocPull `json:"nodes"`
	}

	// PageInfo is a connection's page position.
	PageInfo struct {
		EndCursor   string `json:"endCursor"`
		HasNextPage bool   `json:"hasNextPage"`
	}

	// ProjectPullPayload is [PRRead]'s data.
	ProjectPullPayload struct {
		Project *PullProject `json:"project"`
	}

	// PullProject is the project [PRRead] answered; Pull is nil where it
	// holds no merge request of that iid.
	PullProject struct {
		Pull     *DocPull `json:"mergeRequest"`
		ID       string   `json:"id"`
		FullPath string   `json:"fullPath"`
	}

	// DocPull is one merge request as the documents select it.
	DocPull struct { //nolint:govet // fieldalignment: the field order is the document's own selection order, so a reader compares this type against the query it decodes
		IID                 string        `json:"iid"`
		ProjectID           int64         `json:"projectId"`
		Title               string        `json:"title"`
		Description         string        `json:"description"`
		WebURL              string        `json:"webUrl"`
		CreatedAt           time.Time     `json:"createdAt"`
		UpdatedAt           time.Time     `json:"updatedAt"`
		State               string        `json:"state"`
		Draft               bool          `json:"draft"`
		Author              *DocAuthor    `json:"author"`
		SourceBranch        string        `json:"sourceBranch"`
		SourceProject       *DocPath      `json:"sourceProject"`
		TargetBranch        string        `json:"targetBranch"`
		DiffHeadSHA         string        `json:"diffHeadSha"`
		Mergeable           *bool         `json:"mergeable"`
		DetailedMergeStatus string        `json:"detailedMergeStatus"`
		AutoMergeEnabled    bool          `json:"autoMergeEnabled"`
		Labels              *DocLabels    `json:"labels"`
		UserNotesCount      *int          `json:"userNotesCount"`
		ApprovedBy          *DocCount     `json:"approvedBy"`
		Reviewers           *DocReviewers `json:"reviewers"`
		HeadPipeline        *DocPipeline  `json:"headPipeline"`
	}

	// DocAuthor is a merge request's author.
	DocAuthor struct {
		Username string `json:"username"`
		Bot      bool   `json:"bot"`
	}

	// DocPath is a project selected for its path.
	DocPath struct {
		FullPath string `json:"fullPath"`
	}

	// DocLabels is a labels connection.
	DocLabels struct {
		Nodes    []DocLabel `json:"nodes"`
		PageInfo PageInfo   `json:"pageInfo"`
		Count    int        `json:"count"`
	}

	// DocLabel is one label as a document selects it.
	DocLabel struct {
		Title       string `json:"title"`
		Color       string `json:"color"`
		Description string `json:"description"`
	}

	// DocCount is a countable connection selected for its count.
	DocCount struct {
		Count int `json:"count"`
	}

	// DocReviewers is a merge request's reviewers with their review state.
	DocReviewers struct {
		Nodes    []DocReviewer `json:"nodes"`
		PageInfo PageInfo      `json:"pageInfo"`
	}

	// DocReviewer is one reviewer's interaction with the merge request.
	DocReviewer struct {
		Interaction *struct {
			ReviewState string `json:"reviewState"`
		} `json:"mergeRequestInteraction"`
	}

	// DocPipeline is a merge request's head pipeline.
	DocPipeline struct {
		Status string `json:"status"`
	}
)
