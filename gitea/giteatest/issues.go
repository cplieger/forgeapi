package giteatest

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// Issue is one issue or, with PullRequest set, one pull request's issue
// record a [Fake] serves (gitea-src modules/structs/issue.go:49-87).
type Issue struct {
	CreatedAt time.Time
	UpdatedAt time.Time
	// ClosedAt and DueDate are the zero time answered as null.
	ClosedAt time.Time
	DueDate  time.Time
	Title    string
	Body     string
	// State is "open" or "closed".
	State string
	// Author is the author's login.
	Author string
	// Assignees is the logins of the users it is assigned to.
	Assignees []string
	// Labels is the ids of the labels it carries.
	Labels   []int64
	ID       int64
	Number   int
	Comments int
	// LastComments are the newest of its Comments, the oldest first.
	LastComments []Word
	Locked       bool
	PullRequest  bool
}

// Label is one repository label a [Fake] serves
// (gitea-src modules/structs/issue_label.go:9-24).
type Label struct {
	Name string
	// Color is six hex digits, answered without its #.
	Color       string
	Description string
	ID          int64
	Exclusive   bool
	Archived    bool
}

// Issues is the issue, comment and label state a [Fake] serves, by
// repository "owner/name", and organizations' labels by login.
type Issues struct {
	f      *Fake
	held   map[string][]Issue
	labels map[string][]Label
	mu     sync.Mutex
}

// Add adds a copy of issue to repository repo, "owner/name".
func (s *Issues) Add(repo string, issue *Issue) {
	held := *issue
	held.Labels = slices.Clone(issue.Labels)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.held == nil {
		s.held = map[string][]Issue{}
	}
	s.held[repo] = append(s.held[repo], held)
	s.f.mu.Lock()
	s.f.lastID = max(s.f.lastID, issue.ID)
	s.f.mu.Unlock()
}

// AddLabel adds label to scope, a repository "owner/name" or an
// organization's login.
func (s *Issues) AddLabel(scope string, label Label) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.labels == nil {
		s.labels = map[string][]Label{}
	}
	s.labels[scope] = append(s.labels[scope], label)
	s.f.mu.Lock()
	s.f.lastID = max(s.f.lastID, label.ID)
	s.f.mu.Unlock()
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

// Labels is scope's labels as the fake holds them now.
func (s *Issues) Labels(scope string) []Label {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.labels[scope])
}

func (s *Issues) routes(m *seam.Mux) {
	const one = "/repos/{owner}/{repo}/issues/{index}"
	in := inRepo
	m.HandleFunc("GET /repos/issues/search", authed(s.search))
	m.HandleFunc("GET /repos/{owner}/{repo}/issues", in(s.list))
	m.HandleFunc("POST /repos/{owner}/{repo}/issues", s.f.writing(in(s.create)))
	m.HandleFunc("GET "+one, in(s.withIssue(s.read)))
	m.HandleFunc("PATCH "+one, authed(in(s.withIssue(s.edit))))
	m.HandleFunc("POST "+one+"/deadline", authed(in(s.withIssue(setDeadline))))
	m.HandleFunc("PUT "+one+"/lock", s.f.from(giteaLock, forgejoLock, authed(in(s.withIssue(s.lock(true))))))
	m.HandleFunc("DELETE "+one+"/lock", s.f.from(giteaLock, forgejoLock, authed(in(s.withIssue(s.lock(false))))))
	m.HandleFunc("GET "+one+"/comments", in(s.comments))
	m.HandleFunc("POST "+one+"/comments", authed(in(s.withIssue(s.comment))))
	m.HandleFunc("GET "+one+"/labels", in(s.withIssue(s.issueLabels)))
	m.HandleFunc("POST "+one+"/labels", authed(in(s.withIssue(s.addLabels))))
	m.HandleFunc("DELETE "+one+"/labels/{id}", authed(in(s.withIssue(s.removeLabel))))
	m.HandleFunc("GET /repos/{owner}/{repo}/labels", in(s.listLabels))
	m.HandleFunc("POST /repos/{owner}/{repo}/labels", authed(in(s.createLabel)))
	m.HandleFunc("PATCH /repos/{owner}/{repo}/labels/{id}", authed(in(s.withLabel(s.editLabel))))
	m.HandleFunc("DELETE /repos/{owner}/{repo}/labels/{id}", authed(in(s.withLabel(s.deleteLabel))))
	m.HandleFunc("GET /orgs/{org}/labels", s.orgLabels)
}

