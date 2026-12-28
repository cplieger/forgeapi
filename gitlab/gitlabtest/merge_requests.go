package gitlabtest

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// MergeRequest is one merge request a [Fake] serves, as GitLab's
// MergeRequest GraphQL type answers it (gitlab-src
// app/graphql/types/merge_request_type.rb:31-332).
type MergeRequest struct {
	CreatedAt time.Time
	UpdatedAt time.Time
	// MergedAt, ClosedAt, PreparedAt and MergeAfter are the zero time
	// answered as null (merge_request_type.rb:29,72,139,385).
	MergedAt   time.Time
	ClosedAt   time.Time
	PreparedAt time.Time
	MergeAfter time.Time
	// BuildStartedAt, BuildFinishedAt and DeployedAt are the times the
	// merge requests API's single answer adds, the zero time answered as
	// null (lib/api/entities/merge_request.rb:24-49).
	BuildStartedAt  time.Time
	BuildFinishedAt time.Time
	DeployedAt      time.Time
	Title           string
	Description     string
	// State is "opened", "closed", "locked" or "merged"
	// (merge_request_state_enum.rb:8-9, issuable_state_enum.rb:24-26).
	State string
	// Author is the author's username; AuthorBot marks a bot (user_interface.rb:22).
	Author       string
	SourceBranch string
	// SourceProject is the source project's full path, empty answered as
	// null (merge_request_type.rb:82).
	SourceProject string
	TargetBranch  string
	HeadSHA       string
	// MergedBy is the username of the account that merged it or set its
	// auto-merge.
	MergedBy string
	// DetailedMergeStatus is a DetailedMergeStatusEnum member, such as
	// "MERGEABLE" (merge_requests/detailed_merge_status_enum.rb).
	DetailedMergeStatus string
	// PipelineStatus is the head pipeline's PipelineStatusEnum member, such
	// as "SUCCESS", empty answered as no head pipeline
	// (merge_request_type.rb:210, ci/pipeline_status_enum.rb:52).
	PipelineStatus string
	Labels         []string
	Reviewers      []Reviewer
	// Assignees are the usernames of the users it is assigned to.
	Assignees []string
	// SourceProjectID is the fork it is opened from, zero for its own
	// project.
	SourceProjectID int64
	IID             int
	Notes           int
	// LastNotes are the newest of its Notes, the oldest first.
	LastNotes []Word
	// Approvals is how many users approved it (merge_request_type.rb:314).
	Approvals int
	AuthorBot bool
	Draft     bool
	Mergeable bool
	AutoMerge bool
	// Squash is the merge request's own squash flag, and SquashOnMerge
	// whether GitLab squashes it, the project's option applied
	// (lib/api/entities/merge_request_basic.rb:270-276).
	Squash        bool
	SquashOnMerge bool
}

// Reviewer is one reviewer of a merge request: its user id and its
// MergeRequestReviewState member, such as "APPROVED" or "UNREVIEWED"
// (merge_request_review_state_enum.rb:8-19).
type Reviewer struct {
	State  string
	UserID int64
}

// MergeRequests is the merge request state a [Fake] serves, by project id.
type MergeRequests struct {
	f    *Fake
	held map[int64][]MergeRequest
	cars map[int64][]Car
	mu   sync.Mutex
}

// Add adds a copy of mr to project projectID.
func (s *MergeRequests) Add(projectID int64, mr *MergeRequest) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.held == nil {
		s.held = map[int64][]MergeRequest{}
	}
	held := *mr
	held.Labels, held.Reviewers, held.Assignees = slices.Clone(mr.Labels), slices.Clone(mr.Reviewers), slices.Clone(mr.Assignees)
	s.held[projectID] = append(s.held[projectID], held)
}

// nestedWindow is the first: the PRList and PRRead documents give a merge
// request's labels and reviewers (internal/gitlabwire mergeRequestFields).
const nestedWindow = 100

