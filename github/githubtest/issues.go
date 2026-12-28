package githubtest

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// Label is one label as GitHub's issue routes answer it
// (https://docs.github.com/en/rest/issues/labels).
type Label struct {
	// CreatedAt and UpdatedAt are the label's times, which only its GraphQL
	// Label carries.
	CreatedAt   time.Time
	UpdatedAt   time.Time
	Name        string
	Color       string
	Description string
	ID          int64
	// Default marks one of the labels GitHub gives a new repository.
	Default bool
}

// Issue is one record of a repository's issue routes, an issue or, with
// PullRequest set, a pull request (https://docs.github.com/en/rest/issues/issues).
type Issue struct {
	CreatedAt time.Time
	UpdatedAt time.Time
	// ClosedAt is the zero time answered as null.
	ClosedAt time.Time
	Title    string
	Body     string
	// State is "open" or "closed".
	State string
	// StateReason is "completed", "reopened", "not_planned", "duplicate" or
	// empty, answered as null.
	StateReason string
	// LockReason is REST's "off-topic", "too heated", "resolved", "spam" or
	// empty, answered as null.
	LockReason string
	// Type is the issue type's name, empty answered as no type.
	Type string
	// Author is the author's login and AuthorType its "User", "Bot" or the
	// other Actor types.
	Author     string
	AuthorType string
	// Assignees are the logins of the users it is assigned to.
	Assignees []string
	Labels    []Label
	ID        int64
	Number    int
	Comments  int
	// LastComments are the newest of its Comments, the oldest first.
	LastComments []Word
	Locked       bool
	// PullRequest makes the record a pull request's.
	PullRequest bool
}

// Issues is the issue state a [Fake] serves.
type Issues struct {
	f      *Fake
	held   map[string][]Issue
	labels map[string][]Label
	mu     sync.Mutex
	lastID int64
}

// AddLabel adds a copy of label to the labels repository repo,
// "owner/name", defines.
func (s *Issues) AddLabel(repo string, label *Label) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.labels == nil {
		s.labels = map[string][]Label{}
	}
	s.labels[repo] = append(s.labels[repo], *label)
	s.lastID = max(s.lastID, label.ID)
}

// Add adds a copy of issue to repository repo, "owner/name".
func (s *Issues) Add(repo string, issue *Issue) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.held == nil {
		s.held = map[string][]Issue{}
	}
	held := *issue
	held.Labels = slices.Clone(issue.Labels)
	s.held[repo] = append(s.held[repo], held)
	s.lastID = max(s.lastID, issue.ID)
}

// Issue is issue number of repo as the fake holds it now, false where it
// holds none.
func (s *Issues) Issue(repo string, number int) (Issue, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.held[repo], func(is Issue) bool { return is.Number == number })
	if i < 0 {
		return Issue{}, false
	}
	out := s.held[repo][i]
	out.Labels = slices.Clone(out.Labels)
	return out, true
}

// Labels is the labels repo defines as the fake holds them now.
func (s *Issues) Labels(repo string) []Label {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.labels[repo])
}

func (s *Issues) routes(m *seam.Mux) {
	const issue = "/repos/{owner}/{repo}/issues/{issue_number}"
	m.HandleFunc("GET /repos/{owner}/{repo}/issues", authed(s.list))
	m.HandleFunc("POST /repos/{owner}/{repo}/issues", writing(s.create))
	m.HandleFunc("GET "+issue, authed(s.read))
	m.HandleFunc("PATCH "+issue, writing(s.withIssue(s.update)))
	m.HandleFunc("PUT "+issue+"/lock", writing(s.withIssue(lockIssue(true))))
	m.HandleFunc("DELETE "+issue+"/lock", writing(s.withIssue(lockIssue(false))))
	m.HandleFunc("GET "+issue+"/comments", authed(s.withIssue(comments)))
	m.HandleFunc("POST "+issue+"/comments", writing(s.withIssue(s.comment)))
	m.HandleFunc("POST "+issue+"/labels", writing(s.labelItem))
	m.HandleFunc("DELETE "+issue+"/labels/{name}", writing(s.withIssue(removeLabel)))
	m.HandleFunc("GET /repos/{owner}/{repo}/labels", authed(s.listLabels))
	m.HandleFunc("POST /repos/{owner}/{repo}/labels", writing(s.createLabel))
	m.HandleFunc("PATCH /repos/{owner}/{repo}/labels/{name}", writing(s.withLabel(s.updateLabel)))
	m.HandleFunc("DELETE /repos/{owner}/{repo}/labels/{name}", writing(s.withLabel(s.deleteLabel)))
}

