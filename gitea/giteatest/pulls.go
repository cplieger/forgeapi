package giteatest

import (
	"cmp"
	"encoding/json"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// The pull list's state filter members (gitea-src routers/api/v1/repo/pull.go:75).
const (
	valueOpen = "open"
	valueAll  = "all"
)

// PullRequest is one pull request a [Fake] serves, as both products'
// PullRequest API struct answers it (gitea-src modules/structs/pull.go,
// services/convert/pull.go ToAPIPullRequest).
type PullRequest struct {
	CreatedAt time.Time
	UpdatedAt time.Time
	// MergedAt, ClosedAt and DueDate are the zero time answered as null
	// (modules/structs/pull.go:67,83,90).
	MergedAt time.Time
	ClosedAt time.Time
	DueDate  time.Time
	Title    string
	Body     string
	// State is "open" or "closed"; a merged one is closed with Merged set.
	State   string
	Author  string
	HeadRef string
	HeadSHA string
	BaseRef string
	// BaseSHA is the target branch's head and MergeBase the merge base, a
	// head behind its target where the two differ (services/convert/pull.go:94,169).
	BaseSHA   string
	MergeBase string
	// MergedBy is the login of the account that merged it, and MergeCommit
	// the commit that merge made.
	MergedBy    string
	MergeCommit string
	// Requested is the logins of the users asked to review it whose request
	// stands (services/convert/pull.go:121-132).
	Requested []string
	// Assignees is the logins of the users it is assigned to.
	Assignees []string
	// Labels is the ids of the labels it carries.
	Labels  []int64
	Reviews []Review
	Number  int
	// Comments and ReviewComments are the issue's comments and the review
	// comments on the diff.
	Comments int
	// LastComments are the newest of its Comments, the oldest first.
	LastComments   []Word
	ReviewComments int
	Draft          bool
	Merged         bool
	Mergeable      bool
	// ChecksPending is a required status check not yet passed, which the
	// merge's branch protection waits on, and Scheduled a merge set to run
	// when the checks pass.
	ChecksPending bool
	Scheduled     bool
}

// Review is one pull request review (gitea-src modules/structs/pull_review.go).
type Review struct {
	// State is "APPROVED", "REQUEST_CHANGES", "COMMENT", "PENDING" or
	// "REQUEST_REVIEW".
	State string
	// CommitID is the commit it was given for, the head where empty.
	CommitID string
	// Reviewer is the reviewer's login.
	Reviewer string
	// BegunAt is when it was begun, which the forge answers as submitted_at,
	// and SubmittedAt when it was submitted, answered as updated_at; each is
	// the other's where it is zero.
	BegunAt     time.Time
	SubmittedAt time.Time
	ReviewerID  int64
	ID          int64
	Stale       bool
	// Thread are the comments on lines of code it holds, replies included.
	Thread []Word
	// Official marks a review the target branch's protection counts
	// (models/issues/review.go:477-505).
	Official  bool
	Dismissed bool
}

// Branch is one branch's record as GET /repos/{owner}/{repo}/branches/{branch}
// answers it (services/convert/convert.go:65-119): Protected and the rule's
// required approvals and status contexts, which an unprotected branch
// answers empty.
type Branch struct {
	Name                string
	StatusCheckContexts []string
	RequiredApprovals   int64
	Protected           bool
	EnableStatusCheck   bool
}

// Pulls is the pull request state a [Fake] serves, by "owner/name".
type Pulls struct {
	f        *Fake
	held     map[string][]PullRequest
	branches map[string][]Branch
	mu       sync.Mutex
}

// AddBranch adds a copy of b to repository repo, "owner/name".
func (s *Pulls) AddBranch(repo string, b *Branch) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.branches == nil {
		s.branches = map[string][]Branch{}
	}
	held := *b
	held.StatusCheckContexts = slices.Clone(b.StatusCheckContexts)
	s.branches[repo] = append(s.branches[repo], held)
}

