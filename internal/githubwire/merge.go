package githubwire

import "time"

// MergeTarget is what a merge reads before its write, decoded into
// [DocTargetPayload]: the repository's id and allowed methods, and the pull
// request's node id, state, head, target branch, whether a merge queue
// takes its branch and its place in a stack. MergeTargetEnterprise is the
// same without the stack selection, which no GHES schema defines.
var (
	MergeTarget           = mergeTarget("MergeTarget", dotcomStack)
	MergeTargetEnterprise = mergeTarget("MergeTargetEnterprise", "")
)

func mergeTarget(name, stack string) Document {
	return Document{
		Name:    name,
		Absence: RepositoryRoot,
		Text: `query ` + name + `($owner: String!, $name: String!, $number: Int!) {` + rateLimitSelection + `
  repository(owner: $owner, name: $name) {
    databaseId nameWithOwner mergeCommitAllowed squashMergeAllowed rebaseMergeAllowed
    pullRequest(number: $number) {
      id state headRefOid baseRefName mergeStateStatus isMergeQueueEnabled autoMergeRequest { enabledAt }` + stack + `
    }
  }
}
`,
	}
}

// EnableAutoMerge arms a pull request's auto-merge, pinned to the head the
// call read (fpt schema enablePullRequestAutoMerge, EnablePullRequestAutoMergeInput).
var EnableAutoMerge = Document{
	Name: "EnableAutoMerge",
	Text: `mutation EnableAutoMerge($id: ID!, $head: GitObjectID, $method: PullRequestMergeMethod, $headline: String, $body: String, $email: String) {
  enablePullRequestAutoMerge(input: {pullRequestId: $id, expectedHeadOid: $head, mergeMethod: $method, commitHeadline: $headline, commitBody: $body, authorEmail: $email}) {
    pullRequest { autoMergeRequest { enabledAt } }
  }
}
`,
}

// DisableAutoMerge cancels a pull request's armed auto-merge (fpt schema
// disablePullRequestAutoMerge, DisablePullRequestAutoMergeInput).
var DisableAutoMerge = Document{
	Name: "DisableAutoMerge",
	Text: `mutation DisableAutoMerge($id: ID!) {
  disablePullRequestAutoMerge(input: {pullRequestId: $id}) { pullRequest { autoMergeRequest { enabledAt } } }
}
`,
}

// MergeState is one pull request's merge state, decoded into
// [DocStatePayload]: its state, merge commit and merging account, and its
// armed auto-merge with every fact GitHub states of it (fpt schema
// PullRequest.mergeCommit, mergedBy, autoMergeRequest; AutoMergeRequest).
var MergeState = Document{
	Name:    "MergeState",
	Absence: RepositoryRoot,
	Text: `query MergeState($owner: String!, $name: String!, $number: Int!) {` + rateLimitSelection + `
  repository(owner: $owner, name: $name) {
    databaseId nameWithOwner
    pullRequest(number: $number) {
      state url mergeCommit { oid } mergedBy { __typename login }
      autoMergeRequest { enabledAt enabledBy { login } mergeMethod commitHeadline commitBody authorEmail }
    }
  }
}
`,
}

type (
	// DocStatePayload is [MergeState]'s data.
	DocStatePayload struct {
		RateLimit  *DocRateLimit `json:"rateLimit"`
		Repository *struct {
			Pull *struct {
				MergeCommit *struct {
					OID string `json:"oid"`
				} `json:"mergeCommit"`
				MergedBy  *DocActor    `json:"mergedBy"`
				AutoMerge *DocArmFacts `json:"autoMergeRequest"`
				State     string       `json:"state"`
				URL       string       `json:"url"`
			} `json:"pullRequest"`
			NameWithOwner string `json:"nameWithOwner"`
			DatabaseID    int64  `json:"databaseId"`
		} `json:"repository"`
	}

	// DocArmFacts is an armed auto-merge as [MergeState] selects it.
	DocArmFacts struct {
		EnabledAt *time.Time `json:"enabledAt"`
		EnabledBy *DocActor  `json:"enabledBy"`
		Headline  *string    `json:"commitHeadline"`
		Body      *string    `json:"commitBody"`
		Email     *string    `json:"authorEmail"`
		Method    string     `json:"mergeMethod"`
	}

	// DocTargetPayload is [MergeTarget]'s data.
	DocTargetPayload struct {
		RateLimit  *DocRateLimit  `json:"rateLimit"`
		Repository *DocTargetRepo `json:"repository"`
	}

	// DocTargetRepo is the repository [MergeTarget] answered; Pull is nil
	// where it holds no such number.
	DocTargetRepo struct { //nolint:govet // fieldalignment: the field order is the document's own selection order
		DatabaseID    int64          `json:"databaseId"`
		NameWithOwner string         `json:"nameWithOwner"`
		MergeAllowed  bool           `json:"mergeCommitAllowed"`
		SquashAllowed bool           `json:"squashMergeAllowed"`
		RebaseAllowed bool           `json:"rebaseMergeAllowed"`
		Pull          *DocTargetPull `json:"pullRequest"`
	}

	// DocTargetPull is the pull request [MergeTarget] answered.
	DocTargetPull struct { //nolint:govet // fieldalignment: the field order is the document's own selection order
		ID               string         `json:"id"`
		State            string         `json:"state"`
		HeadRefOID       string         `json:"headRefOid"`
		BaseRefName      string         `json:"baseRefName"`
		MergeStateStatus string         `json:"mergeStateStatus"`
		MergeQueue       bool           `json:"isMergeQueueEnabled"`
		AutoMerge        *DocAutoMerge  `json:"autoMergeRequest"`
		StackEntry       *DocStackEntry `json:"stackEntry"`
	}

	// DocArmPayload is [EnableAutoMerge]'s data.
	DocArmPayload struct {
		Enable *struct {
			PullRequest *struct {
				AutoMergeRequest *DocAutoMerge `json:"autoMergeRequest"`
			} `json:"pullRequest"`
		} `json:"enablePullRequestAutoMerge"`
	}

	// AsyncResult is merge-async's answer and its result route's
	// (pull-request-merge-async-result in GitHub's REST description at
	// API version 2026-03-10).
	AsyncResult struct {
		Details *AsyncDetails `json:"details"`
		Status  string        `json:"status"`
	}

	// AsyncDetails is a merge-async answer's details: the pending request's
	// handle and options, or the message of a final answer.
	AsyncDetails struct {
		BypassRules     *bool  `json:"bypass_rules"`
		Message         string `json:"message"`
		UUID            string `json:"uuid"`
		MergeMethod     string `json:"merge_method"`
		MergeAction     string `json:"merge_action"`
		ExpectedHeadSHA string `json:"expected_head_sha"`
		SHA             string `json:"sha"`
	}
)

// Cost is the points the document charged, as its rate-limit block states.
func (p *DocTargetPayload) Cost() int {
	return p.RateLimit.charged()
}

// Cost is zero: a mutation's root selects no rate limit.
func (DocArmPayload) Cost() int { return 0 }

// Cost is the points the document charged, as its rate-limit block states.
func (p *DocStatePayload) Cost() int {
	return p.RateLimit.charged()
}
