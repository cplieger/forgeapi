package merge

import (
	"context"
	"slices"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// The document rows the reads choose between: github.com's, which select
// the stack, and GHES's, whose schema defines none.
const (
	rowTargets           = "QueueTargets"
	rowTargetsEnterprise = "QueueTargetsEnterprise"
	rowTarget            = "QueueTarget"
	rowTargetEnterprise  = "QueueTargetEnterprise"
	rowStackPage         = "QueueStackPage"
)

// perDocument is the most pull requests one targets document names, the
// row's repeated block's maximum.
const perDocument = 25

type wireCommit struct {
	OID string `json:"oid"`
}

type wireActor struct {
	Typename string `json:"__typename"`
	Login    string `json:"login"`
}

type wireEntry struct {
	EnqueuedAt time.Time   `json:"enqueuedAt"`
	Enqueuer   *wireActor  `json:"enqueuer"`
	HeadCommit *wireCommit `json:"headCommit"`
	BaseCommit *wireCommit `json:"baseCommit"`
	Estimate   *int64      `json:"estimatedTimeToMerge"`
	State      string      `json:"state"`
	Position   int         `json:"position"`
	Jump       bool        `json:"jump"`
	Solo       bool        `json:"solo"`
}

// wireMember is one stack entry's pull request, each member a pointer so
// an answer that leaves one out is told from its zero value.
type wireMember struct {
	Number *int    `json:"number"`
	State  *string `json:"state"`
	Head   *string `json:"headRefOid"`
	Queue  *bool   `json:"isMergeQueueEnabled"`
}

type wireStackNode struct {
	Position    *int        `json:"position"`
	PullRequest *wireMember `json:"pullRequest"`
}

type wireEntries struct {
	PageInfo struct {
		EndCursor   string `json:"endCursor"`
		HasNextPage bool   `json:"hasNextPage"`
	} `json:"pageInfo"`
	Nodes []*wireStackNode `json:"nodes"`
}

type wireStack struct {
	BaseRefName string      `json:"baseRefName"`
	Entries     wireEntries `json:"entries"`
}

type wirePull struct {
	Entry      *wireEntry `json:"mergeQueueEntry"`
	StackEntry *struct {
		Position int `json:"position"`
	} `json:"stackEntry"`
	Stack *wireStack `json:"stack"`
	Arm   *struct {
		PullRequest struct {
			Number int `json:"number"`
		} `json:"pullRequest"`
	} `json:"autoMergeRequest"`
	State       string `json:"state"`
	HeadRefOID  string `json:"headRefOid"`
	BaseRefName string `json:"baseRefName"`
	Number      int    `json:"number"`
	Queue       bool   `json:"isMergeQueueEnabled"`
}

// ListTargets is the merge path of each pull request in prs, in that order,
// read from repo, whose id the caller stored as repoForgeID: one row for
// each number that names a pull request, whatever its state, and none for
// a number that names none. It reads exactly the pull requests named, so a
// caller names those it shows on a queue or stack path and those it last
// saw on a queue: one whose row answers EntryNone on the head it stored
// left the queue. The answer is one page, never continued.
//
// A repository renamed before the call answers every row with the page's
// Moved; a repository at the address whose id is not repoForgeID, or one
// renamed again between the call's documents, fails the call with
// [forgeapi.KindMoved], [forgeapi.CodeRepoRefStale] and no rows. Any error
// fails the call with no rows: a partial answer would make a pull request
// in an unread document look absent. repoForgeID must be positive and every
// number positive and named once, else [forgeapi.CodeRequestInvalid]
// before any request; an empty prs answers an empty page and sends nothing.
//
// Per forge:
//
//	GitHub   the QueueTargets document (QueueTargetsEnterprise on GHES), one per 25 named pull requests, each an alias of the repository's pullRequest(number:); each pull request's state, head, base, merge queue entry with who queued it, its estimate, jump, solo and the commits its checks run on, and on github.com its stack and the auto-merge request covering it; a databaseId other than the stored one refused moved, repo_ref_stale, with no rows; another nameWithOwner answers Moved and the later documents address the new home, one naming yet another repository refused moved; a NOT_FOUND alias answers no row, every other envelope error fails the call; on github.com a stack past its first 10 entries paged to the end by the QueueStackPage document, 100 entries a page, sent to the repository the first document answered and compared with its id, one request per 25 named pull requests, and one per further 100 entries of a stack past 10
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	merge.ListTargets  GitHub graphql, estimate 1, 1 point
func ListTargets(ctx context.Context, c *forgeapi.Client, repo forgeapi.RepoRef, repoForgeID int64, prs []int) (forgeapi.Page[Target], error) {
	x := seam.Of(c)
	if s, _ := x.Support(opListTargets); s == forgeapi.SupportNo {
		return forgeapi.Page[Target]{}, x.Require(ctx, opListTargets)
	}
	if err := checkNumbers(repoForgeID, prs); err != nil {
		return forgeapi.Page[Target]{}, err
	}
	page := forgeapi.Page[Target]{Items: []Target{}, RepoForgeID: repoForgeID}
	row := rowTargetsEnterprise
	if x.Hosted() {
		row = rowTargets
	}
	at, later := repo, false
	for chunk := range slices.Chunk(prs, perDocument) {
		var pulls []*wirePull
		a, err := x.Document(ctx, opListTargets, &seam.Doc{Row: row, Repo: at, RepoForgeID: repoForgeID, Repeat: chunk, Later: later}, &pulls)
		if err != nil {
			return forgeapi.Page[Target]{}, err
		}
		later = true
		if a.Moved != nil && a.Moved.To != nil {
			page.Moved, at = a.Moved, a.Moved.To.Ref
		}
		rows, err := rowsOf(x, pulls, func(d *seam.Doc, into any) error {
			d.Repo, d.RepoForgeID = at, repoForgeID
			_, failed := x.Document(ctx, opListTargets, d, into)
			return failed
		})
		if err != nil {
			return forgeapi.Page[Target]{}, err
		}
		page.Items = append(page.Items, rows...)
	}
	return page, nil
}

// rowsOf is each pull request a document answered, skipping an absent
// alias.
func rowsOf(x *seam.Conn, pulls []*wirePull, page pager) ([]Target, error) {
	out := make([]Target, 0, len(pulls))
	for _, w := range pulls {
		if w == nil {
			continue
		}
		t, err := target(x, w, page)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, nil
}

// checkNumbers refuses a stored id or a pull request number that names no
// record, and a number named twice.
func checkNumbers(repoForgeID int64, prs []int) error {
	if repoForgeID < 1 {
		return seam.Invalid(seam.Say("the repository's stored id is not positive"))
	}
	seen := make(map[int]bool, len(prs))
	for _, n := range prs {
		if n < 1 || seen[n] {
			return seam.Invalid(seam.Say("every pull request number is positive and named once"))
		}
		seen[n] = true
	}
	return nil
}

// ReadTarget is pull request pr's merge path in repo. A repository answering
// under another name is refused [forgeapi.KindMoved] with
// [forgeapi.CodeRepoRefStale] and its new home, and a number that names no
// pull request [forgeapi.KindNotFound] with
// [forgeapi.CodeRepoOrPRNotVisible]; pr must be positive, else
// [forgeapi.CodeRequestInvalid] before any request.
//
// Per forge:
//
//	GitHub   the QueueTarget document (QueueTargetEnterprise on GHES); each pull request's state, head, base, merge queue entry with who queued it, its estimate, jump, solo and the commits its checks run on, and on github.com its stack and the auto-merge request covering it; another nameWithOwner refused moved, repo_ref_stale, with the new home; a NOT_FOUND pull request refused repo_or_pr_not_visible; on github.com a stack past its first 10 entries paged to the end by the QueueStackPage document, 100 entries a page, sent to the repository the first document answered and compared with its id, 1 request plus one per further 100 entries of a stack past 10
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	merge.ReadTarget  GitHub graphql, estimate 1, 1 point
func ReadTarget(ctx context.Context, c *forgeapi.Client, repo forgeapi.RepoRef, pr int) (Target, error) {
	x := seam.Of(c)
	if s, _ := x.Support(opReadTarget); s == forgeapi.SupportNo {
		return Target{}, x.Require(ctx, opReadTarget)
	}
	if pr < 1 {
		return Target{}, seam.Invalid(seam.Say("the pull request number is not positive"))
	}
	row := rowTargetEnterprise
	if x.Hosted() {
		row = rowTarget
	}
	var out struct {
		Repository struct {
			PullRequest *wirePull `json:"pullRequest"`
			DatabaseID  int64     `json:"databaseId"`
		} `json:"repository"`
	}
	a, err := x.Document(ctx, opReadTarget, &seam.Doc{Row: row, Repo: repo, Vars: map[string]any{"number": pr}}, &out)
	if err != nil {
		return Target{}, err
	}
	if out.Repository.PullRequest == nil {
		return Target{}, a.Refuse(forgeapi.CodeRepoOrPRNotVisible, seam.Say("no pull request of this number is visible in this repository"))
	}
	return target(x, out.Repository.PullRequest, func(d *seam.Doc, into any) error {
		d.Repo, d.RepoForgeID = repo, out.Repository.DatabaseID
		_, err := x.Document(ctx, opReadTarget, d, into)
		return err
	})
}

// pager sends one stack page document to the repository the call's first
// document answered, compared with its id.
type pager func(d *seam.Doc, into any) error

// target is w as a row, its stack's further entries read through page.
func target(x *seam.Conn, w *wirePull, page pager) (Target, error) {
	t := Target{
		PR: w.Number, State: prState(x, w.State), HeadSHA: w.HeadRefOID, BaseRef: w.BaseRefName, Queue: w.Queue,
		Entry: entry(x, w.Entry, w.BaseRefName),
	}
	if w.Stack == nil {
		return t, nil
	}
	nodes, whole, err := stackNodes(w, page)
	if err != nil {
		return Target{}, err
	}
	own := 0
	if w.StackEntry != nil {
		own = w.StackEntry.Position
	}
	s := stackOf(nodes, own, w.Number)
	s.Trunk, s.Readable = w.Stack.BaseRefName, s.Readable && whole
	if w.Arm != nil {
		s.Armed, s.ArmedBy = true, w.Arm.PullRequest.Number
	}
	if q := bottomQueue(nodes); q != nil {
		t.Queue = *q
	}
	if t.Entry.State != EntryNone {
		t.Entry.Branch = s.Trunk
	}
	t.Stack = &s
	return t, nil
}

// stackNodes is every entry of w's stack: its first page and the rest read
// page by page to the end, and whether the walk reached it; a page that
// does not move on stops the walk.
func stackNodes(w *wirePull, send pager) ([]*wireStackNode, bool, error) {
	nodes, info := w.Stack.Entries.Nodes, w.Stack.Entries.PageInfo
	for info.HasNextPage {
		var page struct {
			Repository struct {
				PullRequest *struct {
					Stack *wireStack `json:"stack"`
				} `json:"pullRequest"`
			} `json:"repository"`
		}
		vars := map[string]any{"number": w.Number, "cursor": info.EndCursor}
		if err := send(&seam.Doc{Row: rowStackPage, Vars: vars}, &page); err != nil {
			return nil, false, err
		}
		pr := page.Repository.PullRequest
		if pr == nil || pr.Stack == nil || len(pr.Stack.Entries.Nodes) == 0 || pr.Stack.Entries.PageInfo.EndCursor == info.EndCursor {
			return nodes, false, nil
		}
		nodes, info = append(nodes, pr.Stack.Entries.Nodes...), pr.Stack.Entries.PageInfo
	}
	return nodes, true, nil
}

// stackOf is the stack below position own, held by number: readable only
// where each position from 1 through own answered exactly one whole pull
// request, own's being number, and position 1's carrying its queue.
func stackOf(nodes []*wireStackNode, own, number int) Stack {
	byPosition, readable := positions(nodes, own)
	s := Stack{MergesWith: []int{}, Heads: []string{}}
	for p := 1; p <= own; p++ {
		m, ok := byPosition[p]
		if !ok {
			readable = false
			continue
		}
		if p == 1 && m.Queue == nil {
			readable = false
		}
		if p == own {
			readable = readable && *m.Number == number
			continue
		}
		if *m.State == stateOpen {
			s.MergesWith, s.Heads = append(s.MergesWith, *m.Number), append(s.Heads, *m.Head)
		}
	}
	s.Readable = readable
	return s
}

// positions is each position from 1 through own that answered one whole
// pull request, and false where a node, a position or a number was
// missing or repeated.
func positions(nodes []*wireStackNode, own int) (map[int]*wireMember, bool) {
	byPosition, numbers := map[int]*wireMember{}, map[int]bool{}
	readable := own > 0
	for _, n := range nodes {
		if n == nil || n.Position == nil {
			readable = false
			continue
		}
		p, m := *n.Position, n.PullRequest
		if p < 1 || p > own {
			continue
		}
		whole := m != nil && m.Number != nil && m.State != nil && m.Head != nil
		if _, repeated := byPosition[p]; repeated || !whole || numbers[*m.Number] {
			readable = false
			continue
		}
		byPosition[p], numbers[*m.Number] = m, true
	}
	return byPosition, readable
}

// bottomQueue is the queue switch of the stack's bottom pull request, nil
// where the answer carries none.
func bottomQueue(nodes []*wireStackNode) *bool {
	for _, n := range nodes {
		if n != nil && n.Position != nil && *n.Position == 1 && n.PullRequest != nil {
			return n.PullRequest.Queue
		}
	}
	return nil
}

// The pull request states GitHub answers
// (https://docs.github.com/en/graphql/reference/enums#pullrequeststate).
const (
	stateOpen   = "OPEN"
	stateMerged = "MERGED"
	stateClosed = "CLOSED"
)

func prState(x *seam.Conn, raw string) forgeapi.PRState {
	switch raw {
	case stateOpen:
		return forgeapi.PRStateOpen
	case stateMerged:
		return forgeapi.PRStateMerged
	case stateClosed:
		return forgeapi.PRStateClosed
	}
	x.Unmapped(seam.Say("pull request state"), raw)
	return forgeapi.PRStateUnknown
}

// entryStates maps GitHub's MergeQueueEntryState.
var entryStates = map[string]EntryState{
	"QUEUED": EntryWaiting, "AWAITING_CHECKS": EntryChecking, "MERGEABLE": EntryMergeable,
	"UNMERGEABLE": EntryUnmergeable, "LOCKED": EntryLocked,
}

// entry is w as an Entry on branch, EntryNone where w is nil.
func entry(x *seam.Conn, w *wireEntry, branch string) Entry {
	if w == nil {
		return Entry{State: EntryNone, Position: PositionUnknown, EstimatedTimeToMerge: DurationUnknown}
	}
	state, ok := entryStates[w.State]
	if !ok {
		x.Unmapped(seam.Say("merge queue entry state"), w.State)
	}
	e := Entry{
		EnqueuedAt: w.EnqueuedAt, Branch: branch, State: state, Position: w.Position,
		EstimatedTimeToMerge: seconds(w.Estimate), Jump: w.Jump, Solo: w.Solo,
	}
	if w.Enqueuer != nil {
		e.Enqueuer, e.EnqueuerKind = w.Enqueuer.Login, x.DecodeGitHubActorKind(w.Enqueuer.Typename)
	}
	if w.HeadCommit != nil {
		e.HeadCommit = w.HeadCommit.OID
	}
	if w.BaseCommit != nil {
		e.BaseCommit = w.BaseCommit.OID
	}
	return e
}

// seconds is n seconds, [DurationUnknown] where n is nil.
func seconds(n *int64) time.Duration {
	if n == nil {
		return DurationUnknown
	}
	return time.Duration(*n) * time.Second
}
