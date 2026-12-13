package githubtest

import (
	"cmp"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"
)

// QueueEntry is a pull request's merge queue entry
// (https://docs.github.com/en/graphql/reference/objects#mergequeueentry).
type QueueEntry struct {
	EnqueuedAt time.Time
	// Estimate is the seconds until it merges, nil answered as null.
	Estimate *int
	// State is a MergeQueueEntryState member: "QUEUED", "AWAITING_CHECKS",
	// "MERGEABLE", "UNMERGEABLE" or "LOCKED".
	State string
	// Enqueuer is the queuing account's login and EnqueuerType its Actor
	// type, "User" or "Bot".
	Enqueuer     string
	EnqueuerType string
	// HeadCommit and BaseCommit are the commits its checks run on, empty
	// answered as null.
	HeadCommit string
	BaseCommit string
	Position   int
	Jump       bool
	Solo       bool
}

// Queue is a branch's merge queue
// (https://docs.github.com/en/graphql/reference/objects#mergequeue).
type Queue struct {
	// Config is its configuration, nil answered as null.
	Config *QueueConfig
	// NextEstimate is the seconds a newly added entry would take to merge,
	// nil answered as null.
	NextEstimate *int
}

// QueueConfig is a merge queue's configuration
// (https://docs.github.com/en/graphql/reference/objects#mergequeueconfiguration).
type QueueConfig struct {
	// MergeMethod is a PullRequestMergeMethod member, "MERGE", "SQUASH" or
	// "REBASE", and MergingStrategy "ALLGREEN" or "HEADGREEN".
	MergeMethod     string
	MergingStrategy string
	// CheckResponseTimeout and MinimumEntriesToMergeWaitTime are minutes.
	CheckResponseTimeout          int
	MinimumEntriesToMergeWaitTime int
	MaximumEntriesToBuild         int
	MaximumEntriesToMerge         int
	MinimumEntriesToMerge         int
}

// Merge is the merge queue and stack state a [Fake] serves to github/merge's
// documents: each branch's queue, the documents that move a repository,
// the aliases that answer an error, and the stack members left unread. The
// pull requests themselves, with their queue entries and stack positions,
// are [Pulls]'.
type Merge struct {
	f        *Fake
	queues   map[string]*Queue
	moves    map[string]move
	failures map[string]aliasFailure
	hidden   map[string]bool
	answered int
	mu       sync.Mutex
}

// move is a repository's answer after some documents: another
// repository's, or its own name under another id.
type move struct {
	to    string
	id    int64
	after int
}

type aliasFailure struct{ typ, message string }

// SetQueue sets branch's merge queue in repository repo, "owner/name"; a
// nil q removes it.
func (m *Merge) SetQueue(repo, branch string, q *Queue) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.queues == nil {
		m.queues = map[string]*Queue{}
	}
	if q == nil {
		delete(m.queues, repo+"#"+branch)
		return
	}
	held := *q
	m.queues[repo+"#"+branch] = &held
}

// MoveAfter makes every github/merge document addressed to repository from
// answer as the held repository to, its name and its id, once after such
// documents have been answered: 0 moves it before the first, as a rename
// before the call does, and 1 between a call's first document and its next.
// A to whose id differs from the one the call stored is a replacement at
// the address.
func (m *Merge) MoveAfter(from, to string, after int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.moves == nil {
		m.moves = map[string]move{}
	}
	m.moves[from] = move{to: to, after: after}
}

// ReplaceAfter makes every github/merge document addressed to repository
// repo answer id as its databaseId once after documents have been answered,
// as a repository created at the address another left answers.
func (m *Merge) ReplaceAfter(repo string, id int64, after int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.moves == nil {
		m.moves = map[string]move{}
	}
	m.moves[repo] = move{to: repo, id: id, after: after}
}

// FailAlias makes pull request number of repo answer null with an error of
// GitHub type typ, such as "FORBIDDEN", and message, at its alias's path.
func (m *Merge) FailAlias(repo string, number int, typ, message string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failures == nil {
		m.failures = map[string]aliasFailure{}
	}
	m.failures[repo+"#"+strconv.Itoa(number)] = aliasFailure{typ: typ, message: message}
}

// HideInStack makes pull request number of repo answer its stack entry's
// pullRequest null, as for a member the token cannot read.
func (m *Merge) HideInStack(repo string, number int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.hidden == nil {
		m.hidden = map[string]bool{}
	}
	m.hidden[repo+"#"+strconv.Itoa(number)] = true
}

// addressed is the repository a document addressed to owner/name answers,
// false where the fake holds none, counting the document answered.
func (m *Merge) addressed(v *docVariables) (string, Repo, bool) {
	m.mu.Lock()
	repo, id := v.Owner+"/"+v.Name, int64(0)
	if mv, ok := m.moves[repo]; ok && m.answered >= mv.after {
		repo, id = mv.to, mv.id
	}
	m.answered++
	m.mu.Unlock()
	r, ok := m.f.docRepo(repo)
	if id != 0 {
		r.ID = id
	}
	return repo, r, ok
}

