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
				{Field: "Reviewers", Kind: CannotSupply, Says: "empty: the record names its reviewers with no review state, so who still has to review is not told; ReadPR reads it"},
			})
	default:
		own := issueGitea
		if p == Forgejo {
			own = issueForgejo
		}
		return whole(own, pullWritten, pullWrittenChecks("the pull record carries no status"), pullGitHubTimes, pullGitLabTimes, pullBuildTimes,
			[]Departure{{Field: "Action.AutoMergeArmed", Kind: CannotSupply, Says: "SupportUnknown: no pull record answers a scheduled merge (routers/api/v1/repo/pull.go)"}})
	}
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
	rerunHead := Row{Name: "RerunHead", Exchange: ExchangePreflight, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolGitLabAPI, Document: true, Estimate: 1, Redirect: RedirectFollow}
	gitea := func(p Product, text string, ds []Departure) Entry {
		return Entry{
			Method: methodRerunFailedChecks, Product: p, Variants: one("RerunFailedChecks", giteaRuns),
			Rows: []Row{
				preflight(p, giteaRuns, "page", "limit", "head_sha"), preflight(p, giteaPullRead),
				baseRead(p, "GET /settings/api"), baseRead(p, "GET /repos/{owner}/{repo}"),
				baseWrite(p, giteaFailedJobs), baseWrite(p, giteaWholeRun),
			},
			Exercises: "the re-run verb the version serves, settled before any other request; GET /api/v1/settings/api where the client holds no max_response_items; without a pinned head, GET /api/v1/repos/{owner}/{repo}/pulls/{index} for the head it carries now, a record carrying none refused missing_sha; then GET /api/v1/repos/{owner}/{repo}/actions/runs with head_sha at the instance's max_response_items, " + pick + "; then " + text + "; where the repository moved, the 301 a read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once, refused repo_ref_stale with its new home and nothing written",
			Requests:  Requests{Min: 1, Max: 8}, Preflights: 4, Needs: needsRerun, Support: Supported, Departures: ds,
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
		gitea(Gitea, "POST /api/v1/repos/{owner}/{repo}/actions/runs/{run}/rerun-failed-jobs, served from "+FloorGiteaRerun+giteaVersionServed, nil),
		gitea(Forgejo, "POST /api/v1/repos/{owner}/{repo}/actions/runs/{run}/rerun, served from "+FloorForgejoRerun+giteaVersionServed, append(
			jobs("the whole finished run starts again, its passed jobs included: this product has no failed-jobs route"),
			Departure{Field: verbAbsentBefore17, Kind: CannotSupply, Says: "no re-run verb before Forgejo 17, which its version settles"},
		)),
	}
}

const methodSetDraft = "Client.SetDraft"

// setDraftEntries is SetDraft on every product.
func setDraftEntries() []Entry {
	const (
		githubPullRead = "GET /repos/{owner}/{repo}/pulls/{number}"
		giteaPull      = "PATCH /repos/{owner}/{repo}/pulls/{index}"
		giteaPullRead  = "GET /repos/{owner}/{repo}/pulls/{index}"
		giteaRepo      = "GET /repos/{owner}/{repo}"
		giteaMovedRead = "; where the repository moved, the 301 the read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once, refused repo_ref_stale with its new home and nothing written"
	)
	mutation := func(p Product, name string) Row {
		row := Row{Name: name, Exchange: ExchangeWrite, Replay: ReplayNone, Credential: CredentialRequired, Document: true, Estimate: 1, Redirect: RedirectNone}
		if p == GitHub {
			row.Pool, row.Points = poolGraphQL, 5
		} else {
			row.Pool = PoolGitLabAPI
		}
		return row
	}
	entry := func(p Product, start string, rows []Row, text string, requests Requests, preflights int) Entry {
		return Entry{
			Method: methodSetDraft, Product: p, Variants: one("SetDraft", start), Rows: rows, Exercises: text,
			Requests: requests, Preflights: preflights, Support: Supported,
		}
	}
	gitea := func(p Product) Entry {
		return entry(p, giteaPullRead, []Row{preflight(p, giteaPullRead), baseRead(p, giteaRepo), baseWrite(p, giteaPull)},
			"GET /api/v1/repos/{owner}/{repo}/pulls/{index}, and where its draft flag is not the state asked, PATCH /api/v1/repos/{owner}/{repo}/pulls/{index} with the title under the WIP: prefix, or without the default WIP: or [WIP] prefix it carries, the products' only draft mark (models/issues/pull.go:648-692 at v1.27.3); a draft under a prefix the instance configures beyond the defaults, or an edit leaving the state unmoved, refused answer_mismatch"+giteaMovedRead,
			Requests{Min: 1, Max: 3}, 2)
	}
	return []Entry{
		entry(GitHub, githubPullRead,
			[]Row{preflight(GitHub, githubPullRead), baseRead(GitHub, "GET /repositories/{id}"), mutation(GitHub, "MarkReady"), mutation(GitHub, "ConvertToDraft"), githubVersions},
			"GET /repos/{owner}/{repo}/pulls/{number} for its node id and draft flag, and where the flag is not the state asked, the ConvertToDraft or MarkReady document, convertPullRequestToDraft or markPullRequestReadyForReview by pullRequestId; where the repository moved, the redirect the read answers, followed, then GET /repositories/{id} once, refused repo_ref_stale with its new home and nothing written; "+githubVersionsNote,
			Requests{Min: 1, Max: 4}, 1),
		entry(GitLab, "SetDraft", []Row{mutation(GitLab, "SetDraft")},
			"the SetDraft document, mergeRequestSetDraft by projectPath and iid, whose draft event GitLab applies to the title (app/graphql/mutations/merge_requests/set_draft.rb at v19.6.3-ee); a payload carrying errors refused validation",
			Requests{Min: 1, Max: 1}, 0),
		gitea(Gitea), gitea(Forgejo),
	}
}