// node is mr of project p as the PRList and PRRead documents select it.
// The merge state rides the document's own @include, so a document sent
// mergeState false answers neither field.
func (s *MergeRequests) node(p *Project, mr *MergeRequest, mergeState, reviews bool, labels map[string]Label) map[string]any {
	heldLabels := seam.First(mr.Labels, nestedWindow)
	nodes := make([]map[string]any, 0, len(heldLabels))
	for _, name := range heldLabels {
		l := labels[name]
		nodes = append(nodes, map[string]any{keyTitle: name, "color": l.Color, keyDescription: l.Description})
	}
	var source, pipeline any
	if mr.SourceProject != "" {
		source = map[string]any{keyDocPath: mr.SourceProject}
	}
	if mr.PipelineStatus != "" {
		pipeline = map[string]any{keyStatus: mr.PipelineStatus}
	}
	node := map[string]any{
		"iid": strconv.Itoa(mr.IID), "projectId": p.ID, keyTitle: mr.Title, keyDescription: mr.Description,
		keyDocWebURL: s.f.WebURL() + "/" + p.Path + "/-/merge_requests/" + strconv.Itoa(mr.IID),
		"createdAt":  mr.CreatedAt.UTC().Format(time.RFC3339), "updatedAt": mr.UpdatedAt.UTC().Format(time.RFC3339),
		"mergedAt": stamp(mr.MergedAt), "closedAt": stamp(mr.ClosedAt), "preparedAt": stamp(mr.PreparedAt), "mergeAfter": stamp(mr.MergeAfter),
		"state": mr.State, keyDraft: mr.Draft, keyAuthor: map[string]any{keyUsername: mr.Author, keyBot: mr.AuthorBot},
		"sourceBranch": mr.SourceBranch, "sourceProject": source, "targetBranch": mr.TargetBranch, "diffHeadSha": mr.HeadSHA,
		"autoMergeEnabled": mr.AutoMerge,
		keyLabels:          map[string]any{keyCount: len(mr.Labels), keyPageInfo: map[string]any{keyHasNextPage: len(nodes) < len(mr.Labels)}, keyNodes: nodes},
		"userNotesCount":   mr.Notes, "headPipeline": pipeline, keyAssignees: assigneesDoc(mr.Assignees),
	}
	if mergeState {
		node["mergeable"], node["detailedMergeStatus"] = mr.Mergeable, mr.DetailedMergeStatus
	}
	heldReviewers := seam.First(mr.Reviewers, nestedWindow)
	reviewers := make([]map[string]any, 0, len(heldReviewers))
	for _, r := range heldReviewers {
		reviewers = append(reviewers, map[string]any{keyID: userGID(r.UserID), "mergeRequestInteraction": map[string]any{"reviewState": r.State}})
	}
	node["reviewers"] = map[string]any{keyPageInfo: map[string]any{keyHasNextPage: len(reviewers) < len(mr.Reviewers)}, keyNodes: reviewers}
	if reviews {
		node["approvedBy"] = map[string]any{keyCount: mr.Approvals}
	}
	return node
}

// pulls answers project p's PRList (one page of its merge requests in the
// state asked, newest update first, after a cursor that is an offset) or,
// where iid is set, its PRRead: the merge request of that iid, null where
// p holds none (project_type.rb:403-414, merge_request_resolver.rb:11).
func (s *MergeRequests) pulls(p *Project, v *docVariables) map[string]any {
	s.mu.Lock()
	rows := slices.Clone(s.held[p.ID])
	s.mu.Unlock()
	labels := map[string]Label{}
	for _, l := range s.f.Issues.Labels(p.ID) {
		labels[l.Name] = l
	}
	project := map[string]any{keyID: "gid://gitlab/Project/" + strconv.FormatInt(p.ID, 10), keyDocPath: p.Path}
	if v.IID != "" {
		project["mergeRequest"] = nil
		if i := slices.IndexFunc(rows, func(mr MergeRequest) bool { return strconv.Itoa(mr.IID) == v.IID }); i >= 0 {
			project["mergeRequest"] = s.node(p, &rows[i], true, v.Reviews, labels)
		}
		return project
	}
	rows = slices.DeleteFunc(rows, func(mr MergeRequest) bool {
		return v.State != nil && *v.State != mr.State || v.UpdatedAfter != nil && mr.UpdatedAt.Before(*v.UpdatedAfter)
	})
	slices.SortStableFunc(rows, func(a, b MergeRequest) int { return b.UpdatedAt.Compare(a.UpdatedAt) })
	after := 0
	if v.After != nil {
		after, _ = strconv.Atoi(*v.After)
	}
	start, end := seam.Span{Skip: after, Take: v.First}.In(len(rows))
	nodes := make([]map[string]any, 0, end-start)
	for i := start; i < end; i++ {
		nodes = append(nodes, s.node(p, &rows[i], v.MergeState, v.Reviews, labels))
	}
	project["mergeRequests"] = map[string]any{
		keyPageInfo: map[string]any{keyHasNextPage: end < len(rows), "endCursor": strconv.Itoa(end)}, keyNodes: nodes,
	}
	return project
}

