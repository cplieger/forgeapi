package spec

import "slices"

// The pull request reads' rows: GitHub's and GitLab's list and read
// documents, and the Gitea family's REST pull routes with their per-row
// status and review reads.

// The pull request read methods.
const (
	methodListPRs = "Client.ListPRs"
	methodReadPR  = "Client.ReadPR"
	methodMyPRs   = "Client.ListMyPRs"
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
		{Field: prefix + "Action.ChangesAtHead", Kind: DiffersInShape, Says: "SupportNo where no reviewer requests changes, else SupportUnknown: a reviewer's state names no commit"},
		{Field: prefix + "Action.DirectCancel", Kind: DiffersInShape, Says: "SupportUnknown on a self-managed project whose read carries no merge_trains_enabled, where only the cancel's own version read can tell Community Edition; SupportNo with request_invalid where the read carries it, trains on or off, and on gitlab.com"},
	}
}

// gitlabProject is the project read GitLab's pull request reads send for
// the merge path, and gitlabDirect what they read from it.
const (
	gitlabProject = "GET /projects/{id}"
	gitlabDirect  = "then GET /api/v4/projects/{project_id} once, whose merge_trains_enabled true makes each row's DirectMerge no with queue_required; a read that fails leaves each row's DirectMerge and DirectCancel unknown"
)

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
		giteaFold    = "each row's head statuses, GET /api/v1/repos/{owner}/{repo}/commits/{sha}/status, one page, read as no check where it answers no sha, no status and a total_count of 0, and no X-Total-Count or Link, as Forgejo and Gitea before 1.25 answer a commit with no status, else refused answer_mismatch where it states no sha or another than the head's, and its reviews, GET /api/v1/repos/{owner}/{repo}/pulls/{index}/reviews, one page, unless WithReviews(false), read in rotation order from the row after the client's RotationCursor; a row past StatusReadsPerInterval or StatusTimePerInterval is marked budget, and one the governor holds, a throttle answers or the deadline cuts, with every row not reached, reserve_held, rate_limited or budget"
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
				"GET /api/v1/repos/{owner}/{repo}/pulls with state open, closed or all and sort=recentupdate, merged read as closed with the unmerged rows dropped; GET /api/v1/settings/api first where the client read no max_response_items within the last minute; then "+giteaFold+"; Page.RepoForgeID from the rows' base.repo_id, rows naming two answer_mismatch, and on a page with no row from GET /api/v1/repos/{owner}/{repo}; where the repository moved, the 301 its old path answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once to read its new home; X-Total-Count states the page's Total"+giteaBlocks,
				Requests{Min: 1, Max: 4, PerItemCeiling: 3, Paged: true},
				append(items(own, giteaPullGaps(""), times), Departure{Field: "Total, under WithState(ListStateMerged)", Kind: CannotSupply, Says: "nil: X-Total-Count counts the closed pull requests the route answered, merged or not"})),
			entry(methodReadPR, p, giteaPull, append([]Row{baseRead(p, giteaPull)}, reads...),
				"GET /api/v1/repos/{owner}/{repo}/pulls/{index}, a number naming no pull request in a repository the credential reads answering repo_or_pr_not_visible as the 404 cannot tell them apart; then its head's statuses up to StatusPages pages, a page answering no sha, no status and a total_count of 0, and no X-Total-Count or Link, as Forgejo and Gitea before 1.25 answer one, ending the fold, each other page refused answer_mismatch where it states no sha or another than the head's, and one page of its reviews unless WithReviews(false), a full page marking the read pagination_cap with both counts unknown; where the repository moved, the 301 its old path answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once to read the new home the stale refusal carries; its merge block from GET /api/v1/repos/{owner}/{repo}/branches/{branch}; GET /api/v1/user once per connection where it names requested reviewers, to tell the credential's own account among them",
				Requests{Min: 1, Max: 8}, whole(own, giteaPullGaps(""), times)),
		}
	}
	entries := make([]Entry, 0, 8)
	entries = append(entries,
		entry(methodListPRs, GitHub, "PRList", []Row{doc("PRList", poolGraphQL, 9, 1), doc("PRListEnterprise", poolGraphQL, 9, 1), baseRead(GitHub, githubRepoID), githubVersions},
			"the PRList document (PRListEnterprise on GHES, without the stack selection no GHES schema defines), repository(owner, name).pullRequests by state, newest update first, ending at the first row older than WithUpdatedSince's time, at most 30 rows a page, or 50 with neither merge state, reviews nor last words, each row's head commit rollup with one context beside the per-state count arrays, which keep the verdict and counts exact while the names stop at one, marked pagination_cap, a row whose last commit is not its head refused answer_mismatch, a row whose fold an error can reach (one naming no path, the repository, its pull requests, the row, its commits, its head commit or a field at or under its rollup) marked on the row on the terms of CommitStatus with no verdict and no count, the page marked graphql_partial where an error reaches every row or falls beside every fold, and its first 10 review requests, a row whose requests continue with none naming the credential's account marked pagination_cap; "+resumesUnderAnyBound+"; Page.RepoForgeID from repository.databaseId; where the answer names the repository under another nameWithOwner, GET /repositories/{id} once reads its new home, and before it, on the connection's first REST request, GET /versions, which decides the API version pin",
			Requests{Min: 0, Max: 3, Paged: true}, append([]Departure{
				{Field: "Items[].Partial", Kind: DiffersInShape, Says: "forbidden with no verdict and no count on a row whose fold only FORBIDDEN errors reached, which GitHub answers a fine-grained token holding no Checks permission"},
			}, items(pullGitLabTimes, pullBuildTimes, pullDueDate)...)),
		entry(methodReadPR, GitHub, "PRRead", []Row{doc("PRRead", poolGraphQL, 1, 1), doc("PRReadEnterprise", poolGraphQL, 1, 1), doc("CommitRollup", poolGraphQL, 1, 1), baseRead(GitHub, githubRepoID), githubVersions},
			"the PRRead document (PRReadEnterprise on GHES, without the stack selection no GHES schema defines), repository(owner, name).pullRequest(number), its first 10 review requests, its head commit's first 100 rollup contexts, a last commit that is not its head refused answer_mismatch, the rest read by the CommitRollup document at that commit, 100 a page up to StatusPages pages, each later page held to the first page's commit node id and oid, and refused answer_mismatch where it answers no contexts; an error that can reach the fold (one naming no path, the repository, the pull request, its commits, its head commit or a field at or under its rollup) ends it on the terms of CommitStatus, an error beside the fold on the PRRead page marks the pull request graphql_partial and one on a CommitRollup page, at rateLimit, nothing; a resolved repository with no such number answers pr_not_found; where the answer names the repository under another nameWithOwner, GET /repositories/{id} once reads the new home the stale refusal carries, and before it, on the connection's first REST request, GET /versions, which decides the API version pin",
			Requests{Min: 1, Max: 3}, append([]Departure{
				{Field: "Partial", Kind: DiffersInShape, Says: "forbidden with no verdict and no count where only FORBIDDEN errors reached the fold and none fell beside it, which GitHub answers a fine-grained token holding no Checks permission"},
			}, whole(pullGitLabTimes, pullBuildTimes, pullDueDate)...)),
		entry(methodListPRs, GitLab, "PRList", []Row{doc("PRList", PoolGitLabAPI, 1, 0), baseRead(GitLab, gitlabProject)},
			"the PRList document, project(fullPath).mergeRequests by state and, under WithUpdatedSince, updatedAfter, sort UPDATED_DESC, at most 100 rows a page, each row's head pipeline status, approvals, reviewers with their review states, the requested ones those not yet reviewed, beside the query's currentUser, and labels; Page.RepoForgeID from project.id, a gid://gitlab/Project/ id, any other form refused validation, and each row's projectId held to it; a project whose fullPath differs from the path sent answers answer_mismatch; "+resumesUnderAnyBound+"; "+gitlabDirect,
			Requests{Min: 0, Max: 2, Paged: true}, append(append(gitlabPullChecks("Items[]."),
				Departure{Field: fieldTotal, Kind: CannotSupply, Says: "nil: the document selects no count"}),
				items(pullGitHubTimes, pullDueDate, []Departure{
					{Field: "LatestBuildStartedAt", Kind: CannotSupply, Says: "zero: the document's MergeRequest carries no build time, which ReadPR reads from the merge requests API"},
					{Field: "LatestBuildFinishedAt", Kind: CannotSupply, Says: "zero: the document's MergeRequest carries no build time, which ReadPR reads from the merge requests API"},
					{Field: "FirstDeployedToProductionAt", Kind: CannotSupply, Says: "zero: the document's MergeRequest carries no deployment time, which ReadPR reads from the merge requests API"},
				})...)),
		entry(methodReadPR, GitLab, "PRRead", []Row{doc("PRRead", PoolGitLabAPI, 1, 0), baseRead(GitLab, "GET /projects/{id}/merge_requests/{iid}"), baseRead(GitLab, gitlabProject)},
			"the PRRead document, project(fullPath).mergeRequest(iid); a resolved project with no such iid answers pr_not_found; then GET /api/v4/projects/{id}/merge_requests/{iid} by the project id the document answered, for the build and deployment times only that answer carries, which a token unable to read builds reads null; "+gitlabDirect,
			Requests{Min: 1, Max: 3}, append(gitlabPullChecks(""), whole(pullGitHubTimes, pullDueDate)...)),
	)
	return append(append(entries, gitea(Gitea, issueGitea)...), gitea(Forgejo, issueForgejo)...)
}

