package githubtest

import (
	"encoding/json"
	"net/http"
	"slices"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// Variable is one Actions variable an [Actions] serves
// (https://docs.github.com/en/rest/actions/variables).
type Variable struct {
	CreatedAt time.Time
	UpdatedAt time.Time
	// Name is held upper case, as GitHub holds it.
	Name  string
	Value string
	// Visibility is an organization variable's "all", "private" or
	// "selected", "" on any other.
	Visibility string
	// RepoIDs are the repositories a selected organization variable is
	// visible to.
	RepoIDs []int64
}

// variablesPerPage is the most variables a list page serves: "max 30"
// (https://docs.github.com/en/rest/actions/variables#list-repository-variables).
const variablesPerPage = 30

// EnvScope is the scope key of environment env of repository repo,
// "owner/name", for [Actions.SetVariable] and [Actions.Variable].
func EnvScope(repo, env string) string { return repo + "/" + env }

// SetVariable holds a copy of v in scope: "owner/name" for a repository,
// an organization's login, or [EnvScope] for an environment. A scope no
// variable was ever set in still answers its routes.
func (a *Actions) SetVariable(scope string, v *Variable) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.putVariable(scope, v)
}

// putVariable holds v in scope, replacing one of its name; the caller holds
// the lock.
func (a *Actions) putVariable(scope string, v *Variable) {
	if a.vars == nil {
		a.vars = map[string][]Variable{}
	}
	held := *v
	held.Name, held.RepoIDs = upper(v.Name), slices.Clone(v.RepoIDs)
	if i := a.variableAt(scope, held.Name); i >= 0 {
		a.vars[scope][i] = held
		return
	}
	a.vars[scope] = append(a.vars[scope], held)
}

// Variable is variable name of scope as the fake holds it now, false where
// it holds none.
func (a *Actions) Variable(scope, name string) (Variable, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if i := a.variableAt(scope, name); i >= 0 {
		v := a.vars[scope][i]
		v.RepoIDs = slices.Clone(v.RepoIDs)
		return v, true
	}
	return Variable{}, false
}

func (a *Actions) variableAt(scope, name string) int {
	held := upper(name)
	return slices.IndexFunc(a.vars[scope], func(v Variable) bool { return v.Name == held })
}

// variableScope is the scope a variable route names.
func variableScope(r *http.Request) string {
	if env := r.PathValue("environment_name"); env != "" {
		return EnvScope(repoOf(r), env)
	}
	return scopeOf(r)
}

func (a *Actions) variableRoutes(m *seam.Mux) {
	for _, route := range []string{
		"/repos/{owner}/{repo}/actions/variables", "/orgs/{org}/actions/variables",
		"/repos/{owner}/{repo}/environments/{environment_name}/variables",
	} {
		m.HandleFunc("GET "+route, authed(a.listVariables))
		m.HandleFunc("POST "+route, authed(a.createVariable))
		m.HandleFunc("GET "+route+"/{name}", authed(a.withVariable(func(w http.ResponseWriter, _ *http.Request, v *Variable) {
			send(w, variableRecord(v))
		})))
		m.HandleFunc("PATCH "+route+"/{name}", authed(a.withVariable(a.updateVariable)))
		m.HandleFunc("DELETE "+route+"/{name}", authed(a.deleteVariable))
	}
	repos := "/orgs/{org}/actions/variables/{name}/repositories"
	m.HandleFunc("GET "+repos, authed(func(w http.ResponseWriter, r *http.Request) {
		var repoIDs []int64
		found := false
		a.withVariable(func(w http.ResponseWriter, _ *http.Request, v *Variable) {
			if v.Visibility != valueSelected {
				raw(w, http.StatusConflict, errorBody(http.StatusConflict))
				return
			}
			repoIDs, found = slices.Clone(v.RepoIDs), true
		})(w, r)
		if found {
			a.f.sendRepos(w, r, repoIDs)
		}
	}))
	m.HandleFunc("PUT "+repos, authed(a.withVariable(func(w http.ResponseWriter, r *http.Request, v *Variable) {
		if v.Visibility != valueSelected {
			raw(w, http.StatusConflict, errorBody(http.StatusConflict))
			return
		}
		if set, ok := idSet(w, r, keyRepoIDs); ok {
			v.RepoIDs = set
			w.WriteHeader(http.StatusNoContent)
		}
	})))
}