func labelRecord(l *Label) map[string]any {
	return map[string]any{keyID: l.ID, keyName: l.Name, keyColor: l.Color, keyDescription: l.Description, keyDefault: l.Default}
}

// listLabels answers the labels the repository defines
// (https://docs.github.com/en/rest/issues/labels#list-labels-for-a-repository).
func (s *Issues) listLabels(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	rows := make([]map[string]any, 0, len(s.labels[repoOf(r)]))
	for i := range s.labels[repoOf(r)] {
		rows = append(rows, labelRecord(&s.labels[repoOf(r)][i]))
	}
	s.mu.Unlock()
	send(w, append([]map[string]any{}, paged(w, r, rows)...))
}

// list answers the repository's records in the state the query names, open
// by default, carrying every label the labels parameter names.
func (s *Issues) list(w http.ResponseWriter, r *http.Request) {
	state := r.URL.Query().Get(keyState)
	if state == "" {
		state = valueOpen
	}
	var names []string
	if raw := r.URL.Query().Get(keyLabels); raw != "" {
		names = commaSeparated(raw)
	}
	// since keeps the issues updated after it
	// (https://docs.github.com/en/rest/issues/issues#list-repository-issues).
	since, _ := time.Parse(time.RFC3339, r.URL.Query().Get("since"))
	s.mu.Lock()
	var rows []map[string]any
	for i := range s.held[repoOf(r)] {
		is := &s.held[repoOf(r)][i]
		if (state == valueAll || is.State == state) && carries(is.Labels, names) && (since.IsZero() || is.UpdatedAt.After(since)) {
			rows = append(rows, s.f.issueRecord(repoOf(r), is))
		}
	}
	s.mu.Unlock()
	send(w, append([]map[string]any{}, paged(w, r, rows)...))
}

// carries reports whether labels hold every name of names.
func carries(labels []Label, names []string) bool {
	for _, n := range names {
		if !slices.ContainsFunc(labels, func(l Label) bool { return l.Name == n }) {
			return false
		}
	}
	return true
}

func (s *Issues) read(w http.ResponseWriter, r *http.Request) {
	number, err := strconv.Atoi(r.PathValue("issue_number"))
	is, ok := s.Issue(repoOf(r), number)
	if err != nil || !ok {
		raw(w, http.StatusNotFound, notFoundBody)
		return
	}
	send(w, s.f.issueRecord(repoOf(r), &is))
}

// create adds an issue under the next number, written by the fake's user,
// with the type and labels it names, a label the repository lacks added to
// it, as the route does
// (https://docs.github.com/en/rest/issues/issues#create-an-issue: 201, a
// missing title 422).
func (s *Issues) create(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Title  string   `json:"title"`
		Body   string   `json:"body"`
		Type   string   `json:"type"`
		Labels []string `json:"labels"`
	}
	if json.NewDecoder(r.Body).Decode(&body) != nil || body.Title == "" {
		raw(w, http.StatusUnprocessableEntity, errorBody(http.StatusUnprocessableEntity))
		return
	}
	now, author := s.f.now(), s.f.login()
	s.mu.Lock()
	defer s.mu.Unlock()
	repo := repoOf(r)
	number := s.nextLocked(repo)
	s.lastID++
	is := Issue{
		ID: s.lastID, Number: number, State: valueOpen, Title: body.Title, Body: body.Body, Type: body.Type,
		Author: author, AuthorType: typeUser, CreatedAt: now, UpdatedAt: now, Labels: s.defined(repo, body.Labels),
	}
	if s.held == nil {
		s.held = map[string][]Issue{}
	}
	s.held[repo] = append(s.held[repo], is)
	sendAt(w, http.StatusCreated, s.f.issueRecord(repo, &is))
}

// nextLocked is the next number of repo's one sequence of issues and pull
// requests; s.mu is held, and the pull request lock is taken after it.
func (s *Issues) nextLocked(repo string) int {
	number := 1
	for i := range s.held[repo] {
		number = max(number, s.held[repo][i].Number+1)
	}
	s.f.Pulls.mu.Lock()
	defer s.f.Pulls.mu.Unlock()
	return max(number, s.f.Pulls.next(repo))
}

