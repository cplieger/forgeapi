package spec

// The merge's rows: the target read a merge decides on and its write.

// capMerge is what an unserved product's merge refusal names.
const capMerge = "merge"

// The merge methods.
const (
	methodMergePR         = "Client.MergePR"
	methodMergeResult     = "Client.MergeResult"
	methodMergeStatus     = "Client.MergeStatus"
	methodCancelAutoMerge = "Client.CancelAutoMerge"
)

// mergeEntries is MergePR on every product.
func mergeEntries() []Entry {
	const (
		githubAsync = "PUT /repos/{owner}/{repo}/pulls/{number}/merge-async"
		githubSync  = "PUT /repos/{owner}/{repo}/pulls/{number}/merge"
	)
	target := func(name string) Row {
		return Row{Name: name, Exchange: ExchangePreflight, Replay: ReplayRead, Credential: CredentialRequired, Pool: poolGraphQL, Document: true, Estimate: 1, Points: 1, Redirect: RedirectFollow}
	}
	arm := Row{Name: "EnableAutoMerge", Exchange: ExchangeWrite, Replay: ReplayNone, Credential: CredentialRequired, Pool: poolGraphQL, Document: true, Estimate: 1, Points: 5, Redirect: RedirectNone}
	github := Entry{
		Method: methodMergePR, Product: GitHub, Variants: one("MergePR", "MergeTarget"),
		Rows: []Row{
			target("MergeTarget"), target("MergeTargetEnterprise"), baseRead(GitHub, "GET /repositories/{id}"),
			baseWrite(GitHub, githubAsync), baseWrite(GitHub, githubSync), arm, githubVersions,
		},
		Exercises: "the MergeTarget document (MergeTargetEnterprise on GHES, without the stack selection no GHES schema defines): the repository's databaseId, nameWithOwner and allowed methods, the pull request's node id, state, headRefOid, baseRefName, mergeStateStatus, isMergeQueueEnabled and on github.com stackEntry; " +
			"a databaseId other than RepoForgeID refused moved, repo_ref_stale, naming the confirmed id; another nameWithOwner refused moved with its new home from GET /repositories/{id} once; " +
			"merged since answers merged, closed not_mergeable, a stack stack_required and a merge queue queue_required naming github/merge.Merge, a head other than HeadSHA stale_head, another base merge_target_changed, all before any write; " +
			"IntentDefault sends the one method the repository allows, several or none refused strategy_required; " +
			"on github.com PUT /repos/{owner}/{repo}/pulls/{number}/merge-async with sha, merge_method, merge_action default and bypass_rules false, 202 pending accepted with its ticket, 200 merged or enqueued, 409 adopted where the pending request's options match and merge_pending where they differ, 400 not_mergeable, 422 validation; " +
			"on GHES PUT /repos/{owner}/{repo}/pulls/{number}/merge with sha and merge_method, sent only where mergeStateStatus is CLEAN, HAS_HOOKS or UNSTABLE, UNKNOWN refused not_mergeable and retryable, BLOCKED, BEHIND, DIRTY and DRAFT not_mergeable; " +
			"under AutoMerge, where the pull request cannot merge now, the EnableAutoMerge document, enablePullRequestAutoMerge by pullRequestId with expectedHeadOid the head read; a write never follows a redirect; " + githubVersionsNote,
		Requests: Requests{Min: 1, Max: 3}, Preflights: 1, Support: Supported,
	}
	state := Row{Name: "MergeState", Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: poolGraphQL, Document: true, Estimate: 1, Points: 1, Redirect: RedirectFollow}
	stateText := "the MergeState document: the repository's databaseId and nameWithOwner, the pull request's state, url, mergeCommit, mergedBy and autoMergeRequest with when, by whom, the method, headline, body and author email; a databaseId other than the confirmed one refused moved, repo_ref_stale, with no state; another nameWithOwner answers Moved with the new home from GET /repositories/{id} once"
	disarm := Row{Name: "DisableAutoMerge", Exchange: ExchangeWrite, Replay: ReplayNone, Credential: CredentialRequired, Pool: poolGraphQL, Document: true, Estimate: 1, Points: 5, Redirect: RedirectNone}
	out := make([]Entry, 0, 16)
	out = append(out, github,
		Entry{
			Method: methodMergeResult, Product: GitHub, Variants: one("MergeResult", "GET /repos/{owner}/{repo}/pulls/{number}/merge-async/{uuid}"),
			Rows:      []Row{baseRead(GitHub, "GET /repos/{owner}/{repo}/pulls/{number}/merge-async/{uuid}"), state, baseRead(GitHub, "GET /repositories/{id}"), githubVersions},
			Exercises: "on github.com GET /repos/{owner}/{repo}/pulls/{number}/merge-async/{uuid}, whose pending answers accepted with the ticket re-minted, merged merged, failed refused merge_refused with GitHub's message, enqueued routed or, where the pull request has merged since, merged; a 404 reads " + stateText + ", and answers merged where it merged, ticket_not_visible as Followup on accepted with the same ticket up to 24 hours after the ticket's last pending answer, ticket_expired past them; on GHES, which runs no merge in the background, any ticket refused cursor_invalid before any request, as is one minted for another connection, repository or pull request; " + githubVersionsNote,
			Requests:  Requests{Min: 1, Max: 4}, Support: Supported,
		},
		Entry{
			Method: methodMergeStatus, Product: GitHub, Variants: one("MergeStatus", "MergeState"),
			Rows: []Row{state, baseRead(GitHub, "GET /repositories/{id}"), githubVersions}, Exercises: stateText + "; " + githubVersionsNote,
			Requests: Requests{Min: 1, Max: 3}, Support: Supported,
		},
		Entry{
			Method: methodCancelAutoMerge, Product: GitHub, Variants: one("CancelAutoMerge", "MergeTarget"),
			Rows:      []Row{target("MergeTarget"), target("MergeTargetEnterprise"), baseRead(GitHub, "GET /repositories/{id}"), disarm, githubVersions},
			Exercises: "the MergeTarget document (MergeTargetEnterprise on GHES), with the merge's compares: another repository id refused moved, a stack stack_required and a merge queue queue_required naming github/merge.CancelAutoMerge, a head other than HeadSHA stale_head, another base merge_target_changed, all before any write; a pull request merged, closed or with no autoMergeRequest answers nil with no write; else the DisableAutoMerge document, disablePullRequestAutoMerge by pullRequestId; " + githubVersionsNote,
			Requests:  Requests{Min: 1, Max: 3}, Preflights: 1, Support: Supported,
		},
	)
	out = append(out, gitlabMergeEntries()...)
	for _, p := range []Product{GitLab, Gitea, Forgejo} {
		out = append(out, Entry{Method: methodMergeResult, Product: p, Support: Unsupported, Needs: "background_merge"})
	}
	for _, p := range []Product{Gitea, Forgejo} {
		out = append(out,
			Entry{Method: methodMergePR, Product: p, Support: Unsupported, Needs: capMerge},
			Entry{Method: methodMergeStatus, Product: p, Support: Unsupported, Needs: capMerge},
			Entry{Method: methodCancelAutoMerge, Product: p, Support: Unsupported, Needs: capMerge},
		)
	}
	return out
}

