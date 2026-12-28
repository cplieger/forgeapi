package githubtest

import (
	"cmp"
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// PullRequest is one pull request as GitHub's PullRequest GraphQL type
// answers it (https://docs.github.com/en/graphql/reference/objects#pullrequest).
type PullRequest struct {
	// QueueEntry is its merge queue entry, nil for none.
	QueueEntry *QueueEntry
	CreatedAt  time.Time
	UpdatedAt  time.Time
	// MergedAt, ClosedAt, EditedAt and PublishedAt are the zero time
	// answered as null.
	MergedAt    time.Time
	ClosedAt    time.Time
	EditedAt    time.Time
	PublishedAt time.Time
	Title       string
	Body        string
	// State is docOpen, docClosed or "MERGED".
	State string
	// Author is the author's login and AuthorType its Actor type, "User",
	// "Bot" and the others.
	Author     string
	AuthorType string
	HeadRef    string
	// HeadRepo is the head branch's repository, "owner/name", empty answered
	// as null, as for a deleted fork.
	HeadRepo string
	BaseRef  string
	HeadSHA  string
	// Mergeable is "MERGEABLE", "CONFLICTING" or "UNKNOWN", and MergeState a
	// MergeStateStatus member such as "CLEAN" or "BLOCKED".
	Mergeable  string
	MergeState string
	// MergeRequest is the handle of its background merge, and MergeResult
	// that merge's result, "pending", "merged", "enqueued" or "failed".
	MergeRequest string
	MergeResult  string
	// MergedBy is the login of the account that merged it.
	MergedBy string
	// ArmMethod is the merge method an arm set, a PullRequestMergeMethod
	// member.
	ArmMethod string
	Labels    []Label
	// Reviews are the latest opinionated review states, one per reviewer:
	// "APPROVED" or "CHANGES_REQUESTED".
	Reviews []string
	// ReviewSHA is the commit those reviews were given for, HeadSHA where
	// empty.
	ReviewSHA string
	// Assignees are the logins of the users it is assigned to.
	Assignees []string
	// Requested are the logins of the users asked to review it, the fake's
	// own user answered isViewer true.
	Requested []string
	Number    int
	Comments  int
	// LastComments and LastReviews are the newest of its comments and of its
	// submitted reviews, the oldest first.
	LastComments []Word
	LastReviews  []Word
	// StackPosition is its place in stack Stack, 1 the bottom and zero for
	// none, which only github.com's schema answers.
	StackPosition int
	Stack         int
	Draft         bool
	// AutoMerge arms the pull request's auto-merge request, and ArmStack
	// says an arm set covers the stack below it.
	AutoMerge bool
	ArmStack  bool
	// MergeQueue is whether a merge queue takes its base branch.
	MergeQueue bool
}

// Pulls is the pull request state a [Fake] serves.
type Pulls struct {
	f    *Fake
	held map[string][]PullRequest
	mu   sync.Mutex
}

// Add adds a copy of pr to repository repo, "owner/name".
func (s *Pulls) Add(repo string, pr *PullRequest) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.held == nil {
		s.held = map[string][]PullRequest{}
	}
	s.held[repo] = append(s.held[repo], copyPull(pr))
}

// Get is a copy of pull request number of repository repo, the zero value
// where it holds none.
func (s *Pulls) Get(repo string, number int) PullRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.held[repo] {
		if s.held[repo][i].Number == number {
			return copyPull(&s.held[repo][i])
		}
	}
	return PullRequest{}
}