// labelItem is the issue label route on the issue or the pull request its
// number names.
func (s *Issues) labelItem(w http.ResponseWriter, r *http.Request) {
	number, err := strconv.Atoi(r.PathValue("issue_number"))
	s.mu.Lock()
	issue := slices.ContainsFunc(s.held[repoOf(r)], func(is Issue) bool { return is.Number == number })
	s.mu.Unlock()
	if err == nil && !issue && s.f.Pulls.holds(repoOf(r), number) {
		s.f.Pulls.addLabels(w, r, number)
		return
	}
	s.withIssue(s.addLabels)(w, r)
}

// defined is the repository's label for each of names, a label added to
// the repository for a name it lacks; s.mu is held.
func (s *Issues) defined(repo string, names []string) []Label {
	out := []Label{}
	for _, name := range names {
		i := slices.IndexFunc(s.labels[repo], func(l Label) bool { return l.Name == name })
		if i < 0 {
			s.lastID++
			if s.labels == nil {
				s.labels = map[string][]Label{}
			}
			s.labels[repo] = append(s.labels[repo], Label{ID: s.lastID, Name: name, Color: defaultLabelColor})
			i = len(s.labels[repo]) - 1
		}
		if !slices.ContainsFunc(out, func(l Label) bool { return l.Name == name }) {
			out = append(out, s.labels[repo][i])
		}
	}
	return out
}

// withIssue answers the route's issue to next with s.mu held, and 404 where
// the repository holds none.
func (s *Issues) withIssue(next func(http.ResponseWriter, *http.Request, *Issue)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		number, err := strconv.Atoi(r.PathValue("issue_number"))
		s.mu.Lock()
		defer s.mu.Unlock()
		i := slices.IndexFunc(s.held[repoOf(r)], func(is Issue) bool { return is.Number == number })
		if err != nil || i < 0 {
			raw(w, http.StatusNotFound, notFoundBody)
			return
		}
		next(w, r, &s.held[repoOf(r)][i])
	}
}

// update writes the fields the body names: a close stamps ClosedAt and
// takes state_reason, completed by default, duplicate_issue_id setting
// duplicate, and a reopen answers reopened
// (https://docs.github.com/en/rest/issues/issues#update-an-issue).
func (s *Issues) update(w http.ResponseWriter, r *http.Request, is *Issue) {
	var body struct {
		Title       *string  `json:"title"`
		Body        *string  `json:"body"`
		State       *string  `json:"state"`
		StateReason *string  `json:"state_reason"`
		Labels      []string `json:"labels"`
		Duplicate   int64    `json:"duplicate_issue_id"`
	}
	if json.NewDecoder(r.Body).Decode(&body) != nil || body.State != nil && *body.State != valueOpen && *body.State != valueClosed {
		raw(w, http.StatusUnprocessableEntity, errorBody(http.StatusUnprocessableEntity))
		return
	}
	if body.Title != nil {
		is.Title = *body.Title
	}
	if body.Body != nil {
		is.Body = *body.Body
	}
	if body.Labels != nil {
		is.Labels = s.defined(repoOf(r), body.Labels)
	}
	now := s.f.now()
	switch {
	case body.State != nil && *body.State == valueClosed:
		reason := "completed"
		switch {
		case body.Duplicate > 0:
			reason = "duplicate"
		case body.StateReason != nil:
			reason = *body.StateReason
		}
		if is.State != valueClosed {
			is.ClosedAt = now
		}
		is.State, is.StateReason = valueClosed, reason
	case body.State != nil && is.State == valueClosed:
		is.State, is.StateReason, is.ClosedAt = valueOpen, "reopened", time.Time{}
	}
	is.UpdatedAt = now
	send(w, s.f.issueRecord(repoOf(r), is))
}