// inRepo hands next the "owner/name" of the repository
// [Fake.inRepository] admitted.
func inRepo(next func(http.ResponseWriter, *http.Request, string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		full, _ := r.Context().Value(repoKey{}).(string)
		next(w, r, full)
	}
}

// withIssue answers the route's issue to next with s.mu held, 404 where
// the repository holds none.
func (s *Issues) withIssue(next func(http.ResponseWriter, *http.Request, string, *Issue)) func(http.ResponseWriter, *http.Request, string) {
	return func(w http.ResponseWriter, r *http.Request, repo string) {
		number, err := strconv.Atoi(r.PathValue("index"))
		s.mu.Lock()
		defer s.mu.Unlock()
		i := slices.IndexFunc(s.held[repo], func(is Issue) bool { return is.Number == number })
		if err != nil || i < 0 {
			notFound(w)
			return
		}
		next(w, r, repo, &s.held[repo][i])
	}
}

// issueFilter is the list filters the fake reads: the state, the type and
// every label name the issue must carry
// (gitea-src routers/api/v1/repo/issue.go:271-291).
type issueFilter struct {
	since  time.Time
	state  string
	kind   string
	labels []string
}

func filterOf(r *http.Request) issueFilter {
	q := r.URL.Query()
	out := issueFilter{state: q.Get(keyState), kind: q.Get("type")}
	if out.state == "" {
		out.state = stateOpen
	}
	out.since, _ = time.Parse(time.RFC3339, q.Get("since"))
	if v := q.Get(keyLabels); v != "" {
		out.labels = strings.Split(v, ",")
	}
	return out
}

// holds reports whether is meets the filter; s.mu is held.
func (s *Issues) holds(q *issueFilter, repo string, is *Issue) bool {
	switch {
	case q.state != "all" && is.State != q.state, is.UpdatedAt.Before(q.since),
		q.kind == "issues" && is.PullRequest, q.kind == "pulls" && !is.PullRequest:
		return false
	}
	for _, name := range q.labels {
		if !slices.ContainsFunc(s.carried(repo, is), func(l Label) bool { return l.Name == name }) {
			return false
		}
	}
	return true
}

// labelRecords is the records of the labels ids name in repo.
func (s *Issues) labelRecords(repo string, ids []int64) []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	carried := s.carried(repo, &Issue{Labels: ids})
	out := make([]map[string]any, 0, len(carried))
	for i := range carried {
		out = append(out, s.labelRecord(repo, &carried[i]))
	}
	return out
}

// carried is the labels is carries; s.mu is held.
func (s *Issues) carried(repo string, is *Issue) []Label {
	owner, _, _ := strings.Cut(repo, "/")
	var out []Label
	for _, id := range is.Labels {
		for _, scope := range []string{repo, owner} {
			if i := slices.IndexFunc(s.labels[scope], func(l Label) bool { return l.ID == id }); i >= 0 {
				out = append(out, s.labels[scope][i])
				break
			}
		}
	}
	return out
}

// list answers the repository's records in the state the query names,
// open by default (gitea-src routers/api/v1/repo/issue.go:271-291).
func (s *Issues) list(w http.ResponseWriter, r *http.Request, repo string) {
	q := filterOf(r)
	s.mu.Lock()
	var rows []map[string]any
	for i := range s.held[repo] {
		if is := &s.held[repo][i]; s.holds(&q, repo, is) {
			rows = append(rows, s.record(repo, is))
		}
	}
	s.mu.Unlock()
	send(w, paged(w, r, rows))
}