// Set replaces the pull request of pr's number in repository repo with a
// copy of pr, adding it where it holds none.
func (s *Pulls) Set(repo string, pr *PullRequest) {
	s.mu.Lock()
	i := slices.IndexFunc(s.held[repo], func(held PullRequest) bool { return held.Number == pr.Number })
	if i >= 0 {
		s.held[repo][i] = copyPull(pr)
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()
	s.Add(repo, pr)
}

// copyPull is pr with its slices and its queue entry copied.
func copyPull(pr *PullRequest) PullRequest {
	held := *pr
	held.Labels, held.Reviews, held.Requested = slices.Clone(pr.Labels), slices.Clone(pr.Reviews), slices.Clone(pr.Requested)
	if pr.QueueEntry != nil {
		entry := *pr.QueueEntry
		held.QueueEntry = &entry
	}
	return held
}

// The nested windows the documents select (internal/githubwire): labels on
// a pull request (pullRequestFields) and an issue (IssueMine), a pull
// request's reviews and review requests, a repository's topics (RepoOwned).
const (
	labelsWindow   = 100
	reviewsWindow  = 20
	requestsWindow = 10
	topicsWindow   = 20
)

// node is pr as the PRList and PRRead documents select it in repo of id
// repoID, its head's rollup a page of contexts under v.
func (s *Pulls) node(repo string, repoID int64, pr *PullRequest, v *docVariables) map[string]any {
	heldLabels, heldReviews, heldRequests := seam.First(pr.Labels, labelsWindow), seam.First(pr.Reviews, reviewsWindow), seam.First(pr.Requested, requestsWindow)
	labels := make([]map[string]any, 0, len(heldLabels))
	for _, l := range heldLabels {
		labels = append(labels, map[string]any{keyName: l.Name, keyColor: l.Color, keyDescription: l.Description})
	}
	reviews := make([]map[string]any, 0, len(heldReviews))
	for _, r := range heldReviews {
		reviews = append(reviews, map[string]any{keyState: r, keyCommit: map[string]any{keyOID: cmp.Or(pr.ReviewSHA, pr.HeadSHA)}})
	}
	requests := make([]map[string]any, 0, len(heldRequests))
	for _, login := range heldRequests {
		requests = append(requests, map[string]any{"requestedReviewer": map[string]any{typename: typeUser, "isViewer": login == s.f.login()}})
	}
	var head, auto any
	if pr.HeadRepo != "" {
		head = map[string]any{keyNameWithOwner: pr.HeadRepo}
		if x, ok := s.f.heldRepo(pr.HeadRepo); ok {
			head = map[string]any{keyNameWithOwner: x.Owner.Login + "/" + x.Name}
		}
	}
	if pr.AutoMerge {
		auto = map[string]any{keyEnabledAt: stamp(pr.UpdatedAt)}
	}
	node := map[string]any{
		keyNumber: pr.Number, keyTitle: pr.Title, keyBody: pr.Body, keyURL: s.f.web + "/" + repo + "/pull/" + strconv.Itoa(pr.Number),
		keyCreatedDoc: stamp(pr.CreatedAt), keyUpdatedDoc: stamp(pr.UpdatedAt), "isDraft": pr.Draft, keyState: pr.State,
		"mergedAt": stamp(pr.MergedAt), "closedAt": stamp(pr.ClosedAt), "lastEditedAt": stamp(pr.EditedAt), "publishedAt": stamp(pr.PublishedAt),
		"reviewRequests": map[string]any{keyTotalCount: len(pr.Requested), keyNodes: requests},
		keyAuthor:        map[string]any{typename: pr.AuthorType, keyLogin: pr.Author},
		"headRefName":    pr.HeadRef, "headRepository": head, keyBaseRefName: pr.BaseRef, keyHeadRefOID: pr.HeadSHA,
		keyAutoMergeRequest: auto, keyLabels: map[string]any{keyTotalCount: len(pr.Labels), keyNodes: labels}, keyAssignees: assigneesDoc(pr.Assignees),
		keyQueueEnabled:      pr.MergeQueue,
		"totalCommentsCount": pr.Comments,
		"commits": map[string]any{keyNodes: []any{map[string]any{keyCommit: map[string]any{
			keyID: commitID(repoID, pr.HeadSHA), keyOID: pr.HeadSHA, "statusCheckRollup": s.f.Commits.rollupOf(repo, pr.HeadSHA, v),
		}}}},
	}
	if v.MergeState {
		node["mergeable"], node["mergeStateStatus"] = pr.Mergeable, pr.MergeState
	}
	if v.stack {
		node["stackEntry"] = stackOf(pr)
	}
	if v.Reviews {
		node["latestOpinionatedReviews"] = map[string]any{keyTotalCount: len(pr.Reviews), keyNodes: reviews}
	}
	if v.LastWords {
		node["comments"], node["reviews"] = words(pr.LastComments, keyCreatedDoc), words(pr.LastReviews, "submittedAt")
	}
	return node
}

// list answers the PRList document: a page of the repository's pull
// requests in the states asked, newest update first.
func (s *Pulls) list(w http.ResponseWriter, v *docVariables) {
	r, repo, ok := s.f.docRepo(v, v.Owner+"/"+v.Name)
	if !ok {
		s.f.unresolved(w, v.First, v)
		return
	}
	s.mu.Lock()
	var rows []PullRequest
	for i := range s.held[repo] {
		if len(v.States) == 0 || slices.Contains(v.States, s.held[repo][i].State) {
			rows = append(rows, s.held[repo][i])
		}
	}
	s.mu.Unlock()
	slices.SortStableFunc(rows, func(a, b PullRequest) int { return b.UpdatedAt.Compare(a.UpdatedAt) })
	start, end := window(v, len(rows))
	nodes := make([]map[string]any, 0, end-start)
	one := *v
	one.First, one.After = 1, nil
	for i := start; i < end; i++ {
		nodes = append(nodes, s.node(repo, r.ID, &rows[i], &one))
	}
	s.f.sendDocument(w, v.First, map[string]any{keyRepository: map[string]any{
		keyDatabaseID: r.ID, keyNameWithOwner: repo, "pullRequests": map[string]any{
			keyTotalCount: len(rows), keyPageInfo: map[string]any{keyHasNextPage: end < len(rows), keyEndCursor: strconv.Itoa(end)}, keyNodes: nodes,
		},
	}})
}

// read answers the PRRead document: the pull request of the number asked,
// null where the repository holds none, with its head commit's first 100
// contexts.
func (s *Pulls) read(w http.ResponseWriter, v *docVariables) {
	r, repo, ok := s.f.docRepo(v, v.Owner+"/"+v.Name)
	if !ok {
		s.f.unresolved(w, 1, v)
		return
	}
	s.mu.Lock()
	i := slices.IndexFunc(s.held[repo], func(pr PullRequest) bool { return pr.Number == v.Number })
	var pr PullRequest
	if i >= 0 {
		pr = s.held[repo][i]
	}
	s.mu.Unlock()
	data := map[string]any{keyDatabaseID: r.ID, keyNameWithOwner: repo, keyPullRequest: nil}
	if i >= 0 {
		page := *v
		page.First, page.After = 100, nil
		data["pullRequest"] = s.node(repo, r.ID, &pr, &page)
	}
	s.f.sendDocument(w, 1, map[string]any{keyRepository: data})
}

// search answers the PRMine document: the pull requests across the
// repositories the caller may read that its query's qualifiers select, of type:pr, author:@me or
// user:<owner>, user-review-requested:@me, assignee:@me and state:open
// (https://docs.github.com/en/search-github/searching-on-github/searching-issues-and-pull-requests),
// each row naming its repository.
func (s *Pulls) search(w http.ResponseWriter, v *docVariables) {
	login, readable := s.f.login(), s.f.readable(v.caller)
	s.mu.Lock()
	repos := slices.Sorted(maps.Keys(s.held))
	type hit struct {
		repo string
		pr   PullRequest
	}
	var hits []hit
	for _, repo := range repos {
		if _, ok := readable[repo]; !ok {
			continue
		}
		for i := range s.held[repo] {
			pr := &s.held[repo][i]
			if searchMatches(v.Query, &searchRow{viewer: login, repo: repo, author: pr.Author, state: lower(pr.State), updated: pr.UpdatedAt, requested: pr.Requested, assigned: pr.Assignees, pr: true}) {
				hits = append(hits, hit{repo, *pr})
			}
		}
	}
	s.mu.Unlock()
	served := min(len(hits), searchWindow)
	start, end := window(v, served)
	one := *v
	one.First, one.After = 1, nil
	nodes := make([]map[string]any, 0, end-start)
	for i := start; i < end; i++ {
		node := s.node(hits[i].repo, readable[hits[i].repo].ID, &hits[i].pr, &one)
		node[typename], node[keyRepository] = "PullRequest", map[string]any{keyDatabaseID: readable[hits[i].repo].ID, keyNameWithOwner: hits[i].repo}
		nodes = append(nodes, node)
	}
	s.f.sendDocument(w, v.First, map[string]any{"search": map[string]any{
		"issueCount": len(hits), keyNodes: nodes,
		keyPageInfo: map[string]any{keyHasNextPage: end < served, keyEndCursor: strconv.Itoa(end)},
	}})
}

// restRoutes routes the pull request REST routes: the record read, the
// creation and the update.
func (s *Pulls) restRoutes(m *seam.Mux) {
	const pull = "/repos/{owner}/{repo}/pulls/{pull_number}"
	m.HandleFunc("GET "+pull, authed(s.withPull(s.readRecord)))
	m.HandleFunc("POST /repos/{owner}/{repo}/pulls", writing(s.create))
	m.HandleFunc("PATCH "+pull, writing(s.withPull(s.update)))
	m.HandleFunc("POST "+pull+"/reviews", writing(s.withPull(s.review)))
	m.HandleFunc("POST "+pull+"/requested_reviewers", writing(s.withPull(s.requestReviewers)))
	m.HandleFunc("PUT "+pull+"/update-branch", writing(s.withPull(s.updateBranch)))
	m.HandleFunc("PUT "+pull+"/merge-async", writing(s.withPull(s.mergeAsync)))
	m.HandleFunc("PUT "+pull+"/merge", writing(s.withPull(s.mergeSync)))
	m.HandleFunc("GET "+pull+"/merge-async/{uuid}", authed(s.withPull(mergeResult)))
}

// document answers the pull request documents name names, false for
// another: the reads in either edition, the merge's target and state, and
// the pull request mutations.
func (s *Pulls) document(w http.ResponseWriter, name string, v *docVariables) bool {
	switch name {
	case "PRList", "PRListEnterprise":
		s.list(w, v)
	case "PRRead", "PRReadEnterprise":
		s.read(w, v)
	case "PRMine", "PRMineEnterprise":
		s.search(w, v)
	case "MergeTarget", "MergeTargetEnterprise":
		s.target(w, v)
	case docEnableAutoMerge:
		s.arm(w, v)
	case "DisableAutoMerge":
		s.disarm(w, v)
	case "MergeState":
		s.state(w, v)
	case docMarkReady, docConvertToDraft, docUpdateBranch:
		s.mutate(w, name, v)
	default:
		return false
	}
	return true
}

// nodeID is pr's GraphQL node id in repo, which its mutations address it by.
func nodeID(repo string, pr *PullRequest) string { return "PR_" + repo + "#" + strconv.Itoa(pr.Number) }

// githubReviewStates is the latest opinion each review event leaves, a
// comment none
// (https://docs.github.com/en/rest/pulls/reviews?apiVersion=2026-03-10#create-a-review-for-a-pull-request).
var githubReviewStates = map[string]string{"APPROVE": "APPROVED", "REQUEST_CHANGES": "CHANGES_REQUESTED", "COMMENT": ""}

// review records a review by the fake's user, its opinion kept, and
// answers it with 200; an event outside the three, or a comment with no
// body, answers 422.
func (s *Pulls) review(w http.ResponseWriter, r *http.Request, pr *PullRequest) {
	var body struct {
		Event    string `json:"event"`
		Body     string `json:"body"`
		CommitID string `json:"commit_id"`
	}
	state, ok := "", false
	if json.NewDecoder(r.Body).Decode(&body) == nil {
		state, ok = githubReviewStates[body.Event]
	}
	if !ok || body.Event == "COMMENT" && body.Body == "" || body.CommitID != "" && body.CommitID != pr.HeadSHA {
		raw(w, http.StatusUnprocessableEntity, errorBody(http.StatusUnprocessableEntity))
		return
	}
	if state != "" {
		pr.Reviews = append(pr.Reviews, state)
	}
	shown := state
	if shown == "" {
		shown = "COMMENTED"
	}
	send(w, map[string]any{
		keyID: len(pr.Reviews) + 79, keyNodeID: "PRR_" + strconv.Itoa(len(pr.Reviews)+79), keyUser: map[string]any{keyLogin: s.f.login(), keyType: typeUser},
		keyBody: body.Body, keyState: shown, keyWebURL: s.f.web + "/" + repoOf(r) + "/pull/" + strconv.Itoa(pr.Number),
		"commit_id": pr.HeadSHA, "submitted_at": stamp(s.f.now()),
	})
}

// requestReviewers asks each login named, beside those already asked, and
// answers the pull request with 201. GitHub asks only a collaborator, never
// the author, and a refused request asks no one, so every login is checked
// before any is asked: one naming no user the fake holds (it models no
// repository membership), or the author, in any case, answers 422
// (https://docs.github.com/en/rest/pulls/review-requests?apiVersion=2026-03-10#request-reviewers-for-a-pull-request).
func (s *Pulls) requestReviewers(w http.ResponseWriter, r *http.Request, pr *PullRequest) {
	var body struct {
		Reviewers []string `json:"reviewers"`
	}
	asked := []string{}
	if json.NewDecoder(r.Body).Decode(&body) == nil {
		for _, sent := range body.Reviewers {
			o, ok := s.f.account(func(o *forgeapi.Owner) bool { return o.Kind == forgeapi.OwnerUser && hasLogin(o, sent) })
			if !ok || hasLogin(&o, pr.Author) {
				asked = nil
				break
			}
			asked = append(asked, o.Login)
		}
	}
	if len(asked) == 0 {
		raw(w, http.StatusUnprocessableEntity, errorBody(http.StatusUnprocessableEntity))
		return
	}
	for _, login := range asked {
		if !slices.ContainsFunc(pr.Requested, func(l string) bool { return seam.FoldASCII(l) == seam.FoldASCII(login) }) {
			pr.Requested = append(pr.Requested, login)
		}
	}
	rec := s.record(repoOf(r), pr)
	requested := make([]map[string]any, 0, len(pr.Requested))
	for _, login := range pr.Requested {
		requested = append(requested, map[string]any{keyLogin: login, keyType: typeUser})
	}
	rec["requested_reviewers"] = requested
	sendAt(w, http.StatusCreated, rec)
}

// updateBranch answers 202, the update running apart; an expected head the
// pull request no longer carries answers 422
// (https://docs.github.com/en/rest/pulls/pulls?apiVersion=2026-03-10#update-a-pull-request-branch).
func (s *Pulls) updateBranch(w http.ResponseWriter, r *http.Request, pr *PullRequest) {
	var body struct {
		ExpectedHeadSHA string `json:"expected_head_sha"`
	}
	if r.ContentLength != 0 && json.NewDecoder(r.Body).Decode(&body) != nil || body.ExpectedHeadSHA != "" && body.ExpectedHeadSHA != pr.HeadSHA {
		raw(w, http.StatusUnprocessableEntity, errorBody(http.StatusUnprocessableEntity))
		return
	}
	pr.UpdatedAt = s.f.now()
	sendAt(w, http.StatusAccepted, map[string]any{keyMessage: "Updating pull request branch.", keyURL: s.f.APIURL() + "/repos/" + repoOf(r) + "/pulls/" + strconv.Itoa(pr.Number)})
}

// mutate answers the MarkReady, ConvertToDraft and UpdateBranch documents,
// each on the pull request its node id names, NOT_FOUND where none
// (fpt schema: markPullRequestReadyForReview, convertPullRequestToDraft,
// updatePullRequestBranch).
func (s *Pulls) mutate(w http.ResponseWriter, name string, v *docVariables) {
	field := map[string]string{docMarkReady: "markPullRequestReadyForReview", docConvertToDraft: "convertPullRequestToDraft", docUpdateBranch: "updatePullRequestBranch"}[name]
	s.mu.Lock()
	defer s.mu.Unlock()
	pr := s.byNode(v.ID)
	if pr == nil {
		send(w, map[string]any{keyDocData: map[string]any{field: nil}, keyErrors: []any{map[string]any{keyType: typeNotFound, keyPath: []string{field}, keyMessage: "Could not resolve to a node with the global id of '" + v.ID + "'"}}})
		return
	}
	if name == docUpdateBranch && v.Head != "" && v.Head != pr.HeadSHA {
		send(w, map[string]any{keyDocData: map[string]any{field: nil}, keyErrors: []any{map[string]any{keyType: "UNPROCESSABLE", keyPath: []string{field}, keyMessage: "Expected head oid does not match"}}})
		return
	}
	switch name {
	case docMarkReady:
		pr.Draft = false
	case docConvertToDraft:
		pr.Draft = true
	}
	pr.UpdatedAt = s.f.now()
	send(w, map[string]any{keyDocData: map[string]any{field: map[string]any{"pullRequest": map[string]any{"isDraft": pr.Draft, "headRefOid": pr.HeadSHA}}}})
}

// record is pr of repo as the pull-request REST schema answers it
// (https://docs.github.com/en/rest/pulls/pulls?apiVersion=2026-03-10#get-a-pull-request),
// its mergeability the unsettled answer a write receives.
func (s *Pulls) record(repo string, pr *PullRequest) map[string]any {
	labels := make([]map[string]any, 0, len(pr.Labels))
	for i := range pr.Labels {
		labels = append(labels, map[string]any{keyName: pr.Labels[i].Name, keyColor: pr.Labels[i].Color, keyDescription: pr.Labels[i].Description})
	}
	side := func(ref, sha, full string) map[string]any {
		var r any
		if x, ok := s.f.heldRepo(full); ok {
			r = map[string]any{keyID: x.ID, keyFullName: x.Owner.Login + "/" + x.Name}
		}
		return map[string]any{"ref": ref, keySHA: sha, "repo": r}
	}
	var auto any
	if pr.AutoMerge {
		auto = map[string]any{keyMergeMethod: "merge"}
	}
	state := valueOpen
	if pr.State != docOpen {
		state = valueClosed
	}
	return map[string]any{
		keyNumber: pr.Number, keyNodeID: nodeID(repo, pr), keyState: state, keyTitle: pr.Title, keyBody: pr.Body,
		keyUser:   map[string]any{keyLogin: pr.Author, keyType: pr.AuthorType},
		keyWebURL: s.f.web + "/" + repo + "/pull/" + strconv.Itoa(pr.Number), keyCreatedAt: stamp(pr.CreatedAt), keyUpdatedAt: stamp(pr.UpdatedAt),
		"closed_at": stamp(pr.ClosedAt), "merged_at": stamp(pr.MergedAt), keyMerged: pr.State == docMerged, "draft": pr.Draft,
		keyLabels: labels, keyAssignees: assigneesOf(pr.Assignees), keyComments: pr.Comments, "review_comments": 0, "head": side(pr.HeadRef, pr.HeadSHA, pr.HeadRepo),
		"base": side(pr.BaseRef, "", repo), "auto_merge": auto, "mergeable": nil, "mergeable_state": "unknown",
	}
}

// withPull answers the route's pull request to next with s.mu held, and 404
// where the repository holds none.
func (s *Pulls) withPull(next func(http.ResponseWriter, *http.Request, *PullRequest)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		number, err := strconv.Atoi(r.PathValue("pull_number"))
		s.mu.Lock()
		defer s.mu.Unlock()
		i := slices.IndexFunc(s.held[repoOf(r)], func(pr PullRequest) bool { return pr.Number == number })
		if err != nil || i < 0 {
			raw(w, http.StatusNotFound, notFoundBody)
			return
		}
		next(w, r, &s.held[repoOf(r)][i])
	}
}