// lockIssue sets the issue's lock, with the lock_reason a lock names, and
// answers 204 (https://docs.github.com/en/rest/issues/issues#lock-an-issue).
func lockIssue(locked bool) func(http.ResponseWriter, *http.Request, *Issue) {
	return func(w http.ResponseWriter, r *http.Request, is *Issue) {
		var body struct {
			Reason string `json:"lock_reason"`
		}
		if locked && r.ContentLength != 0 && json.NewDecoder(r.Body).Decode(&body) != nil {
			raw(w, http.StatusUnprocessableEntity, errorBody(http.StatusUnprocessableEntity))
			return
		}
		is.Locked, is.LockReason = locked, body.Reason
		w.WriteHeader(http.StatusNoContent)
	}
}

// Word is one comment or review: who wrote it and when.
type Word struct {
	At         time.Time
	Author     string
	AuthorType string
}

// comments answers a page of the issue's comments, the oldest first
// (https://docs.github.com/en/rest/issues/comments#list-issue-comments).
func comments(w http.ResponseWriter, r *http.Request, is *Issue) {
	rows := make([]map[string]any, 0, is.Comments)
	for i := range is.Comments {
		var user any
		at := is.CreatedAt
		if j := i - is.Comments + len(is.LastComments); j >= 0 {
			last := is.LastComments[j]
			user, at = map[string]any{keyLogin: last.Author, keyID: 1, keyType: last.AuthorType}, last.At
		}
		rows = append(rows, map[string]any{keyID: i + 1, keyUser: user, keyCreatedAt: stamp(at), keyUpdatedAt: stamp(at)})
	}
	send(w, paged(w, r, rows))
}

// words is the documents' connection of the last ten of all, whose time stands
// under at.
func words(all []Word, at string) map[string]any {
	last := all[max(0, len(all)-10):]
	nodes := make([]map[string]any, 0, len(last))
	for _, w := range last {
		nodes = append(nodes, map[string]any{keyAuthor: map[string]any{typename: w.AuthorType, keyLogin: w.Author}, at: stamp(w.At)})
	}
	return map[string]any{keyNodes: nodes}
}

// comment adds one comment by the fake's user and answers it
// (https://docs.github.com/en/rest/issues/comments#create-an-issue-comment).
func (s *Issues) comment(w http.ResponseWriter, r *http.Request, is *Issue) {
	var body struct {
		Body string `json:"body"`
	}
	if json.NewDecoder(r.Body).Decode(&body) != nil || body.Body == "" {
		raw(w, http.StatusUnprocessableEntity, errorBody(http.StatusUnprocessableEntity))
		return
	}
	now := s.f.now()
	s.lastID++
	is.Comments++
	repo := repoOf(r)
	sendAt(w, http.StatusCreated, map[string]any{
		keyID: s.lastID, keyBody: body.Body, keyCreatedAt: stamp(now), keyUpdatedAt: stamp(now),
		keyWebURL: s.f.web + "/" + repo + "/issues/" + strconv.Itoa(is.Number) + "#issuecomment-" + strconv.FormatInt(s.lastID, 10),
		keyUser:   map[string]any{keyLogin: s.f.login(), keyID: s.f.userID(), keyType: typeUser},
	})
}

// addLabels adds the labels the body names and answers the issue's labels
// (https://docs.github.com/en/rest/issues/labels#add-labels-to-an-issue).
func (s *Issues) addLabels(w http.ResponseWriter, r *http.Request, is *Issue) {
	var body struct {
		Labels []string `json:"labels"`
	}
	if json.NewDecoder(r.Body).Decode(&body) != nil || len(body.Labels) == 0 {
		raw(w, http.StatusUnprocessableEntity, errorBody(http.StatusUnprocessableEntity))
		return
	}
	for _, l := range s.defined(repoOf(r), body.Labels) {
		if !slices.ContainsFunc(is.Labels, func(have Label) bool { return have.Name == l.Name }) {
			is.Labels = append(is.Labels, l)
		}
	}
	sendIssueLabels(w, is)
}

// removeLabel removes the named label and answers the issue's remaining
// labels, 404 "Label does not exist" where the issue carries none of that
// name (https://docs.github.com/en/rest/issues/labels#remove-a-label-from-an-issue).
func removeLabel(w http.ResponseWriter, r *http.Request, is *Issue) {
	i := slices.IndexFunc(is.Labels, func(l Label) bool { return l.Name == r.PathValue("name") })
	if i < 0 {
		raw(w, http.StatusNotFound, `{"message":"Label does not exist","documentation_url":"https://docs.github.com/rest/issues/labels#remove-a-label-from-an-issue","status":"404"}`)
		return
	}
	is.Labels = slices.Delete(is.Labels, i, i+1)
	sendIssueLabels(w, is)
}

