package gitlabtest

import (
	"encoding/json"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// Issue is one issue a [Fake] serves
// (gitlab-src lib/api/entities/issuable_entity.rb:6-15, issue_basic.rb:10-50,
// issue.rb:16-73).
type Issue struct {
	CreatedAt time.Time
	UpdatedAt time.Time
	// ClosedAt is the zero time answered as null.
	ClosedAt time.Time
	// DueDate is "YYYY-MM-DD", empty answered as null.
	DueDate     string
	Title       string
	Description string
	// State is "opened" or "closed".
	State string
	// IssueType is "issue", "incident", "test_case", "requirement", "task"
	// or "ticket" (gitlab-src app/graphql/types/issue_type_enum.rb).
	IssueType string
	// Author is the author's username.
	Author string
	// Assignees are the usernames of the users it is assigned to.
	Assignees []string
	Labels    []string
	ID        int64
	// MovedToID is the issue it moved to, zero answered as null.
	MovedToID int64
	IID       int
	// Notes is the user notes count.
	Notes int
	// LastNotes are the newest of its Notes, the oldest first.
	LastNotes []Word
	Locked    bool
}

// Label is one project label a [Fake] serves
// (gitlab-src lib/api/entities/label_basic.rb:6-19, label.rb:7-20).
type Label struct {
	Name        string
	Color       string
	Description string
	ID          int64
	Archived    bool
}

// Issues is the issue, note and label state a [Fake] serves, by project id.
type Issues struct {
	f      *Fake
	held   map[int64][]Issue
	labels map[int64][]Label
	mu     sync.Mutex
}

// Add adds a copy of issue to project projectID.
func (s *Issues) Add(projectID int64, issue *Issue) {
	held := *issue
	held.Labels = slices.Clone(issue.Labels)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.held == nil {
		s.held = map[int64][]Issue{}
	}
	s.held[projectID] = append(s.held[projectID], held)
	s.f.mu.Lock()
	s.f.lastID = max(s.f.lastID, issue.ID)
	s.f.mu.Unlock()
}

// AddLabel adds label to project projectID.
func (s *Issues) AddLabel(projectID int64, label Label) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.labels == nil {
		s.labels = map[int64][]Label{}
	}
	s.labels[projectID] = append(s.labels[projectID], label)
	s.f.mu.Lock()
	s.f.lastID = max(s.f.lastID, label.ID)
	s.f.mu.Unlock()
}

// Issue is issue iid of project projectID as the fake holds it now, false
// where it holds none.
func (s *Issues) Issue(projectID int64, iid int) (Issue, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.held[projectID], func(is Issue) bool { return is.IID == iid })
	if i < 0 {
		return Issue{}, false
	}
	out := s.held[projectID][i]
	out.Labels = slices.Clone(out.Labels)
	return out, true
}

// Labels is project projectID's labels as the fake holds them now.
func (s *Issues) Labels(projectID int64) []Label {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.labels[projectID])
}

func (s *Issues) routes(m *seam.Mux) {
	const one = "/projects/{id}/issues/{iid}"
	m.HandleFunc("GET /issues", authed(s.listMine))
	m.HandleFunc("GET /groups/{id}/issues", s.listGroup)
	m.HandleFunc("GET /projects/{id}/issues", s.inProject(s.list))
	m.HandleFunc("POST /projects/{id}/issues", s.f.writing(s.inProject(s.create)))
	m.HandleFunc("GET "+one, s.inProject(s.withIssue(s.read)))
	m.HandleFunc("PUT "+one, s.f.writing(s.inProject(s.withIssue(s.update))))
	m.HandleFunc("GET "+one+"/notes", s.inProject(s.withIssue(func(w http.ResponseWriter, r *http.Request, _ project, is *Issue) {
		s.f.notes(w, r, is.Notes, is.LastNotes, is.CreatedAt)
	})))
	m.HandleFunc("POST "+one+"/notes", s.f.writing(s.inProject(s.withIssue(s.note))))
	m.HandleFunc("GET /projects/{id}/labels", s.inProject(s.listLabels))
	m.HandleFunc("POST /projects/{id}/labels", s.f.writing(s.inProject(s.createLabel)))
	m.HandleFunc("PUT /projects/{id}/labels/{name}", s.f.writing(s.inProject(s.withLabel(s.updateLabel))))
	m.HandleFunc("DELETE /projects/{id}/labels/{name}", s.f.writing(s.inProject(s.withLabel(s.deleteLabel))))
}