// userGID is user id as a GraphQL global id.
func userGID(id int64) string { return "gid://gitlab/User/" + strconv.FormatInt(id, 10) }

// pullDocument answers a PRList or PRRead document, its project null where
// the token reads none at the path, and its currentUser the fake's user,
// null on an anonymous request (query_type.rb:78, :348-349).
func (f *Fake) pullDocument(w http.ResponseWriter, r *http.Request, v *docVariables, complexity map[string]any) {
	var project, current any
	if p, ok := f.projectByPath(v.FullPath); ok && authorized(r) {
		project = f.MergeRequests.pulls(&p, v)
	}
	if id := f.userID(); id > 0 && authorized(r) {
		current = map[string]any{keyID: userGID(id)}
	}
	send(w, map[string]any{keyData: map[string]any{keyProject: project, "currentUser": current, keyComplexity: complexity}})
}

// read answers GET /projects/:id/merge_requests/:iid with the keys the
// single answer adds to the documents' (lib/api/merge_requests.rb:514-525,
// lib/api/entities/merge_request.rb:24-49), 404 where p holds no such iid.
func (s *MergeRequests) read(w http.ResponseWriter, r *http.Request, p *Project) {
	s.mu.Lock()
	rows := slices.Clone(s.held[p.ID])
	s.mu.Unlock()
	i := slices.IndexFunc(rows, func(mr MergeRequest) bool { return strconv.Itoa(mr.IID) == r.PathValue("iid") })
	if i < 0 {
		notFound(w, "Merge Request")
		return
	}
	send(w, s.mergeRecord(p.ID, p.Path, &rows[i]))
}

// projectByPath is the project at full path, compared ignoring case as
// GitLab's full path loader does (lib/gitlab/graphql/loaders/full_path_model_loader.rb:14).
func (f *Fake) projectByPath(path string) (Project, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	i := slices.IndexFunc(f.projects, func(p Project) bool { return strings.EqualFold(p.Path, path) })
	if i < 0 {
		return Project{}, false
	}
	return f.projects[i], true
}

// lists routes the merge request lists: the instance-wide one, its default
// scope created_by_me, and a group's and a project's, theirs all
// (lib/api/merge_requests.rb:250-275, :307, :401).
func (s *MergeRequests) lists(m *seam.Mux) {
	m.HandleFunc("GET /merge_requests", authed(func(w http.ResponseWriter, r *http.Request) {
		s.sendAcross(w, r, "created_by_me", func(string, int64) bool { return true })
	}))
	m.HandleFunc("GET /groups/{id}/merge_requests", func(w http.ResponseWriter, r *http.Request) {
		s.f.mu.Lock()
		ns, ok := s.f.namespaceAt(r.PathValue("id"))
		s.f.mu.Unlock()
		if !ok || ns.Kind != forgeapi.OwnerOrg {
			notFound(w, "Group")
			return
		}
		s.sendAcross(w, r, "all", func(path string, _ int64) bool { return strings.HasPrefix(path, ns.Path+"/") })
	})
	m.HandleFunc("GET /projects/{id}/merge_requests", s.f.inProject(func(w http.ResponseWriter, r *http.Request, p project) {
		s.sendAcross(w, r, "all", func(_ string, id int64) bool { return id == p.id })
	}))
}