func sendIssueLabels(w http.ResponseWriter, is *Issue) {
	rows := make([]map[string]any, 0, len(is.Labels))
	for i := range is.Labels {
		rows = append(rows, labelRecord(&is.Labels[i]))
	}
	send(w, rows)
}

// labelBody is the label create and update body
// (https://docs.github.com/en/rest/issues/labels#create-a-label).
type labelBody struct {
	Name        *string `json:"name"`
	NewName     *string `json:"new_name"`
	Color       *string `json:"color"`
	Description *string `json:"description"`
}

// createLabel adds a label, 422 where the name is missing or taken.
func (s *Issues) createLabel(w http.ResponseWriter, r *http.Request) {
	var body labelBody
	if json.NewDecoder(r.Body).Decode(&body) != nil || body.Name == nil || *body.Name == "" {
		raw(w, http.StatusUnprocessableEntity, errorBody(http.StatusUnprocessableEntity))
		return
	}
	now := s.f.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	repo := repoOf(r)
	if slices.ContainsFunc(s.labels[repo], func(l Label) bool { return l.Name == *body.Name }) {
		raw(w, http.StatusUnprocessableEntity, alreadyExists)
		return
	}
	s.lastID++
	l := Label{ID: s.lastID, Name: *body.Name, Color: defaultLabelColor, CreatedAt: now, UpdatedAt: now}
	if body.Color != nil {
		l.Color = *body.Color
	}
	if body.Description != nil {
		l.Description = *body.Description
	}
	if s.labels == nil {
		s.labels = map[string][]Label{}
	}
	s.labels[repo] = append(s.labels[repo], l)
	sendAt(w, http.StatusCreated, labelRecord(&l))
}

// withLabel answers the route's label to next with s.mu held, and 404
// where the repository defines none of that name.
func (s *Issues) withLabel(next func(http.ResponseWriter, *http.Request, int)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		i := slices.IndexFunc(s.labels[repoOf(r)], func(l Label) bool { return l.Name == r.PathValue("name") })
		if i < 0 {
			raw(w, http.StatusNotFound, notFoundBody)
			return
		}
		next(w, r, i)
	}
}

// updateLabel writes the fields the body names, the issues carrying the
// label carrying the change
// (https://docs.github.com/en/rest/issues/labels#update-a-label).
func (s *Issues) updateLabel(w http.ResponseWriter, r *http.Request, i int) {
	var body labelBody
	if json.NewDecoder(r.Body).Decode(&body) != nil {
		raw(w, http.StatusUnprocessableEntity, errorBody(http.StatusUnprocessableEntity))
		return
	}
	repo := repoOf(r)
	l := &s.labels[repo][i]
	was := l.Name
	if body.NewName != nil {
		l.Name = *body.NewName
	}
	if body.Color != nil {
		l.Color = *body.Color
	}
	if body.Description != nil {
		l.Description = *body.Description
	}
	l.UpdatedAt = s.f.now()
	s.relabel(repo, was, l)
	send(w, labelRecord(l))
}

// deleteLabel removes the label from the repository and every issue and
// answers 204 (https://docs.github.com/en/rest/issues/labels#delete-a-label).
func (s *Issues) deleteLabel(w http.ResponseWriter, r *http.Request, i int) {
	repo := repoOf(r)
	name := s.labels[repo][i].Name
	s.labels[repo] = slices.Delete(s.labels[repo], i, i+1)
	s.relabel(repo, name, nil)
	w.WriteHeader(http.StatusNoContent)
}

// relabel puts to on every issue of repo carrying the label named was, or
// removes it where to is nil; s.mu is held.
func (s *Issues) relabel(repo, was string, to *Label) {
	for i := range s.held[repo] {
		is := &s.held[repo][i]
		j := slices.IndexFunc(is.Labels, func(l Label) bool { return l.Name == was })
		switch {
		case j < 0:
		case to == nil:
			is.Labels = slices.Delete(is.Labels, j, j+1)
		default:
			is.Labels[j] = *to
		}
	}
}