// project is what a route below a project hands on: the project's id and
// full path.
type project struct {
	path string
	head string
	id   int64
}

// inProject answers the route's readable project to next, 404 "Project
// Not Found" where there is none (gitlab-src lib/api/helpers.rb:636-641).
func (s *Issues) inProject(next func(http.ResponseWriter, *http.Request, project)) http.HandlerFunc {
	return s.f.inProject(next)
}

func (f *Fake) inProject(next func(http.ResponseWriter, *http.Request, project)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		var p project
		held, ok := f.admit(r)
		if ok {
			p = project{id: held.ID, path: held.Path, head: held.DefaultBranch}
		}
		f.mu.Unlock()
		if !ok {
			notFound(w, "Project")
			return
		}
		next(w, r, p)
	}
}

// withIssue answers the route's issue to next with s.mu held, 404 "Issue
// Not Found" where the project holds none.
func (s *Issues) withIssue(next func(http.ResponseWriter, *http.Request, project, *Issue)) func(http.ResponseWriter, *http.Request, project) {
	return func(w http.ResponseWriter, r *http.Request, p project) {
		iid, err := strconv.Atoi(r.PathValue("iid"))
		s.mu.Lock()
		defer s.mu.Unlock()
		i := slices.IndexFunc(s.held[p.id], func(is Issue) bool { return is.IID == iid })
		if err != nil || i < 0 {
			notFound(w, "Issue")
			return
		}
		next(w, r, p, &s.held[p.id][i])
	}
}

// issueFilter is the list filters the fake reads: the state, every label
// the issue must carry, and the label form
// (gitlab-src lib/api/issues.rb:63, :103-104).
type issueFilter struct {
	updated time.Time
	state   string
	labels  []string
	details bool
}

func filterOf(r *http.Request, state string) issueFilter {
	q := r.URL.Query()
	if v := q.Get(keyState); v != "" {
		state = v
	}
	var names []string
	if v := q.Get(keyLabels); v != "" {
		names = strings.Split(v, ",")
	}
	return issueFilter{state: state, updated: updatedAfter(r), labels: names, details: q.Get("with_labels_details") == valueTrue}
}

// updatedAfter is the least last update r's list asks for, itself included
// (gitlab-src app/models/concerns/updated_at_filterable.rb).
func updatedAfter(r *http.Request) time.Time {
	t, _ := time.Parse(time.RFC3339, r.URL.Query().Get("updated_after"))
	return t
}

func (q *issueFilter) holds(is *Issue) bool {
	if q.state != "all" && is.State != q.state || is.UpdatedAt.Before(q.updated) {
		return false
	}
	for _, name := range q.labels {
		if !slices.Contains(is.Labels, name) {
			return false
		}
	}
	return true
}

// list answers the project's issues, every state by default
// (gitlab-src lib/api/issues.rb:285, :104).
func (s *Issues) list(w http.ResponseWriter, r *http.Request, p project) {
	q, login := filterOf(r, "all"), s.f.login()
	s.mu.Lock()
	var rows []map[string]any
	for i := range s.held[p.id] {
		if is := &s.held[p.id][i]; q.holds(is) && (!assignedTo(r) || slices.Contains(is.Assignees, login)) {
			rows = append(rows, s.record(p, is, q.details))
		}
	}
	s.mu.Unlock()
	send(w, paged(w, r, rows))
}

