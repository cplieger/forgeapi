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
	for _, p := range []Product{GitLab, Gitea, Forgejo} {
		out = append(out,
			Entry{Method: methodMergePR, Product: p, Support: Unsupported, Needs: capMerge},
			Entry{Method: methodMergeResult, Product: p, Support: Unsupported, Needs: "background_merge"},
			Entry{Method: methodMergeStatus, Product: p, Support: Unsupported, Needs: capMerge},
			Entry{Method: methodCancelAutoMerge, Product: p, Support: Unsupported, Needs: capMerge},
		)
	}
	return out
}