// search answers the issues the user created, or under assigned=true those it
// is assigned to, across every repository it
// reads, under the owner the query names, as the search route does with
// created=true (gitea-src routers/api/v1/repo/issue.go SearchIssues).
func (s *Issues) search(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("type") == "pulls" {
		s.f.Pulls.search(w, r)
		return
	}
	q, login := filterOf(r), s.f.login()
	owner := r.URL.Query().Get(keyOwner)
	s.f.mu.Lock()
	type held struct {
		full string
		id   int64
	}
	var repos []held
	for i := range s.f.repos {
		x := &s.f.repos[i]
		if owner == "" || strings.EqualFold(x.Owner, owner) {
			repos = append(repos, held{full: x.Owner + "/" + x.Name, id: x.ID})
		}
	}
	s.f.mu.Unlock()
	s.mu.Lock()
	var rows []map[string]any
	for _, x := range repos {
		for i := range s.held[x.full] {
			is := &s.held[x.full][i]
			if !s.holds(&q, x.full, is) || !mine(r.URL.Query(), login, is.Author, nil, is.Assignees) {
				continue
			}
			rec := s.record(x.full, is)
			o, name, _ := strings.Cut(x.full, "/")
			rec["repository"] = map[string]any{keyID: x.id, keyName: name, keyOwner: o, keyFullName: x.full}
			rows = append(rows, rec)
		}
	}
	s.mu.Unlock()
	send(w, paged(w, r, rows))
}

func (s *Issues) read(w http.ResponseWriter, _ *http.Request, repo string, is *Issue) {
	send(w, s.record(repo, is))
}

// create adds an issue under the next number by the fake's user with the
// labels whose ids it names, answering 201; a missing title answers 422
// (gitea-src routers/api/v1/api.go:1559, modules/structs/issue.go:90-107).
func (s *Issues) create(w http.ResponseWriter, r *http.Request, repo string) {
	var body struct {
		Title  string  `json:"title"`
		Body   string  `json:"body"`
		Labels []int64 `json:"labels"`
	}
	if json.NewDecoder(r.Body).Decode(&body) != nil || body.Title == "" {
		apiError(w, http.StatusUnprocessableEntity, "[Title]: Required")
		return
	}
	now, login, id := s.f.now(), s.f.login(), s.f.nextID()
	s.mu.Lock()
	defer s.mu.Unlock()
	number := 1
	for i := range s.held[repo] {
		number = max(number, s.held[repo][i].Number+1)
	}
	is := Issue{ID: id, Number: number, State: stateOpen, Title: body.Title, Body: body.Body, Author: login, CreatedAt: now, UpdatedAt: now}
	for _, l := range body.Labels {
		if !slices.Contains(is.Labels, l) {
			is.Labels = append(is.Labels, l)
		}
	}
	if s.held == nil {
		s.held = map[string][]Issue{}
	}
	s.held[repo] = append(s.held[repo], is)
	sendAt(w, http.StatusCreated, s.record(repo, &is))
}

// edit writes the fields the body names, a close stamping ClosedAt and a
// reopen clearing it, and answers 201
// (gitea-src routers/api/v1/api.go:1585, modules/structs/issue.go:110-126).
func (s *Issues) edit(w http.ResponseWriter, r *http.Request, repo string, is *Issue) {
	var body struct {
		Title *string `json:"title"`
		Body  *string `json:"body"`
		State *string `json:"state"`
	}
	if json.NewDecoder(r.Body).Decode(&body) != nil || body.State != nil && *body.State != stateOpen && *body.State != stateClosed {
		apiError(w, http.StatusUnprocessableEntity, "the body is no issue edit")
		return
	}
	now := s.f.now()
	if body.Title != nil {
		is.Title = *body.Title
	}
	if body.Body != nil {
		is.Body = *body.Body
	}
	switch {
	case body.State != nil && *body.State == stateClosed && is.State != stateClosed:
		is.State, is.ClosedAt = stateClosed, now
	case body.State != nil && *body.State == stateOpen && is.State == stateClosed:
		is.State, is.ClosedAt = stateOpen, time.Time{}
	}
	is.UpdatedAt = now
	sendAt(w, http.StatusCreated, s.record(repo, is))
}

// setDeadline sets or, with a null due_date, clears the due date and answers
// it 201 (gitea-src routers/api/v1/api.go:1612, modules/structs/issue.go:134-145).
func setDeadline(w http.ResponseWriter, r *http.Request, _ string, is *Issue) {
	var body struct {
		DueDate *time.Time `json:"due_date"`
	}
	if json.NewDecoder(r.Body).Decode(&body) != nil {
		apiError(w, http.StatusUnprocessableEntity, "the body is no deadline")
		return
	}
	is.DueDate = time.Time{}
	if body.DueDate != nil {
		is.DueDate = body.DueDate.UTC()
	}
	sendAt(w, http.StatusCreated, map[string]any{keyDueDate: stamp(is.DueDate)})
}