// Add adds a copy of pr to repository repo, "owner/name".
func (s *Pulls) Add(repo string, pr *PullRequest) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.held == nil {
		s.held = map[string][]PullRequest{}
	}
	held := *pr
	held.Labels, held.Reviews, held.Requested = slices.Clone(pr.Labels), slices.Clone(pr.Reviews), slices.Clone(pr.Requested)
	s.held[repo] = append(s.held[repo], held)
}

func (s *Pulls) routes(m *seam.Mux) {
	in := inRepo
	m.HandleFunc("GET /repos/{owner}/{repo}/pulls", in(s.list))
	m.HandleFunc("GET /repos/{owner}/{repo}/pulls/{index}", in(s.withPull(s.read)))
	m.HandleFunc("GET /repos/{owner}/{repo}/pulls/{index}/reviews/{id}/comments", in(func(w http.ResponseWriter, r *http.Request, repo string) {
		s.withPull(func(w http.ResponseWriter, _ string, pr *PullRequest) { s.thread(w, r, pr) })(w, r, repo)
	}))
	m.HandleFunc("GET /repos/{owner}/{repo}/pulls/{index}/reviews", in(func(w http.ResponseWriter, r *http.Request, repo string) {
		s.withPull(func(w http.ResponseWriter, repo string, pr *PullRequest) { s.reviews(w, r, repo, pr) })(w, r, repo)
	}))
	m.HandleFunc("GET /repos/{owner}/{repo}/branches/{branch...}", in(s.branch))
}

// branch answers one branch's record, 404 where the repository holds none
// of that name (routers/api/v1/repo/branch.go:32-90 GetBranch).
func (s *Pulls) branch(w http.ResponseWriter, r *http.Request, repo string) {
	s.mu.Lock()
	i := slices.IndexFunc(s.branches[repo], func(b Branch) bool { return b.Name == r.PathValue("branch") })
	var b Branch
	if i >= 0 {
		b = s.branches[repo][i]
	}
	s.mu.Unlock()
	if i < 0 {
		notFound(w)
		return
	}
	contexts := b.StatusCheckContexts
	if contexts == nil {
		contexts = []string{}
	}
	send(w, map[string]any{
		keyName: b.Name, "protected": b.Protected, "required_approvals": b.RequiredApprovals,
		"enable_status_check": b.EnableStatusCheck, "status_check_contexts": contexts,
		"user_can_push": true, "user_can_merge": true,
	})
}

// list answers the repository's pull requests in the state the query
// names, open where it names none, most recently updated first
// (gitea-src routers/api/v1/repo/pull.go:71-81 ListPullRequests).
func (s *Pulls) list(w http.ResponseWriter, r *http.Request, repo string) {
	state := r.URL.Query().Get(keyState)
	if state == "" {
		state = valueOpen
	}
	s.mu.Lock()
	rows := slices.Clone(s.held[repo])
	s.mu.Unlock()
	rows = slices.DeleteFunc(rows, func(pr PullRequest) bool { return state != valueAll && pr.State != state })
	slices.SortStableFunc(rows, func(a, b PullRequest) int { return b.UpdatedAt.Compare(a.UpdatedAt) })
	out := make([]map[string]any, 0, len(rows))
	for i := range rows {
		out = append(out, s.record(repo, &rows[i]))
	}
	send(w, paged(w, r, out))
}

// withPull answers the route's pull request to next, 404 where the
// repository holds none.
func (s *Pulls) withPull(next func(http.ResponseWriter, string, *PullRequest)) func(http.ResponseWriter, *http.Request, string) {
	return func(w http.ResponseWriter, r *http.Request, repo string) {
		number, err := strconv.Atoi(r.PathValue("index"))
		s.mu.Lock()
		i := slices.IndexFunc(s.held[repo], func(pr PullRequest) bool { return pr.Number == number })
		var pr PullRequest
		if i >= 0 {
			pr = s.held[repo][i]
		}
		s.mu.Unlock()
		if err != nil || i < 0 {
			notFound(w)
			return
		}
		next(w, repo, &pr)
	}
}

func (s *Pulls) read(w http.ResponseWriter, repo string, pr *PullRequest) {
	send(w, s.record(repo, pr))
}

