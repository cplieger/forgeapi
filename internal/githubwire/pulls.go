package githubwire

import (
	"time"

	"github.com/cplieger/forgeapi/v3/internal/relay"
)

// pullRequestFields is the pull request selection both documents share, its
// check contexts paged by contextsPage. mergeable and mergeStateStatus
// answer different questions: GitHub answers MERGEABLE beside BLOCKED.
// latestOpinionatedReviews is already the latest opinionated review per
// reviewer; reviews' last one leaves out the caller's own pending review; and
// labels(first: 100) and assignees(first: 10) are GitHub's
// per-row limits
// (https://docs.github.com/en/issues/tracking-your-work-with-issues/using-issues/assigning-issues-and-pull-requests-to-other-github-users). A
// review request leaves reviewRequests once its reviewer reviews. stack is
// the stack selection, which only github.com's schema defines.
func pullRequestFields(contextsPage, stack string) string {
	return `
        number title body url createdAt updatedAt mergedAt closedAt lastEditedAt publishedAt isDraft state
        author { __typename login }
        headRefName headRepository { nameWithOwner } baseRefName headRefOid
        mergeable @include(if: $mergeState)
        mergeStateStatus @include(if: $mergeState)
        autoMergeRequest { enabledAt }
        isMergeQueueEnabled` + stack + `
        labels(first: 100) { totalCount nodes { name color description } }
        assignees(first: 10) { totalCount nodes { login } }
        totalCommentsCount
        latestOpinionatedReviews(first: 20) @include(if: $reviews) { totalCount nodes { state commit { oid } } }
        comments(last: 10) @include(if: $lastWords) { nodes { author { __typename login } createdAt } }
        reviews(last: 10, states: [APPROVED, CHANGES_REQUESTED, COMMENTED, DISMISSED]) @include(if: $lastWords) { nodes { author { __typename login } submittedAt } }
        reviewRequests(first: 10) { totalCount nodes { requestedReviewer { __typename ... on User { isViewer } } } }
        commits(last: 1) {
          nodes {
            commit {
              id oid
              statusCheckRollup {
                contexts(` + contextsPage + `) {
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
        }`
}

// PRList is one page of a repository's pull requests, decoded into
// [DocPullsPayload], newest update first. Each row selects one check
// context: the per-state counts describe the whole collection, so a row's
// verdict is exact from any page, and a hundred contexts a row would
// multiply the answer for names a list does not need. PRListEnterprise
// is the same without the stack selection.
var (
	PRList           = prList("PRList", dotcomStack)
	PRListEnterprise = prList("PRListEnterprise", "")
)

func prList(name, stack string) Document {
	return Document{
		Name:    name,
		Absence: RepositoryRoot,
		Text: `query ` + name + `($owner: String!, $name: String!, $first: Int!, $after: String, $states: [PullRequestState!], $mergeState: Boolean!, $reviews: Boolean!, $lastWords: Boolean!) {` + rateLimitSelection + `
  repository(owner: $owner, name: $name) {
    databaseId nameWithOwner
    pullRequests(first: $first, after: $after, states: $states, orderBy: {field: UPDATED_AT, direction: DESC}) {
      totalCount
      pageInfo { hasNextPage endCursor }
      nodes {` + pullRequestFields("first: 1", stack) + `
      }
    }
  }
}
`,
	}
}

// PRListPageCeiling is the most rows [PRList] asks for on one page where
// [PullsLeanCeiling] does not hold: a page
// of 50 rows, each carrying its rollup and merge state, answered 502 after
// 10.8 to 12 s on 8 of 15 attempts against repositories of 1,355 and 3,128
// open pull requests, where 30 answered every attempt within 9.1 s.
const PRListPageCeiling = 30

// PRMine is one page of a cross-repository pull request search, decoded
// into [DocPullSearchPayload]; each row names its own repository and, like
// [PRList]'s, selects one check context beside the per-state counts;
// PRMineEnterprise is the same without the stack selection.
var (
	PRMine           = prMine("PRMine", dotcomStack)
	PRMineEnterprise = prMine("PRMineEnterprise", "")
)

