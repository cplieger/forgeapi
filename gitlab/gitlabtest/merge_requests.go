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
	CreatedAt   time.Time
	UpdatedAt   time.Time
	Title       string
	Description string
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
	// ReviewStates are the reviewers' MergeRequestReviewState members, such
	// as "APPROVED" (merge_request_review_state_enum.rb).
	ReviewStates []string
	IID          int
	Notes        int
	// Approvals is how many users approved it (merge_request_type.rb:314).
	Approvals int
	AuthorBot bool
	Draft     bool
	Mergeable bool
	AutoMerge bool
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
	held.Labels, held.ReviewStates = slices.Clone(mr.Labels), slices.Clone(mr.ReviewStates)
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
		"state": mr.State, "draft": mr.Draft, "author": map[string]any{keyUsername: mr.Author, "bot": mr.AuthorBot},
		"sourceBranch": mr.SourceBranch, "sourceProject": source, "targetBranch": mr.TargetBranch, "diffHeadSha": mr.HeadSHA,
		"autoMergeEnabled": mr.AutoMerge,
		"labels":           map[string]any{keyCount: len(nodes), "pageInfo": map[string]any{"hasNextPage": false}, "nodes": nodes},
		"userNotesCount":   mr.Notes, "headPipeline": pipeline,
	}
	if mergeState {
		node["mergeable"], node["detailedMergeStatus"] = mr.Mergeable, mr.DetailedMergeStatus
	}
	if reviews {
		reviewers := make([]map[string]any, 0, len(mr.ReviewStates))
		for _, state := range mr.ReviewStates {
			reviewers = append(reviewers, map[string]any{"mergeRequestInteraction": map[string]any{"reviewState": state}})
		}
		node["approvedBy"] = map[string]any{keyCount: mr.Approvals}
		node["reviewers"] = map[string]any{"pageInfo": map[string]any{"hasNextPage": false}, "nodes": reviewers}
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
		"pageInfo": map[string]any{"hasNextPage": end < len(rows), "endCursor": strconv.Itoa(end)}, "nodes": nodes,
	}
	return project
}

// pullDocument answers a PRList or PRRead document, its project null where
// the token reads none at the path.
func (f *Fake) pullDocument(w http.ResponseWriter, r *http.Request, v *docVariables, complexity map[string]any) {
	var project any
	if p, ok := f.projectByPath(v.FullPath); ok && authorized(r) {
		project = f.MergeRequests.pulls(&p, v)
	}
	send(w, map[string]any{keyData: map[string]any{"project": project, "queryComplexity": complexity}})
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
