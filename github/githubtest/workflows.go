package githubtest

import (
	"encoding/json"
	"maps"
	"net/http"
	"path"
	"slices"
	"strconv"
	"time"

	"github.com/cplieger/forgeapi/v3"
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

// Dispatch is one workflow dispatch an [Actions] received.
type Dispatch struct {
	Inputs map[string]any
	Ref    string
	// RunID is the run the dispatch answered, 0 where it answered none.
	RunID      int64
	WorkflowID int64
}

// AddWorkflow adds a copy of wf to repository repo, "owner/name".
func (a *Actions) AddWorkflow(repo string, wf *Workflow) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.flows == nil {
		a.flows = map[string][]Workflow{}
	}
	held := *wf
	held.Billable = maps.Clone(wf.Billable)
	a.flows[repo] = append(a.flows[repo], held)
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

// Dispatches is every dispatch the fake received, in order.
func (a *Actions) Dispatches() []Dispatch {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.dispatches)
}

func (a *Actions) workflowRoutes(m *seam.Mux) {
	route := "/repos/{owner}/{repo}/actions/workflows"
	one := route + "/{workflow_id}"
	m.HandleFunc("GET "+route, authed(a.listWorkflows))
	m.HandleFunc("GET "+one, authed(a.withWorkflow(func(w http.ResponseWriter, r *http.Request, wf *Workflow) {
		send(w, a.f.workflowRecord(repoOf(r), wf))
	})))
	for verb, state := range map[string]string{"enable": "active", "disable": "disabled_manually"} {
		m.HandleFunc("PUT "+one+"/"+verb, authed(a.withWorkflow(func(w http.ResponseWriter, _ *http.Request, wf *Workflow) {
			wf.State = state
			w.WriteHeader(http.StatusNoContent)
		})))
	}
	m.HandleFunc("POST "+one+"/dispatches", authed(a.withWorkflow(a.dispatch)))
	m.HandleFunc("GET "+one+"/timing", authed(a.withWorkflow(func(w http.ResponseWriter, _ *http.Request, wf *Workflow) {
		billable := map[string]any{}
		for system, ms := range wf.Billable {
			billable[system] = map[string]any{"total_ms": ms}
		}
		send(w, map[string]any{"billable": billable})
	})))
	m.HandleFunc("GET "+one+"/runs", authed(func(w http.ResponseWriter, r *http.Request) {
		var id int64
		a.withWorkflow(func(_ http.ResponseWriter, _ *http.Request, wf *Workflow) { id = wf.ID })(w, r)
		if id != 0 {
			a.sendRuns(w, r, func(run *WorkflowRun) bool { return run.WorkflowID == id })
		}
	}))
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

// dispatch answers 204, or on github.com 200 with the run where the body
// asks for its details, as GitHub documents the two answers.
func (a *Actions) dispatch(w http.ResponseWriter, r *http.Request, wf *Workflow) {
	var body struct {
		Inputs  map[string]any `json:"inputs"`
		Ref     string         `json:"ref"`
		Details bool           `json:"return_run_details"`
	}
	if json.NewDecoder(r.Body).Decode(&body) != nil || body.Ref == "" {
		raw(w, http.StatusUnprocessableEntity, errorBody(http.StatusUnprocessableEntity))
		return
	}
	d := Dispatch{Inputs: body.Inputs, Ref: body.Ref, WorkflowID: wf.ID}
	if !body.Details || a.f.product != forgeapi.ProductGitHubCom {
		a.dispatches = append(a.dispatches, d)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	a.runID++
	d.RunID = 9000 + a.runID
	a.dispatches = append(a.dispatches, d)
	run := "/" + repoOf(r) + "/actions/runs/" + strconv.FormatInt(d.RunID, 10)
	send(w, map[string]any{"workflow_run_id": d.RunID, "run_url": a.f.APIURL() + "/repos" + run, keyWebURL: a.f.web + run})
}