// reviews answers the pull request's reviews in id order
// (gitea-src routers/api/v1/repo/pull_review.go ListPullReviews).
// thread answers the comments of one review, the oldest first and on one page
// (gitea-src routers/api/v1/repo/pull_review.go GetPullReviewComments).
func (s *Pulls) thread(w http.ResponseWriter, r *http.Request, pr *PullRequest) {
	for _, rv := range pr.Reviews {
		if strconv.FormatInt(rv.ID, 10) != r.PathValue("id") {
			continue
		}
		rows := make([]map[string]any, 0, len(rv.Thread))
		for i, said := range rv.Thread {
			rows = append(rows, map[string]any{keyID: i + 1, keyUser: s.f.person(said.Author), keyCreatedAt: stamp(said.At), keyUpdatedAt: stamp(said.At)})
		}
		send(w, rows)
		return
	}
	notFound(w)
}

func (s *Pulls) reviews(w http.ResponseWriter, r *http.Request, repo string, pr *PullRequest) {
	out := make([]map[string]any, 0, len(pr.Reviews))
	for _, rv := range pr.Reviews {
		// A request names no commit (models/issues/review.go AddReviewRequest).
		commit := cmp.Or(rv.CommitID, pr.HeadSHA)
		if rv.State == stateRequested {
			commit = rv.CommitID
		}
		out = append(out, map[string]any{
			keyID: rv.ID, keyUser: map[string]any{keyID: rv.ReviewerID, keyLogin: rv.Reviewer}, "submitted_at": stamp(cmp.Or(rv.BegunAt, rv.SubmittedAt)), keyUpdatedAt: stamp(cmp.Or(rv.SubmittedAt, rv.BegunAt)), keyState: rv.State, keyStale: rv.Stale, keyOfficial: rv.Official, keyDismissed: rv.Dismissed,
			keyCommitID: commit, "comments_count": len(rv.Thread),
			keyWebURL: s.f.WebURL() + "/" + repo + "/pulls/" + strconv.Itoa(pr.Number) + "#issuecomment-" + strconv.FormatInt(rv.ID, 10),
		})
	}
	send(w, paged(w, r, out))
}

// record is pr as the pull routes answer it, both branches in repository
// repo, whose id each branch's repo_id carries.
func (s *Pulls) record(repo string, pr *PullRequest) map[string]any {
	s.f.mu.Lock()
	var repoID int64
	var repoRec map[string]any
	owner, name, _ := strings.Cut(repo, "/")
	if i := s.f.repoAt(owner, name); i >= 0 {
		repoID, repoRec = s.f.repos[i].ID, map[string]any{keyID: s.f.repos[i].ID, keyFullName: repo}
	}
	s.f.mu.Unlock()
	branch := func(ref, sha string) map[string]any {
		return map[string]any{"label": ref, "ref": ref, "sha": sha, "repo_id": repoID, "repo": repoRec}
	}
	requested := make([]map[string]any, 0, len(pr.Requested))
	for _, login := range pr.Requested {
		requested = append(requested, s.f.person(login))
	}
	return map[string]any{
		keyID: int64(pr.Number) + 1000, keyURL: s.f.APIURL() + "/repos/" + repo + "/pulls/" + strconv.Itoa(pr.Number), keyNumber: pr.Number,
		keyWebURL: s.f.WebURL() + "/" + repo + "/pulls/" + strconv.Itoa(pr.Number), keyUser: s.f.person(pr.Author),
		keyTitle: pr.Title, keyBody: pr.Body, keyLabels: s.f.Issues.labelRecords(repo, pr.Labels), keyState: pr.State, keyDraft: pr.Draft,
		keyComments: pr.Comments, "review_comments": pr.ReviewComments, "mergeable": pr.Mergeable, keyMerged: pr.Merged,
		"base": branch(pr.BaseRef, pr.BaseSHA), "head": branch(pr.HeadRef, pr.HeadSHA), "merge_base": pr.MergeBase,
		"requested_reviewers": requested, keyAssignees: s.f.people(pr.Assignees), keyMergedAt: stamp(pr.MergedAt), keyClosedAt: stamp(pr.ClosedAt), keyDueDate: stamp(pr.DueDate),
		keyCreatedAt: stamp(pr.CreatedAt), keyUpdatedAt: stamp(pr.UpdatedAt),
		"merge_commit_sha": nullString(pr.MergeCommit), "merged_by": s.mergedBy(pr),
	}
}

