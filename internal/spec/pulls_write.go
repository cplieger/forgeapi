package spec

// The pull request writes' rows, which every product serves on its REST
// pull request routes, and the re-run of a pull request's failed checks.

// The pull request write methods.
const (
	methodCreatePR          = "Client.CreatePR"
	methodClosePR           = "Client.ClosePR"
	methodReopenPR          = "Client.ReopenPR"
	methodRerunFailedChecks = "Client.RerunFailedChecks"
)

// pullWritten is what every product's written pull request leaves unread:
// the mergeability check a write re-queues, and the account's review
// request, which a write's answer is not held against.
var pullWritten = []Departure{
	{Field: "Action.Mergeable", Kind: CannotSupply, Says: "SupportUnknown: the forge checks mergeability apart from the write, which queues the check again, so the record states the check's instant"},
	{Field: "Action.MergeBlocked", Kind: CannotSupply, Says: "MergeBlockUnknown: the forge checks mergeability apart from the write, which queues the check again"},
	{Field: "ReviewRequested", Kind: CannotSupply, Says: "false: a write's answer is not read for the account's review request; ReadPR reads it"},
	{Field: "Action.Approvals", Kind: CannotSupply, Says: "CountUnknown: the record carries no reviews"},
	{Field: "Action.ChangesRequested", Kind: CannotSupply, Says: "CountUnknown: the record carries no reviews"},
}

// pullWrittenChecks is a written record that carries no check fold.
func pullWrittenChecks(why string) []Departure {
	return pullNoHead("CheckUnknown with no count: "+why, "Action.Checks", "Action.ChecksPassing", "Action.ChecksTotal")
}

// pullNoPath is a written record that cannot tell whether the base merges
// or cancels on it directly.
func pullNoPath(why string) []Departure {
	return pullNoHead("SupportUnknown: "+why, "Action.DirectMerge", "Action.DirectCancel")
}

// pullAnswer is the departures of the pull request a product's write
// answers, from its pull request record.
func pullAnswer(p Product) []Departure {
	switch p {
	case GitHub:
		return whole(pullWritten, pullWrittenChecks("the pull request record carries no check rollup"),
			pullNoPath("the pull request record carries no merge queue or stack"), pullGitLabTimes, pullBuildTimes, pullDueDate, []Departure{
				{Field: fieldEditedAt, Kind: CannotSupply, Says: "zero: the pull request record carries no edit time, which the GraphQL PullRequest's lastEditedAt holds"},
				{Field: fieldPublishedAt, Kind: CannotSupply, Says: "zero: the pull request record carries no publish time, which the GraphQL PullRequest's publishedAt holds"},
			})
	case GitLab:
		return whole(pullWritten, pullWrittenChecks("the write answers no head pipeline on a merge request it just changed, and its status is no fold"),
			pullNoPath("the merge request carries no merge train setting, which the project read holds"),
			pullGitHubTimes, pullDueDate, []Departure{
				{Field: "ClosedAt", Kind: DiffersInShape, Says: "zero on a merged merge request: GitLab sets closed_at on a close alone (app/services/merge_request_metrics_service.rb:16-22)"},
				{Field: fieldLabelColor, Kind: CannotSupply, Says: "empty: the write answers its labels as names (lib/api/entities/merge_request_basic.rb)"},
				{Field: fieldLabelDesc, Kind: CannotSupply, Says: "empty: the write answers its labels as names"},
			})
	}
	own := issueGitea
	if p == Forgejo {
		own = issueForgejo
	}
	return whole(own, pullWritten, pullWrittenChecks("the pull record carries no status"), pullGitHubTimes, pullGitLabTimes, pullBuildTimes,
		[]Departure{{Field: "Action.AutoMergeArmed", Kind: CannotSupply, Says: "SupportUnknown: no pull record answers a scheduled merge (routers/api/v1/repo/pull.go)"}})
}