// sendAcross answers, a page at a time, the merge requests of every
// readable project holds keeps that the query's state and scope select, the
// scope defaulting to def: the user's own, those it reviews or is assigned
// to, or all
// (doc/api/merge_requests.md:104), each as MergeRequestBasic answers it.
func (s *MergeRequests) sendAcross(w http.ResponseWriter, r *http.Request, def string, holds func(path string, project int64) bool) {
	q := r.URL.Query()
	scope := q.Get("scope")
	if scope == "" {
		scope = def
	}
	login, me := s.f.login(), s.f.userID()
	s.f.mu.Lock()
	var projects []Project
	for i := range s.f.projects {
		if readable(r, &s.f.projects[i]) && holds(s.f.projects[i].Path, s.f.projects[i].ID) {
			projects = append(projects, s.f.projects[i])
		}
	}
	s.f.mu.Unlock()
	var rows []map[string]any
	for i := range projects {
		labels := map[string]Label{}
		for _, l := range s.f.Issues.Labels(projects[i].ID) {
			labels[l.Name] = l
		}
		s.mu.Lock()
		held := slices.Clone(s.held[projects[i].ID])
		s.mu.Unlock()
		for j := range held {
			if selects(q.Get(keyState), scope, login, me, &held[j]) && !held[j].UpdatedAt.Before(updatedAfter(r)) {
				rows = append(rows, s.row(&projects[i], &held[j], labels))
			}
		}
	}
	send(w, paged(w, r, rows))
}

// selects reports whether state and scope select mr for the user login, id
// me.
func selects(state, scope, login string, me int64, mr *MergeRequest) bool {
	switch {
	case state != "" && state != "all" && state != mr.State:
		return false
	case scope == "created_by_me":
		return mr.Author == login
	case scope == scopeAssigned:
		return slices.Contains(mr.Assignees, login)
	case scope == "reviews_for_me":
		return slices.ContainsFunc(mr.Reviewers, func(rv Reviewer) bool { return rv.UserID == me })
	}
	return true
}

// scopeAssigned is the scope of the items the token's user is assigned to.
const scopeAssigned = "assigned_to_me"

const keyAssignees = "assignees"

// assigneesDoc is usernames as the documents' assignees connection answers
// them.
func assigneesDoc(usernames []string) map[string]any {
	held := seam.First(usernames, nestedWindow)
	nodes := make([]map[string]any, 0, len(held))
	for _, u := range held {
		nodes = append(nodes, map[string]any{keyUsername: u})
	}
	return map[string]any{keyPageInfo: map[string]any{keyHasNextPage: len(held) < len(usernames)}, keyNodes: nodes}
}

// row is mr of project p as MergeRequestBasic answers it
// (lib/api/entities/merge_request_basic.rb), its labels as objects.
func (s *MergeRequests) row(p *Project, mr *MergeRequest, labels map[string]Label) map[string]any {
	source := p.ID
	if mr.SourceProjectID != 0 {
		source = mr.SourceProjectID
	}
	rowLabels := make([]map[string]any, 0, len(mr.Labels))
	for _, name := range mr.Labels {
		l := labels[name]
		rowLabels = append(rowLabels, map[string]any{keyName: name, "color": l.Color, keyDescription: l.Description})
	}
	reviewers := make([]map[string]any, 0, len(mr.Reviewers))
	for _, rv := range mr.Reviewers {
		reviewers = append(reviewers, map[string]any{keyID: rv.UserID})
	}
	iid := strconv.Itoa(mr.IID)
	return map[string]any{
		keyIID: mr.IID, keyProjectID: p.ID, "source_project_id": source, "target_project_id": p.ID,
		keyTitle: mr.Title, keyDescription: mr.Description, keyState: mr.State, keyDraft: mr.Draft,
		keyAuthor: map[string]any{keyUsername: mr.Author, keyBot: mr.AuthorBot}, "reviewers": reviewers, keyAssignees: s.f.people(mr.Assignees),
		"web_url":    s.f.WebURL() + "/" + p.Path + "/-/merge_requests/" + iid,
		keyCreatedAt: stamp(mr.CreatedAt), "updated_at": stamp(mr.UpdatedAt), keyMergedAt: stamp(mr.MergedAt), keyClosedAt: stamp(mr.ClosedAt),
		"prepared_at": stamp(mr.PreparedAt), "merge_after": stamp(mr.MergeAfter),
		keySource: mr.SourceBranch, keyTargetBranch: mr.TargetBranch, keySHA: mr.HeadSHA,
		keyDetailedStatus: strings.ToLower(mr.DetailedMergeStatus), keyMWPS: mr.AutoMerge,
		keyLabels: rowLabels, keyNotes: mr.Notes,
		keyReferences: map[string]any{keyShort: "!" + iid, keyRelative: p.Path + "!" + iid, keyFull: p.Path + "!" + iid},
	}
}
