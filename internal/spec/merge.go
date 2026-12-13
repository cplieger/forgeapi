package spec

// The merge's rows: the target read a merge decides on and its write.

const methodMergePR = "Client.MergePR"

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
	out := make([]Entry, 0, 4)
	out = append(out, github)
	for _, p := range []Product{GitLab, Gitea, Forgejo} {
		out = append(out, Entry{Method: methodMergePR, Product: p, Support: Unsupported})
	}
	return out
}