// pullWritesEntries is the pull request creation, close, reopen and re-run
// on every product.
func pullWritesEntries() []Entry {
	const (
		githubPulls   = "POST /repos/{owner}/{repo}/pulls"
		githubPull    = "PATCH /repos/{owner}/{repo}/pulls/{number}"
		githubLabels  = "POST /repos/{owner}/{repo}/issues/{number}/labels"
		gitlabPulls   = "POST /projects/{id}/merge_requests"
		gitlabPull    = "PUT /projects/{id}/merge_requests/{iid}"
		giteaPulls    = "POST /repos/{owner}/{repo}/pulls"
		giteaPull     = "PATCH /repos/{owner}/{repo}/pulls/{index}"
		giteaLabels   = "GET /repos/{owner}/{repo}/labels"
		giteaOrg      = "GET /orgs/{org}/labels"
		giteaRepo     = "GET /repos/{owner}/{repo}"
		writeAnswered = "; the answer's base names the repository's id, a record naming none refused answer_mismatch"
	)
	github := func(method, row, text string) Entry {
		return Entry{
			Method: method, Product: GitHub, Variants: one(method[len("Client."):], row),
			Rows: []Row{baseWrite(GitHub, row), githubVersions}, Exercises: text + writeAnswered + githubWriteMoved + githubVersionsNote,
			Requests: Requests{Min: 1, Max: 2}, Support: Supported, Departures: pullAnswer(GitHub),
		}
	}
	gitlab := func(method, row, text string) Entry {
		return Entry{
			Method: method, Product: GitLab, Variants: one(method[len("Client."):], row),
			Rows: []Row{baseWrite(GitLab, row)}, Exercises: text + gitlabWriteMoved,
			Requests: Requests{Min: 1, Max: 1}, Support: Supported, Departures: pullAnswer(GitLab),
		}
	}
	gitea := func(p Product, method, row, text string) Entry {
		return Entry{
			Method: method, Product: p, Variants: one(method[len("Client."):], row),
			Rows: []Row{baseWrite(p, row)}, Exercises: text + writeAnswered + giteaWriteMoved,
			Requests: Requests{Min: 1, Max: 1}, Support: Supported, Departures: pullAnswer(p),
		}
	}
	creating := func(e Entry, labels string) Entry {
		e.Variants = []Variant{
			{Name: "CreatePR:nolabels", Selects: "with no Labels", Row: e.Variants[0].Row},
			{Name: "CreatePR:labels", Selects: "with Labels", Row: labels},
		}
		return e
	}
	githubCreate := github(methodCreatePR, githubPulls, "POST /repos/{owner}/{repo}/pulls with title, body, head, base and draft; for labels, which that route takes none of, then POST /repos/{owner}/{repo}/issues/{number}/labels by name on the created number, which creates a label the repository lacks and answers every label the pull request then holds, a failure of it answered beside the created pull request; a due date or a merge-after time refused before any request")
	githubCreate.Rows = append(githubCreate.Rows, baseWrite(GitHub, githubLabels))
	githubCreate.Requests.Max = 3
	giteaCreate := func(p Product) Entry {
		e := gitea(p, methodCreatePR, giteaPulls, "")
		e.Exercises = "POST /api/v1/repos/{owner}/{repo}/pulls with head, base, title, body, due_date and labels by id, a draft opened under the WIP: title prefix, Gitea's and Forgejo's default work-in-progress marker (modules/setting/repository.go:229 at v1.27.3), since the route takes no draft flag; for labels, first one page of GET /api/v1/repos/{owner}/{repo}/labels at the instance's max_response_items and, for a name it lacks, the same page of GET /api/v1/orgs/{org}/labels, each name resolved to its id, a name neither holds refused validation, or label_page_truncated where a page came back full; GET /api/v1/settings/api first where the client holds no max_response_items; where the repository moved, the 301 its labels read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once, refused repo_ref_stale with its new home and nothing written; a merge-after time refused before any request" + writeAnswered
		e.Rows = append(e.Rows, baseRead(p, giteaLabels, "page", "limit"), baseRead(p, giteaOrg, "page", "limit"),
			baseRead(p, "GET /settings/api"), baseRead(p, giteaRepo))
		e.Requests = Requests{Min: 1, Max: 5}
		return creating(e, giteaLabels)
	}
	return append([]Entry{
		creating(githubCreate, githubPulls),
		creating(gitlab(methodCreatePR, gitlabPulls, "POST /api/v4/projects/{id}/merge_requests with title, description, source_branch, target_branch, labels by name, which creates a project label for a name the project lacks, and merge_after, a draft opened under the Draft: title prefix GitLab reads a draft by (app/models/merge_request.rb:998-1023), since the route takes no draft flag; a due date refused before any request"), gitlabPulls),
		giteaCreate(Gitea),
		giteaCreate(Forgejo),
		github(methodClosePR, githubPull, "PATCH /repos/{owner}/{repo}/pulls/{number} with state=closed"),
		gitlab(methodClosePR, gitlabPull, "PUT /api/v4/projects/{id}/merge_requests/{iid} with state_event=close"),
		gitea(Gitea, methodClosePR, giteaPull, "PATCH /api/v1/repos/{owner}/{repo}/pulls/{index} with state=closed"),
		gitea(Forgejo, methodClosePR, giteaPull, "PATCH /api/v1/repos/{owner}/{repo}/pulls/{index} with state=closed"),
		github(methodReopenPR, githubPull, "PATCH /repos/{owner}/{repo}/pulls/{number} with state=open"),
		gitlab(methodReopenPR, gitlabPull, "PUT /api/v4/projects/{id}/merge_requests/{iid} with state_event=reopen"),
		gitea(Gitea, methodReopenPR, giteaPull, "PATCH /api/v1/repos/{owner}/{repo}/pulls/{index} with state=open"),
		gitea(Forgejo, methodReopenPR, giteaPull, "PATCH /api/v1/repos/{owner}/{repo}/pulls/{index} with state=open"),
	}, rerunChecksEntries()...)
}