func variableRecord(v *Variable) map[string]any {
	rec := map[string]any{
		keyName: v.Name, "value": v.Value,
		keyCreatedAt: stamp(v.CreatedAt), keyUpdatedAt: stamp(v.UpdatedAt),
	}
	if v.Visibility != "" {
		rec[keyVisibility] = v.Visibility
	}
	return rec
}

func (a *Actions) listVariables(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	held := a.vars[variableScope(r)]
	rows := make([]map[string]any, 0, len(held))
	for i := range held {
		rows = append(rows, variableRecord(&held[i]))
	}
	a.mu.Unlock()
	send(w, map[string]any{keyTotal: len(rows), "variables": append([]map[string]any{}, pagedUpTo(w, r, rows, variablesPerPage)...)})
}

// withVariable runs do on the variable the route names under the lock,
// answering 404 where the fake holds none.
func (a *Actions) withVariable(do func(http.ResponseWriter, *http.Request, *Variable)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		scope := variableScope(r)
		a.mu.Lock()
		defer a.mu.Unlock()
		i := a.variableAt(scope, r.PathValue(keyName))
		if i < 0 {
			raw(w, http.StatusNotFound, notFoundBody)
			return
		}
		do(w, r, &a.vars[scope][i])
	}
}

// variableBody is a variable write's body.
type variableBody struct {
	Name       *string  `json:"name"`
	Value      *string  `json:"value"`
	Visibility *string  `json:"visibility"`
	RepoIDs    *[]int64 `json:"selected_repository_ids"`
}

// createVariable answers 201, or 409 where the scope holds the name.
func (a *Actions) createVariable(w http.ResponseWriter, r *http.Request) {
	var body variableBody
	org := r.PathValue("org") != ""
	if json.NewDecoder(r.Body).Decode(&body) != nil || body.Name == nil || body.Value == nil || org != (body.Visibility != nil) {
		raw(w, http.StatusUnprocessableEntity, errorBody(http.StatusUnprocessableEntity))
		return
	}
	scope := variableScope(r)
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.variableAt(scope, *body.Name) >= 0 {
		raw(w, http.StatusConflict, errorBody(http.StatusConflict))
		return
	}
	now := time.Now().UTC()
	v := Variable{Name: *body.Name, Value: *body.Value, CreatedAt: now, UpdatedAt: now}
	body.apply(&v)
	a.putVariable(scope, &v)
	raw(w, http.StatusCreated, "{}")
}

func (*Actions) updateVariable(w http.ResponseWriter, r *http.Request, v *Variable) {
	var body variableBody
	if json.NewDecoder(r.Body).Decode(&body) != nil {
		raw(w, http.StatusUnprocessableEntity, errorBody(http.StatusUnprocessableEntity))
		return
	}
	if body.Name != nil {
		v.Name = upper(*body.Name)
	}
	if body.Value != nil {
		v.Value = *body.Value
	}
	body.apply(v)
	v.UpdatedAt = time.Now().UTC()
	w.WriteHeader(http.StatusNoContent)
}

// apply sets on v the organization members b names.
func (b *variableBody) apply(v *Variable) {
	if b.Visibility != nil {
		v.Visibility = *b.Visibility
	}
	if b.RepoIDs != nil {
		v.RepoIDs = slices.Clone(*b.RepoIDs)
	}
}

func (a *Actions) deleteVariable(w http.ResponseWriter, r *http.Request) {
	a.withVariable(func(w http.ResponseWriter, r *http.Request, _ *Variable) {
		scope := variableScope(r)
		i := a.variableAt(scope, r.PathValue(keyName))
		a.vars[scope] = slices.Delete(a.vars[scope], i, i+1)
		w.WriteHeader(http.StatusNoContent)
	})(w, r)
}

// upper is s with its ASCII letters upper case, GitHub's folding of a
// variable name; this package imports no strings, which its match test
// holds.
func upper(s string) string {
	b := []byte(s)
	for i, c := range b {
		if 'a' <= c && c <= 'z' {
			b[i] = c - 'a' + 'A'
		}
	}
	return string(b)
}