// listMine answers the issues the user wrote, or under assigned_to_me those
// it is assigned to, across every project, the route's default scope
// created_by_me
// (gitlab-src lib/api/issues.rb:176, :94).
func (s *Issues) listMine(w http.ResponseWriter, r *http.Request) {
	login := s.f.login()
	q := filterOf(r, "all")
	s.sendAcross(w, r, func(_ string, is *Issue) bool {
		if assignedTo(r) {
			return slices.Contains(is.Assignees, login) && q.holds(is)
		}
		return is.Author == login && q.holds(is)
	}, q.details)
}

// listGroup answers the issues of the group's projects and its subgroups'
// (gitlab-src lib/api/issues.rb:231).
func (s *Issues) listGroup(w http.ResponseWriter, r *http.Request) {
	s.f.mu.Lock()
	ns, ok := s.f.namespaceAt(r.PathValue("id"))
	s.f.mu.Unlock()
	if !ok || ns.Kind != forgeapi.OwnerOrg {
		notFound(w, "Group")
		return
	}
	q, login := filterOf(r, "all"), s.f.login()
	s.sendAcross(w, r, func(path string, is *Issue) bool {
		return strings.HasPrefix(path, ns.Path+"/") && q.holds(is) && (!assignedTo(r) || slices.Contains(is.Assignees, login))
	}, q.details)
}

func assignedTo(r *http.Request) bool { return r.URL.Query().Get("scope") == scopeAssigned }

// sendAcross answers the issues of every readable project holds keeps.
func (s *Issues) sendAcross(w http.ResponseWriter, r *http.Request, holds func(string, *Issue) bool, details bool) {
	s.f.mu.Lock()
	var projects []project
	for i := range s.f.projects {
		if readable(r, &s.f.projects[i]) {
			projects = append(projects, project{id: s.f.projects[i].ID, path: s.f.projects[i].Path})
		}
	}
	s.f.mu.Unlock()
	s.mu.Lock()
	var rows []map[string]any
	for _, p := range projects {
		for i := range s.held[p.id] {
			if is := &s.held[p.id][i]; holds(p.path, is) {
				rec := s.record(p, is, details)
				rec["references"] = map[string]any{keyShort: "#" + strconv.Itoa(is.IID), keyRelative: p.path + "#" + strconv.Itoa(is.IID), keyFull: p.path + "#" + strconv.Itoa(is.IID)}
				rows = append(rows, rec)
			}
		}
	}
	s.mu.Unlock()
	send(w, paged(w, r, rows))
}

func (s *Issues) read(w http.ResponseWriter, _ *http.Request, p project, is *Issue) {
	send(w, s.record(p, is, false))
}

// issueBody is the create and update body
// (gitlab-src lib/api/issues.rb:119-132, :441).
type issueBody struct {
	Title        *string   `json:"title"`
	Description  *string   `json:"description"`
	StateEvent   string    `json:"state_event"`
	DueDate      *string   `json:"due_date"`
	Locked       *bool     `json:"discussion_locked"`
	Labels       *[]string `json:"labels"`
	AddLabels    []string  `json:"add_labels"`
	RemoveLabels []string  `json:"remove_labels"`
	dueSet       bool
}

// decodeIssueBody is r's body, its due_date's presence noted, since null
// clears the date; false where it is no JSON object.
func decodeIssueBody(r *http.Request) (issueBody, bool) {
	var raw map[string]json.RawMessage
	var body issueBody
	if json.NewDecoder(r.Body).Decode(&raw) != nil {
		return body, false
	}
	whole, err := json.Marshal(raw)
	if err != nil || json.Unmarshal(whole, &body) != nil {
		return body, false
	}
	_, body.dueSet = raw["due_date"]
	return body, true
}

