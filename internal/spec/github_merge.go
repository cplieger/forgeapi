package spec

// The rows of github/merge: the merge queue and stack reads, and the
// writes that merge through them.

const pkgMerge = "github/merge"

// The merge and status operations both merge packages spell alike.
const (
	methodQueueMerge  = "merge.Merge"
	methodQueueStatus = "merge.Status"
)

// floorMergeQueue is the first GHES release whose GraphQL schema defines
// MergeQueue and PullRequest.isMergeQueueEnabled
// (https://docs.github.com/public/ghes-3.19/schema.docs-enterprise.graphql);
// no GHES schema defines PullRequest.stack.
const floorMergeQueue = "3.19"

// absentPull is a single pull request read's absence path.
const absentPull = "repository.pullRequest"

// targetMax is the most pull requests one targets document names.
const targetMax = 25

// queueEntry is the selection of a pull request's merge queue entry.
const queueEntry = `mergeQueueEntry { state position enqueuedAt jump solo estimatedTimeToMerge enqueuer { __typename login } headCommit { oid } baseCommit { oid } }`

// stackNodes is the selection of a stack's entries, and stackPage of one
// page of them.
const (
	stackNodes = `nodes { position pullRequest { number state headRefOid isMergeQueueEnabled } }`
	stackPage  = `pageInfo { hasNextPage endCursor } ` + stackNodes
)

// targetFields is a pull request's selection on a targets read: on
// github.com with its stack and the auto-merge request covering it, on GHES
// without the stack fields its schema lacks.
func targetFields(hosted bool, first string) string {
	fields := `id number state headRefOid baseRefName isMergeQueueEnabled ` + queueEntry
	if !hosted {
		return fields + ` autoMergeRequest { enabledAt pullRequest { number } }`
	}
	return fields + ` stackEntry { position } stack { baseRefName entries(first: ` + first + `) { ` + stackPage + ` } }` +
		` autoMergeRequest(includeStack: true) { enabledAt pullRequest { number } }`
}

