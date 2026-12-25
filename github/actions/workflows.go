package actions

import (
	"context"
	"fmt"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// WorkflowState is whether a workflow runs.
type WorkflowState int

// The WorkflowState members, the workflow state enumeration of GitHub's
// "Get a workflow"
// (https://docs.github.com/en/rest/actions/workflows#get-a-workflow).
const (
	// WorkflowStateUnknown is the zero value: GitHub sent no state, or one
	// outside this table, which is counted and logged, so a state GitHub
	// adds fails no list.
	WorkflowStateUnknown WorkflowState = iota
	// WorkflowActive is a workflow that runs on its triggers.
	WorkflowActive
	// WorkflowDeleted is a workflow whose file was removed, kept for its
	// runs.
	WorkflowDeleted
	// WorkflowDisabledFork is a fork's workflow, which GitHub disables until
	// a person enables it.
	WorkflowDisabledFork
	// WorkflowDisabledInactivity is a scheduled workflow GitHub disabled
	// after the repository saw no activity.
	WorkflowDisabledInactivity
	// WorkflowDisabledManually is a workflow a person disabled.
	WorkflowDisabledManually
)

// String returns the member's spelling: "unknown", or GitHub's "active",
// "deleted", "disabled_fork", "disabled_inactivity" or
// "disabled_manually".
func (s WorkflowState) String() string {
	names := []string{nameUnknown, "active", "deleted", "disabled_fork", "disabled_inactivity", "disabled_manually"}
	if s < 0 || int(s) >= len(names) {
		return nameUnknown
	}
	return names[s]
}

var _ fmt.Stringer = WorkflowState(0)

// workflowState is raw as a WorkflowState, an unlisted value counted.
func workflowState(x *seam.Conn, raw string) WorkflowState {
	folded := member(raw)
	for s := WorkflowActive; s <= WorkflowDisabledManually; s++ {
		if s.String() == folded {
			return s
		}
	}
	if folded != "" {
		x.Unmapped(seam.Say("workflow state (rest)"), raw)
	}
	return WorkflowStateUnknown
}

// Workflow is one workflow of a repository.
type Workflow struct {
	// CreatedAt is when the workflow was created.
	CreatedAt time.Time
	// UpdatedAt is when the workflow last changed.
	UpdatedAt time.Time
	// DeletedAt is when the workflow's file was removed, zero where GitHub
	// sends none.
	DeletedAt time.Time
	// Name is the workflow's name.
	Name string
	// Path is the workflow's file, ".github/workflows/<file>".
	Path string
	// WebURL is the workflow file's page.
	WebURL string
	// BadgeURL is the workflow's status badge.
	BadgeURL string
	// ID is the workflow's id.
	ID int64
	// State is whether the workflow runs.
	State WorkflowState
}

type (
	wireWorkflow struct {
		CreatedAt time.Time  `json:"created_at"`
		UpdatedAt time.Time  `json:"updated_at"`
		DeletedAt *time.Time `json:"deleted_at"`
		Name      string     `json:"name"`
		Path      string     `json:"path"`
		State     string     `json:"state"`
		WebURL    string     `json:"html_url"`
		BadgeURL  string     `json:"badge_url"`
		ID        int64      `json:"id"`
	}
	wireWorkflows struct {
		Workflows  []wireWorkflow `json:"workflows"`
		TotalCount int            `json:"total_count"`
	}
)

func workflow(x *seam.Conn, w *wireWorkflow) Workflow {
	return Workflow{
		CreatedAt: w.CreatedAt, UpdatedAt: w.UpdatedAt, DeletedAt: at(w.DeletedAt),
		Name: w.Name, Path: w.Path, WebURL: w.WebURL, BadgeURL: w.BadgeURL, ID: w.ID,
		State: workflowState(x, w.State),
	}
}

// workflowCall is the call naming workflow idOrFile of repo.
func workflowCall(repo forgeapi.RepoRef, idOrFile string) (*seam.Call, error) {
	if idOrFile == "" {
		return nil, seam.Invalid(seam.Say("the call names no workflow"))
	}
	segments, err := seam.RepoSegments(repo)
	if err != nil {
		return nil, err
	}
	return &seam.Call{Segments: append(segments, idOrFile)}, nil
}

// ListWorkflows is one page of repo's workflows. [forgeapi.WithPageBound]
// and [forgeapi.WithAfter] page it, and [forgeapi.ListAll] walks it.
//
// Per forge:
//
//	GitHub   GET /repos/{owner}/{repo}/actions/workflows; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests per page
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Attempt.Variant] names:
//
//	actions.ListWorkflows  GitHub core, estimate 1, 1 point
func ListWorkflows(ctx context.Context, c *forgeapi.Client, repo forgeapi.RepoRef, opts ...forgeapi.ListOption) (_ forgeapi.Page[Workflow], err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	segments, err := seam.RepoSegments(repo)
	if err != nil {
		return forgeapi.Page[Workflow]{}, err
	}
	return seam.List(ctx, x, opListWorkflows, &seam.Call{Segments: segments}, opts, func(_ seam.Answer, w *wireWorkflows) (seam.Rows[Workflow], error) {
		rows := make([]Workflow, 0, len(w.Workflows))
		for i := range w.Workflows {
			rows = append(rows, workflow(x, &w.Workflows[i]))
		}
		return seam.Rows[Workflow]{Items: rows, Answered: len(w.Workflows), Total: &w.TotalCount}, nil
	})
}

// ReadWorkflow is workflow idOrFile of repo, named by its id or its file
// name, "ci.yaml".
//
// Per forge:
//
//	GitHub   GET /repos/{owner}/{repo}/actions/workflows/{workflow_id}, the workflow named by its id or its file name; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Attempt.Variant] names:
//
//	actions.ReadWorkflow  GitHub core, estimate 1, 1 point
func ReadWorkflow(ctx context.Context, c *forgeapi.Client, repo forgeapi.RepoRef, idOrFile string) (_ Workflow, err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	call, err := workflowCall(repo, idOrFile)
	if err != nil {
		return Workflow{}, err
	}
	var w wireWorkflow
	if _, err := x.Read(ctx, opReadWorkflow, call, &w); err != nil {
		return Workflow{}, err
	}
	return workflow(x, &w), nil
}