// create adds an issue under the next iid by the fake's user, a label it
// names that the project lacks created, answering 201; a missing title
// answers 400 (gitlab-src lib/api/issues.rb:368, :126).
func (s *Issues) create(w http.ResponseWriter, r *http.Request, p project) {
	body, ok := decodeIssueBody(r)
	if !ok || body.Title == nil || *body.Title == "" {
		sendAt(w, http.StatusBadRequest, map[string]any{keyError: "title is missing"})
		return
	}
	now, login, id := s.f.now(), s.f.login(), s.f.nextID()
	s.mu.Lock()
	defer s.mu.Unlock()
	iid := 1
	for i := range s.held[p.id] {
		iid = max(iid, s.held[p.id][i].IID+1)
	}
	is := Issue{ID: id, IID: iid, Title: *body.Title, State: stateOpened, IssueType: "issue", Author: login, CreatedAt: now, UpdatedAt: now}
	if body.Description != nil {
		is.Description = *body.Description
	}
	if body.dueSet && body.DueDate != nil {
		is.DueDate = *body.DueDate
	}
	if body.Labels != nil {
		is.Labels = s.defined(p.id, *body.Labels)
	}
	if s.held == nil {
		s.held = map[int64][]Issue{}
	}
	s.held[p.id] = append(s.held[p.id], is)
	sendAt(w, http.StatusCreated, s.record(p, &is, false))
}

// defined is names deduplicated, each label the project lacks created at
// GitLab's default colour (gitlab-src app/models/concerns/base_label.rb:6);
// s.mu is held.
func (s *Issues) defined(projectID int64, names []string) []string {
	out := []string{}
	for _, name := range names {
		if name == "" || slices.Contains(out, name) {
			continue
		}
		if !slices.ContainsFunc(s.labels[projectID], func(l Label) bool { return l.Name == name }) {
			if s.labels == nil {
				s.labels = map[int64][]Label{}
			}
			s.labels[projectID] = append(s.labels[projectID], Label{ID: s.f.nextID(), Name: name, Color: defaultLabelColor})
		}
		out = append(out, name)
	}
	return out
}

// defaultLabelColor is the colour a label created with none takes
// (gitlab-src app/models/concerns/base_label.rb:6).
const defaultLabelColor = "#6699cc"

// update writes the fields the body names: close and reopen by
// state_event, stamping or clearing ClosedAt, the due date, null clearing
// it, the lock, and the labels, add_labels and remove_labels after labels
// (gitlab-src lib/api/issues.rb:423, :126-132, :441).
func (s *Issues) update(w http.ResponseWriter, r *http.Request, p project, is *Issue) {
	body, ok := decodeIssueBody(r)
	if !ok || body.StateEvent != "" && body.StateEvent != eventClose && body.StateEvent != eventReopen {
		sendAt(w, http.StatusBadRequest, map[string]any{keyError: "state_event does not have a valid value"})
		return
	}
	now := s.f.now()
	if body.Title != nil {
		is.Title = *body.Title
	}
	if body.Description != nil {
		is.Description = *body.Description
	}
	if body.dueSet {
		is.DueDate = ""
		if body.DueDate != nil {
			is.DueDate = *body.DueDate
		}
	}
	if body.Locked != nil {
		is.Locked = *body.Locked
	}
	s.relabel(p.id, is, &body)
	switch {
	case body.StateEvent == eventClose && is.State != stateClosed:
		is.State, is.ClosedAt = stateClosed, now
	case body.StateEvent == eventReopen && is.State == stateClosed:
		is.State, is.ClosedAt = stateOpened, time.Time{}
	}
	is.UpdatedAt = now
	send(w, s.record(p, is, false))
}

// relabel applies the body's label fields to is; s.mu is held.
func (s *Issues) relabel(projectID int64, is *Issue, body *issueBody) {
	if body.Labels != nil {
		is.Labels = s.defined(projectID, *body.Labels)
	}
	for _, name := range s.defined(projectID, body.AddLabels) {
		if !slices.Contains(is.Labels, name) {
			is.Labels = append(is.Labels, name)
		}
	}
	is.Labels = slices.DeleteFunc(is.Labels, func(name string) bool { return slices.Contains(body.RemoveLabels, name) })
}