func prMine(name, stack string) Document {
	return Document{
		Name: name,
		Text: `query ` + name + `($q: String!, $first: Int!, $after: String, $mergeState: Boolean!, $reviews: Boolean!, $lastWords: Boolean!) {` + rateLimitSelection + `
  search(query: $q, type: ISSUE, first: $first, after: $after) {
    issueCount
    pageInfo { hasNextPage endCursor }
    nodes {
      __typename
      ... on PullRequest {` + pullRequestFields("first: 1", stack) + `
        repository { databaseId nameWithOwner }
      }
    }
  }
}
`,
	}
}

// PRMinePageCeiling is the most rows [PRMine] asks for on one page where
// [PullsLeanCeiling] does not hold: a page
// of 25 answered 502 on 2 of 5 attempts under an owner holding 57,746 open
// pull requests, 20 answered in up to 10.2 s, and 15 answered every attempt
// within 8.1 s.
const PRMinePageCeiling = 15

// PullsLeanCeiling is the most rows [PRList] and [PRMine] ask for on one page
// with neither merge state, reviews nor last words: 16 of 16 pages of 50
// answered within 7.0 s on 28 December 2026, against two repositories with
// thousands of open pull requests and an owner's search, where 100 rows of the
// search answered 502.
const PullsLeanCeiling = 50

// PRRead is one pull request, decoded into [DocPullPayload], with its head
// commit's first page of check contexts, the rest read by [CommitRollup] at
// that commit; PRReadEnterprise is the same without the stack selection.
var (
	PRRead           = prRead("PRRead", dotcomStack)
	PRReadEnterprise = prRead("PRReadEnterprise", "")
)

func prRead(name, stack string) Document {
	return Document{
		Name:    name,
		Absence: RepositoryRoot,
		Text: `query ` + name + `($owner: String!, $name: String!, $number: Int!, $mergeState: Boolean!, $reviews: Boolean!, $lastWords: Boolean!) {` + rateLimitSelection + `
  repository(owner: $owner, name: $name) {
    databaseId nameWithOwner
    pullRequest(number: $number) {` + pullRequestFields("first: 100", stack) + `
    }
  }
}
`,
	}
}

// dotcomStack selects a pull request's place in a stack, which no GHES
// schema through 3.23 defines (fpt schema PullRequest.stackEntry).
const dotcomStack = " stackEntry { position }"

// The pull request routes' wire shapes
// (https://docs.github.com/en/rest/pulls/pulls?apiVersion=2026-03-10).
type (
	// RestPull is a pull request record, the pull-request schema the
	// create, update and single read answer.
	RestPull struct {
		Number         int          `json:"number"`
		NodeID         string       `json:"node_id"`
		State          string       `json:"state"`
		Title          string       `json:"title"`
		Body           string       `json:"body"`
		User           *RestUser    `json:"user"`
		WebURL         string       `json:"html_url"`
		CreatedAt      time.Time    `json:"created_at"`
		UpdatedAt      time.Time    `json:"updated_at"`
		ClosedAt       *time.Time   `json:"closed_at"`
		MergedAt       *time.Time   `json:"merged_at"`
		Draft          bool         `json:"draft"`
		Labels         []RestLabel  `json:"labels"`
		Assignees      []RestUser   `json:"assignees"`
		Head           *RestPullRef `json:"head"`
		Base           *RestPullRef `json:"base"`
		Comments       *int         `json:"comments"`
		ReviewComments *int         `json:"review_comments"`
		AutoMerge      *struct{}    `json:"auto_merge"`
	}

	// RestPullRef is one side of a pull request: its branch, head commit and
	// repository, null where the repository is gone.
	RestPullRef struct {
		Repo *RestPullRepo `json:"repo"`
		Ref  string        `json:"ref"`
		SHA  string        `json:"sha"`
	}

	// RestPullRepo is the repository one side of a pull request lives in.
	RestPullRepo struct {
		FullName string `json:"full_name"`
		ID       int64  `json:"id"`
	}
)

