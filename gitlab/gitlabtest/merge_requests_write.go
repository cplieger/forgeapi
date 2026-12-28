package gitlabtest

import (
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// draftTitle is the title prefix GitLab reads a draft by
// (gitlab-src lib/gitlab/regex/merge_requests.rb:10-11).
var draftTitle = regexp.MustCompile(`(?i)\A(\[draft\]|\(draft\)|draft:)`)

// mergeRequestBody is the merge request create and update parameters the
// fake reads (gitlab-src lib/api/merge_requests.rb:335-367, :432-434,
// :863-871).
type mergeRequestBody struct {
	Title        *string   `json:"title"`
	Description  *string   `json:"description"`
	SourceBranch *string   `json:"source_branch"`
	TargetBranch *string   `json:"target_branch"`
	StateEvent   *string   `json:"state_event"`
	MergeAfter   *string   `json:"merge_after"`
	Labels       *[]string `json:"labels"`
}

// writes routes the merge request create and update.
func (s *MergeRequests) writes(m *seam.Mux) {
	m.HandleFunc("POST /projects/{id}/merge_requests", s.f.writing(s.f.inProject(s.create)))
	m.HandleFunc("PUT /projects/{id}/merge_requests/{iid}", s.f.writing(s.f.inProject(s.update)))
}

// create opens a merge request under the next iid by the fake's user from
// a source branch the project holds, answering the MergeRequest entity with
// 201; a missing title or branch answers 400, and a source branch the
// project lacks 400 naming it (gitlab-src lib/api/merge_requests.rb:444-467,
// lib/api/helpers.rb:738-746, app/models/merge_request.rb:1494-1499).
func (s *MergeRequests) create(w http.ResponseWriter, r *http.Request, p project) {
	var body mergeRequestBody
	if json.NewDecoder(r.Body).Decode(&body) != nil || body.Title == nil || body.SourceBranch == nil || body.TargetBranch == nil {
		sendAt(w, http.StatusBadRequest, map[string]any{keyError: "title is missing, source_branch is missing, target_branch is missing"})
		return
	}
	head, ok := s.f.Pipelines.revisions(p, nil).Branch(*body.SourceBranch)
	if !ok {
		sendAt(w, http.StatusBadRequest, map[string]any{keyMessage: map[string]any{keySource: []string{"does not exist"}}})
		return
	}
	now, login := s.f.now(), s.f.login()
	mr := MergeRequest{
		Title: *body.Title, State: stateOpened, Author: login, SourceBranch: *body.SourceBranch, SourceProject: p.path,
		TargetBranch: *body.TargetBranch, HeadSHA: head.SHA, DetailedMergeStatus: "PREPARING", Draft: draftTitle.MatchString(*body.Title),
		CreatedAt: now, UpdatedAt: now,
	}
	if !s.apply(w, &mr, &body, p) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	mr.IID = 1
	for i := range s.held[p.id] {
		mr.IID = max(mr.IID, s.held[p.id][i].IID+1)
	}
	if s.held == nil {
		s.held = map[int64][]MergeRequest{}
	}
	s.held[p.id] = append(s.held[p.id], mr)
	sendAt(w, http.StatusCreated, s.entity(p, &mr))
}

// apply writes body's description, labels and merge-after time on mr,
// answering 400 for a merge-after time that is not one and false then.
func (s *MergeRequests) apply(w http.ResponseWriter, mr *MergeRequest, body *mergeRequestBody, p project) bool {
	if body.Description != nil {
		mr.Description = *body.Description
	}
	if body.Labels != nil {
		s.f.Issues.mu.Lock()
		mr.Labels = s.f.Issues.defined(p.id, *body.Labels)
		s.f.Issues.mu.Unlock()
	}
	if body.MergeAfter != nil {
		at, err := time.Parse(time.RFC3339, *body.MergeAfter)
		if err != nil {
			sendAt(w, http.StatusBadRequest, map[string]any{keyError: "merge_after is invalid"})
			return false
		}
		mr.MergeAfter = at
	}
	return true
}

// update writes the fields the body names, a close stamping ClosedAt; at
// least one parameter is required, and state_event takes close or reopen
// (gitlab-src lib/api/merge_requests.rb:862-871, :880-903).
func (s *MergeRequests) update(w http.ResponseWriter, r *http.Request, p project) {
	var body mergeRequestBody
	if json.NewDecoder(r.Body).Decode(&body) != nil || body == (mergeRequestBody{}) ||
		body.StateEvent != nil && *body.StateEvent != eventClose && *body.StateEvent != eventReopen {
		sendAt(w, http.StatusBadRequest, map[string]any{keyError: "at least one parameter must be provided, state_event does not have a valid value"})
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.held[p.id], func(mr MergeRequest) bool { return strconv.Itoa(mr.IID) == r.PathValue("iid") })
	if i < 0 {
		notFound(w, "Merge Request")
		return
	}
	mr := &s.held[p.id][i]
	if body.Title != nil {
		mr.Title, mr.Draft = *body.Title, draftTitle.MatchString(*body.Title)
	}
	if !s.apply(w, mr, &body, p) {
		return
	}
	now := s.f.now()
	switch {
	case body.StateEvent == nil:
	case *body.StateEvent == eventClose && mr.State == stateOpened:
		mr.State, mr.ClosedAt = "closed", now
	case *body.StateEvent == eventReopen && mr.State == "closed":
		mr.State, mr.ClosedAt = stateOpened, time.Time{}
	}
	mr.UpdatedAt = now
	sendAt(w, http.StatusOK, s.entity(p, mr))
}

// entity is mr of project p as the MergeRequest entity answers it: the
// MergeRequestBasic keys, its labels as names, and the build and
// deployment times (gitlab-src lib/api/entities/merge_request_basic.rb,
// lib/api/entities/merge_request.rb:24-49).
func (s *MergeRequests) entity(p project, mr *MergeRequest) map[string]any {
	iid := strconv.Itoa(mr.IID)
	source := p.id
	if mr.SourceProjectID != 0 {
		source = mr.SourceProjectID
	}
	return map[string]any{
		keyIID: mr.IID, keyProjectID: p.id, "source_project_id": source, "target_project_id": p.id,
		keyTitle: mr.Title, keyDescription: mr.Description, keyState: mr.State, keyDraft: mr.Draft,
		keyAuthor:    map[string]any{keyUsername: mr.Author, keyBot: mr.AuthorBot},
		"web_url":    s.f.WebURL() + "/" + p.path + "/-/merge_requests/" + iid,
		keyCreatedAt: stamp(mr.CreatedAt), "updated_at": stamp(mr.UpdatedAt), keyMergedAt: stamp(mr.MergedAt), keyClosedAt: stamp(mr.ClosedAt),
		"prepared_at": stamp(mr.PreparedAt), "merge_after": stamp(mr.MergeAfter),
		keySource: mr.SourceBranch, keyTargetBranch: mr.TargetBranch, keySHA: mr.HeadSHA,
		keyDetailedStatus: strings.ToLower(mr.DetailedMergeStatus), "merge_status": "checking", keyMWPS: mr.AutoMerge,
		keyLabels: append([]string{}, mr.Labels...), keyAssignees: s.f.people(mr.Assignees), keyNotes: mr.Notes, "head_pipeline": nil,
		keyReferences:             map[string]any{keyShort: "!" + iid, keyRelative: p.path + "!" + iid, keyFull: p.path + "!" + iid},
		"latest_build_started_at": stamp(mr.BuildStartedAt), "latest_build_finished_at": stamp(mr.BuildFinishedAt),
		"first_deployed_to_production_at": stamp(mr.DeployedAt),
	}
}

// rerunHead answers the RerunHead document: the merge request's diff head
// and its head pipeline, the project's latest pipeline on that head,
// null where none ran (gitlab-src app/models/merge_request.rb:923-925,
// app/graphql/types/merge_request_type.rb:35,210).
func (f *Fake) rerunHead(w http.ResponseWriter, r *http.Request, v *docVariables, complexity map[string]any) {
	var project any
	if p, ok := f.projectByPath(v.FullPath); ok && authorized(r) {
		f.MergeRequests.mu.Lock()
		held := slices.Clone(f.MergeRequests.held[p.ID])
		f.MergeRequests.mu.Unlock()
		node := map[string]any{keyID: "gid://gitlab/Project/" + strconv.FormatInt(p.ID, 10), keyDocPath: p.Path, "mergeRequest": nil}
		if i := slices.IndexFunc(held, func(mr MergeRequest) bool { return strconv.Itoa(mr.IID) == v.IID }); i >= 0 {
			node["mergeRequest"] = map[string]any{"diffHeadSha": held[i].HeadSHA, "headPipeline": f.Pipelines.headOf(p.ID, held[i].HeadSHA)}
		}
		project = node
	}
	send(w, map[string]any{keyData: map[string]any{keyProject: project, keyComplexity: complexity}})
}

// reviewWrites routes a merge request's notes and rebase.
func (s *MergeRequests) reviewWrites(m *seam.Mux) {
	const one = "/projects/{id}/merge_requests/{iid}"
	m.HandleFunc("GET "+one+"/notes", s.f.inProject(s.withMR(func(w http.ResponseWriter, r *http.Request, _ project, mr *MergeRequest) {
		s.f.notes(w, r, mr.Notes, mr.LastNotes, mr.CreatedAt)
	})))
	m.HandleFunc("POST "+one+"/notes", s.f.writing(s.f.inProject(s.withMR(s.note))))
	m.HandleFunc("PUT "+one+"/rebase", s.f.writing(s.f.inProject(s.withMR(s.rebase))))
}

// withMR answers the route's merge request to next with s.mu held, 404
// "Merge Request Not Found" where none.
func (s *MergeRequests) withMR(next func(http.ResponseWriter, *http.Request, project, *MergeRequest)) func(http.ResponseWriter, *http.Request, project) {
	return func(w http.ResponseWriter, r *http.Request, p project) {
		s.mu.Lock()
		defer s.mu.Unlock()
		i := slices.IndexFunc(s.held[p.id], func(mr MergeRequest) bool { return strconv.Itoa(mr.IID) == r.PathValue("iid") })
		if i < 0 {
			notFound(w, "Merge Request")
			return
		}
		next(w, r, p, &s.held[p.id][i])
	}
}

// note adds a note by the fake's user, answering it with 201; an empty
// body answers 400 (gitlab-src lib/api/notes.rb:157-169,
// lib/api/entities/note.rb).
func (s *MergeRequests) note(w http.ResponseWriter, r *http.Request, p project, mr *MergeRequest) {
	var body struct {
		Body string `json:"body"`
	}
	if json.NewDecoder(r.Body).Decode(&body) != nil || body.Body == "" {
		sendAt(w, http.StatusBadRequest, map[string]any{keyError: "body is missing"})
		return
	}
	now := s.f.now()
	mr.Notes++
	sendAt(w, http.StatusCreated, map[string]any{
		keyID: s.f.nextID(), "body": body.Body, keyAuthor: s.f.author(), keyCreatedAt: stamp(now), keyUpdatedAt: stamp(now),
		keySystem: false, "noteable_id": mr.IID, "noteable_type": "MergeRequest", keyProjectID: p.id, "noteable_iid": mr.IID, //nolint:misspell // GitLab's own member names
	})
}

// rebase answers 202 with rebase_in_progress, the rebase running apart
// (gitlab-src lib/api/merge_requests.rb:1053-1065).
func (s *MergeRequests) rebase(w http.ResponseWriter, _ *http.Request, _ project, mr *MergeRequest) {
	mr.UpdatedAt = s.f.now()
	sendAt(w, http.StatusAccepted, map[string]any{"rebase_in_progress": true})
}

// userNamed is the id of the user login names: the fake's own, or a user
// namespace of that path.
func (f *Fake) userNamed(login string) (int64, bool) {
	if login == f.login() {
		return f.userID(), true
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	ns, ok := f.namespaceAt(login)
	if !ok || ns.Kind != forgeapi.OwnerUser || ns.Path != login {
		return 0, false
	}
	return ns.UserID, true
}

// mutation answers the SetDraft and AddReviewers documents: the payload's
// errors, empty on success, null where the token reads no such merge
// request, and AddReviewers naming each login no user of the fake holds
// (gitlab-src app/graphql/mutations/merge_requests/set_draft.rb,
// set_reviewers.rb:27-58).
func (f *Fake) mutation(w http.ResponseWriter, r *http.Request, name string, v *docVariables) {
	field := map[string]string{docSetDraft: "mergeRequestSetDraft", "AddReviewers": "mergeRequestSetReviewers"}[name]
	p, ok := f.projectByPath(v.ProjectPath)
	var payload any
	if ok && authorized(r) {
		ids, unresolved := f.usersNamed(v.Reviewers)
		now := f.now()
		s := f.MergeRequests
		s.mu.Lock()
		if i := slices.IndexFunc(s.held[p.ID], func(mr MergeRequest) bool { return strconv.Itoa(mr.IID) == v.IID }); i >= 0 {
			mr := &s.held[p.ID][i]
			errs := applyMutation(mr, name, v.Draft, ids, unresolved)
			mr.UpdatedAt = now
			payload = map[string]any{keyErrors: errs}
		}
		s.mu.Unlock()
	}
	send(w, map[string]any{keyData: map[string]any{field: payload}})
}

// applyMutation applies the mutation name to mr and answers its payload's
// errors.
func applyMutation(mr *MergeRequest, name string, draft bool, ids []int64, unresolved []string) []string {
	if name == docSetDraft {
		setDraft(mr, draft)
		return []string{}
	}
	for _, id := range ids {
		if !slices.ContainsFunc(mr.Reviewers, func(rv Reviewer) bool { return rv.UserID == id }) {
			mr.Reviewers = append(mr.Reviewers, Reviewer{UserID: id, State: "UNREVIEWED"})
		}
	}
	if len(unresolved) > 0 {
		return []string{"Reviewers not able to be set: " + strings.Join(unresolved, ", ")}
	}
	return []string{}
}

// setDraft retitles mr under GitLab's draft prefix, or without it.
func setDraft(mr *MergeRequest, draft bool) {
	title := strings.TrimLeft(draftTitle.ReplaceAllString(mr.Title, ""), " ")
	if draft {
		title = "Draft: " + title
	}
	mr.Title, mr.Draft = title, draft
}

// usersNamed is the id of each login a user of the fake holds, and the
// logins none holds.
func (f *Fake) usersNamed(logins []string) (ids []int64, unresolved []string) {
	for _, login := range logins {
		if id, ok := f.userNamed(login); ok {
			ids = append(ids, id)
		} else {
			unresolved = append(unresolved, login)
		}
	}
	return ids, unresolved
}