func (s *Pulls) readRecord(w http.ResponseWriter, r *http.Request, pr *PullRequest) {
	send(w, s.record(repoOf(r), pr))
}

// create opens a pull request under the next number of the repository's
// one sequence of issues and pull requests, from a head branch the
// repository holds, 422 for a missing title or head
// (https://docs.github.com/en/rest/pulls/pulls?apiVersion=2026-03-10#create-a-pull-request).
func (s *Pulls) create(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Title string `json:"title"`
		Body  string `json:"body"`
		Head  string `json:"head"`
		Base  string `json:"base"`
		Draft bool   `json:"draft"`
	}
	repo, held := repoOf(r), admitted(r)
	decoded := json.NewDecoder(r.Body).Decode(&body) == nil
	head, found := s.f.Commits.revisions(&held).Branch(body.Head)
	if !decoded || body.Title == "" || body.Base == "" || !found {
		raw(w, http.StatusUnprocessableEntity, errorBody(http.StatusUnprocessableEntity))
		return
	}
	now := s.f.now()
	pr := PullRequest{
		Title: body.Title, Body: body.Body, State: docOpen, Author: s.f.login(), AuthorType: typeUser,
		HeadRef: body.Head, HeadRepo: repo, BaseRef: body.Base, HeadSHA: head.SHA, Draft: body.Draft,
		Mergeable: "UNKNOWN", MergeState: "UNKNOWN", CreatedAt: now, UpdatedAt: now,
	}
	s.f.Issues.mu.Lock()
	pr.Number = s.f.Issues.nextLocked(repo)
	s.mu.Lock()
	if s.held == nil {
		s.held = map[string][]PullRequest{}
	}
	s.held[repo] = append(s.held[repo], pr)
	s.mu.Unlock()
	s.f.Issues.mu.Unlock()
	sendAt(w, http.StatusCreated, s.record(repo, &pr))
}