// gitlabMergeEntries is the merge, the merge state and the cancel on GitLab,
// every read and write addressed by the confirmed project's id.
func gitlabMergeEntries() []Entry {
	const (
		project = "GET /projects/{id}"
		mr      = "GET /projects/{id}/merge_requests/{iid}"
		merge   = "PUT /projects/{id}/merge_requests/{iid}/merge"
		car     = "GET /projects/{id}/merge_trains/merge_requests/{iid}"
		cancel  = "POST /projects/{id}/merge_requests/{iid}/cancel_auto_merge"
		older   = "POST /projects/{id}/merge_requests/{iid}/cancel_merge_when_pipeline_succeeds"
		fresh   = "on self-managed GitLab GET /api/v4/metadata first, sent fresh before any other request whatever version is held, its version choosing the request, a refused or failed read answered before any write and held 10 minutes, during which the call sends nothing; gitlab.com sends none"
		reads   = "GET /api/v4/projects/{project_id} by the confirmed RepoForgeID, a project at another path refused moved, repo_ref_stale, with its new home, then GET /api/v4/projects/{project_id}/merge_requests/{iid}"
	)
	preflight := func(name string) Row {
		row := baseRead(GitLab, name)
		row.Exchange = ExchangePreflight
		return row
	}
	metadata := preflight("GET /metadata")
	return []Entry{
		{
			Method: methodMergePR, Product: GitLab, Variants: one("MergePR", "GET /metadata"),
			Rows: []Row{metadata, preflight(project), preflight(mr), baseWrite(GitLab, merge), preflight(car)},
			Exercises: fresh + "; " + reads + "; merge_trains_enabled true refused queue_required naming gitlab/merge.Merge, merged answers merged, another state not_mergeable, a sha other than HeadSHA stale_head, another target_branch merge_target_changed, a squash the merge request's flags would not apply strategy_not_allowed, all before any write; " +
				"a merge now from 19.2 sent only where detailed_merge_status is mergeable, ci_still_running or ci_must_pass refused checks_pending, or already_armed where merge_when_pipeline_succeeds is set, and every other status not_mergeable; " +
				"PUT /api/v4/projects/{project_id}/merge_requests/{iid}/merge with sha, should_remove_source_branch where DeleteBranch is set, merge_commit_message and squash_commit_message from CommitMessage, and auto_merge=true on a merge now from 19.2 and on an arm from 17.11, merge_when_pipeline_succeeds=true on an arm below 17.11; the merge request merged answers merged, open and set to merge armed, where the project read carried merge_trains_enabled on Enterprise Edition after GET /api/v4/projects/{project_id}/merge_trains/merge_requests/{iid}, a car answering routed; 405 and 422 not_mergeable, 409 stale_head (lib/api/merge_requests.rb:906-951 at v19.6.3-ee)",
			Requests: Requests{Min: 3, Max: 5}, Preflights: 4, Support: Supported,
		},
		{
			Method: methodMergeStatus, Product: GitLab, Variants: one("MergeStatus", mr),
			Rows:      []Row{baseRead(GitLab, mr), baseRead(GitLab, project)},
			Exercises: "GET /api/v4/projects/{project_id}/merge_requests/{iid} by the recorded project id, so a project now at the address is never read: its state, merge or squash commit, merge_user and merge_when_pipeline_succeeds; where the reference names another path, Moved with the project from GET /api/v4/projects/{project_id} once",
			Requests:  Requests{Min: 1, Max: 2}, Support: Supported,
			Departures: []Departure{
				{Field: "MergedByKind", Kind: CannotSupply, Says: "AccountKindUnknown: merge_user is a UserBasic, which carries no bot flag (lib/api/entities/user_basic.rb)"},
				{Field: "AutoMerge.EnabledAt", Kind: CannotSupply, Says: "zero: the record states who set the auto-merge (merge_user) and not when"},
				{Field: "AutoMerge.Method", Kind: CannotSupply, Says: "empty: the project's merge method decides"},
			},
		},
		{
			Method: methodCancelAutoMerge, Product: GitLab, Variants: one("CancelAutoMerge", "GET /metadata"),
			Rows:      []Row{metadata, preflight(project), preflight(mr), baseWrite(GitLab, cancel), baseWrite(GitLab, older)},
			Exercises: "on gitlab.com refused request_invalid before any request, as auto-merge on a project that can run a merge train is cancelled on GitLab's page; " + fresh + ", an answer naming Enterprise Edition or no edition refused request_invalid; " + reads + ", a project read carrying merge_trains_enabled refused request_invalid, a merge request merged, closed or not set to merge answered nil, a sha other than HeadSHA stale_head and another target_branch merge_target_changed, all before any write; then POST /api/v4/projects/{project_id}/merge_requests/{iid}/cancel_auto_merge from 19.5, POST .../cancel_merge_when_pipeline_succeeds below it, a 409 answered nil (lib/api/merge_requests.rb:980-1030 at v19.6.3-ee)",
			Requests:  Requests{Min: 0, Max: 4}, Preflights: 3, Support: Supported,
		},
	}
}
