package spec

// The pull request reads' rows: GitHub's and GitLab's list and read
// documents, and the Gitea family's REST pull routes with their per-row
// status and review reads.

// The pull request read methods.
const (
	methodListPRs = "Client.ListPRs"
	methodReadPR  = "Client.ReadPR"
)

// gitlabPullChecks is how GitLab's head pipeline status departs from a fold,
// on a list's rows or on one read.
func gitlabPullChecks(prefix string) []Departure {
	return []Departure{
		{Field: prefix + "Action.ChecksPassing", Kind: CannotSupply, Says: "0: the head pipeline's status is one value with no check under it, so no count is read"},
		{Field: prefix + "Action.ChecksTotal", Kind: CannotSupply, Says: "0: the head pipeline's status is one value with no check under it, so no count is read"},
		{Field: prefix + "Action.Approvals", Kind: DiffersInShape, Says: "approvedBy's count, every approval standing on the merge request, which a later request for changes does not withdraw"},
	}
}

// giteaPullGaps is what the Gitea family's pull record does not carry.
func giteaPullGaps(prefix string) []Departure {
	return []Departure{
		{Field: prefix + "Action.AutoMergeArmed", Kind: CannotSupply, Says: "SupportUnknown: no pull read answers a scheduled merge (routers/api/v1/repo/pull.go)"},
		{Field: prefix + "Action.MergeBlocked", Kind: CannotSupply, Says: "MergeBlockUnknown: the pull record carries mergeable alone"},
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
		reads := []Row{baseRead(p, giteaStatus, "page", "limit"), baseRead(p, giteaReviews, "page", "limit"), baseRead(p, "GET /settings/api"), baseRead(p, giteaRepo)}
		return []Entry{
			entry(methodListPRs, p, giteaPulls, append([]Row{baseRead(p, giteaPulls, "page", "limit", "state", "sort")}, reads...),
				"GET /api/v1/repos/{owner}/{repo}/pulls with state open, closed or all and sort=recentupdate, merged read as closed with the unmerged rows dropped; GET /api/v1/settings/api first where the client holds no max_response_items; then "+giteaFold+"; Page.RepoForgeID from the rows' base.repo_id, rows naming two answer_mismatch, and on a page with no row from GET /api/v1/repos/{owner}/{repo}; where the repository moved, the 301 its old path answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once to read its new home; X-Total-Count states the page's Total",
				Requests{Min: 1, Max: 3, PerItemCeiling: 2, Paged: true},
				append(items(own, giteaPullGaps("")), Departure{Field: "Total, under WithState(ListStateMerged)", Kind: CannotSupply, Says: "nil: X-Total-Count counts the closed pull requests the route answered, merged or not"})),
			entry(methodReadPR, p, giteaPull, append([]Row{baseRead(p, giteaPull)}, reads...),
				"GET /api/v1/repos/{owner}/{repo}/pulls/{index}, a number naming no pull request in a repository the credential reads answering repo_or_pr_not_visible as the 404 cannot tell them apart; then its head's statuses up to StatusPages pages and one page of its reviews unless WithReviews(false), a full page marking the read pagination_cap with both counts unknown; where the repository moved, the 301 its old path answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once to read the new home the stale refusal carries",
				Requests{Min: 1, Max: 6}, whole(own, giteaPullGaps(""))),
		}
	}
	entries := make([]Entry, 0, 8)
	entries = append(entries,
		entry(methodListPRs, GitHub, "PRList", []Row{doc("PRList", poolGraphQL, 5, 1), baseRead(GitHub, githubRepoID), githubVersions},
			"the PRList document, repository(owner, name).pullRequests by state, newest update first, at most 30 rows a page, each row's head commit rollup with one context beside the per-state count arrays, which keep the verdict and counts exact while the names stop at one, marked pagination_cap; Page.RepoForgeID from repository.databaseId; where the answer names the repository under another nameWithOwner, GET /repositories/{id} once reads its new home, and before it, on the connection's first REST request, GET /versions, which decides the API version pin",
			Requests{Min: 0, Max: 3, Paged: true}, []Departure{
				{Field: "Items[].Partial", Kind: DiffersInShape, Says: "forbidden with no verdict and no count on a row whose rollup GitHub refused a fine-grained token holding no Checks permission"},
			}),
		entry(methodReadPR, GitHub, "PRRead", []Row{doc("PRRead", poolGraphQL, 1, 1), baseRead(GitHub, githubRepoID), githubVersions},
			"the PRRead document, repository(owner, name).pullRequest(number), its head commit rollup 100 contexts a page up to StatusPages pages, each later page held to the first page's repository id; a resolved repository with no such number answers pr_not_found; where the answer names the repository under another nameWithOwner, GET /repositories/{id} once reads the new home the stale refusal carries, and before it, on the connection's first REST request, GET /versions, which decides the API version pin",
			Requests{Min: 1, Max: 5}, []Departure{
				{Field: "Partial", Kind: DiffersInShape, Says: "forbidden with no verdict and no count where GitHub refused the rollup to a fine-grained token holding no Checks permission"},
			}),
		entry(methodListPRs, GitLab, "PRList", []Row{doc("PRList", PoolGitLabAPI, 1, 0)},
			"the PRList document, project(fullPath).mergeRequests by state, sort UPDATED_DESC, at most 100 rows a page, each row's head pipeline status, approvals, reviewers' review states and labels; Page.RepoForgeID from project.id, a gid://gitlab/Project/ id, any other form refused validation, and each row's projectId held to it; a project whose fullPath differs from the path sent answers answer_mismatch",
			Requests{Min: 0, Max: 1, Paged: true}, append(gitlabPullChecks("Items[]."),
				Departure{Field: fieldTotal, Kind: CannotSupply, Says: "nil: the document selects no count"})),
		entry(methodReadPR, GitLab, "PRRead", []Row{doc("PRRead", PoolGitLabAPI, 1, 0)},
			"the PRRead document, project(fullPath).mergeRequest(iid); a resolved project with no such iid answers pr_not_found",
			Requests{Min: 1, Max: 1}, gitlabPullChecks("")),
	)
	return append(append(entries, gitea(Gitea, issueGitea)...), gitea(Forgejo, issueForgejo)...)
}