// next is the number after repo's last pull request; s.mu is held.
func (s *Pulls) next(repo string) int {
	n := 1
	for i := range s.held[repo] {
		n = max(n, s.held[repo][i].Number+1)
	}
	return n
}

// update writes the fields the body names, a close stamping ClosedAt and a
// reopen clearing it; a merged pull request is not reopened, 422
// (https://docs.github.com/en/rest/pulls/pulls?apiVersion=2026-03-10#update-a-pull-request).
func (s *Pulls) update(w http.ResponseWriter, r *http.Request, pr *PullRequest) {
	var body struct {
		Title *string `json:"title"`
		Body  *string `json:"body"`
		State *string `json:"state"`
		Base  *string `json:"base"`
	}
	if json.NewDecoder(r.Body).Decode(&body) != nil || body.State != nil && *body.State != valueOpen && *body.State != valueClosed ||
		body.State != nil && *body.State == valueOpen && pr.State == docMerged {
		raw(w, http.StatusUnprocessableEntity, errorBody(http.StatusUnprocessableEntity))
		return
	}
	set(&pr.Title, body.Title)
	set(&pr.Body, body.Body)
	set(&pr.BaseRef, body.Base)
	now := s.f.now()
	switch {
	case body.State != nil && *body.State == valueClosed && pr.State == docOpen:
		pr.State, pr.ClosedAt = docClosed, now
	case body.State != nil && *body.State == valueOpen && pr.State == docClosed:
		pr.State, pr.ClosedAt = docOpen, time.Time{}
	}
	pr.UpdatedAt = now
	send(w, s.record(repoOf(r), pr))
}