// note adds one note by the fake's user, answering 201 with the Note
// (gitlab-src lib/api/notes.rb:169, lib/api/entities/note.rb:9-77).
func (s *Issues) note(w http.ResponseWriter, r *http.Request, p project, is *Issue) {
	var body struct {
		Body string `json:"body"`
	}
	if json.NewDecoder(r.Body).Decode(&body) != nil || body.Body == "" {
		sendAt(w, http.StatusBadRequest, map[string]any{keyError: "body is missing"})
		return
	}
	now, author, id := s.f.now(), s.f.author(), s.f.nextID()
	is.Notes++
	sendAt(w, http.StatusCreated, map[string]any{
		keyID: id, keyType: nil, "body": body.Body, keyAuthor: author, keyCreatedAt: stamp(now), keyUpdatedAt: stamp(now),
		keySystem: false, "noteable_id": is.ID, "noteable_type": "Issue", keyProjectID: p.id, "noteable_iid": is.IID, //nolint:misspell // GitLab's own member names
		"resolvable": false, "confidential": false, "internal": false, "imported": false, "imported_from": "none",
	})
}

// keySystem tells what GitLab noted itself from what a person wrote.
const keySystem = "system"

// Word is one note a person wrote: who and when.
type Word struct {
	At     time.Time
	Author string
}

// notes answers a page of an item's count notes, the newest first, last on
// top and the others of created. Before them stands what GitLab notes itself,
// unless activity_filter leaves it out (gitlab-src lib/api/notes.rb).
func (f *Fake) notes(w http.ResponseWriter, r *http.Request, count int, last []Word, created time.Time) {
	rows := make([]map[string]any, 0, count+1)
	if r.URL.Query().Get("activity_filter") != "only_comments" {
		rows = append(rows, map[string]any{keyID: 1, keySystem: true, keyAuthor: f.person("gitlab"), keyCreatedAt: stamp(created)})
	}
	for i := range count {
		note := map[string]any{keyID: i + 2, keySystem: false, keyAuthor: nil, keyCreatedAt: stamp(created)}
		if j := len(last) - 1 - i; j >= 0 {
			note[keyAuthor], note[keyCreatedAt] = f.person(last[j].Author), stamp(last[j].At)
		}
		rows = append(rows, note)
	}
	send(w, paged(w, r, rows))
}

// record is is as Entities::Issue answers it, its labels names or, where
// details, LabelBasic objects; s.mu is held.
func (s *Issues) record(p project, is *Issue, details bool) map[string]any {
	var labels any = append([]string{}, is.Labels...)
	if details {
		objects := []map[string]any{}
		for _, name := range is.Labels {
			if i := slices.IndexFunc(s.labels[p.id], func(l Label) bool { return l.Name == name }); i >= 0 {
				l := s.labels[p.id][i]
				objects = append(objects, map[string]any{
					keyID: l.ID, keyName: l.Name, keyColor: l.Color, keyDescription: l.Description,
					"description_html": l.Description, "text_color": textColor(l.Color),
				})
			}
		}
		labels = objects
	}
	var moved any
	if is.MovedToID != 0 {
		moved = is.MovedToID
	}
	page := s.f.WebURL() + "/" + p.path + "/-/issues/" + strconv.Itoa(is.IID)
	self := s.f.APIURL() + "/projects/" + strconv.FormatInt(p.id, 10) + "/issues/" + strconv.Itoa(is.IID)
	return map[string]any{
		keyID: is.ID, keyIID: is.IID, keyProjectID: p.id, keyTitle: is.Title, keyDescription: is.Description, keyState: is.State,
		keyCreatedAt: stamp(is.CreatedAt), keyUpdatedAt: stamp(is.UpdatedAt), keyClosedAt: stamp(is.ClosedAt),
		keyLabels: labels, keyAuthor: s.f.person(is.Author), keyAssignees: s.f.people(is.Assignees), keyNotes: is.Notes,
		"due_date": nullable(is.DueDate), "discussion_locked": is.Locked, "issue_type": is.IssueType,
		keyType: upperType(is.IssueType), keyWebURL: page, "moved_to_id": moved,
		keyLinks: map[string]any{keySelf: self, "notes": self + "/notes", "closed_as_duplicate_of": nil},
	}
}