// The stack entries one targets alias reads, and one action target read:
// GitHub's largest page, so a write never assembles a stack from pages
// read at different moments.
const (
	stackFirstRead  = "10"
	stackFirstWrite = "100"
)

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
		row.Repeat = &Repeat{Parent: "repository", Block: "pr{i}: pullRequest(number: $n{i}) { " + targetFields(hosted, stackFirstRead) + " }", Var: "n", Max: targetMax}
		row.Absent = []string{"repository.pr{i}"}
		hostedOrFloored(&row, hosted)
		return row
	}
	singleRow := func(name string, hosted bool) Row {
		row := doc(name, `query `+name+`($owner: String!, $name: String!, $number: Int!) {
  rateLimit { cost }
  `+repo+` pullRequest(number: $number) { `+targetFields(hosted, stackFirstRead)+` } }
}`, ScopeSingle)
		row.Absent = []string{absentPull}
		hostedOrFloored(&row, hosted)
		return row
	}
	page := doc("QueueStackPage", `query QueueStackPage($owner: String!, $name: String!, $number: Int!) {
  rateLimit { cost }
  `+repo+` pullRequest(number: $number) { stackEntry { position } stack { baseRefName entries(first: 100) { `+stackNodes+` } } } }
}`, ScopeSingle)
	page.HostedOnly = true
	queue := doc("QueueConfig", `query QueueConfig($owner: String!, $name: String!, $branch: String) {
  rateLimit { cost }
  `+repo+` mergeQueue(branch: $branch) { url nextEntryEstimatedTimeToMerge configuration { checkResponseTimeout maximumEntriesToBuild maximumEntriesToMerge mergeMethod mergingStrategy minimumEntriesToMerge minimumEntriesToMergeWaitTime } } }
}`, ScopeSingle)
	queue.Floor = floorMergeQueue
	const (
		stackSays = "; on github.com a stack whose first 10 entries leave out a pull request below this one and go on is read again by the QueueStackPage document, sent to the repository the first document answered and compared with its id: this pull request's place, the trunk and the first 100 entries, used alone and never joined to the first document's, so a stack whose own entry lies past 100 is unreadable"
		rowSays   = "; each pull request's state, head, base, merge queue entry with who queued it, its estimate, jump, solo and the commits its checks run on, and on github.com its stack and the auto-merge request covering it"
	)
	ops := []extensionOp{
		{"merge.ListTargets", Entry{
			Variants: one("merge.ListTargets", "QueueTargetsEnterprise"),
			Rows:     []Row{list("QueueTargets", true), list("QueueTargetsEnterprise", false), page},
			Exercises: "the QueueTargets document (QueueTargetsEnterprise on GHES), one per 25 named pull requests, each an alias of the repository's pullRequest(number:)" + rowSays +
				"; a databaseId other than the stored one refused moved, repo_ref_stale, with no rows; another nameWithOwner answers Moved and the later documents address the new home, one naming yet another repository refused moved; a NOT_FOUND alias answers no row, every other envelope error fails the call" + stackSays,
			Requests: Requests{PerName: 1, Named: "25 named pull requests, and one per stack read again"},
		}},
		{"merge.ReadTarget", Entry{
			Variants: one("merge.ReadTarget", "QueueTargetEnterprise"),
			Rows:     []Row{singleRow("QueueTarget", true), singleRow("QueueTargetEnterprise", false), page},
			Exercises: "the QueueTarget document (QueueTargetEnterprise on GHES)" + rowSays +
				"; another nameWithOwner refused moved, repo_ref_stale, with the new home; a NOT_FOUND pull request refused repo_or_pr_not_visible" + stackSays,
			Requests: Requests{Min: 1, Max: 2},
		}},
		{"merge.ReadQueue", Entry{
			Variants:  one("merge.ReadQueue", "QueueConfig"),
			Rows:      []Row{queue},
			Exercises: "the QueueConfig document: the branch's merge queue, the default branch's where none is named, with its configuration and the estimated time to merge a newly added entry; a branch without a queue answers none; another nameWithOwner refused moved, repo_ref_stale",
			Requests:  Requests{Min: 1, Max: 1},
		}},
	}
	out := make([]Entry, 0, (len(ops)+4)*len(Products))
	for i := range ops {
		out = append(out, githubOnlyEntries(pkgMerge, ops[i].method, &ops[i].entry)...)
	}
	return append(out, githubMergeWriteEntries(doc)...)
}