// document answers github/merge's document name, false for another.
func (m *Merge) document(w http.ResponseWriter, name string, v *docVariables) bool {
	switch name {
	case "QueueTargets", "QueueTargetsEnterprise":
		m.queueTargets(w, v, false)
	case "QueueTarget", "QueueTargetEnterprise":
		m.queueTargets(w, v, true)
	case "QueueStackPage":
		m.stackPageDocument(w, v)
	case "QueueConfig":
		m.queueConfig(w, v)
	default:
		return false
	}
	return true
}

// queueEntryOf is pr's queue entry as the documents select it.
func queueEntryOf(e *QueueEntry) any {
	if e == nil {
		return nil
	}
	commit := func(oid string) any {
		if oid == "" {
			return nil
		}
		return map[string]any{keyOID: oid}
	}
	var estimate any
	if e.Estimate != nil {
		estimate = *e.Estimate
	}
	return map[string]any{
		keyState: e.State, keyPosition: e.Position, "enqueuedAt": stamp(e.EnqueuedAt), "jump": e.Jump, "solo": e.Solo,
		"estimatedTimeToMerge": estimate, "enqueuer": map[string]any{typename: cmp.Or(e.EnqueuerType, typeUser), keyLogin: e.Enqueuer},
		"headCommit": commit(e.HeadCommit), "baseCommit": commit(e.BaseCommit),
	}
}

// stackMembers is the pull requests of pr's stack in repo, bottom first,
// s.mu held.
func (s *Pulls) stackMembers(repo string, pr *PullRequest) []*PullRequest {
	var out []*PullRequest
	for i := range s.held[repo] {
		if other := &s.held[repo][i]; other.Stack == pr.Stack && other.StackPosition > 0 {
			out = append(out, other)
		}
	}
	slices.SortFunc(out, func(a, b *PullRequest) int { return a.StackPosition - b.StackPosition })
	return out
}

// stackPage is a page of pr's stack entries from offset start, at most
// first, s.mu held.
func (s *Pulls) stackPage(repo string, pr *PullRequest, start, first int) map[string]any {
	members := s.stackMembers(repo, pr)
	start = min(max(start, 0), len(members))
	end := min(start+first, len(members))
	nodes := make([]any, 0, end-start)
	for _, member := range members[start:end] {
		var node any
		if !s.f.Merge.isHidden(repo, member.Number) {
			node = map[string]any{keyNumber: member.Number, keyState: member.State, keyHeadRefOID: member.HeadSHA, keyQueueEnabled: member.MergeQueue}
		}
		nodes = append(nodes, map[string]any{keyPosition: member.StackPosition, keyPullRequest: node})
	}
	return map[string]any{
		keyPageInfo: map[string]any{keyHasNextPage: end < len(members), keyEndCursor: strconv.Itoa(end)},
		keyNodes:    nodes,
	}
}

func (m *Merge) isHidden(repo string, number int) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.hidden[repo+"#"+strconv.Itoa(number)]
}

// coveringArm is the auto-merge request covering pr, as
// autoMergeRequest(includeStack: true) answers it: its own, or the nearest
// armed stack member above it, s.mu held.
func (s *Pulls) coveringArm(repo string, pr *PullRequest, stack bool) any {
	arm := func(by *PullRequest) any {
		return map[string]any{keyEnabledAt: stamp(by.UpdatedAt), keyPullRequest: map[string]any{keyNumber: by.Number}}
	}
	if pr.AutoMerge || !stack || pr.StackPosition == 0 {
		if !pr.AutoMerge {
			return nil
		}
		return arm(pr)
	}
	for _, member := range s.stackMembers(repo, pr) {
		if member.StackPosition > pr.StackPosition && member.AutoMerge {
			return arm(member)
		}
	}
	return nil
}

// queueTarget is pr as the targets documents select it, s.mu held.
func (s *Pulls) queueTarget(repo string, pr *PullRequest, stack bool) map[string]any {
	node := map[string]any{
		keyID: nodeID(repo, pr), keyNumber: pr.Number, keyState: pr.State, keyHeadRefOID: pr.HeadSHA, keyBaseRefName: pr.BaseRef,
		keyQueueEnabled: pr.MergeQueue, "mergeQueueEntry": queueEntryOf(pr.QueueEntry), keyAutoMergeRequest: s.coveringArm(repo, pr, stack),
	}
	if !stack {
		return node
	}
	node["stackEntry"], node["stack"] = s.stackOf(pr), nil
	if pr.StackPosition > 0 {
		members := s.stackMembers(repo, pr)
		node["stack"] = map[string]any{keyBaseRefName: members[0].BaseRef, "entries": s.stackPage(repo, pr, 0, 10)}
	}
	return node
}

