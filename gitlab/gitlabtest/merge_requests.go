package gitlabtest

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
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
	// DetailedMergeStatus is a DetailedMergeStatusEnum member, such as
	// "MERGEABLE" (merge_requests/detailed_merge_status_enum.rb).
	DetailedMergeStatus string
	// PipelineStatus is the head pipeline's PipelineStatusEnum member, such
	// as "SUCCESS", empty answered as no head pipeline
	// (merge_request_type.rb:210, ci/pipeline_status_enum.rb:52).
	PipelineStatus string
	Labels         []string
	Reviewers      []Reviewer
	IID            int
	Notes          int
	// Approvals is how many users approved it (merge_request_type.rb:314).
	Approvals int
	AuthorBot bool
	Draft     bool
	Mergeable bool
	AutoMerge bool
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
	held.Labels, held.Reviewers = slices.Clone(mr.Labels), slices.Clone(mr.Reviewers)
	s.held[projectID] = append(s.held[projectID], held)
}

// node is mr of project p as the PRList and PRRead documents select it.
// The merge state rides the document's own @include, so a document sent
// mergeState false answers neither field.
func (s *MergeRequests) node(p *Project, mr *MergeRequest, mergeState, reviews bool, labels map[string]Label) map[string]any {
	nodes := make([]map[string]any, 0, len(mr.Labels))
	for _, name := range mr.Labels {
		l := labels[name]
		nodes = append(nodes, map[string]any{keyTitle: name, "color": l.Color, keyDescription: l.Description})
	}
	var source, pipeline any
	if mr.SourceProject != "" {
		source = map[string]any{keyDocPath: mr.SourceProject}
	}
	if mr.PipelineStatus != "" {
		pipeline = map[string]any{"status": mr.PipelineStatus}
	}
	node := map[string]any{
		"iid": strconv.Itoa(mr.IID), "projectId": p.ID, keyTitle: mr.Title, keyDescription: mr.Description,
		keyDocWebURL: s.f.WebURL() + "/" + p.Path + "/-/merge_requests/" + strconv.Itoa(mr.IID),
		"createdAt":  mr.CreatedAt.UTC().Format(time.RFC3339), "updatedAt": mr.UpdatedAt.UTC().Format(time.RFC3339),
		"mergedAt": stamp(mr.MergedAt), "closedAt": stamp(mr.ClosedAt), "preparedAt": stamp(mr.PreparedAt), "mergeAfter": stamp(mr.MergeAfter),
		"state": mr.State, "draft": mr.Draft, "author": map[string]any{keyUsername: mr.Author, "bot": mr.AuthorBot},
		"sourceBranch": mr.SourceBranch, "sourceProject": source, "targetBranch": mr.TargetBranch, "diffHeadSha": mr.HeadSHA,
		"autoMergeEnabled": mr.AutoMerge,
		"labels":           map[string]any{keyCount: len(nodes), keyPageInfo: map[string]any{keyHasNextPage: false}, keyNodes: nodes},
		"userNotesCount":   mr.Notes, "headPipeline": pipeline,
	}
	if mergeState {
		node["mergeable"], node["detailedMergeStatus"] = mr.Mergeable, mr.DetailedMergeStatus
	}
	reviewers := make([]map[string]any, 0, len(mr.Reviewers))
	for _, r := range mr.Reviewers {
		reviewers = append(reviewers, map[string]any{keyID: userGID(r.UserID), "mergeRequestInteraction": map[string]any{"reviewState": r.State}})
	}
	node["reviewers"] = map[string]any{keyPageInfo: map[string]any{keyHasNextPage: false}, keyNodes: reviewers}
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
	rows = slices.DeleteFunc(rows, func(mr MergeRequest) bool { return v.State != nil && *v.State != mr.State })
	slices.SortStableFunc(rows, func(a, b MergeRequest) int { return b.UpdatedAt.Compare(a.UpdatedAt) })
	start := 0
	if v.After != nil {
		start, _ = strconv.Atoi(*v.After)
		start = min(max(start, 0), len(rows))
	}
	end := min(start+max(v.First, 0), len(rows))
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
	send(w, map[string]any{keyData: map[string]any{"project": project, "currentUser": current, keyComplexity: complexity}})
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
	mr := &rows[i]
	send(w, map[string]any{
		"iid": mr.IID, "project_id": p.ID, "title": mr.Title,
		"latest_build_started_at": stamp(mr.BuildStartedAt), "latest_build_finished_at": stamp(mr.BuildFinishedAt),
		"first_deployed_to_production_at": stamp(mr.DeployedAt),
	})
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