// pullNoHead is what a cross-repository row carrying no head pipeline and
// no reviews departs at.
func pullNoHead(why string, fields ...string) []Departure {
	out := make([]Departure, 0, len(fields))
	for _, f := range fields {
		out = append(out, Departure{Field: f, Kind: CannotSupply, Says: why})
	}
	return out
}

// myPRsEntries is ListMyPRs on every product.
func myPRsEntries() []Entry {
	const (
		search      = "PRMine"
		giteaSearch = "GET /repos/issues/search"
		giteaText   = "GET /api/v1/repos/issues/search with type=pulls and state=open or WithState's, closed for the merged ones with the others dropped, under WithUpdatedSince since, and created=true, the account's own, or owner={owner} under an owner scope, every open pull request in that owner's repositories, or review_requested=true under WithReviewRequested, whose condition drops a request the reviewer answered, or assigned=true under WithAssigned; before the first page, GET /api/v1/settings/api where the client read no max_response_items within the last minute; the route reads the issue indexer (routers/api/v1/repo/issue.go SearchIssues), so every page is Indexed; each row names its repository, whose id is RepoForgeID; X-Total-Count states the page's Total"
	)
	githubEnterprise := Row{Name: search + "Enterprise", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: poolGraphQL, Document: true, Estimate: 9, Points: 1, Redirect: RedirectFollow}
	githubDoc := Row{Name: search, Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: poolGraphQL, Document: true, Estimate: 9, Points: 1, Redirect: RedirectFollow}
	gitlabDoc := Row{Name: ownerLookupRow, Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolGitLabAPI, Document: true, Estimate: 1, Redirect: RedirectFollow}
	noReviews := append(pullNoHead("CountUnknown: the row carries no reviews", "Items[].Action.Approvals", "Items[].Action.ChangesRequested"),
		pullNoHead("SupportUnknown: the row carries no reviews", "Items[].Action.ChangesAtHead")...)
	giteaEntry := func(p Product, own []Departure) Entry {
		ds := items(own, pullGitHubTimes, pullGitLabTimes, pullBuildTimes)
		ds = append(ds, pullNoHead("empty: the issue search's row names no branch or head", "Items[].HeadSHA", "Items[].SourceBranch", "Items[].SourceRepo", "Items[].TargetBranch")...)
		ds = append(ds, pullNoHead("CheckUnknown with no count: the issue search's row names no head to fold", "Items[].Action.Checks", "Items[].Action.ChecksPassing", "Items[].Action.ChecksTotal")...)
		ds = append(ds, pullNoHead("unknown: the issue search's row carries no merge state", "Items[].Action.Mergeable", "Items[].Action.AutoMergeArmed", "Items[].Action.MergeBlocked")...)
		ds = append(ds, noReviews...)
		ds = append(ds, Departure{Field: "Items[].ReviewRequested", Kind: CannotSupply, Says: "false: the issue search's row names no requested reviewer, so only WithReviewRequested's rows read true"})
		return Entry{
			Method: methodMyPRs, Product: p, Variants: ownerVariants("ListMyPRs", giteaSearch, giteaSearch, giteaSearch),
			Rows:      []Row{baseRead(p, giteaSearch, "page", "limit", "type", "state", "created", "owner", "review_requested", "assigned", "since"), baseRead(p, "GET /settings/api")},
			Exercises: giteaText, Requests: Requests{Min: 1, Max: 2, Paged: true}, Support: Supported, Departures: ds,
		}
	}
	gitlabDs := append(append(slices.DeleteFunc(gitlabPullChecks("Items[]."), func(d Departure) bool {
		return d.Field == "Items[].Action.Approvals" || d.Field == "Items[].Action.ChangesAtHead" || d.Field == "Items[].Action.DirectCancel"
	}),
		Departure{Field: "Items[].Action.DirectMerge", Kind: CannotSupply, Says: "SupportUnknown: the rows come from many projects, so the merge reads its own project and decides"},
		Departure{Field: "Items[].Action.DirectCancel", Kind: CannotSupply, Says: "SupportUnknown: the rows are read without their projects; the cancel sends nothing on gitlab.com, and elsewhere its own version and merge request reads decide"},
		Departure{Field: totalOnUser, Kind: CannotSupply, Says: "nil: the walk reads one route per project and none states the user's total"}),
		items(pullGitHubTimes, pullBuildTimes, pullDueDate)...)
	gitlabDs = append(gitlabDs, pullNoHead("CheckUnknown: the list row carries no head pipeline", "Items[].Action.Checks")...)
	gitlabDs = append(gitlabDs, pullNoHead("SupportUnknown: the list row carries no mergeable", "Items[].Action.Mergeable")...)
	gitlabDs = append(gitlabDs, noReviews...)
	gitlabDs = append(gitlabDs,
		Departure{Field: "Items[].Action.MergeBlocked", Kind: DiffersInShape, Says: "the detailed_merge_status the merge request last stored, which a list read does not recheck (doc/api/merge_requests.md, single merge request response notes)"},
		Departure{Field: "Items[].ReviewRequested", Kind: DiffersInShape, Says: "the token's user among the row's reviewers, which a list row names with no review state, so a reviewer who already reviewed still reads asked"})
	return []Entry{
		{
			Method: methodMyPRs, Product: GitHub, Variants: ownerVariants("ListMyPRs", search, search, search),
			Rows:      []Row{githubDoc, githubEnterprise},
			Exercises: "the PRMine search document (PRMineEnterprise on GHES, without the stack selection no GHES schema defines), search(type: ISSUE) for type:pr author:@me state:open or WithState's, is:unmerged beside a closed one, updated:>= under WithUpdatedSince, or user:{owner} in the author keyword's place under an owner scope, every open pull request in that owner's repositories, or user-review-requested:@me under WithReviewRequested, which drops a request once its reviewer reviews, or assignee:@me under WithAssigned; at most 15 rows a page, or 50 with neither merge state, reviews nor last words, each with PRList's selection and its repository's databaseId, which is RepoForgeID; every page is Indexed; a row the search answered as no pull request of a named repository dropped beside an error and refused validation with none, each row's fold marked on the terms of ListPRs, and the page marked graphql_partial where it dropped a row or carries an error no published row carries; a walk past the search's 1,000th result ends with result_window, read where every error lies on a published row; " + resumesUnderAnyBound,
			Requests:  Requests{Min: 0, Max: 1, Paged: true}, Support: Supported,
			Departures: append(append([]Departure{
				{Field: "Items[].Partial", Kind: DiffersInShape, Says: "forbidden with no verdict and no count on a row whose fold only FORBIDDEN errors reached, which GitHub answers a fine-grained token holding no Checks permission"},
			}, items(pullGitLabTimes, pullBuildTimes, pullDueDate)...),
				Departure{Field: fieldTotal, Kind: CannotSupply, Says: "nil: the issueCount counts results the search's window does not serve past the 1,000th"},
				Departure{Field: fieldOwnerUnresolved, Kind: CannotSupply, Says: "empty: an owner the search index holds no account for answers issueCount 0 and no error"}),
		},
		{
			Method: methodMyPRs, Product: GitLab, Variants: ownerVariants("ListMyPRs", "GET /merge_requests", ownerLookupRow, ownerLookupRow),
			Rows: []Row{
				baseRead(GitLab, "GET /merge_requests", "page", "per_page", "scope", "state", "with_labels_details", "updated_after"),
				gitlabDoc,
				baseRead(GitLab, "GET /groups/{id}/merge_requests", "page", "per_page", "scope", "state", "with_labels_details", "updated_after"),
				baseRead(GitLab, "GET /users/{owner}/projects", "simple", "with_merge_requests_enabled", "order_by", "sort", "id_before", "page", "per_page"),
				baseRead(GitLab, "GET /projects/{id}/merge_requests", "page", "per_page", "scope", "state", "with_labels_details", "updated_after"),
				baseRead(GitLab, "GET /projects/{id}"),
				baseRead(GitLab, "GET /user"),
			},
			Exercises: "GET /api/v4/merge_requests with scope=created_by_me and state=opened or WithState's, updated_after under WithUpdatedSince, or scope=reviews_for_me under WithReviewRequested or assigned_to_me under WithAssigned; under an owner scope the owner's kind first, by name through the OwnerLookup document, a group before a user, a continuation recording another kind of owner than the lookup now finds refused cursor_invalid and one whose owner the lookup now resolves to neither answered owner_unresolved, both under a positive page budget, since a zero one sends no lookup; a group's open merge requests by GET /api/v4/groups/{id}/merge_requests with state=opened; a user's by one page of its projects, GET /api/v4/users/{owner}/projects with simple=true, with_merge_requests_enabled=true, which leaves out a project whose merge requests are switched off or hidden from the token, order_by=id, sort=desc and per_page=20, from the project the walk stands at by id_before, so a project created or removed between two pages moves no other, an answer out of that order or past that project refused answer_mismatch, then each project's GET /api/v4/projects/{id}/merge_requests with state=opened and per_page=100, the page ending at a project whose merge requests continue, its continuation recording the page bound though these sizes are fixed; an empty first page of a user's projects that states the list ends is read once more without that filter, and marked profile_hidden where that one is empty too; every route with with_labels_details=true; each row names its project by its full reference and its project_id, which is RepoForgeID; a fork row's source project by one GET /api/v4/projects/{id} per distinct fork, the zero reference where the token cannot read it; GET /api/v4/user once per connection where a row names reviewers, to tell the token's own user among them",
			Requests:  Requests{Min: 1, Max: 23, PerItemCeiling: 1, Paged: true}, Support: Supported, Departures: gitlabDs,
		},
		giteaEntry(Gitea, issueGitea),
		giteaEntry(Forgejo, issueForgejo),
	}
}
