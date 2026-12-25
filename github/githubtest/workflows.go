package githubtest

import (
	"maps"
	"net/http"
	"path"
	"slices"
	"strconv"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// Workflow is one workflow of a repository an [Actions] serves
// (https://docs.github.com/en/rest/actions/workflows).
type Workflow struct {
	CreatedAt time.Time
	UpdatedAt time.Time
	// DeletedAt is the zero time answered as no member.
	DeletedAt time.Time
	// Billable is the usage figures GET .../timing answers, total
	// milliseconds by runner operating system.
	Billable map[string]int64
	Name     string
	// Path is ".github/workflows/<file>"; the routes take the file name in
	// place of the id.
	Path string
	// State is GitHub's "active", "disabled_manually" and the others.
	State string
	ID    int64
}

// AddWorkflow adds a copy of wf to repository repo, "owner/name", in place of
// the one it has under wf's ID, as when it is disabled.
func (a *Actions) AddWorkflow(repo string, wf *Workflow) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.flows == nil {
		a.flows = map[string][]Workflow{}
	}
	held := *wf
	held.Billable = maps.Clone(wf.Billable)
	a.flows[repo] = put(a.flows[repo], held, func(x *Workflow) bool { return x.ID == wf.ID })
}

// Workflow is workflow id of repo as the fake holds it now, false where it
// holds none.
func (a *Actions) Workflow(repo string, id int64) (Workflow, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	i := slices.IndexFunc(a.flows[repo], func(wf Workflow) bool { return wf.ID == id })
	if i < 0 {
		return Workflow{}, false
	}
	wf := a.flows[repo][i]
	wf.Billable = maps.Clone(wf.Billable)
	return wf, true
}

func (a *Actions) workflowRoutes(m *seam.Mux) {
	route := "/repos/{owner}/{repo}/actions/workflows"
	one := route + "/{workflow_id}"
	m.HandleFunc("GET "+route, authed(a.listWorkflows))
	m.HandleFunc("GET "+one, authed(a.withWorkflow(func(w http.ResponseWriter, r *http.Request, wf *Workflow) {
		send(w, a.f.workflowRecord(repoOf(r), wf))
	})))
}

func (f *Fake) workflowRecord(repo string, wf *Workflow) map[string]any {
	rec := map[string]any{
		keyID: wf.ID, keyName: wf.Name, keyPath: wf.Path, keyState: wf.State,
		keyCreatedAt: stamp(wf.CreatedAt), keyUpdatedAt: stamp(wf.UpdatedAt),
		keyWebURL:   f.web + "/" + repo + "/blob/main/" + wf.Path,
		"badge_url": f.web + "/" + repo + "/workflows/" + wf.Name + "/badge.svg",
	}
	if !wf.DeletedAt.IsZero() {
		rec["deleted_at"] = stamp(wf.DeletedAt)
	}
	return rec
}

func (a *Actions) listWorkflows(w http.ResponseWriter, r *http.Request) {
	repo := repoOf(r)
	a.mu.Lock()
	held := a.flows[repo]
	rows := make([]map[string]any, 0, len(held))
	for i := range held {
		rows = append(rows, a.f.workflowRecord(repo, &held[i]))
	}
	a.mu.Unlock()
	send(w, map[string]any{keyTotal: len(rows), "workflows": append([]map[string]any{}, paged(w, r, rows)...)})
}

// withWorkflow runs do on the workflow the route names by id or file name
// under the lock, answering 404 where the fake holds none.
func (a *Actions) withWorkflow(do func(http.ResponseWriter, *http.Request, *Workflow)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		repo, named := repoOf(r), r.PathValue("workflow_id")
		a.mu.Lock()
		defer a.mu.Unlock()
		i := slices.IndexFunc(a.flows[repo], func(wf Workflow) bool {
			return strconv.FormatInt(wf.ID, 10) == named || path.Base(wf.Path) == named
		})
		if i < 0 {
			raw(w, http.StatusNotFound, notFoundBody)
			return
		}
		do(w, r, &a.flows[repo][i])
	}
}