// queueTargets answers the QueueTargets and QueueTarget documents, in
// either edition: each named pull request, null with a NOT_FOUND where the
// repository holds no such number, or with the error FailAlias set.
func (m *Merge) queueTargets(w http.ResponseWriter, v *docVariables, single bool) {
	repo, r, ok := m.addressed(v)
	if !ok {
		m.f.sendDocumentError(w, 1, keyRepository, "Could not resolve to a Repository with the name '"+v.Owner+"/"+v.Name+"'.")
		return
	}
	numbers, alias := v.aliases, func(i int) string { return "pr" + strconv.Itoa(i) }
	if single {
		numbers, alias = []int{v.Number}, func(int) string { return keyPullRequest }
	}
	s := m.f.Pulls
	s.mu.Lock()
	data := map[string]any{keyDatabaseID: r.ID, keyNameWithOwner: repo}
	var errs []any
	for i, n := range numbers {
		data[alias(i)] = nil
		m.mu.Lock()
		failure, failed := m.failures[repo+"#"+strconv.Itoa(n)]
		m.mu.Unlock()
		j := slices.IndexFunc(s.held[repo], func(pr PullRequest) bool { return pr.Number == n })
		switch {
		case failed:
			errs = append(errs, map[string]any{keyType: failure.typ, keyPath: []string{keyRepository, alias(i)}, keyMessage: failure.message})
		case j < 0:
			errs = append(errs, map[string]any{keyType: typeNotFound, keyPath: []string{keyRepository, alias(i)}, keyMessage: "Could not resolve to a PullRequest with the number of " + strconv.Itoa(n) + "."})
		default:
			data[alias(i)] = s.queueTarget(repo, &s.held[repo][j], v.stack)
		}
	}
	s.mu.Unlock()
	m.f.sendDocumentErrors(w, len(numbers), map[string]any{keyRepository: data}, errs)
}

// stackPageDocument answers the QueueStackPage document: a page of 100 of
// the pull request's stack entries after the cursor, an offset.
func (m *Merge) stackPageDocument(w http.ResponseWriter, v *docVariables) {
	repo, r, ok := m.addressed(v)
	if !ok {
		m.f.sendDocumentError(w, 1, keyRepository, "Could not resolve to a Repository with the name '"+v.Owner+"/"+v.Name+"'.")
		return
	}
	start := 0
	if v.Cursor != nil {
		start, _ = strconv.Atoi(*v.Cursor)
	}
	s := m.f.Pulls
	s.mu.Lock()
	data := map[string]any{keyDatabaseID: r.ID, keyNameWithOwner: repo, keyPullRequest: nil}
	if j := slices.IndexFunc(s.held[repo], func(pr PullRequest) bool { return pr.Number == v.Number }); j >= 0 {
		pr := &s.held[repo][j]
		var stack any
		if pr.StackPosition > 0 {
			stack = map[string]any{"entries": s.stackPage(repo, pr, start, 100)}
		}
		data[keyPullRequest] = map[string]any{"stack": stack}
	}
	s.mu.Unlock()
	m.f.sendDocument(w, 1, map[string]any{keyRepository: data})
}

// queueConfig answers the QueueConfig document: the branch's merge queue,
// the default branch's where none is named, null where it has none.
func (m *Merge) queueConfig(w http.ResponseWriter, v *docVariables) {
	repo, r, ok := m.addressed(v)
	if !ok {
		m.f.sendDocumentError(w, 1, keyRepository, "Could not resolve to a Repository with the name '"+v.Owner+"/"+v.Name+"'.")
		return
	}
	branch := r.DefaultBranch
	if v.Branch != nil {
		branch = *v.Branch
	}
	m.mu.Lock()
	q := m.queues[repo+"#"+branch]
	m.mu.Unlock()
	data := map[string]any{keyDatabaseID: r.ID, keyNameWithOwner: repo, "mergeQueue": nil}
	if q != nil {
		var config, next any
		if c := q.Config; c != nil {
			config = map[string]any{
				"checkResponseTimeout": c.CheckResponseTimeout, "maximumEntriesToBuild": c.MaximumEntriesToBuild, "maximumEntriesToMerge": c.MaximumEntriesToMerge,
				"mergeMethod": c.MergeMethod, "mergingStrategy": c.MergingStrategy, "minimumEntriesToMerge": c.MinimumEntriesToMerge,
				"minimumEntriesToMergeWaitTime": c.MinimumEntriesToMergeWaitTime,
			}
		}
		if q.NextEstimate != nil {
			next = *q.NextEstimate
		}
		data["mergeQueue"] = map[string]any{keyURL: m.f.web + "/" + repo + "/queue/" + branch, "nextEntryEstimatedTimeToMerge": next, "configuration": config}
	}
	m.f.sendDocument(w, 1, map[string]any{keyRepository: data})
}
