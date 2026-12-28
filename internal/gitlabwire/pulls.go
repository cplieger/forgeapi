package gitlabwire

import (
	"time"

	"github.com/cplieger/forgeapi/v3/internal/relay"
)

// mergeRequestFields is the merge request selection both documents share,
// its merge state behind gate. reviewers' and assignees' max page size is
// Issuable::MAX_NUMBER_OF_ASSIGNEES_OR_REVIEWERS, 100
// (app/graphql/types/merge_request_type.rb:292-297 at v19.6.3-ee); reviewers
// are read whatever $reviews says, since they name the requested ones.
func mergeRequestFields(gate string) string {
	return `
      iid projectId title description webUrl createdAt updatedAt mergedAt closedAt preparedAt mergeAfter state draft
      author { username bot }
      sourceBranch sourceProject { fullPath } targetBranch diffHeadSha
      mergeable` + gate + `
      detailedMergeStatus` + gate + `
      autoMergeEnabled
      assignees(first: 100) { pageInfo { hasNextPage } nodes { username } }
      labels(first: 100) { count pageInfo { hasNextPage } nodes { title color description } }
      userNotesCount
      approvedBy @include(if: $reviews) { count }
      reviewers(first: 100) { pageInfo { hasNextPage } nodes { id mergeRequestInteraction { reviewState } } }
      headPipeline { status }`
}

// PRList is one page of a project's merge requests, decoded into
// [ProjectPullsPayload], newest update first.
var PRList = Document{
	Name: "PRList",
	Text: `query PRList($fullPath: ID!, $state: MergeRequestState, $first: Int!, $after: String, $mergeState: Boolean!, $reviews: Boolean!, $updatedAfter: Time) {
  project(fullPath: $fullPath) {
    id fullPath
    mergeRequests(state: $state, updatedAfter: $updatedAfter, first: $first, after: $after, sort: UPDATED_DESC) {
      pageInfo { hasNextPage endCursor }
      nodes {` + mergeRequestFields(" @include(if: $mergeState)") + `
      }
    }
  }
  currentUser { id }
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
  currentUser { id }
  queryComplexity { score limit }
}
`,
}

// RerunHead is a merge request's head and the pipeline GitLab matches to it
// (app/graphql/types/merge_request_type.rb:35,210 at v19.6.3-ee, the
// pipeline's project naming a fork's), decoded into [RerunHeadPayload].
var RerunHead = Document{
	Name: "RerunHead",
	Text: `query RerunHead($fullPath: ID!, $iid: String!) {
  project(fullPath: $fullPath) {
    id fullPath
    mergeRequest(iid: $iid) {
      diffHeadSha
      headPipeline { id status project { id } }
    }
  }
  queryComplexity { score limit }
}
`,
}

