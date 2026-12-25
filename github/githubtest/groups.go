package githubtest

import (
	"net/http"
	"slices"
	"strconv"

	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// RunnerGroup is one runner group of an organization an [Actions] serves
// (https://docs.github.com/en/rest/actions/self-hosted-runner-groups). Its
// runners are the organization's runners whose GroupID names it.
type RunnerGroup struct {
	Name string
	// Visibility is "all", "selected" or "private".
	Visibility string
	// NetworkConfigurationID is "" answered as no member.
	NetworkConfigurationID string
	// HostedRunnersURL is "" answered as no member, as GHES answers.
	HostedRunnersURL             string
	SelectedWorkflows            []string
	RepoIDs                      []int64
	ID                           int64
	Default                      bool
	Inherited                    bool
	AllowsPublicRepos            bool
	InheritedAllowsPublicRepos   bool
	RestrictedToWorkflows        bool
	WorkflowRestrictionsReadOnly bool
}

const (
	valueAll      = "all"
	valueSelected = "selected"
	valuePrivate  = "private"
)

// AddRunnerGroup adds a copy of g to organization org. An organization no
// group was ever added to answers its runner group routes 404, as GitHub
// answers a token that cannot see it.
func (a *Actions) AddRunnerGroup(org string, g *RunnerGroup) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.groups == nil {
		a.groups = map[string][]RunnerGroup{}
	}
	a.groups[org] = append(a.groups[org], cloneGroup(g))
}

// RunnerGroup is group id of org as the fake holds it now, false where it
// holds none.
func (a *Actions) RunnerGroup(org string, id int64) (RunnerGroup, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if i := a.groupAt(org, id); i >= 0 {
		return cloneGroup(&a.groups[org][i]), true
	}
	return RunnerGroup{}, false
}

func cloneGroup(g *RunnerGroup) RunnerGroup {
	held := *g
	held.SelectedWorkflows, held.RepoIDs = slices.Clone(g.SelectedWorkflows), slices.Clone(g.RepoIDs)
	return held
}

func (a *Actions) groupAt(org string, id int64) int {
	return slices.IndexFunc(a.groups[org], func(g RunnerGroup) bool { return g.ID == id })
}

func (a *Actions) groupRoutes(m *seam.Mux) {
	groups := "/orgs/{org}/actions/runner-groups"
	group := groups + "/{runner_group_id}"
	m.HandleFunc("GET "+groups, authed(a.listGroups))
	m.HandleFunc("GET "+group+"/repositories", authed(a.groupRepos))
}

func groupRecord(g *RunnerGroup) map[string]any {
	rec := map[string]any{
		keyID: g.ID, keyName: g.Name, keyVisibility: g.Visibility, keyDefault: g.Default, "inherited": g.Inherited,
		"allows_public_repositories": g.AllowsPublicRepos, "inherited_allows_public_repositories": g.InheritedAllowsPublicRepos,
		"restricted_to_workflows": g.RestrictedToWorkflows, "workflow_restrictions_read_only": g.WorkflowRestrictionsReadOnly,
		"selected_workflows": append([]string{}, g.SelectedWorkflows...),
	}
	if g.NetworkConfigurationID != "" {
		rec["network_configuration_id"] = g.NetworkConfigurationID
	}
	if g.HostedRunnersURL != "" {
		rec["hosted_runners_url"] = g.HostedRunnersURL
	}
	return rec
}

func (a *Actions) listGroups(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	held, ok := a.groups[r.PathValue("org")]
	rows := make([]map[string]any, 0, len(held))
	for i := range held {
		rows = append(rows, groupRecord(&held[i]))
	}
	a.mu.Unlock()
	if !ok {
		raw(w, http.StatusNotFound, notFoundBody)
		return
	}
	send(w, map[string]any{keyTotal: len(rows), "runner_groups": append([]map[string]any{}, paged(w, r, rows)...)})
}

// withGroup runs do on the group the route names under the lock, answering
// 404 where the fake holds none.
func (a *Actions) withGroup(do func(http.ResponseWriter, *http.Request, *RunnerGroup)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("runner_group_id"), 10, 64)
		org := r.PathValue("org")
		a.mu.Lock()
		defer a.mu.Unlock()
		i := a.groupAt(org, id)
		if err != nil || i < 0 {
			raw(w, http.StatusNotFound, notFoundBody)
			return
		}
		do(w, r, &a.groups[org][i])
	}
}

func (a *Actions) groupRepos(w http.ResponseWriter, r *http.Request) {
	var repoIDs []int64
	found := false
	a.withGroup(func(_ http.ResponseWriter, _ *http.Request, g *RunnerGroup) {
		repoIDs, found = slices.Clone(g.RepoIDs), true
	})(w, r)
	if found {
		a.f.sendRepos(w, r, repoIDs)
	}
}

// sendRepos answers the repository list of the held repositories repoIDs
// names, in the order the fake holds them.
func (f *Fake) sendRepos(w http.ResponseWriter, r *http.Request, repoIDs []int64) {
	f.mu.Lock()
	var rows []map[string]any
	for i := range f.repos {
		if slices.Contains(repoIDs, f.repos[i].ID) {
			rows = append(rows, f.repoRecord(&f.repos[i], true))
		}
	}
	f.mu.Unlock()
	send(w, map[string]any{keyTotal: len(rows), keyRepositories: append([]map[string]any{}, paged(w, r, rows)...)})
}