// githubMergeWriteEntries is github/merge's writes and their reconciling
// read on every product, doc a read document row.
func githubMergeWriteEntries(doc func(name, text string, scope Scope) Row) []Entry {
	repo := `repository(owner: $owner, name: $name) { nameWithOwner databaseId`
	action := func(name string, hosted bool) Row {
		row := doc(name, `query `+name+`($owner: String!, $name: String!, $number: Int!) {
  rateLimit { cost }
  `+repo+` mergeCommitAllowed squashMergeAllowed rebaseMergeAllowed pullRequest(number: $number) { mergeStateStatus `+targetFields(hosted, stackFirstWrite)+` } }
}`, ScopeSingle)
		row.Exchange, row.Absent = ExchangePreflight, []string{absentPull}
		hostedOrFloored(&row, hosted)
		return row
	}
	state := func(name string, hosted bool) Row {
		stack := ""
		if hosted {
			stack = ` stack { baseRefName }`
		}
		row := doc(name, `query `+name+`($owner: String!, $name: String!, $number: Int!) {
  rateLimit { cost }
  `+repo+` pullRequest(number: $number) { state baseRefName `+queueEntry+stack+` autoMergeRequest { enabledAt } } }
}`, ScopeSingle)
		row.Absent = []string{absentPull}
		hostedOrFloored(&row, hosted)
		return row
	}
	mutation := func(name, text string, hosted bool) Row {
		row := Row{
			Name: name, Exchange: ExchangeWrite, Replay: ReplayNone, Credential: CredentialRequired, Pool: poolGraphQL,
			Document: true, Estimate: 1, Points: 5, Redirect: RedirectNone, Text: text,
		}
		hostedOrFloored(&row, hosted)
		return row
	}
	enqueue := mutation("QueueEnqueue", `mutation QueueEnqueue($id: ID!, $head: GitObjectID!, $jump: Boolean!) {
  enqueuePullRequest(input: {pullRequestId: $id, expectedHeadOid: $head, jump: $jump}) { `+queueEntry+` }
}`, false)
	enqueue.Floor = floorMergeQueue
	armed := `pullRequest { isMergeQueueEnabled ` + queueEntry + ` autoMergeRequest { enabledAt mergeMethod } }`
	arm := mutation("QueueArm", `mutation QueueArm($id: ID!, $head: GitObjectID!, $method: PullRequestMergeMethod!, $stack: Boolean!) {
  enablePullRequestAutoMerge(input: {pullRequestId: $id, expectedHeadOid: $head, mergeMethod: $method, includeStack: $stack}) { `+armed+` }
}`, true)
	armEnterprise := mutation("QueueArmEnterprise", `mutation QueueArmEnterprise($id: ID!, $head: GitObjectID!, $method: PullRequestMergeMethod!) {
  enablePullRequestAutoMerge(input: {pullRequestId: $id, expectedHeadOid: $head, mergeMethod: $method}) { `+armed+` }
}`, false)
	disarm := mutation("QueueDisarm", `mutation QueueDisarm($id: ID!, $stack: Boolean!) {
  disablePullRequestAutoMerge(input: {pullRequestId: $id, includeStack: $stack}) { pullRequest { autoMergeRequest { enabledAt } } }
}`, true)
	disarmEnterprise := mutation("QueueDisarmEnterprise", `mutation QueueDisarmEnterprise($id: ID!) {
  disablePullRequestAutoMerge(input: {pullRequestId: $id}) { pullRequest { autoMergeRequest { enabledAt } } }
}`, false)
	dequeue := mutation("QueueDequeue", `mutation QueueDequeue($id: ID!) {
  dequeuePullRequest(input: {id: $id}) { mergeQueueEntry { state } }
}`, false)
	async := githubWrite("PUT /repos/{owner}/{repo}/pulls/{number}/merge-async", "")
	async.HostedOnly = true
	result := githubRead("GET /repos/{owner}/{repo}/pulls/{number}/merge-async/{uuid}", "")
	result.HostedOnly = true
	const (
		reads   = "the QueueAction document (QueueActionEnterprise on GHES): the repository's databaseId, nameWithOwner and allowed methods, the pull request's node id, state, head, base, merge state, merge queue entry, the auto-merge request covering it and on github.com its stack with its first 100 entries, never paged; a databaseId other than the confirmed one refused moved, repo_ref_stale, and another nameWithOwner refused moved with the new home; "
		compare = "a head other than the confirmed one stale_head, another base merge_target_changed, and a stack other than the confirmed one, its presence, trunk, members in order and their heads, merges_with_changed, all before any write"
	)
	ops := []extensionOp{
		{methodQueueMerge, Entry{
			Variants: one(methodQueueMerge, "QueueActionEnterprise"),
			Rows:     []Row{action("QueueAction", true), action("QueueActionEnterprise", false), async, enqueue, arm, armEnterprise},
			Exercises: reads + "merged since answers merged, closed not_mergeable, a pull request with neither a queue nor a stack capability_unsupported naming MergePR, a stack whose own entry lies past the 100 read stack_too_deep and one with a member below unreadable stack_unreadable, " + compare + ", and a queue other than the confirmed one merge_path_changed; " +
				"on a queue without AutoMerge, a strategy or an intent other than the default refused strategy_not_allowed before any request; the arm's fallback method, and a stacked direct merge's method, the one the repository allows for the intent, several refused strategy_required; " +
				"on github.com PUT /repos/{owner}/{repo}/pulls/{number}/merge-async with sha and bypass_rules false, merge_action merge_queue and no merge_method onto a queue, merge_action default and the method for a stack whose trunk has none, 202 pending accepted with its ticket, 200 merged or enqueued, 409 adopted where the pending request's head, action and method match and merge_pending where they differ, 409 naming none upstream, 400 not_mergeable, 422 validation; " +
				"on GHES, and on either with Jump, the QueueEnqueue document, enqueuePullRequest by pullRequestId with expectedHeadOid the head read and jump, answered enqueued with its entry; " +
				"under AutoMerge, where the pull request cannot merge now, the QueueArm document (QueueArmEnterprise on GHES), enablePullRequestAutoMerge by pullRequestId with expectedHeadOid, the method, and on a stack includeStack, answered enqueued or armed as its payload shows; a mutation refused with errors and no data not_mergeable with GitHub's message, one answering data beside errors outcome_unknown",
			Requests: Requests{Min: 1, Max: 2}, Preflights: 1,
		}},
		{methodQueueStatus, Entry{
			Variants: one(methodQueueStatus, "QueueStateEnterprise"),
			Rows:     []Row{state("QueueState", true), state("QueueStateEnterprise", false), result},
			Exercises: "with a ticket, on github.com GET /repos/{owner}/{repo}/pulls/{number}/merge-async/{uuid}, whose pending answers accepted with the ticket re-minted, merged merged, failed refused merge_refused with GitHub's message, and enqueued the pull request's entry read by the QueueState document, a pull request with none since answered as its state is; a 404 reads the QueueState document and answers merged where it merged, ticket_not_visible as Followup on accepted with the same ticket up to 24 hours after the ticket's last pending answer, ticket_expired past them; a ticket minted for another connection, repository id or pull request, and any ticket on GHES, refused cursor_invalid before any request; " +
				"without one, the QueueState document (QueueStateEnterprise on GHES): merged, enqueued with its entry, armed, or not queued, with the state it read; every QueueState document's databaseId other than the recorded one refused moved, repo_ref_stale, and another nameWithOwner refused moved",
			Requests: Requests{Min: 1, Max: 2},
		}},
		{"merge.CancelAutoMerge", Entry{
			Variants: one("merge.CancelAutoMerge", "QueueActionEnterprise"),
			Rows:     []Row{action("QueueAction", true), action("QueueActionEnterprise", false), disarm, disarmEnterprise},
			Exercises: reads + "merged, closed or with no auto-merge request answers nil with no write, a pull request with neither a queue nor a stack capability_unsupported naming Client.CancelAutoMerge, " + compare + "; one in the merge queue, or whose stack's auto-merge was set on a pull request above it, refused request_invalid; " +
				"else the QueueDisarm document (QueueDisarmEnterprise on GHES), disablePullRequestAutoMerge by pullRequestId, with includeStack where a stack's auto-merge covers it; one answering data beside errors outcome_unknown",
			Requests: Requests{Min: 1, Max: 2}, Preflights: 1,
		}},
		{"merge.Dequeue", Entry{
			Variants:  one("merge.Dequeue", "QueueActionEnterprise"),
			Rows:      []Row{action("QueueAction", true), action("QueueActionEnterprise", false), dequeue},
			Exercises: reads + "merged, closed or on no merge queue answers nil with no write, " + compare + "; else the QueueDequeue document, dequeuePullRequest by the pull request's node id; one answering data beside errors outcome_unknown",
			Requests:  Requests{Min: 1, Max: 2}, Preflights: 1,
		}},
	}
	out := make([]Entry, 0, len(ops)*len(Products))
	for i := range ops {
		if ops[i].method == methodQueueMerge || ops[i].method == methodQueueStatus {
			out = append(out, githubOnly(pkgMerge, ops[i].method, &ops[i].entry)...)
			continue
		}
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