// lock sets the issue's lock and answers 204; Forgejo's lock requires a reason, 422
// without one (gitea-src routers/api/v1/api.go:1651-1654, forgejo-src
// modules/structs/issue_lock.go).
func (s *Issues) lock(locked bool) func(http.ResponseWriter, *http.Request, string, *Issue) {
	return func(w http.ResponseWriter, r *http.Request, _ string, is *Issue) {
		var body struct {
			Reason string `json:"reason"`
		}
		if locked && s.f.forgejo() && (json.NewDecoder(r.Body).Decode(&body) != nil || body.Reason == "") {
			apiError(w, http.StatusUnprocessableEntity, "[Reason]: Required")
			return
		}
		is.Locked = locked
		noContent(w)
	}
}

// Word is one comment: who wrote it and when.
type Word struct {
	At     time.Time
	Author string
}

// comments answers every comment of the issue or pull request, the oldest
// first and on one page (gitea-src routers/api/v1/repo/issue_comment.go
// ListIssueComments).
func (s *Issues) comments(w http.ResponseWriter, r *http.Request, repo string) {
	index := r.PathValue("index")
	count, last, created, found := 0, []Word(nil), time.Time{}, false
	s.mu.Lock()
	for _, is := range s.held[repo] {
		if strconv.Itoa(is.Number) == index {
			count, last, created, found = is.Comments, is.LastComments, is.CreatedAt, true
		}
	}
	s.mu.Unlock()
	s.f.Pulls.mu.Lock()
	for i := range s.f.Pulls.held[repo] {
		if pr := &s.f.Pulls.held[repo][i]; strconv.Itoa(pr.Number) == index {
			count, last, created, found = pr.Comments, pr.LastComments, pr.CreatedAt, true
		}
	}
	s.f.Pulls.mu.Unlock()
	if !found {
		notFound(w)
		return
	}
	rows := make([]map[string]any, 0, count)
	for i := range count {
		author, at := "", created
		if j := i - count + len(last); j >= 0 {
			author, at = last[j].Author, last[j].At
		}
		rows = append(rows, map[string]any{keyID: i + 1, keyUser: s.f.person(author), keyCreatedAt: stamp(at), keyUpdatedAt: stamp(at)})
	}
	send(w, rows)
}

// comment adds one comment by the fake's user and answers it 201
// (gitea-src routers/api/v1/api.go:1591, modules/structs/issue_comment.go).
func (s *Issues) comment(w http.ResponseWriter, r *http.Request, repo string, is *Issue) {
	var body struct {
		Body string `json:"body"`
	}
	if json.NewDecoder(r.Body).Decode(&body) != nil || body.Body == "" {
		apiError(w, http.StatusUnprocessableEntity, "[Body]: Required")
		return
	}
	now, id, author := s.f.now(), s.f.nextID(), s.f.person(s.f.login())
	is.Comments++
	page := s.f.WebURL() + "/" + repo + "/issues/" + strconv.Itoa(is.Number)
	sendAt(w, http.StatusCreated, map[string]any{
		keyID: id, keyBody: body.Body, keyUser: author, keyCreatedAt: stamp(now), keyUpdatedAt: stamp(now),
		keyWebURL: page + "#issuecomment-" + strconv.FormatInt(id, 10), "issue_url": page, "pull_request_url": "",
		"original_author": "", "original_author_id": 0, keyAssets: []any{},
	})
}

// issueLabels answers the labels the issue carries
// (gitea-src routers/api/v1/api.go:1599).
func (s *Issues) issueLabels(w http.ResponseWriter, _ *http.Request, repo string, is *Issue) {
	s.sendLabels(w, repo, s.carried(repo, is))
}