// rerunChecksEntries is RerunFailedChecks on every product.
func rerunChecksEntries() []Entry {
	const (
		githubRuns      = "GET /repos/{owner}/{repo}/actions/runs"
		githubPullRead  = "GET /repos/{owner}/{repo}/pulls/{number}"
		githubRerun     = "POST /repos/{owner}/{repo}/actions/runs/{run}/rerun-failed-jobs"
		gitlabRetry     = "POST /projects/{id}/pipelines/{run}/retry"
		giteaRuns       = "GET /repos/{owner}/{repo}/actions/runs"
		giteaPullRead   = "GET /repos/{owner}/{repo}/pulls/{index}"
		giteaFailedJobs = "POST /repos/{owner}/{repo}/actions/runs/{run}/rerun-failed-jobs"
		giteaWholeRun   = "POST /repos/{owner}/{repo}/actions/runs/{run}/rerun"
		pick            = "the first run on the head that failed or was cancelled, whatever its event or pull request, at most 3 pages, a full last page with none refused run_page_truncated, a pinned head no run carries stale_head and a head with no such run run_not_failed, each before any write"
	)
	preflight := func(p Product, name string, query ...string) Row {
		row := baseRead(p, name, query...)
		row.Exchange = ExchangePreflight
		return row
	}
	document := Row{Name: swaggerRow, Exchange: ExchangePreflight, Replay: ReplayNone, Credential: CredentialNever, Pool: PoolService, Estimate: 1, Redirect: RedirectFollow}
	rerunHead := Row{Name: "RerunHead", Exchange: ExchangePreflight, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolGitLabAPI, Document: true, Estimate: 1, Redirect: RedirectFollow}
	gitea := func(p Product, text string, ds []Departure) Entry {
		return Entry{
			Method: methodRerunFailedChecks, Product: p, Variants: one("RerunFailedChecks", giteaRuns),
			Rows: []Row{
				preflight(p, giteaRuns, "page", "limit", "head_sha"), preflight(p, giteaPullRead), document,
				baseRead(p, "GET /settings/api"), baseRead(p, "GET /repos/{owner}/{repo}"),
				baseWrite(p, giteaFailedJobs), baseWrite(p, giteaWholeRun),
			},
			Exercises: "GET /swagger.v1.json first where the connection holds no API document, read once per connection, for the re-run verb it declares; GET /api/v1/settings/api where the client holds no max_response_items; without a pinned head, GET /api/v1/repos/{owner}/{repo}/pulls/{index} for the head it carries now, a record carrying none refused missing_sha; then GET /api/v1/repos/{owner}/{repo}/actions/runs with head_sha at the instance's max_response_items, " + pick + "; then " + text + "; where the repository moved, the 301 a read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once, refused repo_ref_stale with its new home and nothing written",
			Requests:  Requests{Min: 1, Max: 7}, Preflights: 5, Needs: needsRerun, Support: Supported, Departures: ds,
		}
	}
	jobs := func(says string) []Departure {
		return []Departure{{Field: fieldJobsRerun, Kind: DiffersInShape, Says: says}}
	}
	return []Entry{
		{
			Method: methodRerunFailedChecks, Product: GitHub, Variants: one("RerunFailedChecks", githubRuns),
			Rows: []Row{
				preflight(GitHub, githubRuns, "per_page", "page", "head_sha"), preflight(GitHub, githubPullRead),
				baseRead(GitHub, "GET /repositories/{id}"), baseWrite(GitHub, githubRerun), githubVersions,
			},
			Exercises: "without a pinned head, GET /repos/{owner}/{repo}/pulls/{number} for the head it carries now, a record carrying none refused missing_sha; then GET /repos/{owner}/{repo}/actions/runs with head_sha and per_page=100, " + pick + "; then POST /repos/{owner}/{repo}/actions/runs/{run}/rerun-failed-jobs; where the repository moved, the redirect a read answers, followed, then GET /repositories/{id} once, refused repo_ref_stale with its new home and nothing written; " + githubVersionsNote,
			Requests:  Requests{Min: 1, Max: 6}, Preflights: 4, Support: Supported,
			Departures: jobs("the failed jobs and their dependent jobs, as the route documents (https://docs.github.com/en/rest/actions/workflow-runs#re-run-failed-jobs-from-a-workflow-run)"),
		},
		{
			Method: methodRerunFailedChecks, Product: GitLab, Variants: one("RerunFailedChecks", "RerunHead"),
			Rows:      []Row{rerunHead, baseWrite(GitLab, gitlabRetry)},
			Exercises: "the RerunHead document, project(fullPath).mergeRequest(iid) with its diffHeadSha and the headPipeline GitLab matches to it, a merged-results pipeline or a fork's included, which a pipeline list filtered by the head finds neither of; a head other than the pinned one refused stale_head, and no head pipeline, or one that did not fail and was not canceled, run_not_failed, each before any write; then POST /api/v4/projects/{id}/pipelines/{run}/retry in the project holding the pipeline",
			Requests:  Requests{Min: 1, Max: 2}, Preflights: 1, Needs: needsRerun, Support: Supported,
			Departures: jobs("failed or canceled jobs, as the route documents; a retry of a pipeline whose retry is in flight answers 409, read as KindConflict, from 19.6 (doc/api/pipelines.md:602-619)"),
		},
		gitea(Gitea, "POST /api/v1/repos/{owner}/{repo}/actions/runs/{run}/rerun-failed-jobs, which the document declares", nil),
		gitea(Forgejo, "POST /api/v1/repos/{owner}/{repo}/actions/runs/{run}/rerun, or rerun-failed-jobs where the document declares that", append(
			jobs("the whole finished run starts again, its passed jobs included: this product has no failed-jobs route"),
			Departure{Field: "error, verb absent, before 17", Kind: CannotSupply, Says: "no re-run verb before Forgejo 17, which its API document settles"},
		)),
	}
}

