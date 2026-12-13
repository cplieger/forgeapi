package spec

// The rows of github/merge: the merge queue and stack reads.

const pkgMerge = "github/merge"

// floorMergeQueue is the first GHES release whose GraphQL schema defines
// MergeQueue and PullRequest.isMergeQueueEnabled
// (https://docs.github.com/public/ghes-3.19/schema.docs-enterprise.graphql);
// no GHES schema defines PullRequest.stack.
const floorMergeQueue = "3.19"

// targetMax is the most pull requests one targets document names.
const targetMax = 25

// queueEntry is the selection of a pull request's merge queue entry.
const queueEntry = `mergeQueueEntry { state position enqueuedAt jump solo estimatedTimeToMerge enqueuer { __typename login } headCommit { oid } baseCommit { oid } }`

// stackPage is the selection of one page of a stack's entries.
const stackPage = `pageInfo { hasNextPage endCursor } nodes { position pullRequest { number state headRefOid isMergeQueueEnabled } }`

// targetFields is a pull request's selection on a targets read: on
// github.com with its stack and the auto-merge request covering it, on GHES
// without the stack fields its schema lacks.
func targetFields(hosted bool) string {
	fields := `id number state headRefOid baseRefName isMergeQueueEnabled ` + queueEntry
	if !hosted {
		return fields + ` autoMergeRequest { enabledAt pullRequest { number } }`
	}
	return fields + ` stackEntry { position } stack { baseRefName entries(first: 10) { ` + stackPage + ` } }` +
		` autoMergeRequest(includeStack: true) { enabledAt pullRequest { number } }`
}

// githubMergeEntries is github/merge's operations on every product.
func githubMergeEntries() []Entry {
	doc := func(name, text string, scope Scope) Row {
		return Row{
			Name: name, Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: poolGraphQL,
			Document: true, Estimate: 1, Points: 1, Redirect: RedirectFollow, Text: text, Scope: scope,
		}
	}
	repo := `repository(owner: $owner, name: $name) { nameWithOwner databaseId`
	list := func(name string, hosted bool) Row {
		row := doc(name, `query `+name+`($owner: String!, $name: String!, {repeat-vars}) {
  rateLimit { cost }
  `+repo+`
{repeat}
  }
}`, ScopeList)
		row.Repeat = &Repeat{Parent: "repository", Block: "pr{i}: pullRequest(number: $n{i}) { " + targetFields(hosted) + " }", Var: "n", Max: targetMax}
		row.Absent = []string{"repository.pr{i}"}
		hostedOrFloored(&row, hosted)
		return row
	}
	singleRow := func(name string, hosted bool) Row {
		row := doc(name, `query `+name+`($owner: String!, $name: String!, $number: Int!) {
  rateLimit { cost }
  `+repo+` pullRequest(number: $number) { `+targetFields(hosted)+` } }
}`, ScopeSingle)
		row.Absent = []string{"repository.pullRequest"}
		hostedOrFloored(&row, hosted)
		return row
	}
	page := doc("QueueStackPage", `query QueueStackPage($owner: String!, $name: String!, $number: Int!, $cursor: String!) {
  rateLimit { cost }
  `+repo+` pullRequest(number: $number) { stack { entries(first: 100, after: $cursor) { `+stackPage+` } } } }
}`, ScopeSingle)
	page.HostedOnly = true
	queue := doc("QueueConfig", `query QueueConfig($owner: String!, $name: String!, $branch: String) {
  rateLimit { cost }
  `+repo+` mergeQueue(branch: $branch) { url nextEntryEstimatedTimeToMerge configuration { checkResponseTimeout maximumEntriesToBuild maximumEntriesToMerge mergeMethod mergingStrategy minimumEntriesToMerge minimumEntriesToMergeWaitTime } } }
}`, ScopeSingle)
	queue.Floor = floorMergeQueue
	const (
		stackSays = "; on github.com a stack past its first 10 entries paged to the end by the QueueStackPage document, 100 entries a page, sent to the repository the first document answered and compared with its id"
		rowSays   = "; each pull request's state, head, base, merge queue entry with who queued it, its estimate, jump, solo and the commits its checks run on, and on github.com its stack and the auto-merge request covering it"
	)
	ops := []extensionOp{
		{"merge.ListTargets", Entry{
			Variants: one("merge.ListTargets", "QueueTargetsEnterprise"),
			Rows:     []Row{list("QueueTargets", true), list("QueueTargetsEnterprise", false), page},
			Exercises: "the QueueTargets document (QueueTargetsEnterprise on GHES), one per 25 named pull requests, each an alias of the repository's pullRequest(number:)" + rowSays +
				"; a databaseId other than the stored one refused moved, repo_ref_stale, with no rows; another nameWithOwner answers Moved and the later documents address the new home, one naming yet another repository refused moved; a NOT_FOUND alias answers no row, every other envelope error fails the call" + stackSays,
			Requests: Requests{PerName: 1, Named: "25 named pull requests, and one per further 100 entries of a stack past 10"},
		}},
		{"merge.ReadTarget", Entry{
			Variants: one("merge.ReadTarget", "QueueTargetEnterprise"),
			Rows:     []Row{singleRow("QueueTarget", true), singleRow("QueueTargetEnterprise", false), page},
			Exercises: "the QueueTarget document (QueueTargetEnterprise on GHES)" + rowSays +
				"; another nameWithOwner refused moved, repo_ref_stale, with the new home; a NOT_FOUND pull request refused repo_or_pr_not_visible" + stackSays,
			Requests: Requests{Min: 1, Max: 1, PerName: 1, Named: "further 100 entries of a stack past 10"},
		}},
		{"merge.ReadQueue", Entry{
			Variants:  one("merge.ReadQueue", "QueueConfig"),
			Rows:      []Row{queue},
			Exercises: "the QueueConfig document: the branch's merge queue, the default branch's where none is named, with its configuration and the estimated time to merge a newly added entry; a branch without a queue answers none; another nameWithOwner refused moved, repo_ref_stale",
			Requests:  Requests{Min: 1, Max: 1},
		}},
	}
	out := make([]Entry, 0, len(ops)*len(Products))
	for i := range ops {
		out = append(out, githubOnlyEntries(pkgMerge, ops[i].method, &ops[i].entry)...)
	}
	return out
}

// hostedOrFloored serves row on github.com alone, or from the merge
// queue's GHES floor.
func hostedOrFloored(row *Row, hosted bool) {
	if hosted {
		row.HostedOnly = true
	} else {
		row.Floor = floorMergeQueue
	}
}