// search answers the issue search's pull request rows: the open pull
// requests of every repository, or the owner's, that the account opened or,
// under review_requested, is asked to review or, under assigned, is assigned
// to, each as an issue record naming
// its repository and its PullRequestMeta (routers/api/v1/repo/issue.go:91-230
// SearchIssues, modules/structs/issue.go:31-44).
func (s *Pulls) search(w http.ResponseWriter, r *http.Request) {
	q, login := r.URL.Query(), s.f.login()
	owner := q.Get(keyOwner)
	s.f.mu.Lock()
	ids := map[string]int64{}
	for i := range s.f.repos {
		if x := &s.f.repos[i]; owner == "" || strings.EqualFold(x.Owner, owner) {
			ids[x.Owner+"/"+x.Name] = x.ID
		}
	}
	s.f.mu.Unlock()
	s.mu.Lock()
	var rows []map[string]any
	for _, repo := range slices.Sorted(maps.Keys(ids)) {
		for i := range s.held[repo] {
			pr := &s.held[repo][i]
			if state := cmp.Or(q.Get(keyState), valueOpen); state != valueAll && pr.State != state || pr.UpdatedAt.Before(filterOf(r).since) || !mine(q, login, pr.Author, pr.Requested, pr.Assignees) {
				continue
			}
			o, name, _ := strings.Cut(repo, "/")
			page := s.f.WebURL() + "/" + repo + "/pulls/" + strconv.Itoa(pr.Number)
			meta := map[string]any{keyMerged: pr.Merged, keyMergedAt: stamp(pr.MergedAt), keyDraft: pr.Draft, keyWebURL: page}
			rows = append(rows, map[string]any{
				keyID: int64(pr.Number) + 1000, keyNumber: pr.Number, keyUser: s.f.person(pr.Author), keyTitle: pr.Title, keyBody: pr.Body,
				keyLabels: s.f.Issues.labelRecords(repo, pr.Labels), keyAssignees: s.f.people(pr.Assignees), keyState: pr.State, keyComments: pr.Comments,
				keyWebURL: page, keyCreatedAt: stamp(pr.CreatedAt), keyUpdatedAt: stamp(pr.UpdatedAt), keyClosedAt: stamp(pr.ClosedAt),
				keyDueDate: stamp(pr.DueDate), "pull_request": meta,
				keyRepository: map[string]any{keyID: ids[repo], keyName: name, keyOwner: o, keyFullName: repo},
			})
		}
	}
	s.mu.Unlock()
	send(w, paged(w, r, rows))
}

// mine reports whether the search's created, review_requested and assigned
// filters select login's item of author, asked of and assigned to those named.
func mine(q url.Values, login, author string, asked, assigned []string) bool {
	return (q.Get(keyCreated) != valueTrue || author == login) &&
		(q.Get("review_requested") != valueTrue || slices.Contains(asked, login)) &&
		(q.Get("assigned") != valueTrue || slices.Contains(assigned, login))
}

// writeRoutes routes the pull request creation and edit.
func (s *Pulls) writeRoutes(m *seam.Mux) {
	in := inRepo
	m.HandleFunc("POST /repos/{owner}/{repo}/pulls", s.f.writing(in(s.create)))
	m.HandleFunc("PATCH /repos/{owner}/{repo}/pulls/{index}", authed(in(s.edit)))
}

// pullBody is the pull request create and edit options the fake reads
// (gitea-src modules/structs/pull.go:121-175).
type pullBody struct {
	DueDate *time.Time `json:"due_date"`
	Title   *string    `json:"title"`
	Body    *string    `json:"body"`
	State   *string    `json:"state"`
	Head    string     `json:"head"`
	Base    string     `json:"base"`
	Labels  []int64    `json:"labels"`
}