// The pull request edit, draft, review and branch update methods.
const (
	methodEditPR        = "Client.EditPR"
	methodSetDraft      = "Client.SetDraft"
	methodSubmitReview  = "Client.SubmitReview"
	methodRequestReview = "Client.RequestReview"
	methodUpdateBranch  = "Client.UpdateBranch"
)

// pullEditsEntries is EditPR, SetDraft, SubmitReview, RequestReview and
// UpdateBranch on every product.
func pullEditsEntries() []Entry {
	const (
		githubPull      = "PATCH /repos/{owner}/{repo}/pulls/{number}"
		githubPullRead  = "GET /repos/{owner}/{repo}/pulls/{number}"
		githubReviews   = "POST /repos/{owner}/{repo}/pulls/{number}/reviews"
		githubRequested = "POST /repos/{owner}/{repo}/pulls/{number}/requested_reviewers"
		githubUpdate    = "PUT /repos/{owner}/{repo}/pulls/{number}/update-branch"
		gitlabPull      = "PUT /projects/{id}/merge_requests/{iid}"
		gitlabPullRead  = "GET /projects/{id}/merge_requests/{iid}"
		gitlabApprove   = "POST /projects/{id}/merge_requests/{iid}/approve"
		gitlabNotes     = "POST /projects/{id}/merge_requests/{iid}/notes"
		gitlabRebase    = "PUT /projects/{id}/merge_requests/{iid}/rebase"
		giteaPull       = "PATCH /repos/{owner}/{repo}/pulls/{index}"
		giteaPullRead   = "GET /repos/{owner}/{repo}/pulls/{index}"
		giteaRepo       = "GET /repos/{owner}/{repo}"
		giteaReviews    = "POST /repos/{owner}/{repo}/pulls/{index}/reviews"
		giteaRequested  = "POST /repos/{owner}/{repo}/pulls/{index}/requested_reviewers"
		giteaUpdate     = "POST /repos/{owner}/{repo}/pulls/{index}/update"
		giteaMovedRead  = "; where the repository moved, the 301 the read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once, refused repo_ref_stale with its new home and nothing written"
	)
	preflight := func(p Product, name string) Row {
		row := baseRead(p, name)
		row.Exchange = ExchangePreflight
		return row
	}
	mutation := func(p Product, name string) Row {
		row := Row{Name: name, Exchange: ExchangeWrite, Replay: ReplayNone, Credential: CredentialRequired, Document: true, Estimate: 1, Redirect: RedirectNone}
		if p == GitHub {
			row.Pool, row.Points = poolGraphQL, 5
		} else {
			row.Pool = PoolGitLabAPI
		}
		return row
	}
	entry := func(method string, p Product, variants []Variant, rows []Row, text string, requests Requests, preflights int) Entry {
		return Entry{
			Method: method, Product: p, Variants: variants, Rows: rows, Exercises: text,
			Requests: requests, Preflights: preflights, Support: Supported,
		}
	}
	reviews := func(approve, changes, comment string) []Variant {
		return []Variant{
			{Name: "SubmitReview:approve", Selects: "with ReviewApprove", Row: approve},
			{Name: "SubmitReview:request_changes", Selects: "with ReviewRequestChanges", Row: changes},
			{Name: "SubmitReview:comment", Selects: "with ReviewComment", Row: comment},
		}
	}
	updates := func(merge, rebase, mergeSelects string) []Variant {
		return []Variant{
			{Name: "UpdateBranch:merge", Selects: mergeSelects, Row: merge},
			{Name: "UpdateBranch:rebase", Selects: "with Rebase", Row: rebase},
		}
	}
	editing := func(p Product, row, text string, requests Requests) Entry {
		e := entry(methodEditPR, p, one("EditPR", row), []Row{baseWrite(p, row)}, text, requests, 0)
		e.Departures = pullAnswer(p)
		if p == GitHub {
			e.Rows = append(e.Rows, githubVersions)
		}
		return e
	}
	gitea := func(p Product) []Entry {
		reviewText := "POST /api/v1/repos/{owner}/{repo}/pulls/{index}/reviews with event APPROVED, REQUEST_CHANGES or COMMENT, body and commit_id where the review pins a head (modules/structs/pull_review.go:79-84 at v1.27.3)" + giteaWriteMoved
		return []Entry{
			editing(p, giteaPull, "PATCH /api/v1/repos/{owner}/{repo}/pulls/{index} with title and body where the edit sets them, and due_date, or unset_due_date=true to clear it (modules/structs/pull.go:150-175 at v1.27.3); a merge-after time refused before any request; the answer's base names the repository's id, a record naming none refused answer_mismatch; a title changes the draft state, which the products read by its prefix"+giteaWriteMoved, Requests{Min: 1, Max: 1}),
			entry(methodSetDraft, p, one("SetDraft", giteaPullRead), []Row{preflight(p, giteaPullRead), baseRead(p, giteaRepo), baseWrite(p, giteaPull)},
				"GET /api/v1/repos/{owner}/{repo}/pulls/{index}, and where its draft flag is not the state asked, PATCH /api/v1/repos/{owner}/{repo}/pulls/{index} with the title under the WIP: prefix, or without the default WIP: or [WIP] prefix it carries, the products' only draft mark (models/issues/pull.go:648-692 at v1.27.3); a draft under a prefix the instance configures beyond the defaults, or an edit leaving the state unmoved, refused answer_mismatch"+giteaMovedRead,
				Requests{Min: 1, Max: 3}, 2),
			entry(methodSubmitReview, p, reviews(giteaReviews, giteaReviews, giteaReviews), []Row{baseWrite(p, giteaReviews)}, reviewText, Requests{Min: 1, Max: 1}, 0),
			entry(methodRequestReview, p, one("RequestReview", giteaRequested), []Row{baseWrite(p, giteaRequested)},
				"POST /api/v1/repos/{owner}/{repo}/pulls/{index}/requested_reviewers with reviewers by login"+giteaWriteMoved, Requests{Min: 1, Max: 1}, 0),
			entry(methodUpdateBranch, p, updates(giteaUpdate, giteaUpdate, "with Rebase false"), []Row{baseWrite(p, giteaUpdate), preflight(p, giteaPullRead), baseRead(p, giteaRepo)},
				"POST /api/v1/repos/{owner}/{repo}/pulls/{index}/update with style=merge, or style=rebase under Rebase; the route takes no head pin, so under HeadSHA GET /api/v1/repos/{owner}/{repo}/pulls/{index} first, a head other than the pinned one refused stale_head, a push between the two unseen"+giteaMovedRead,
				Requests{Min: 1, Max: 3}, 2),
		}
	}
	out := make([]Entry, 0, 20)
	out = append(out,
		editing(GitHub, githubPull, "PATCH /repos/{owner}/{repo}/pulls/{number} with title and body where the edit sets them; a due date or a merge-after time refused before any request; the answer's base names the repository's id, a record naming none refused answer_mismatch"+githubWriteMoved+githubVersionsNote, Requests{Min: 1, Max: 2}),
		editing(GitLab, gitlabPull, "PUT /api/v4/projects/{id}/merge_requests/{iid} with title, description and merge_after where the edit sets them, merge_after null to clear it, which the update service takes as the GraphQL update documents (app/graphql/mutations/merge_requests/update.rb:37-40); a due date refused before any request; a title changes the draft state, which GitLab reads by its Draft: prefix"+gitlabWriteMoved, Requests{Min: 1, Max: 1}),
		entry(methodSetDraft, GitHub, one("SetDraft", githubPullRead),
			[]Row{preflight(GitHub, githubPullRead), baseRead(GitHub, "GET /repositories/{id}"), mutation(GitHub, "MarkReady"), mutation(GitHub, "ConvertToDraft"), githubVersions},
			"GET /repos/{owner}/{repo}/pulls/{number} for its node id and draft flag, and where the flag is not the state asked, the ConvertToDraft or MarkReady document, convertPullRequestToDraft or markPullRequestReadyForReview by pullRequestId; where the repository moved, the redirect the read answers, followed, then GET /repositories/{id} once, refused repo_ref_stale with its new home and nothing written; "+githubVersionsNote,
			Requests{Min: 1, Max: 4}, 1),
		entry(methodSetDraft, GitLab, one("SetDraft", "SetDraft"), []Row{mutation(GitLab, "SetDraft")},
			"the SetDraft document, mergeRequestSetDraft by projectPath and iid, whose draft event GitLab applies to the title (app/graphql/mutations/merge_requests/set_draft.rb at v19.6.3-ee); a payload carrying errors refused validation",
			Requests{Min: 1, Max: 1}, 0),
		entry(methodSubmitReview, GitHub, reviews(githubReviews, githubReviews, githubReviews), []Row{baseWrite(GitHub, githubReviews), githubVersions},
			"POST /repos/{owner}/{repo}/pulls/{number}/reviews with event APPROVE, REQUEST_CHANGES or COMMENT, body and commit_id where the review pins a head"+githubWriteMoved+githubVersionsNote,
			Requests{Min: 1, Max: 2}, 0),
		entry(methodSubmitReview, GitLab, reviews(gitlabApprove, "RequestChanges", gitlabNotes), []Row{baseWrite(GitLab, gitlabApprove), mutation(GitLab, "RequestChanges"), baseWrite(GitLab, gitlabNotes)},
			"an approval by POST /api/v4/projects/{id}/merge_requests/{iid}/approve with sha where the review pins a head, a head it no longer carries answering 409 (lib/api/merge_request_approvals.rb:59-90 at v19.6.3-ee); a request for changes by the RequestChanges document, mergeRequestRequestChanges (app/graphql/mutations/merge_requests/request_changes.rb), a payload carrying errors refused validation; a comment by POST /api/v4/projects/{id}/merge_requests/{iid}/notes with body; an approval or a request for changes with a body, or a comment or a request for changes with a head pin, refused request_invalid before any request, GitLab taking neither"+gitlabWriteMoved,
			Requests{Min: 1, Max: 1}, 0),
		entry(methodRequestReview, GitHub, one("RequestReview", githubRequested), []Row{baseWrite(GitHub, githubRequested), githubVersions},
			"POST /repos/{owner}/{repo}/pulls/{number}/requested_reviewers with reviewers by login"+githubWriteMoved+githubVersionsNote, Requests{Min: 1, Max: 2}, 0),
		entry(methodRequestReview, GitLab, one("RequestReview", "AddReviewers"), []Row{mutation(GitLab, "AddReviewers")},
			"the AddReviewers document, mergeRequestSetReviewers with operationMode APPEND and reviewerUsernames, a login matching no user the token sees reported in its errors and refused validation (app/graphql/mutations/merge_requests/set_reviewers.rb:15-25 at v19.6.3-ee)",
			Requests{Min: 1, Max: 1}, 0),
		entry(methodUpdateBranch, GitHub, updates(githubUpdate, githubPullRead, "with Rebase false"),
			[]Row{baseWrite(GitHub, githubUpdate), preflight(GitHub, githubPullRead), baseRead(GitHub, "GET /repositories/{id}"), mutation(GitHub, "UpdateBranch"), githubVersions},
			"PUT /repos/{owner}/{repo}/pulls/{number}/update-branch with expected_head_sha under HeadSHA, which merges the target in and answers 202; under Rebase GET /repos/{owner}/{repo}/pulls/{number} for its node id, then the UpdateBranch document, updatePullRequestBranch with updateMethod REBASE and expectedHeadOid under HeadSHA, the REST route taking no method"+githubWriteMoved+githubVersionsNote,
			Requests{Min: 1, Max: 4}, 1),
		entry(methodUpdateBranch, GitLab, updates(gitlabRebase, gitlabRebase, "with Rebase false, refused before any request"), []Row{baseWrite(GitLab, gitlabRebase), preflight(GitLab, gitlabPullRead)},
			"PUT /api/v4/projects/{id}/merge_requests/{iid}/rebase, which answers 202 and rebases in the background, GitLab's only branch update (lib/api/merge_requests.rb:1034-1065 at v19.6.3-ee); Rebase false refused request_invalid before any request; the route takes no head pin, so under HeadSHA GET /api/v4/projects/{id}/merge_requests/{iid} first, a sha other than the pinned one refused stale_head, a push between the two unseen"+gitlabWriteMoved,
			Requests{Min: 1, Max: 2}, 1),
	)
	return append(append(out, gitea(Gitea)...), gitea(Forgejo)...)
}
