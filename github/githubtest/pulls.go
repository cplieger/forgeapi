package githubtest

import (
	"maps"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"
)

// PullRequest is one pull request as GitHub's PullRequest GraphQL type
// answers it (https://docs.github.com/en/graphql/reference/objects#pullrequest).
type PullRequest struct {
	CreatedAt time.Time
	UpdatedAt time.Time
	// MergedAt, ClosedAt, EditedAt and PublishedAt are the zero time
	// answered as null.
	MergedAt    time.Time
	ClosedAt    time.Time
	EditedAt    time.Time
	PublishedAt time.Time
	Title       string
	Body        string
	// State is "OPEN", "CLOSED" or "MERGED".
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
	Labels     []Label
	// Reviews are the latest opinionated review states, one per reviewer:
	// "APPROVED" or "CHANGES_REQUESTED".
	Reviews []string
	// Requested are the logins of the users asked to review it, the fake's
	// own user answered isViewer true.
	Requested []string
	Number    int
	Comments  int
	Draft     bool
	// AutoMerge arms the pull request's auto-merge request.
	AutoMerge bool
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
	held := *pr
	held.Labels, held.Reviews, held.Requested = slices.Clone(pr.Labels), slices.Clone(pr.Reviews), slices.Clone(pr.Requested)
	s.held[repo] = append(s.held[repo], held)
}

// node is pr as the PRList and PRRead documents select it, its head's
// rollup a page of contexts under v.
func (s *Pulls) node(repo string, pr *PullRequest, v *docVariables) map[string]any {
	labels := make([]map[string]any, 0, len(pr.Labels))
	for i := range pr.Labels {
		labels = append(labels, map[string]any{keyName: pr.Labels[i].Name, keyColor: pr.Labels[i].Color, keyDescription: pr.Labels[i].Description})
	}
	reviews := make([]map[string]any, 0, len(pr.Reviews))
	for _, r := range pr.Reviews {
		reviews = append(reviews, map[string]any{keyState: r})
	}
	requests := make([]map[string]any, 0, min(len(pr.Requested), 10))
	for _, login := range pr.Requested[:min(len(pr.Requested), 10)] {
		requests = append(requests, map[string]any{"requestedReviewer": map[string]any{typename: typeUser, "isViewer": login == s.f.login()}})
	}
	var head, auto any
	if pr.HeadRepo != "" {
		head = map[string]any{keyNameWithOwner: pr.HeadRepo}
	}
	if pr.AutoMerge {
		auto = map[string]any{"enabledAt": stamp(pr.UpdatedAt)}
	}
	node := map[string]any{
		keyNumber: pr.Number, keyTitle: pr.Title, keyBody: pr.Body, keyURL: s.f.web + "/" + repo + "/pull/" + strconv.Itoa(pr.Number),
		keyCreatedDoc: stamp(pr.CreatedAt), keyUpdatedDoc: stamp(pr.UpdatedAt), "isDraft": pr.Draft, keyState: pr.State,
		"mergedAt": stamp(pr.MergedAt), "closedAt": stamp(pr.ClosedAt), "lastEditedAt": stamp(pr.EditedAt), "publishedAt": stamp(pr.PublishedAt),
		"reviewRequests": map[string]any{keyTotalCount: len(pr.Requested), keyNodes: requests},
		keyAuthor:        map[string]any{typename: pr.AuthorType, keyLogin: pr.Author},
		"headRefName":    pr.HeadRef, "headRepository": head, "baseRefName": pr.BaseRef, "headRefOid": pr.HeadSHA,
		"autoMergeRequest": auto, "labels": map[string]any{keyTotalCount: len(labels), keyNodes: labels},
		"totalCommentsCount": pr.Comments,
		"commits": map[string]any{keyNodes: []any{map[string]any{keyCommit: map[string]any{
			"oid": pr.HeadSHA, "statusCheckRollup": s.f.Commits.rollupOf(repo, pr.HeadSHA, v),
		}}}},
	}
	if v.MergeState {
		node["mergeable"], node["mergeStateStatus"] = pr.Mergeable, pr.MergeState
	}
	if v.Reviews {
		node["latestOpinionatedReviews"] = map[string]any{keyTotalCount: len(reviews), keyNodes: reviews}
	}
	return node
}