// create opens a pull request from a head branch the repository holds
// under the next number of its one sequence of issues and pull requests,
// answering 201, in the products' order (gitea-src
// routers/api/v1/repo/pull.go:370-584): the same head and base answer 422
// (:409), a head or base [guessed] as no ref 404 (:1162-1166), one naming a
// tag or a commit 422 (:427 "base and head must be branches"), and an open
// pull request between the same branches 409.
func (s *Pulls) create(w http.ResponseWriter, r *http.Request, repo string) {
	var body pullBody
	if json.NewDecoder(r.Body).Decode(&body) != nil || body.Title == nil || *body.Title == "" || body.Head == "" || body.Base == "" {
		apiError(w, http.StatusUnprocessableEntity, "[Head Base Title]: Required")
		return
	}
	if body.Head == body.Base {
		apiError(w, http.StatusUnprocessableEntity, "Invalid PullRequest: There are no changes between the head and the base")
		return
	}
	refs := s.f.Checks.revisions(repo, s.f.headsOf(repo))
	base, baseBranch, baseOK := guessed(refs, body.Base)
	head, headBranch, headOK := guessed(refs, body.Head)
	switch {
	case !baseOK || !headOK:
		notFound(w)
		return
	case baseBranch == "" || headBranch == "":
		apiError(w, http.StatusUnprocessableEntity, "Invalid PullRequest: base and head must be branches")
		return
	}
	now, login := s.f.now(), s.f.login()
	pr := PullRequest{
		Title: *body.Title, Draft: workInProgress(*body.Title), State: valueOpen, Author: login,
		HeadRef: headBranch, HeadSHA: head.SHA, BaseRef: baseBranch,
		BaseSHA: base.SHA, MergeBase: base.SHA, Labels: slices.Clone(body.Labels), Mergeable: true, CreatedAt: now, UpdatedAt: now,
	}
	if body.Body != nil {
		pr.Body = *body.Body
	}
	if body.DueDate != nil {
		pr.DueDate = *body.DueDate
	}
	if !s.open(repo, &pr) {
		apiError(w, http.StatusConflict, "pull request already exists for these targets")
		return
	}
	sendAt(w, http.StatusCreated, s.record(repo, &pr))
}

// open numbers pr after every issue and pull request of repo and holds it,
// false where an open pull request joins the same branches. The issue lock
// is taken before the pull request lock.
func (s *Pulls) open(repo string, pr *PullRequest) bool {
	s.f.Issues.mu.Lock()
	defer s.f.Issues.mu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if slices.ContainsFunc(s.held[repo], func(p PullRequest) bool {
		return p.State == valueOpen && p.HeadRef == pr.HeadRef && p.BaseRef == pr.BaseRef
	}) {
		return false
	}
	pr.Number = 1
	for i := range s.f.Issues.held[repo] {
		pr.Number = max(pr.Number, s.f.Issues.held[repo][i].Number+1)
	}
	for i := range s.held[repo] {
		pr.Number = max(pr.Number, s.held[repo][i].Number+1)
	}
	if s.held == nil {
		s.held = map[string][]PullRequest{}
	}
	s.held[repo] = append(s.held[repo], *pr)
	return true
}

// edit writes the fields the body names, a close stamping ClosedAt and a
// reopen clearing it, and answers 201; a merged pull request is not
// reopened, 409 (gitea-src routers/api/v1/repo/pull.go:588-834).
func (s *Pulls) edit(w http.ResponseWriter, r *http.Request, repo string) {
	var body pullBody
	if json.NewDecoder(r.Body).Decode(&body) != nil || body.State != nil && *body.State != valueOpen && *body.State != stateClosed {
		apiError(w, http.StatusUnprocessableEntity, "[State]: invalid")
		return
	}
	number, err := strconv.Atoi(r.PathValue("index"))
	s.mu.Lock()
	i := slices.IndexFunc(s.held[repo], func(pr PullRequest) bool { return pr.Number == number })
	if err != nil || i < 0 {
		s.mu.Unlock()
		notFound(w)
		return
	}
	pr := &s.held[repo][i]
	if body.State != nil && *body.State == valueOpen && pr.Merged {
		s.mu.Unlock()
		apiError(w, http.StatusConflict, "cannot reopen a merged pull request")
		return
	}
	set(&pr.Title, body.Title)
	set(&pr.Body, body.Body)
	set(&pr.DueDate, body.DueDate)
	pr.Draft = workInProgress(pr.Title)
	now := s.f.now()
	switch {
	case body.State == nil:
	case *body.State == stateClosed && pr.State == valueOpen:
		pr.State, pr.ClosedAt = stateClosed, now
	case *body.State == valueOpen && pr.State == stateClosed:
		pr.State, pr.ClosedAt = valueOpen, time.Time{}
	}
	pr.UpdatedAt = now
	out := *pr
	s.mu.Unlock()
	sendAt(w, http.StatusCreated, s.record(repo, &out))
}