// addLabels adds the labels whose ids the body names and answers the
// issue's labels; an id no label of the repository or its owner holds
// answers 422 (gitea-src routers/api/v1/api.go:1600).
func (s *Issues) addLabels(w http.ResponseWriter, r *http.Request, repo string, is *Issue) {
	var body struct {
		Labels []int64 `json:"labels"`
	}
	if json.NewDecoder(r.Body).Decode(&body) != nil {
		apiError(w, http.StatusUnprocessableEntity, "the body is no label list")
		return
	}
	owner, _, _ := strings.Cut(repo, "/")
	for _, id := range body.Labels {
		known := slices.ContainsFunc(s.labels[repo], func(l Label) bool { return l.ID == id }) ||
			slices.ContainsFunc(s.labels[owner], func(l Label) bool { return l.ID == id })
		if !known {
			apiError(w, http.StatusUnprocessableEntity, "label "+strconv.FormatInt(id, 10)+" does not exist")
			return
		}
	}
	for _, id := range body.Labels {
		if !slices.Contains(is.Labels, id) {
			is.Labels = append(is.Labels, id)
		}
	}
	s.sendLabels(w, repo, s.carried(repo, is))
}

// removeLabel removes the label the path names, by id, or on Forgejo by
// id or name, and answers 204; one the issue does not carry answers 404
// on Gitea and 422 on Forgejo, as each answers a label it cannot find
// (gitea-src routers/api/v1/api.go:1603, forgejo-src routers/api/v1/repo/issue_label.go).
func (s *Issues) removeLabel(w http.ResponseWriter, r *http.Request, repo string, is *Issue) {
	named := r.PathValue("id")
	id, err := strconv.ParseInt(named, 10, 64)
	carried := s.carried(repo, is)
	i := slices.IndexFunc(carried, func(l Label) bool { return err == nil && l.ID == id || s.f.forgejo() && l.Name == named })
	if i < 0 {
		status := http.StatusNotFound
		if s.f.forgejo() {
			status = http.StatusUnprocessableEntity
		}
		apiError(w, status, "label not found")
		return
	}
	is.Labels = slices.DeleteFunc(is.Labels, func(held int64) bool { return held == carried[i].ID })
	noContent(w)
}

func (s *Issues) labelRecord(scope string, l *Label) map[string]any {
	return map[string]any{
		keyID: l.ID, keyName: l.Name, keyColor: strings.TrimPrefix(l.Color, "#"), keyDescription: l.Description,
		"exclusive": l.Exclusive, "is_archived": l.Archived, keyURL: s.f.APIURL() + "/repos/" + scope + "/labels/" + strconv.FormatInt(l.ID, 10),
	}
}

func (s *Issues) sendLabels(w http.ResponseWriter, scope string, labels []Label) {
	rows := make([]map[string]any, 0, len(labels))
	for i := range labels {
		rows = append(rows, s.labelRecord(scope, &labels[i]))
	}
	send(w, rows)
}

// record is is as the issue record answers it; s.mu is held.
func (s *Issues) record(repo string, is *Issue) map[string]any {
	carried := s.carried(repo, is)
	labels := make([]map[string]any, 0, len(carried))
	for i := range carried {
		labels = append(labels, s.labelRecord(repo, &carried[i]))
	}
	var pull any
	if is.PullRequest {
		pull = map[string]any{keyMerged: false, keyMergedAt: nil, keyWebURL: s.f.WebURL() + "/" + repo + "/pulls/" + strconv.Itoa(is.Number)}
	}
	return map[string]any{
		keyID: is.ID, keyURL: s.f.APIURL() + "/repos/" + repo + "/issues/" + strconv.Itoa(is.Number),
		keyWebURL: s.f.WebURL() + "/" + repo + "/issues/" + strconv.Itoa(is.Number), keyNumber: is.Number,
		keyUser: s.f.person(is.Author), keyTitle: is.Title, keyBody: is.Body, keyLabels: labels, keyAssignees: s.f.people(is.Assignees), keyState: is.State,
		"is_locked": is.Locked, keyComments: is.Comments, keyCreatedAt: stamp(is.CreatedAt), keyUpdatedAt: stamp(is.UpdatedAt),
		keyClosedAt: stamp(is.ClosedAt), keyDueDate: stamp(is.DueDate), "pull_request": pull, keyAssets: []any{},
		keyRepository: s.f.repoMeta(repo),
	}
}