// list answers the PRList document: a page of the repository's pull
// requests in the states asked, newest update first.
func (s *Pulls) list(w http.ResponseWriter, v *docVariables) {
	repo := v.Owner + "/" + v.Name
	r, ok := s.f.docRepo(repo)
	if !ok {
		s.f.sendDocumentError(w, v.First, keyRepository, "Could not resolve to a Repository with the name '"+repo+"'.")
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
		nodes = append(nodes, s.node(repo, &rows[i], &one))
	}
	s.f.sendDocument(w, v.First, map[string]any{keyRepository: map[string]any{
		keyDatabaseID: r.ID, keyNameWithOwner: repo, "pullRequests": map[string]any{
			keyTotalCount: len(rows), keyPageInfo: map[string]any{keyHasNextPage: end < len(rows), keyEndCursor: strconv.Itoa(end)}, keyNodes: nodes,
		},
	}})
}

// read answers the PRRead document: the pull request of the number asked,
// null where the repository holds none, its contexts paged from
// checksAfter.
func (s *Pulls) read(w http.ResponseWriter, v *docVariables) {
	repo := v.Owner + "/" + v.Name
	r, ok := s.f.docRepo(repo)
	if !ok {
		s.f.sendDocumentError(w, 1, keyRepository, "Could not resolve to a Repository with the name '"+repo+"'.")
		return
	}
	s.mu.Lock()
	i := slices.IndexFunc(s.held[repo], func(pr PullRequest) bool { return pr.Number == v.Number })
	var pr PullRequest
	if i >= 0 {
		pr = s.held[repo][i]
	}
	s.mu.Unlock()
	data := map[string]any{keyDatabaseID: r.ID, keyNameWithOwner: repo, "pullRequest": nil}
	if i >= 0 {
		page := *v
		page.First, page.After = 100, v.ChecksAfter
		data["pullRequest"] = s.node(repo, &pr, &page)
	}
	s.f.sendDocument(w, 1, map[string]any{keyRepository: data})
}

// search answers the PRMine document: the pull requests across the fake's
// repositories its query's qualifiers select, of type:pr, author:@me or
// user:<owner>, user-review-requested:@me and state:open
// (https://docs.github.com/en/search-github/searching-on-github/searching-issues-and-pull-requests),
// each row naming its repository.
func (s *Pulls) search(w http.ResponseWriter, v *docVariables) {
	login := s.f.login()
	s.mu.Lock()
	repos := slices.Sorted(maps.Keys(s.held))
	type hit struct {
		repo string
		pr   PullRequest
	}
	var hits []hit
	for _, repo := range repos {
		for i := range s.held[repo] {
			if pullMatches(v.Query, login, repo, &s.held[repo][i]) {
				hits = append(hits, hit{repo, s.held[repo][i]})
			}
		}
	}
	s.mu.Unlock()
	start, end := window(v, len(hits))
	one := *v
	one.First, one.After = 1, nil
	nodes := make([]map[string]any, 0, end-start)
	for i := start; i < end; i++ {
		r, _ := s.f.docRepo(hits[i].repo)
		node := s.node(hits[i].repo, &hits[i].pr, &one)
		node[typename], node[keyRepository] = "PullRequest", map[string]any{keyDatabaseID: r.ID, keyNameWithOwner: hits[i].repo}
		nodes = append(nodes, node)
	}
	s.f.sendDocument(w, v.First, map[string]any{"search": map[string]any{
		"issueCount": len(hits), keyNodes: nodes,
		keyPageInfo: map[string]any{keyHasNextPage: end < len(hits), keyEndCursor: strconv.Itoa(end)},
	}})
}

// valueMe is the search qualifier value naming the account.
const valueMe = "@me"

// pullMatches reports whether pr, of repo, holds every qualifier of q.
func pullMatches(q, login, repo string, pr *PullRequest) bool {
	for _, term := range commaSeparated(spacesToCommas(q)) {
		key, value := term, ""
		for i := range len(term) {
			if term[i] == ':' {
				key, value = term[:i], term[i+1:]
				break
			}
		}
		var holds bool
		switch key {
		case "type":
			holds = value == "pr"
		case keyAuthor:
			holds = value == valueMe && pr.Author == login || value == pr.Author
		case keyUser:
			holds = len(repo) > len(value) && repo[:len(value)] == value && repo[len(value)] == '/'
		case "user-review-requested":
			holds = value == valueMe && slices.Contains(pr.Requested, login)
		case keyState:
			holds = map[string]string{"open": "OPEN", "closed": "CLOSED"}[value] == pr.State
		}
		if !holds {
			return false
		}
	}
	return true
}