// The pull request documents' wire shapes.
type (
	// DocPullsPayload is [PRList]'s data.
	DocPullsPayload struct {
		RateLimit  *DocRateLimit `json:"rateLimit"`
		Repository *DocPullsRepo `json:"repository"`
	}

	// DocPullsRepo is the repository [PRList] answered.
	DocPullsRepo struct {
		Pulls         *DocPullPage `json:"pullRequests"`
		NameWithOwner string       `json:"nameWithOwner"`
		DatabaseID    int64        `json:"databaseId"`
	}

	// DocPullPage is one page of a repository's pull requests.
	DocPullPage struct {
		PageInfo   relay.PageInfo `json:"pageInfo"`
		Nodes      []DocPull      `json:"nodes"`
		TotalCount int            `json:"totalCount"`
	}

	// DocPullPayload is [PRRead]'s data.
	DocPullPayload struct {
		RateLimit  *DocRateLimit `json:"rateLimit"`
		Repository *DocPullRepo  `json:"repository"`
	}

	// DocPullRepo is the repository [PRRead] answered; Pull is nil where it
	// holds no pull request of that number.
	DocPullRepo struct {
		Pull          *DocPull `json:"pullRequest"`
		NameWithOwner string   `json:"nameWithOwner"`
		DatabaseID    int64    `json:"databaseId"`
	}

	// DocPullSearchPayload is [PRMine]'s data.
	DocPullSearchPayload struct {
		RateLimit *DocRateLimit  `json:"rateLimit"`
		Search    *DocPullSearch `json:"search"`
	}

	// DocPullSearch is one page of the search connection.
	DocPullSearch struct {
		PageInfo   relay.PageInfo   `json:"pageInfo"`
		Nodes      []*DocSearchPull `json:"nodes"`
		IssueCount int              `json:"issueCount"`
	}

	// DocSearchPull is one search row, a pull request where Typename says
	// so, naming its repository.
	DocSearchPull struct {
		DocPull
		Repository *DocSearchRepo `json:"repository"`
		Typename   string         `json:"__typename"`
	}

	// DocSearchRepo is the repository a search row belongs to.
	DocSearchRepo struct {
		NameWithOwner string `json:"nameWithOwner"`
		DatabaseID    int64  `json:"databaseId"`
	}

	// DocPull is one pull request as the documents select it.
	DocPull struct {
		Number           int             `json:"number"`
		Title            string          `json:"title"`
		Body             string          `json:"body"`
		URL              string          `json:"url"`
		CreatedAt        time.Time       `json:"createdAt"`
		UpdatedAt        time.Time       `json:"updatedAt"`
		MergedAt         *time.Time      `json:"mergedAt"`
		ClosedAt         *time.Time      `json:"closedAt"`
		LastEditedAt     *time.Time      `json:"lastEditedAt"`
		PublishedAt      *time.Time      `json:"publishedAt"`
		IsDraft          bool            `json:"isDraft"`
		State            string          `json:"state"`
		Author           *DocActor       `json:"author"`
		HeadRefName      string          `json:"headRefName"`
		HeadRepository   *DocRepoRef     `json:"headRepository"`
		BaseRefName      string          `json:"baseRefName"`
		HeadRefOID       string          `json:"headRefOid"`
		Mergeable        string          `json:"mergeable"`
		MergeStateStatus string          `json:"mergeStateStatus"`
		AutoMergeRequest *DocAutoMerge   `json:"autoMergeRequest"`
		MergeQueue       bool            `json:"isMergeQueueEnabled"`
		StackEntry       *DocStackEntry  `json:"stackEntry"`
		Labels           *DocLabels      `json:"labels"`
		Assignees        *DocAssignees   `json:"assignees"`
		Comments         *int            `json:"totalCommentsCount"`
		Reviews          *DocReviews     `json:"latestOpinionatedReviews"`
		ReviewRequests   *DocRequests    `json:"reviewRequests"`
		LastComments     *DocWords       `json:"comments"`
		LastReviews      *DocWords       `json:"reviews"`
		Commits          *DocPullCommits `json:"commits"`
	}

	// DocStackEntry is a pull request's place in a stack; its presence is
	// the stacked answer.
	DocStackEntry struct {
		Position int `json:"position"`
	}

	// DocAutoMerge is a pull request's armed auto-merge request; its
	// presence is the armed answer.
	DocAutoMerge struct {
		EnabledAt *time.Time `json:"enabledAt"`
	}

	// DocReviews is a pull request's latest opinionated review per
	// reviewer, nil where the document left it out.
	DocReviews struct {
		Nodes      []DocReview `json:"nodes"`
		TotalCount int         `json:"totalCount"`
	}

	// DocReview is one review's state and the commit it was given for, null
	// where that commit is gone.
	DocReview struct {
		Commit *struct {
			OID string `json:"oid"`
		} `json:"commit"`
		State string `json:"state"`
	}

	// DocRequests is a pull request's first review requests.
	DocRequests struct {
		Nodes      []DocRequest `json:"nodes"`
		TotalCount int          `json:"totalCount"`
	}

	// DocRequest is one review request; Reviewer is nil where the
	// credential cannot read the reviewer.
	DocRequest struct {
		Reviewer *DocReviewer `json:"requestedReviewer"`
	}

	// DocReviewer is a requested reviewer, IsViewer set on a User that is
	// the credential's own account.
	DocReviewer struct {
		Typename string `json:"__typename"`
		IsViewer bool   `json:"isViewer"`
	}

	// DocPullCommits is a pull request's last commit.
	DocPullCommits struct {
		Nodes []DocPullCommit `json:"nodes"`
	}

	// DocPullCommit is one node of the commits connection.
	DocPullCommit struct {
		Commit *DocCommitObject `json:"commit"`
	}
)