func (f *Fake) issueRecord(repo string, is *Issue) map[string]any {
	labels := make([]map[string]any, 0, len(is.Labels))
	for _, l := range is.Labels {
		labels = append(labels, map[string]any{keyName: l.Name, keyColor: l.Color, keyDescription: l.Description})
	}
	rec := map[string]any{
		keyID: is.ID, keyNumber: is.Number, keyState: is.State, keyTitle: is.Title, keyBody: is.Body,
		keyUser:      map[string]any{keyLogin: is.Author, keyID: 1, keyType: is.AuthorType},
		keyWebURL:    f.web + "/" + repo + "/issues/" + strconv.Itoa(is.Number),
		keyCreatedAt: stamp(is.CreatedAt), keyUpdatedAt: stamp(is.UpdatedAt), "closed_at": stamp(is.ClosedAt),
		keyLabels: labels, keyAssignees: assigneesOf(is.Assignees), keyComments: is.Comments, "locked": is.Locked,
		"state_reason": nullable(is.StateReason), "active_lock_reason": nullable(is.LockReason), keyType: nil,
	}
	if is.Type != "" {
		rec[keyType] = map[string]any{keyID: 1, keyName: is.Type}
	}
	if is.PullRequest {
		rec["pull_request"] = map[string]any{keyWebURL: f.web + "/" + repo + "/pull/" + strconv.Itoa(is.Number)}
	}
	return rec
}

// issueSearch answers the IssueMine document: the issues across the
// repositories the caller may read that its query's qualifiers select, of type:issue,
// author:@me, assignee:@me or user:<owner>, and state:open or state:closed
// (https://docs.github.com/en/search-github/searching-on-github/searching-issues-and-pull-requests).
func (f *Fake) issueSearch(w http.ResponseWriter, v *docVariables) {
	login, readable := f.login(), f.readable(v.caller)
	s := f.Issues
	s.mu.Lock()
	repos := make([]string, 0, len(s.held))
	for repo := range s.held {
		if _, ok := readable[repo]; ok {
			repos = append(repos, repo)
		}
	}
	slices.Sort(repos)
	var nodes []map[string]any
	for _, repo := range repos {
		for i := range s.held[repo] {
			if is := &s.held[repo][i]; searchMatches(v.Query, &searchRow{viewer: login, repo: repo, author: is.Author, state: is.State, updated: is.UpdatedAt, assigned: is.Assignees, pr: is.PullRequest}) {
				node := issueNode(f.web, repo, readable[repo].ID, is)
				if v.LastWords {
					node["lastComments"] = words(is.LastComments, keyCreatedDoc)
				}
				nodes = append(nodes, node)
			}
		}
	}
	s.mu.Unlock()
	served := min(len(nodes), searchWindow)
	start, end := window(v, served)
	f.sendDocument(w, v.First, map[string]any{"search": map[string]any{
		"issueCount": len(nodes), keyNodes: append([]map[string]any{}, nodes[start:end]...),
		keyPageInfo: map[string]any{keyHasNextPage: end < served, keyEndCursor: strconv.Itoa(end)},
	}})
}

type searchRow struct {
	updated      time.Time
	viewer       string
	repo, author string
	// state is lower case.
	state     string
	requested []string
	assigned  []string
	pr        bool
}

const valueMe = "@me"

func searchMatches(q string, row *searchRow) bool {
	for _, term := range commaSeparated(spacesToCommas(q)) {
		if !qualifies(term, row) {
			return false
		}
	}
	return true
}

// qualifies reports whether row holds one qualifier, an empty term
// holding; a login in a qualifier is read in any case, as GitHub reads
// account names.
func qualifies(term string, row *searchRow) bool {
	key, value := term, ""
	for i := range len(term) {
		if term[i] == ':' {
			key, value = term[:i], term[i+1:]
			break
		}
	}
	value = seam.FoldASCII(value)
	account := value
	if value == valueMe {
		account = seam.FoldASCII(row.viewer)
	}
	switch key {
	case "type":
		return value == "issue" && !row.pr || value == "pr" && row.pr
	case keyAuthor:
		return account == seam.FoldASCII(row.author)
	case keyUser:
		return len(row.repo) > len(account) && row.repo[len(account)] == '/' && seam.FoldASCII(row.repo[:len(account)]) == account
	case "user-review-requested":
		return slices.ContainsFunc(row.requested, func(l string) bool { return seam.FoldASCII(l) == account })
	case "assignee":
		return slices.ContainsFunc(row.assigned, func(l string) bool { return seam.FoldASCII(l) == account })
	}
	return qualifiesState(key, value, term, row)
}