// set writes *v to field where the body named v.
func set[T any](field, v *T) {
	if v != nil {
		*field = *v
	}
}

// reviewRoutes routes a pull request's review, review request and branch
// update.
func (s *Pulls) reviewRoutes(m *seam.Mux) {
	in := inRepo
	const one = "/repos/{owner}/{repo}/pulls/{index}"
	m.HandleFunc("POST "+one+"/reviews", authed(in(s.withHeld(s.review))))
	m.HandleFunc("POST "+one+"/requested_reviewers", authed(in(s.withHeld(s.requestReviewers))))
	m.HandleFunc("POST "+one+"/update", authed(in(s.withHeld(s.update))))
	m.HandleFunc("POST "+one+"/merge", s.f.writing(in(s.withHeld(s.merge))))
	m.HandleFunc("DELETE "+one+"/merge", authed(in(s.withHeld(cancelMerge))))
}

// withHeld answers the route's pull request to next with s.mu held, 404
// where the repository holds none.
func (s *Pulls) withHeld(next func(http.ResponseWriter, *http.Request, string, *PullRequest)) func(http.ResponseWriter, *http.Request, string) {
	return func(w http.ResponseWriter, r *http.Request, repo string) {
		number, err := strconv.Atoi(r.PathValue("index"))
		s.mu.Lock()
		defer s.mu.Unlock()
		i := slices.IndexFunc(s.held[repo], func(pr PullRequest) bool { return pr.Number == number })
		if err != nil || i < 0 {
			notFound(w)
			return
		}
		next(w, r, repo, &s.held[repo][i])
	}
}

// review records a review by the fake's user and answers it with 200; an
// approval or a request for changes of the user's own pull request, or a
// comment with no body, answers 422
// (gitea-src routers/api/v1/repo/pull_review.go:466-580, :673-712).
func (s *Pulls) review(w http.ResponseWriter, r *http.Request, repo string, pr *PullRequest) {
	var body struct {
		Event    string `json:"event"`
		Body     string `json:"body"`
		CommitID string `json:"commit_id"`
	}
	login := s.f.login()
	switch {
	case json.NewDecoder(r.Body).Decode(&body) != nil:
		apiError(w, http.StatusUnprocessableEntity, "invalid review")
		return
	case (body.Event == "APPROVED" || body.Event == "REQUEST_CHANGES") && pr.Author == login:
		apiError(w, http.StatusUnprocessableEntity, "approve your own pull is not allowed")
		return
	case body.Event == "COMMENT" && body.Body == "":
		apiError(w, http.StatusUnprocessableEntity, "review event COMMENT requires a body or a comment")
		return
	case body.Event != "APPROVED" && body.Event != "REQUEST_CHANGES" && body.Event != "COMMENT":
		apiError(w, http.StatusUnprocessableEntity, "unknown review event")
		return
	}
	id := int64(len(pr.Reviews)) + 80
	pr.Reviews = append(pr.Reviews, Review{ID: id, State: body.Event})
	commit := body.CommitID
	if commit == "" {
		commit = pr.HeadSHA
	}
	send(w, map[string]any{
		keyID: id, keyUser: s.f.person(login), keyBody: body.Body, keyState: body.Event, keyCommitID: commit,
		keyStale: commit != pr.HeadSHA, keyOfficial: false, keyDismissed: false,
		keyWebURL:      s.f.WebURL() + "/" + repo + "/pulls/" + strconv.Itoa(pr.Number) + "#issuecomment-" + strconv.FormatInt(id, 10),
		"submitted_at": stamp(s.f.now()),
	})
}