// upperType is an issue type as the EE IssueBasic's type answers it,
// "issue" read ISSUE (gitlab-src ee/lib/ee/api/entities/issue_basic.rb).
func upperType(t string) string { return strings.ToUpper(t) }

// listLabels answers the project's labels, with their issue and merge
// request counts where with_counts is true
// (gitlab-src lib/api/labels.rb:46, :33, lib/api/entities/label.rb:7-20).
func (s *Issues) listLabels(w http.ResponseWriter, r *http.Request, p project) {
	counts := r.URL.Query().Get("with_counts") == valueTrue
	s.mu.Lock()
	rows := make([]map[string]any, 0, len(s.labels[p.id]))
	for i := range s.labels[p.id] {
		rec := labelRecord(&s.labels[p.id][i])
		if counts {
			open, closed := s.countOf(p.id, s.labels[p.id][i].Name)
			rec["open_issues_count"], rec["closed_issues_count"], rec["open_merge_requests_count"] = open, closed, 0
		}
		rows = append(rows, rec)
	}
	s.mu.Unlock()
	send(w, paged(w, r, rows))
}

// countOf is the open and closed issues carrying label name; s.mu is held.
func (s *Issues) countOf(projectID int64, name string) (open, closed int) {
	for i := range s.held[projectID] {
		if is := &s.held[projectID][i]; slices.Contains(is.Labels, name) {
			if is.State == stateClosed {
				closed++
			} else {
				open++
			}
		}
	}
	return open, closed
}

func labelRecord(l *Label) map[string]any {
	return map[string]any{
		keyID: l.ID, keyName: l.Name, keyColor: l.Color, keyDescription: l.Description, "description_html": l.Description,
		"text_color": textColor(l.Color), "archived": l.Archived, "subscribed": false, "priority": nil, "is_project_label": true,
	}
}

// labelBody is the label create and update body
// (gitlab-src lib/api/labels.rb:75, :141).
type labelBody struct {
	Name        *string `json:"name"`
	NewName     *string `json:"new_name"`
	Color       *string `json:"color"`
	Description *string `json:"description"`
	Archived    *bool   `json:"archived"`
}

// createLabel adds a label, 409 "Label already exists" where the name is
// taken (gitlab-src lib/api/helpers/label_helpers.rb:57-73).
func (s *Issues) createLabel(w http.ResponseWriter, r *http.Request, p project) {
	var body labelBody
	if json.NewDecoder(r.Body).Decode(&body) != nil || body.Name == nil || *body.Name == "" || body.Color == nil {
		sendAt(w, http.StatusBadRequest, map[string]any{keyError: "name is missing, color is missing"})
		return
	}
	id := s.f.nextID()
	s.mu.Lock()
	defer s.mu.Unlock()
	if slices.ContainsFunc(s.labels[p.id], func(l Label) bool { return l.Name == *body.Name }) {
		apiError(w, http.StatusConflict, "Label already exists")
		return
	}
	l := Label{ID: id, Name: *body.Name, Color: *body.Color}
	if body.Description != nil {
		l.Description = *body.Description
	}
	if body.Archived != nil {
		l.Archived = *body.Archived
	}
	if s.labels == nil {
		s.labels = map[int64][]Label{}
	}
	s.labels[p.id] = append(s.labels[p.id], l)
	sendAt(w, http.StatusCreated, labelRecord(&l))
}