// Head is the pull request's head commit, its last commit node, nil where
// none was answered.
func (p *DocPull) Head() *DocCommitObject {
	if p.Commits == nil || len(p.Commits.Nodes) == 0 {
		return nil
	}
	return p.Commits.Nodes[len(p.Commits.Nodes)-1].Commit
}

// Rollup is the status rollup of the pull request's head commit, nil where
// none was answered.
func (p *DocPull) Rollup() *DocRollup {
	if c := p.Head(); c != nil {
		return c.Rollup
	}
	return nil
}

// Cost is the points the document charged, as its rate-limit block states.
func (p *DocPullsPayload) Cost() int {
	return p.RateLimit.charged()
}

// Cost is the points the document charged, as its rate-limit block states.
func (p *DocPullSearchPayload) Cost() int {
	return p.RateLimit.charged()
}

// Cost is the points the document charged, as its rate-limit block states.
func (p *DocPullPayload) Cost() int {
	return p.RateLimit.charged()
}

// The pull request mutations, addressed by the pull request's node id
// (fpt schema: markPullRequestReadyForReview, convertPullRequestToDraft,
// updatePullRequestBranch). A mutation's root selects no rate limit.
var (
	MarkReady = Document{
		Name: "MarkReady",
		Text: `mutation MarkReady($id: ID!) {
  markPullRequestReadyForReview(input: {pullRequestId: $id}) { pullRequest { isDraft } }
}
`,
	}
	ConvertToDraft = Document{
		Name: "ConvertToDraft",
		Text: `mutation ConvertToDraft($id: ID!) {
  convertPullRequestToDraft(input: {pullRequestId: $id}) { pullRequest { isDraft } }
}
`,
	}
	UpdateBranch = Document{
		Name: "UpdateBranch",
		Text: `mutation UpdateBranch($id: ID!, $head: GitObjectID, $method: PullRequestBranchUpdateMethod) {
  updatePullRequestBranch(input: {pullRequestId: $id, expectedHeadOid: $head, updateMethod: $method}) { pullRequest { headRefOid } }
}
`,
	}
)

// DocMutationPayload is a pull request mutation's data, which the caller
// reads for no field.
type DocMutationPayload map[string]any

// Cost is zero: a mutation's root selects no rate limit.
func (DocMutationPayload) Cost() int { return 0 }
