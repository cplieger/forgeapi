package spec

// The pull request reads' rows: GitHub's and GitLab's list and read
// documents, and the Gitea family's REST pull routes with their per-row
// status and review reads.

// The pull request read methods.
const (
	methodListPRs = "Client.ListPRs"
	methodReadPR  = "Client.ReadPR"
)

// The pull request times one forge sends, which every other product's rows
// leave zero.
var (
	pullGitHubTimes = []Departure{
		{Field: fieldEditedAt, Kind: CannotSupply, Says: "zero: the pull request record carries no edit time"},
		{Field: fieldPublishedAt, Kind: CannotSupply, Says: "zero: the pull request record carries no publish time"},
	}
	pullGitLabTimes = []Departure{
		{Field: "PreparedAt", Kind: CannotSupply, Says: "zero: the pull request record carries no prepared time"},
		{Field: "MergeAfter", Kind: CannotSupply, Says: "zero: the pull request record carries no merge-after time"},
	}
	pullBuildTimes = []Departure{
		{Field: "LatestBuildStartedAt", Kind: CannotSupply, Says: "zero: the pull request record carries no build time"},
		{Field: "LatestBuildFinishedAt", Kind: CannotSupply, Says: "zero: the pull request record carries no build time"},
		{Field: "FirstDeployedToProductionAt", Kind: CannotSupply, Says: "zero: the pull request record carries no deployment time"},
	}
	pullDueDate = []Departure{{Field: fieldDueDate, Kind: CannotSupply, Says: "zero: pull requests carry no due date"}}
)

// gitlabPullChecks is how GitLab's head pipeline status departs from a fold,
// on a list's rows or on one read.
func gitlabPullChecks(prefix string) []Departure {
	return []Departure{
		{Field: prefix + "ClosedAt", Kind: DiffersInShape, Says: "zero on a merged merge request: GitLab sets latest_closed_at on a close alone (app/services/merge_request_metrics_service.rb:16-22)"},
		{Field: prefix + "Action.ChecksPassing", Kind: CannotSupply, Says: "0: the head pipeline's status is one value with no check under it, so no count is read"},
		{Field: prefix + "Action.ChecksTotal", Kind: CannotSupply, Says: "0: the head pipeline's status is one value with no check under it, so no count is read"},
		{Field: prefix + "Action.Approvals", Kind: DiffersInShape, Says: "approvedBy's count, every approval standing on the merge request, which a later request for changes does not withdraw"},
	}
}

// giteaPullGaps is what the Gitea family's pull record does not carry.
func giteaPullGaps(prefix string) []Departure {
	return []Departure{
		{Field: prefix + "Action.AutoMergeArmed", Kind: CannotSupply, Says: "SupportUnknown: no pull read answers a scheduled merge (routers/api/v1/repo/pull.go)"},
		{Field: prefix + "Action.MergeBlocked", Kind: DiffersInShape, Says: "read from the target branch's record, the head's statuses and the official reviews: none where every rule they show clears, unknown where mergeable is false, the branch is unreadable, the statuses or reviews were not read whole, a required context is a glob pattern, or an official request for changes, an official review request or a head behind its base stands, whose blocking rule only an administrator reads; a protected-file, signed-commit or instance-required workflow rule is not seen (services/pull/merge.go:580-624 at v1.27.3)"},
	}
}