// withLabel answers the route's label, by name or id, to next with s.mu
// held, 404 "Label Not Found" where none
// (gitlab-src lib/api/helpers/label_helpers.rb:33-40).
func (s *Issues) withLabel(next func(http.ResponseWriter, *http.Request, project, int)) func(http.ResponseWriter, *http.Request, project) {
	return func(w http.ResponseWriter, r *http.Request, p project) {
		name := r.PathValue("name")
		id, err := strconv.ParseInt(name, 10, 64)
		s.mu.Lock()
		defer s.mu.Unlock()
		i := slices.IndexFunc(s.labels[p.id], func(l Label) bool { return l.Name == name || err == nil && l.ID == id })
		if i < 0 {
			notFound(w, "Label")
			return
		}
		next(w, r, p, i)
	}
}

// updateLabel writes the fields the body names, a rename carried onto every
// issue (gitlab-src lib/api/helpers/label_helpers.rb:79-107).
func (s *Issues) updateLabel(w http.ResponseWriter, r *http.Request, p project, i int) {
	var body labelBody
	if json.NewDecoder(r.Body).Decode(&body) != nil {
		sendAt(w, http.StatusBadRequest, map[string]any{keyError: "the body is no JSON object"})
		return
	}
	l := &s.labels[p.id][i]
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
	if body.Archived != nil {
		l.Archived = *body.Archived
	}
	for j := range s.held[p.id] {
		is := &s.held[p.id][j]
		if k := slices.Index(is.Labels, was); k >= 0 {
			is.Labels[k] = l.Name
		}
	}
	send(w, labelRecord(l))
}

// deleteLabel removes the label from the project and its issues,
// answering 204 (gitlab-src lib/api/helpers/label_helpers.rb:110-119).
func (s *Issues) deleteLabel(w http.ResponseWriter, _ *http.Request, p project, i int) {
	name := s.labels[p.id][i].Name
	s.labels[p.id] = slices.Delete(s.labels[p.id], i, i+1)
	for j := range s.held[p.id] {
		s.held[p.id][j].Labels = slices.DeleteFunc(s.held[p.id][j].Labels, func(n string) bool { return n == name })
	}
	w.WriteHeader(http.StatusNoContent)
}

// textColor is the text colour GitLab gives a label of background color:
// its dark text on a light background, white otherwise, by its WCAG
// contrast rule (gitlab-src lib/gitlab/color.rb:12-13, :205-245,
// app/models/concerns/base_label.rb:111-112).
func textColor(color string) string {
	rgb, ok := parseColor(color)
	if !ok {
		return "#FFFFFF"
	}
	luminance := relativeLuminance(rgb)
	light, dark := relativeLuminance([3]float64{255, 255, 255}), relativeLuminance([3]float64{31, 30, 36})
	contrastLight := (light + 0.05) / (luminance + 0.05)
	contrastDark := (luminance + 0.05) / (dark + 0.05)
	if !(contrastLight >= 2.4 || contrastLight > contrastDark) {
		return "#1F1E24"
	}
	return "#FFFFFF"
}

func parseColor(color string) ([3]float64, bool) {
	hex, ok := strings.CutPrefix(color, "#")
	if !ok || len(hex) != 6 {
		return [3]float64{}, false
	}
	var out [3]float64
	for i := range 3 {
		v, err := strconv.ParseUint(hex[2*i:2*i+2], 16, 8)
		if err != nil {
			return [3]float64{}, false
		}
		out[i] = float64(v)
	}
	return out, true
}

func relativeLuminance(rgb [3]float64) float64 {
	srgb := func(v float64) float64 {
		n := v / 255
		if n <= 0.03928 {
			return n / 12.92
		}
		return math.Pow((n+0.055)/1.055, 2.4)
	}
	return 0.2126*srgb(rgb[0]) + 0.7152*srgb(rgb[1]) + 0.0722*srgb(rgb[2])
}