// listLabels answers the repository's labels
// (gitea-src routers/api/v1/api.go:1658-1659).
func (s *Issues) listLabels(w http.ResponseWriter, r *http.Request, repo string) {
	s.mu.Lock()
	rows := make([]map[string]any, 0, len(s.labels[repo]))
	for i := range s.labels[repo] {
		rows = append(rows, s.labelRecord(repo, &s.labels[repo][i]))
	}
	s.mu.Unlock()
	send(w, paged(w, r, rows))
}

// orgLabels answers an organization's labels
// (gitea-src routers/api/v1/api.go:1735-1736).
func (s *Issues) orgLabels(w http.ResponseWriter, r *http.Request) {
	org := r.PathValue("org")
	s.mu.Lock()
	rows := make([]map[string]any, 0, len(s.labels[org]))
	for i := range s.labels[org] {
		rows = append(rows, s.labelRecord(org, &s.labels[org][i]))
	}
	s.mu.Unlock()
	send(w, paged(w, r, rows))
}

// labelBody is the label create and edit body
// (gitea-src modules/structs/issue_label.go:27-54).
type labelBody struct {
	Name        *string `json:"name"`
	Color       *string `json:"color"`
	Description *string `json:"description"`
	Exclusive   *bool   `json:"exclusive"`
	Archived    *bool   `json:"is_archived"`
}

func (l *Label) apply(body *labelBody) {
	if body.Name != nil {
		l.Name = *body.Name
	}
	if body.Color != nil {
		l.Color = strings.TrimPrefix(*body.Color, "#")
	}
	if body.Description != nil {
		l.Description = *body.Description
	}
	if body.Exclusive != nil {
		l.Exclusive = *body.Exclusive
	}
	if body.Archived != nil {
		l.Archived = *body.Archived
	}
}

// createLabel adds a label and answers it 201; a missing name or colour
// answers 422 (gitea-src routers/api/v1/api.go:1660).
func (s *Issues) createLabel(w http.ResponseWriter, r *http.Request, repo string) {
	var body labelBody
	if json.NewDecoder(r.Body).Decode(&body) != nil || body.Name == nil || *body.Name == "" || body.Color == nil {
		apiError(w, http.StatusUnprocessableEntity, "[Name Color]: Required")
		return
	}
	l := Label{ID: s.f.nextID()}
	l.apply(&body)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.labels == nil {
		s.labels = map[string][]Label{}
	}
	s.labels[repo] = append(s.labels[repo], l)
	sendAt(w, http.StatusCreated, s.labelRecord(repo, &l))
}

// withLabel answers the route's label, by id, to next with s.mu held, 404
// where the repository holds none.
func (s *Issues) withLabel(next func(http.ResponseWriter, *http.Request, string, int)) func(http.ResponseWriter, *http.Request, string) {
	return func(w http.ResponseWriter, r *http.Request, repo string) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		s.mu.Lock()
		defer s.mu.Unlock()
		i := slices.IndexFunc(s.labels[repo], func(l Label) bool { return err == nil && l.ID == id })
		if i < 0 {
			notFound(w)
			return
		}
		next(w, r, repo, i)
	}
}

// editLabel writes the fields the body names (gitea-src routers/api/v1/api.go:1662).
func (s *Issues) editLabel(w http.ResponseWriter, r *http.Request, repo string, i int) {
	var body labelBody
	if json.NewDecoder(r.Body).Decode(&body) != nil {
		apiError(w, http.StatusUnprocessableEntity, "the body is no label edit")
		return
	}
	s.labels[repo][i].apply(&body)
	send(w, s.labelRecord(repo, &s.labels[repo][i]))
}

// deleteLabel removes the label from the repository and its issues and
// answers 204.
func (s *Issues) deleteLabel(w http.ResponseWriter, _ *http.Request, repo string, i int) {
	id := s.labels[repo][i].ID
	s.labels[repo] = slices.Delete(s.labels[repo], i, i+1)
	for j := range s.held[repo] {
		s.held[repo][j].Labels = slices.DeleteFunc(s.held[repo][j].Labels, func(held int64) bool { return held == id })
	}
	noContent(w)
}