// qualifiesState is qualifies for what an item's state and last update meet.
func qualifiesState(key, value, term string, row *searchRow) bool {
	switch key {
	case keyState:
		return value == searchState(row)
	case "is":
		// Of the qualifier's values the library sends these two.
		merged := row.state == "merged"
		return value == "merged" && merged || value == "unmerged" && !merged
	case "updated":
		since, err := time.Parse(time.RFC3339, term[min(len("updated:>="), len(term)):])
		return err == nil && !row.updated.Before(since)
	}
	return term == ""
}

// searchState is row's state as state: reads it, open or closed, a merged
// pull request closed
// (https://docs.github.com/en/search-github/searching-on-github/searching-issues-and-pull-requests#search-by-open-or-closed-state).
func searchState(row *searchRow) string {
	if row.state == valueOpen {
		return valueOpen
	}
	return valueClosed
}

func spacesToCommas(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c == ' ' {
			b[i] = ','
		}
	}
	return string(b)
}

// assigneesWindow is the first: the documents give an item's assignees.
const assigneesWindow = 10

const keyAssignees = "assignees"

// assigneesDoc is logins as the documents' assignees connection answers them.
func assigneesDoc(logins []string) map[string]any {
	nodes := make([]map[string]any, 0, len(logins))
	for _, l := range seam.First(logins, assigneesWindow) {
		nodes = append(nodes, map[string]any{keyLogin: l})
	}
	return map[string]any{keyTotalCount: len(logins), keyNodes: nodes}
}

// assigneesOf is logins as the REST records answer them.
func assigneesOf(logins []string) []map[string]any {
	out := make([]map[string]any, 0, len(logins))
	for _, l := range logins {
		out = append(out, map[string]any{keyLogin: l, keyType: typeUser})
	}
	return out
}

// issueNode is is as the IssueMine document's Issue answers it, its enums
// in GraphQL's spelling.
func issueNode(web, repo string, repoID int64, is *Issue) map[string]any {
	held := seam.First(is.Labels, labelsWindow)
	labels := make([]map[string]any, 0, len(held))
	for _, l := range held {
		labels = append(labels, map[string]any{keyName: l.Name, keyColor: l.Color, keyDescription: l.Description})
	}
	var issueType any
	if is.Type != "" {
		issueType = map[string]any{keyName: is.Type}
	}
	return map[string]any{
		typename: "Issue", keyDatabaseID: is.ID, keyNumber: is.Number, keyTitle: is.Title, keyBody: is.Body,
		keyURL: web + "/" + repo + "/issues/" + strconv.Itoa(is.Number), keyCreatedDoc: stamp(is.CreatedAt), keyUpdatedDoc: stamp(is.UpdatedAt),
		"closedAt": stamp(is.ClosedAt), "lastEditedAt": nil, "publishedAt": stamp(is.CreatedAt),
		keyState: upper(is.State), "stateReason": nullable(enumOf(is.StateReason)), "locked": is.Locked,
		"activeLockReason": nullable(enumOf(is.LockReason)), "issueType": issueType, "duplicateOf": nil,
		keyAuthor:     map[string]any{typename: is.AuthorType, keyLogin: is.Author},
		keyLabels:     map[string]any{keyNodes: labels},
		keyAssignees:  assigneesDoc(is.Assignees),
		keyComments:   map[string]any{keyTotalCount: is.Comments},
		keyRepository: map[string]any{keyDatabaseID: repoID, keyNameWithOwner: repo},
	}
}

// enumOf is a REST member in GraphQL's enum spelling: "too heated" and
// "not_planned" read TOO_HEATED and NOT_PLANNED.
func enumOf(member string) string {
	b := []byte(upper(member))
	for i, c := range b {
		if c == ' ' || c == '-' {
			b[i] = '_'
		}
	}
	return string(b)
}

// commaSeparated is raw's comma-separated entries.
func commaSeparated(raw string) []string {
	var out []string
	start := 0
	for i := 0; i <= len(raw); i++ {
		if i == len(raw) || raw[i] == ',' {
			out = append(out, raw[start:i])
			start = i + 1
		}
	}
	return out
}