// pullsEntries is the pull request reads on every product.
func pullsEntries() []Entry {
	const (
		githubRepoID = "GET /repositories/{id}"
		giteaPulls   = "GET /repos/{owner}/{repo}/pulls"
		giteaPull    = "GET /repos/{owner}/{repo}/pulls/{index}"
		giteaStatus  = "GET /repos/{owner}/{repo}/commits/{ref}/status"
		giteaReviews = "GET /repos/{owner}/{repo}/pulls/{index}/reviews"
		giteaRepo    = "GET /repos/{owner}/{repo}"
		giteaBranch  = "GET /repos/{owner}/{repo}/branches/{branch}"
		giteaBlocks  = "; unless WithMergeState(false), each open row's merge block from GET /api/v1/repos/{owner}/{repo}/branches/{branch}, once per distinct target branch; GET /api/v1/user once per connection where a row names requested reviewers, to tell the credential's own account among them"
		giteaFold    = "each row's head statuses, GET /api/v1/repos/{owner}/{repo}/commits/{sha}/status, one page, and its reviews, GET /api/v1/repos/{owner}/{repo}/pulls/{index}/reviews, one page, unless WithReviews(false), read in rotation order from the row after the client's RotationCursor; a row past StatusReadsPerInterval or StatusTimePerInterval is marked budget, and one the governor holds, a throttle answers or the deadline cuts, with every row not reached, reserve_held, rate_limited or budget"
	)
	doc := func(name, pool string, estimate, points int) Row {
		return Row{Name: name, Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: pool, Document: true, Estimate: estimate, Points: points, Redirect: RedirectFollow}
	}
	entry := func(method string, p Product, start string, rows []Row, text string, requests Requests, ds []Departure) Entry {
		return Entry{
			Method: method, Product: p, Variants: one(method[len("Client."):], start), Rows: rows,
			Exercises: text, Requests: requests, Support: Supported, Departures: ds,
		}
	}
	gitea := func(p Product, own []Departure) []Entry {
		reads := []Row{
			baseRead(p, giteaStatus, "page", "limit"), baseRead(p, giteaReviews, "page", "limit"), baseRead(p, "GET /settings/api"), baseRead(p, giteaRepo),
			baseRead(p, giteaBranch), baseRead(p, "GET /user"),
		}
		times := whole(pullGitHubTimes, pullGitLabTimes, pullBuildTimes)
		return []Entry{
			entry(methodListPRs, p, giteaPulls, append([]Row{baseRead(p, giteaPulls, "page", "limit", "state", "sort")}, reads...),
				"GET /api/v1/repos/{owner}/{repo}/pulls with state open, closed or all and sort=recentupdate, merged read as closed with the unmerged rows dropped; GET /api/v1/settings/api first where the client holds no max_response_items; then "+giteaFold+"; Page.RepoForgeID from the rows' base.repo_id, rows naming two answer_mismatch, and on a page with no row from GET /api/v1/repos/{owner}/{repo}; where the repository moved, the 301 its old path answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once to read its new home; X-Total-Count states the page's Total"+giteaBlocks,
				Requests{Min: 1, Max: 4, PerItemCeiling: 3, Paged: true},
				append(items(own, giteaPullGaps(""), times), Departure{Field: "Total, under WithState(ListStateMerged)", Kind: CannotSupply, Says: "nil: X-Total-Count counts the closed pull requests the route answered, merged or not"})),
			entry(methodReadPR, p, giteaPull, append([]Row{baseRead(p, giteaPull)}, reads...),
				"GET /api/v1/repos/{owner}/{repo}/pulls/{index}, a number naming no pull request in a repository the credential reads answering repo_or_pr_not_visible as the 404 cannot tell them apart; then its head's statuses up to StatusPages pages and one page of its reviews unless WithReviews(false), a full page marking the read pagination_cap with both counts unknown; where the repository moved, the 301 its old path answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once to read the new home the stale refusal carries; its merge block from GET /api/v1/repos/{owner}/{repo}/branches/{branch}; GET /api/v1/user once per connection where it names requested reviewers, to tell the credential's own account among them",
				Requests{Min: 1, Max: 8}, whole(own, giteaPullGaps(""), times)),
		}
	}
	entries := make([]Entry, 0, 8)
	entries = append(entries,
		entry(methodListPRs, GitHub, "PRList", []Row{doc("PRList", poolGraphQL, 6, 1), baseRead(GitHub, githubRepoID), githubVersions},
			"the PRList document, repository(owner, name).pullRequests by state, newest update first, at most 30 rows a page, each row's head commit rollup with one context beside the per-state count arrays, which keep the verdict and counts exact while the names stop at one, marked pagination_cap, and its first 10 review requests, a row whose requests continue with none naming the credential's account marked pagination_cap; Page.RepoForgeID from repository.databaseId; where the answer names the repository under another nameWithOwner, GET /repositories/{id} once reads its new home, and before it, on the connection's first REST request, GET /versions, which decides the API version pin",
			Requests{Min: 0, Max: 3, Paged: true}, append([]Departure{
				{Field: "Items[].Partial", Kind: DiffersInShape, Says: "forbidden with no verdict and no count on a row whose rollup GitHub refused a fine-grained token holding no Checks permission"},
			}, items(pullGitLabTimes, pullBuildTimes, pullDueDate)...)),
		entry(methodReadPR, GitHub, "PRRead", []Row{doc("PRRead", poolGraphQL, 1, 1), baseRead(GitHub, githubRepoID), githubVersions},
			"the PRRead document, repository(owner, name).pullRequest(number), its first 10 review requests, its head commit rollup 100 contexts a page up to StatusPages pages, each later page held to the first page's repository id; a resolved repository with no such number answers pr_not_found; where the answer names the repository under another nameWithOwner, GET /repositories/{id} once reads the new home the stale refusal carries, and before it, on the connection's first REST request, GET /versions, which decides the API version pin",
			Requests{Min: 1, Max: 5}, append([]Departure{
				{Field: "Partial", Kind: DiffersInShape, Says: "forbidden with no verdict and no count where GitHub refused the rollup to a fine-grained token holding no Checks permission"},
			}, whole(pullGitLabTimes, pullBuildTimes, pullDueDate)...)),
		entry(methodListPRs, GitLab, "PRList", []Row{doc("PRList", PoolGitLabAPI, 1, 0)},
			"the PRList document, project(fullPath).mergeRequests by state, sort UPDATED_DESC, at most 100 rows a page, each row's head pipeline status, approvals, reviewers with their review states, the requested ones those not yet reviewed, beside the query's currentUser, and labels; Page.RepoForgeID from project.id, a gid://gitlab/Project/ id, any other form refused validation, and each row's projectId held to it; a project whose fullPath differs from the path sent answers answer_mismatch",
			Requests{Min: 0, Max: 1, Paged: true}, append(append(gitlabPullChecks("Items[]."),
				Departure{Field: fieldTotal, Kind: CannotSupply, Says: "nil: the document selects no count"}),
				items(pullGitHubTimes, pullDueDate, []Departure{
					{Field: "LatestBuildStartedAt", Kind: CannotSupply, Says: "zero: the document's MergeRequest carries no build time, which ReadPR reads from the merge requests API"},
					{Field: "LatestBuildFinishedAt", Kind: CannotSupply, Says: "zero: the document's MergeRequest carries no build time, which ReadPR reads from the merge requests API"},
					{Field: "FirstDeployedToProductionAt", Kind: CannotSupply, Says: "zero: the document's MergeRequest carries no deployment time, which ReadPR reads from the merge requests API"},
				})...)),
		entry(methodReadPR, GitLab, "PRRead", []Row{doc("PRRead", PoolGitLabAPI, 1, 0), baseRead(GitLab, "GET /projects/{id}/merge_requests/{iid}")},
			"the PRRead document, project(fullPath).mergeRequest(iid); a resolved project with no such iid answers pr_not_found; then GET /api/v4/projects/{id}/merge_requests/{iid} by the project id the document answered, for the build and deployment times only that answer carries, which a token unable to read builds reads null",
			Requests{Min: 1, Max: 2}, append(gitlabPullChecks(""), whole(pullGitHubTimes, pullDueDate)...)),
	)
	return append(append(entries, gitea(Gitea, issueGitea)...), gitea(Forgejo, issueForgejo)...)
}
