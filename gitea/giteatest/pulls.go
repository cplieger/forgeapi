package giteatest

import (
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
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
	// Requested is the logins of the users asked to review it whose request
	// stands (services/convert/pull.go:121-132).
	Requested []string
	// Labels is the ids of the labels it carries.
	Labels  []int64
	Reviews []Review
	Number  int
	// Comments and ReviewComments are the issue's comments and the review
	// comments on the diff.
	Comments       int
	ReviewComments int
	Draft          bool
	Merged         bool
	Mergeable      bool
}

// Review is one pull request review (gitea-src modules/structs/pull_review.go).
type Review struct {
	// State is "APPROVED", "REQUEST_CHANGES", "COMMENT", "PENDING" or
	// "REQUEST_REVIEW".
	State      string
	ReviewerID int64
	ID         int64
	Stale      bool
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

func (s *Pulls) routes(m *http.ServeMux) {
	in := s.f.inRepo
	m.HandleFunc("GET /repos/{owner}/{repo}/pulls", in(s.list))
	m.HandleFunc("GET /repos/{owner}/{repo}/pulls/{index}", in(s.withPull(s.read)))
	m.HandleFunc("GET /repos/{owner}/{repo}/pulls/{index}/reviews", in(s.withPull(s.reviews)))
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
func (s *Pulls) reviews(w http.ResponseWriter, repo string, pr *PullRequest) {
	out := make([]map[string]any, 0, len(pr.Reviews))
	for _, rv := range pr.Reviews {
		out = append(out, map[string]any{
			keyID: rv.ID, keyUser: map[string]any{keyID: rv.ReviewerID}, keyState: rv.State, "stale": rv.Stale, "official": rv.Official, "dismissed": rv.Dismissed,
			keyWebURL: s.f.WebURL() + "/" + repo + "/pulls/" + strconv.Itoa(pr.Number) + "#issuecomment-" + strconv.FormatInt(rv.ID, 10),
		})
	}
	send(w, out)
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
		"requested_reviewers": requested, keyMergedAt: stamp(pr.MergedAt), keyClosedAt: stamp(pr.ClosedAt), keyDueDate: stamp(pr.DueDate),
		keyCreatedAt: stamp(pr.CreatedAt), keyUpdatedAt: stamp(pr.UpdatedAt),
	}
}

// search answers the issue search's pull request rows: the open pull
// requests of every repository, or the owner's, that the account opened or,
// under review_requested, is asked to review, each as an issue record naming
// its repository and its PullRequestMeta (routers/api/v1/repo/issue.go:91-230
// SearchIssues, modules/structs/issue.go:31-44).
func (s *Pulls) search(w http.ResponseWriter, r *http.Request) {
	q, login := r.URL.Query(), s.f.login()
	owner, created, asked := q.Get(keyOwner), q.Get(keyCreated) == valueTrue, q.Get("review_requested") == valueTrue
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
			if pr.State != valueOpen || created && pr.Author != login || asked && !slices.Contains(pr.Requested, login) {
				continue
			}
			o, name, _ := strings.Cut(repo, "/")
			page := s.f.WebURL() + "/" + repo + "/pulls/" + strconv.Itoa(pr.Number)
			meta := map[string]any{keyMerged: pr.Merged, keyMergedAt: stamp(pr.MergedAt), keyDraft: pr.Draft, keyWebURL: page}
			rows = append(rows, map[string]any{
				keyID: int64(pr.Number) + 1000, keyNumber: pr.Number, keyUser: s.f.person(pr.Author), keyTitle: pr.Title, keyBody: pr.Body,
				keyLabels: s.f.Issues.labelRecords(repo, pr.Labels), keyState: pr.State, keyComments: pr.Comments,
				keyWebURL: page, keyCreatedAt: stamp(pr.CreatedAt), keyUpdatedAt: stamp(pr.UpdatedAt), keyClosedAt: stamp(pr.ClosedAt),
				keyDueDate: stamp(pr.DueDate), "pull_request": meta,
				"repository": map[string]any{keyID: ids[repo], keyName: name, keyOwner: o, keyFullName: repo},
			})
		}
	}
	s.mu.Unlock()
	send(w, paged(w, r, rows))
}