// The merge request documents' wire shapes.
type (
	// ProjectPullsPayload is [PRList]'s data; CurrentUser is nil on an
	// anonymous request.
	ProjectPullsPayload struct {
		Project     *PullsProject `json:"project"`
		CurrentUser *DocID        `json:"currentUser"`
	}

	// DocID is a node selected for its global id.
	DocID struct {
		ID string `json:"id"`
	}

	// PullsProject is the project [PRList] answered.
	PullsProject struct {
		Pulls    *PullPage `json:"mergeRequests"`
		ID       string    `json:"id"`
		FullPath string    `json:"fullPath"`
	}

	// PullPage is one page of a project's merge requests.
	PullPage struct {
		PageInfo relay.PageInfo `json:"pageInfo"`
		Nodes    []DocPull      `json:"nodes"`
	}

	// ProjectPullPayload is [PRRead]'s data.
	ProjectPullPayload struct {
		Project     *PullProject `json:"project"`
		CurrentUser *DocID       `json:"currentUser"`
	}

	// RerunHeadPayload is [RerunHead]'s data.
	RerunHeadPayload struct {
		Project *RerunProject `json:"project"`
	}

	// RerunProject is the project [RerunHead] answered; Pull is nil where it
	// holds no merge request of that iid.
	RerunProject struct {
		Pull *struct {
			HeadPipeline *struct {
				Project *DocID `json:"project"`
				ID      string `json:"id"`
				Status  string `json:"status"`
			} `json:"headPipeline"`
			DiffHeadSHA string `json:"diffHeadSha"`
		} `json:"mergeRequest"`
		ID       string `json:"id"`
		FullPath string `json:"fullPath"`
	}

	// PullProject is the project [PRRead] answered; Pull is nil where it
	// holds no merge request of that iid.
	PullProject struct {
		Pull     *DocPull `json:"mergeRequest"`
		ID       string   `json:"id"`
		FullPath string   `json:"fullPath"`
	}

	// DocPull is one merge request as the documents select it.
	DocPull struct {
		IID                 string        `json:"iid"`
		ProjectID           int64         `json:"projectId"`
		Title               string        `json:"title"`
		Description         string        `json:"description"`
		WebURL              string        `json:"webUrl"`
		CreatedAt           time.Time     `json:"createdAt"`
		UpdatedAt           time.Time     `json:"updatedAt"`
		MergedAt            *time.Time    `json:"mergedAt"`
		ClosedAt            *time.Time    `json:"closedAt"`
		PreparedAt          *time.Time    `json:"preparedAt"`
		MergeAfter          *time.Time    `json:"mergeAfter"`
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
		Assignees           *DocAssignees `json:"assignees"`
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

	// DocAssignees is a merge request's assignees.
	DocAssignees struct {
		PageInfo relay.PageInfo `json:"pageInfo"`
		Nodes    []DocAuthor    `json:"nodes"`
	}

	// DocPath is a project selected for its path.
	DocPath struct {
		FullPath string `json:"fullPath"`
	}

	// DocLabels is a labels connection.
	DocLabels struct {
		PageInfo relay.PageInfo `json:"pageInfo"`
		Nodes    []DocLabel     `json:"nodes"`
		Count    int            `json:"count"`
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
		PageInfo relay.PageInfo `json:"pageInfo"`
		Nodes    []DocReviewer  `json:"nodes"`
	}

	// DocReviewer is one reviewer, by its global id, and its interaction
	// with the merge request.
	DocReviewer struct {
		Interaction *struct {
			ReviewState string `json:"reviewState"`
		} `json:"mergeRequestInteraction"`
		ID string `json:"id"`
	}

	// DocPipeline is a merge request's head pipeline.
	DocPipeline struct {
		Status string `json:"status"`
	}

	// RestPullRow is a merge request row of the merge request lists, the
	// MergeRequestBasic entity (lib/api/entities/merge_request_basic.rb at
	// v19.6.3-ee); its labels are objects under with_labels_details.
	RestPullRow struct {
		IID                 int         `json:"iid"`
		ProjectID           int64       `json:"project_id"`
		Title               string      `json:"title"`
		Description         string      `json:"description"`
		State               string      `json:"state"`
		Draft               bool        `json:"draft"`
		Author              *RestUser   `json:"author"`
		Assignees           []RestUser  `json:"assignees"`
		Reviewers           []RestUser  `json:"reviewers"`
		WebURL              string      `json:"web_url"`
		CreatedAt           time.Time   `json:"created_at"`
		UpdatedAt           time.Time   `json:"updated_at"`
		MergedAt            *time.Time  `json:"merged_at"`
		ClosedAt            *time.Time  `json:"closed_at"`
		PreparedAt          *time.Time  `json:"prepared_at"`
		MergeAfter          *time.Time  `json:"merge_after"`
		SourceBranch        string      `json:"source_branch"`
		TargetBranch        string      `json:"target_branch"`
		SourceProjectID     *int64      `json:"source_project_id"`
		TargetProjectID     int64       `json:"target_project_id"`
		SHA                 string      `json:"sha"`
		DetailedMergeStatus string      `json:"detailed_merge_status"`
		AutoMerge           *bool       `json:"merge_when_pipeline_succeeds"`
		Labels              IssueLabels `json:"labels"`
		UserNotesCount      *int        `json:"user_notes_count"`
		References          *References `json:"references"`
	}

	// RestPull is the times the merge requests API's single answer adds to
	// the documents' (lib/api/entities/merge_request.rb:24-49 at
	// v19.6.3-ee), each null where its build or deployment never happened
	// or the token cannot read builds.
	RestPull struct {
		LatestBuildStartedAt        *time.Time `json:"latest_build_started_at"`
		LatestBuildFinishedAt       *time.Time `json:"latest_build_finished_at"`
		FirstDeployedToProductionAt *time.Time `json:"first_deployed_to_production_at"`
		IID                         int        `json:"iid"`
		ProjectID                   int64      `json:"project_id"`
	}
)

// RestPullRecord is a merge request as the create and update routes answer
// it, the MergeRequest entity: a list row's keys and the single answer's
// times (lib/api/entities/merge_request.rb:24-49 at v19.6.3-ee).
type RestPullRecord struct {
	LatestBuildStartedAt        *time.Time `json:"latest_build_started_at"`
	LatestBuildFinishedAt       *time.Time `json:"latest_build_finished_at"`
	FirstDeployedToProductionAt *time.Time `json:"first_deployed_to_production_at"`
	RestPullRow
}

// The merge request mutations, each answering its payload's errors
// (app/graphql/mutations/merge_requests/set_draft.rb, request_changes.rb
// and set_reviewers.rb at v19.6.3-ee, the operation mode a
// MutationOperationModeEnum member). A mutation's root selects no query
// complexity.
var (
	SetDraft = Document{
		Name: "SetDraft",
		Text: `mutation SetDraft($projectPath: ID!, $iid: String!, $draft: Boolean!) {
  mergeRequestSetDraft(input: {projectPath: $projectPath, iid: $iid, draft: $draft}) { errors }
}
`,
	}
	RequestChanges = Document{
		Name: "RequestChanges",
		Text: `mutation RequestChanges($projectPath: ID!, $iid: String!) {
  mergeRequestRequestChanges(input: {projectPath: $projectPath, iid: $iid}) { errors }
}
`,
	}
	AddReviewers = Document{
		Name: "AddReviewers",
		Text: `mutation AddReviewers($projectPath: ID!, $iid: String!, $reviewers: [String!]!) {
  mergeRequestSetReviewers(input: {projectPath: $projectPath, iid: $iid, reviewerUsernames: $reviewers, operationMode: APPEND}) { errors }
}
`,
	}
)

// MutationPayload is a merge request mutation's data: its one root field's
// errors, null where the mutation resolved nothing.
type MutationPayload map[string]*struct {
	Errors []string `json:"errors"`
}