// requestReviewers asks each login named, beside those already asked, and
// answers each request's review with 201; the fake holds no user directory,
// so every login resolves
// (gitea-src routers/api/v1/repo/pull_review.go:759-966).
func (s *Pulls) requestReviewers(w http.ResponseWriter, r *http.Request, _ string, pr *PullRequest) {
	var body struct {
		Reviewers []string `json:"reviewers"`
	}
	if json.NewDecoder(r.Body).Decode(&body) != nil || len(body.Reviewers) == 0 {
		apiError(w, http.StatusUnprocessableEntity, "no reviewers")
		return
	}
	out := make([]map[string]any, 0, len(body.Reviewers))
	for _, login := range body.Reviewers {
		if !slices.Contains(pr.Requested, login) {
			pr.Requested = append(pr.Requested, login)
		}
		id := int64(len(pr.Reviews)) + 80
		pr.Reviews = append(pr.Reviews, Review{ID: id, State: stateRequested})
		out = append(out, map[string]any{keyID: id, keyUser: s.f.person(login), keyState: stateRequested, keyCommitID: "", keyStale: false, keyOfficial: false, keyDismissed: false})
	}
	sendAt(w, http.StatusCreated, out)
}

// update brings the head up to its base and answers an empty 200; a merged
// or closed pull request answers 422, and a style other than merge or
// rebase 422 (gitea-src routers/api/v1/repo/pull.go:1183-1294).
func (s *Pulls) update(w http.ResponseWriter, r *http.Request, _ string, pr *PullRequest) {
	style := r.URL.Query().Get("style")
	switch {
	case pr.Merged:
		apiError(w, http.StatusUnprocessableEntity, "pull request is already merged")
		return
	case pr.State != valueOpen:
		apiError(w, http.StatusUnprocessableEntity, "pull request is already closed")
		return
	case style != "" && style != "merge" && style != "rebase":
		apiError(w, http.StatusUnprocessableEntity, "unknown update style")
		return
	}
	pr.MergeBase, pr.UpdatedAt = pr.BaseSHA, s.f.now()
	w.WriteHeader(http.StatusOK)
}

// workInProgress reports a title under one of the default work-in-progress
// prefixes, compared ignoring ASCII case, which marks a draft
// (gitea-src models/issues/pull.go:648-669, modules/setting/repository.go:229).
func workInProgress(title string) bool {
	for _, prefix := range []string{"WIP:", "[WIP]"} {
		if len(title) >= len(prefix) && asciiLower(title[:len(prefix)]) == asciiLower(prefix) {
			return true
		}
	}
	return false
}

// asciiLower is s with its ASCII letters lowercased, as the products' own
// prefix compare folds (gitea-src modules/util/string.go AsciiEqualFold).
func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if 'A' <= c && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}

const branchRefs = "refs/heads/"

// guessed is the commit name names as the products guess a pull request's
// head or base (gitea-src modules/git/repo_ref.go:74-94,
// UnstableGuessRefByShortName), each step an exact lookup: the branch named
// name, then the tag, then a refs/heads/ or refs/tags/ name that exists,
// then the commit whose id begins with name as given; branch is the
// branch's short name where the guess is a branch, else ""; false for none,
// which the products answer 404 (routers/api/v1/repo/pull.go:1162-1166).
func guessed(refs seam.Revisions[Commit], name string) (c Commit, branch string, ok bool) {
	if c, ok = refs.Branch(name); ok {
		return c, name, true
	}
	if c, ok = refs.Tag(name); ok {
		return c, "", true
	}
	if short, qualified := strings.CutPrefix(name, branchRefs); qualified {
		if c, ok = refs.Branch(short); ok {
			return c, short, true
		}
	}
	if short, qualified := strings.CutPrefix(name, "refs/tags/"); qualified {
		if c, ok = refs.Tag(short); ok {
			return c, "", true
		}
	}
	if c, ok = refs.Commit(name); ok && strings.HasPrefix(c.SHA, name) {
		return c, "", true
	}
	return Commit{}, "", false
}
