package githubwire

import (
	"encoding/json"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/relay"
)

// CommitRollupPageSize is the most contexts [CommitRollup] asks for on one
// page, the connection's largest first argument.
const CommitRollupPageSize = 100

// CommitRollup is one commit's status rollup, decoded into
// [DocCommitPayload]. It addresses the commit by expression, so a branch or
// a tag resolves as a commit id does. The per-state count arrays describe the
// whole collection, so a fold over them is exact from any page. A status
// context selects createdAt alone: its updatedAt is served only from
// Enterprise Server 3.22 (ghes-3.19 schema, type StatusContext).
var CommitRollup = Document{
	Name:    "CommitRollup",
	Absence: RepositoryRoot,
	Text: `query CommitRollup($owner: String!, $name: String!, $ref: String!, $first: Int!, $after: String) {` + rateLimitSelection + `
  repository(owner: $owner, name: $name) {
    databaseId nameWithOwner
    object(expression: $ref) {
      __typename
      ... on Commit {
        id oid
        statusCheckRollup {
          contexts(first: $first, after: $after) {
            totalCount
            checkRunCountsByState { state count }
            statusContextCountsByState { state count }
            pageInfo { hasNextPage endCursor }
            nodes {
              __typename
              ... on StatusContext { context description targetUrl state createdAt }
              ... on CheckRun { name conclusion status detailsUrl startedAt completedAt }
            }
          }
        }
      }
    }
  }
}
`,
}

type (
	// DocCommitPayload is [CommitRollup]'s data.
	DocCommitPayload struct {
		RateLimit  *DocRateLimit  `json:"rateLimit"`
		Repository *DocCommitRepo `json:"repository"`
	}

	// DocCommitRepo is the repository [CommitRollup] answered.
	DocCommitRepo struct {
		Object        *DocCommitObject `json:"object"`
		NameWithOwner string           `json:"nameWithOwner"`
		DatabaseID    int64            `json:"databaseId"`
	}

	// DocCommitObject is the object the ref resolved to, Typename naming
	// its kind; ID and OID are empty on any object but a commit. ID is the
	// commit's node id, which names its repository and its oid alike
	// through a pull request's commits and through the repository's object.
	DocCommitObject struct {
		Rollup   *DocRollup `json:"statusCheckRollup"`
		Typename string     `json:"__typename"`
		ID       string     `json:"id"`
		OID      string     `json:"oid"`
	}

	// DocRollup is a commit's status rollup.
	DocRollup struct {
		Contexts *DocContexts `json:"contexts"`
	}

	// DocContexts is one page of a rollup's contexts.
	DocContexts struct {
		CheckRunCounts      []DocStateCount `json:"checkRunCountsByState"`
		StatusContextCounts []DocStateCount `json:"statusContextCountsByState"`
		PageInfo            relay.PageInfo  `json:"pageInfo"`
		Nodes               []DocContext    `json:"nodes"`
		TotalCount          int             `json:"totalCount"`
	}

	// DocStateCount is one member of a count array.
	DocStateCount struct {
		State string `json:"state"`
		Count int    `json:"count"`
	}

	// DocContext is one node of the contexts union: a StatusContext carries
	// context and state, a CheckRun name, status and conclusion.
	DocContext struct { //nolint:govet // fieldalignment: the field order is the document's own selection order, so a reader compares this type against the query it decodes
		Typename    string     `json:"__typename"`
		Context     string     `json:"context"`
		Description string     `json:"description"`
		TargetURL   string     `json:"targetUrl"`
		State       string     `json:"state"`
		CreatedAt   time.Time  `json:"createdAt"`
		Name        string     `json:"name"`
		Conclusion  string     `json:"conclusion"`
		Status      string     `json:"status"`
		DetailsURL  string     `json:"detailsUrl"`
		StartedAt   *time.Time `json:"startedAt"`
		CompletedAt *time.Time `json:"completedAt"`
	}

	// RestStatus is a commit status as its create route answers it
	// (https://docs.github.com/en/rest/commits/statuses?apiVersion=2026-03-10#create-a-commit-status).
	RestStatus struct {
		CreatedAt   time.Time `json:"created_at"`
		UpdatedAt   time.Time `json:"updated_at"`
		State       string    `json:"state"`
		Description string    `json:"description"`
		TargetURL   string    `json:"target_url"`
		Context     string    `json:"context"`
	}
)

// Cost is the points the document charged, as its rate-limit block states.
func (p *DocCommitPayload) Cost() int {
	return p.RateLimit.charged()
}

// ErrorPath is an envelope error's path as strings and indices.
func (e *DocError) ErrorPath() []any {
	var path []any
	if json.Unmarshal(e.Path, &path) != nil {
		return nil
	}
	return path
}