// holds reports whether repo holds a pull request numbered number.
func (s *Pulls) holds(repo string, number int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.ContainsFunc(s.held[repo], func(pr PullRequest) bool { return pr.Number == number })
}

// addLabels is the issue label route on a pull request's number, which
// GitHub's issue routes address too: the labels added, a label the
// repository lacks created, the pull request's labels answered. The issue
// lock is taken before the pull request lock, as everywhere in the fake.
func (s *Pulls) addLabels(w http.ResponseWriter, r *http.Request, number int) {
	var body struct {
		Labels []string `json:"labels"`
	}
	if json.NewDecoder(r.Body).Decode(&body) != nil || len(body.Labels) == 0 {
		raw(w, http.StatusUnprocessableEntity, errorBody(http.StatusUnprocessableEntity))
		return
	}
	repo := repoOf(r)
	s.f.Issues.mu.Lock()
	defer s.f.Issues.mu.Unlock()
	labels := s.f.Issues.defined(repo, body.Labels)
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.held[repo], func(pr PullRequest) bool { return pr.Number == number })
	if i < 0 {
		raw(w, http.StatusNotFound, notFoundBody)
		return
	}
	pr := &s.held[repo][i]
	for _, l := range labels {
		if !slices.ContainsFunc(pr.Labels, func(have Label) bool { return have.Name == l.Name }) {
			pr.Labels = append(pr.Labels, l)
		}
	}
	rows := make([]map[string]any, 0, len(pr.Labels))
	for j := range pr.Labels {
		rows = append(rows, labelRecord(&pr.Labels[j]))
	}
	send(w, rows)
}

// set writes *v to field where the body named v.
func set[T any](field, v *T) {
	if v != nil {
		*field = *v
	}
}
