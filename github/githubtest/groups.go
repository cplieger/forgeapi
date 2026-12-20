package githubtest

import (
	"encoding/json"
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

// policy is one organization's self-hosted runner policy.
type policy struct {
	enabled string
	repoIDs []int64
}

// inbound is the Actions inbound domains GET /meta answers.
type inbound struct{ full, wildcard []string }

const (
	keyRepoIDs    = "selected_repository_ids"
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

// SetSelfHostedPolicy sets organization org's self-hosted runner policy to
// enabled, "all", "selected" or "none", and its selected repositories to
// repoIDs. An organization never set answers the policy routes 404.
func (a *Actions) SetSelfHostedPolicy(org, enabled string, repoIDs ...int64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.policies == nil {
		a.policies = map[string]*policy{}
	}
	a.policies[org] = &policy{enabled: enabled, repoIDs: slices.Clone(repoIDs)}
}

// SelfHostedPolicy is organization org's policy and selected repositories
// as the fake holds them now, "" where it holds none.
func (a *Actions) SelfHostedPolicy(org string) (enabled string, repoIDs []int64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if p := a.policies[org]; p != nil {
		return p.enabled, slices.Clone(p.repoIDs)
	}
	return "", nil
}

// SetInboundDomains makes GET /meta answer domains.actions_inbound with
// full and wildcard, a nil list answered as no member; both nil answers no
// actions_inbound, as the fake does until this is called.
func (a *Actions) SetInboundDomains(full, wildcard []string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.inbound = nil
	if full != nil || wildcard != nil {
		a.inbound = &inbound{full: slices.Clone(full), wildcard: slices.Clone(wildcard)}
	}
}

func (a *Actions) inboundRecord() map[string]any {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.inbound == nil {
		return nil
	}
	rec := map[string]any{}
	if a.inbound.full != nil {
		rec["full_domains"] = a.inbound.full
	}
	if a.inbound.wildcard != nil {
		rec["wildcard_domains"] = a.inbound.wildcard
	}
	return rec
}

func (a *Actions) groupAt(org string, id int64) int {
	return slices.IndexFunc(a.groups[org], func(g RunnerGroup) bool { return g.ID == id })
}

func (a *Actions) groupRoutes(m *seam.Mux) {
	groups := "/orgs/{org}/actions/runner-groups"
	group := groups + "/{runner_group_id}"
	m.HandleFunc("GET "+groups, authed(a.listGroups))
	m.HandleFunc("POST "+groups, authed(a.createGroup))
	m.HandleFunc("GET "+group, authed(a.withGroup(func(w http.ResponseWriter, _ *http.Request, g *RunnerGroup) {
		send(w, groupRecord(g))
	})))
	m.HandleFunc("PATCH "+group, authed(a.updateGroup))
	m.HandleFunc("DELETE "+group, authed(a.deleteGroup))
	m.HandleFunc("GET "+group+"/repositories", authed(a.groupRepos))
	m.HandleFunc("PUT "+group+"/repositories", authed(a.withGroup(func(w http.ResponseWriter, r *http.Request, g *RunnerGroup) {
		if set, ok := idSet(w, r, keyRepoIDs); ok {
			g.RepoIDs = set
			w.WriteHeader(http.StatusNoContent)
		}
	})))
	m.HandleFunc("GET "+group+"/runners", authed(a.groupRunners))
	m.HandleFunc("PUT "+group+"/runners", authed(a.setGroupRunners))
	m.HandleFunc("PUT "+group+"/runners/{runner_id}", authed(a.moveRunner(true)))
	m.HandleFunc("DELETE "+group+"/runners/{runner_id}", authed(a.moveRunner(false)))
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

// groupBody is a create or update body, each member's presence kept.
type groupBody map[string]json.RawMessage

// decodeGroup is r's body, or false after answering 422 where it is no JSON
// object, names no name, or a member holds a value of the wrong shape.
func decodeGroup(w http.ResponseWriter, r *http.Request, g *RunnerGroup) (groupBody, bool) {
	var body groupBody
	ok := json.NewDecoder(r.Body).Decode(&body) == nil && body != nil
	if ok {
		ok = json.Unmarshal(body["name"], &g.Name) == nil && g.Name != ""
	}
	for key, into := range map[string]any{
		keyVisibility: &g.Visibility, "allows_public_repositories": &g.AllowsPublicRepos,
		"restricted_to_workflows": &g.RestrictedToWorkflows, "selected_workflows": &g.SelectedWorkflows,
		keyRepoIDs: &g.RepoIDs,
	} {
		if v, present := body[key]; ok && present {
			ok = json.Unmarshal(v, into) == nil
		}
	}
	if v, present := body["network_configuration_id"]; ok && present {
		var network *string
		ok = json.Unmarshal(v, &network) == nil
		g.NetworkConfigurationID = ""
		if network != nil {
			g.NetworkConfigurationID = *network
		}
	}
	if ok && !slices.Contains([]string{valueAll, valueSelected, valuePrivate}, g.Visibility) {
		ok = false
	}
	if !ok {
		raw(w, http.StatusUnprocessableEntity, errorBody(http.StatusUnprocessableEntity))
	}
	return body, ok
}

func (a *Actions) createGroup(w http.ResponseWriter, r *http.Request) {
	org := r.PathValue("org")
	g := RunnerGroup{Visibility: valueAll}
	body, ok := decodeGroup(w, r, &g)
	if !ok {
		return
	}
	var runners []int64
	if v, present := body["runners"]; present && json.Unmarshal(v, &runners) != nil {
		raw(w, http.StatusUnprocessableEntity, errorBody(http.StatusUnprocessableEntity))
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, held := a.groups[org]; !held {
		raw(w, http.StatusNotFound, notFoundBody)
		return
	}
	for i := range a.groups[org] {
		g.ID = max(g.ID, a.groups[org][i].ID)
	}
	g.ID++
	a.groups[org] = append(a.groups[org], g)
	for _, id := range runners {
		if i := a.runnerAt(org, id); i >= 0 {
			a.runners[org][i].GroupID = g.ID
		}
	}
	created, _ := json.Marshal(groupRecord(&g))
	raw(w, http.StatusCreated, string(created))
}

func (a *Actions) updateGroup(w http.ResponseWriter, r *http.Request) {
	a.withGroup(func(w http.ResponseWriter, r *http.Request, g *RunnerGroup) {
		changed := cloneGroup(g)
		if _, ok := decodeGroup(w, r, &changed); ok {
			*g = changed
			send(w, groupRecord(g))
		}
	})(w, r)
}

func (a *Actions) deleteGroup(w http.ResponseWriter, r *http.Request) {
	a.withGroup(func(w http.ResponseWriter, r *http.Request, g *RunnerGroup) {
		org, id := r.PathValue("org"), g.ID
		a.groups[org] = slices.DeleteFunc(a.groups[org], func(held RunnerGroup) bool { return held.ID == id })
		a.regroup(org, id, nil)
		w.WriteHeader(http.StatusNoContent)
	})(w, r)
}

// regroup moves every runner of org in group id that keep does not name to
// the organization's default group; the caller holds the lock.
func (a *Actions) regroup(org string, id int64, keep []int64) {
	fallback := int64(1)
	for i := range a.groups[org] {
		if a.groups[org][i].Default {
			fallback = a.groups[org][i].ID
		}
	}
	for i := range a.runners[org] {
		if x := &a.runners[org][i]; x.GroupID == id && !slices.Contains(keep, x.ID) {
			x.GroupID = fallback
		}
	}
}

// idSet is r's body's key as a list of ids, or false after answering 422
// where the body holds none.
func idSet(w http.ResponseWriter, r *http.Request, key string) ([]int64, bool) {
	var body map[string]*[]int64
	if json.NewDecoder(r.Body).Decode(&body) != nil || body[key] == nil {
		raw(w, http.StatusUnprocessableEntity, errorBody(http.StatusUnprocessableEntity))
		return nil, false
	}
	return *body[key], true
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

func (a *Actions) groupRunners(w http.ResponseWriter, r *http.Request) {
	a.withGroup(func(w http.ResponseWriter, r *http.Request, g *RunnerGroup) {
		var rows []map[string]any
		for i := range a.runners[r.PathValue("org")] {
			if x := &a.runners[r.PathValue("org")][i]; x.GroupID == g.ID {
				rows = append(rows, runnerRecord(x))
			}
		}
		send(w, map[string]any{keyTotal: len(rows), "runners": append([]map[string]any{}, paged(w, r, rows)...)})
	})(w, r)
}

func (a *Actions) setGroupRunners(w http.ResponseWriter, r *http.Request) {
	a.withGroup(func(w http.ResponseWriter, r *http.Request, g *RunnerGroup) {
		set, ok := idSet(w, r, "runners")
		if !ok {
			return
		}
		org := r.PathValue("org")
		a.regroup(org, g.ID, set)
		for _, id := range set {
			if i := a.runnerAt(org, id); i >= 0 {
				a.runners[org][i].GroupID = g.ID
			}
		}
		w.WriteHeader(http.StatusNoContent)
	})(w, r)
}

// moveRunner answers a single runner's move into the group, or out of it
// to the default group.
func (a *Actions) moveRunner(into bool) http.HandlerFunc {
	return a.withGroup(func(w http.ResponseWriter, r *http.Request, g *RunnerGroup) {
		org := r.PathValue("org")
		id, err := strconv.ParseInt(r.PathValue("runner_id"), 10, 64)
		i := a.runnerAt(org, id)
		if err != nil || i < 0 {
			raw(w, http.StatusNotFound, notFoundBody)
			return
		}
		if into {
			a.runners[org][i].GroupID = g.ID
		} else {
			others := slices.DeleteFunc(a.groupMembersLocked(org, g.ID), func(m int64) bool { return m == id })
			a.regroup(org, g.ID, others)
		}
		w.WriteHeader(http.StatusNoContent)
	})
}

// groupMembersLocked is the ids of org's runners in group id; the caller
// holds the lock.
func (a *Actions) groupMembersLocked(org string, id int64) []int64 {
	var out []int64
	for _, x := range a.runners[org] {
		if x.GroupID == id {
			out = append(out, x.ID)
		}
	}
	return out
}

func (a *Actions) policyRoutes(m *seam.Mux) {
	route := "/orgs/{org}/actions/permissions/self-hosted-runners"
	m.HandleFunc("GET "+route, authed(a.withPolicy(func(w http.ResponseWriter, r *http.Request, p *policy) {
		send(w, map[string]any{
			"enabled_repositories":      p.enabled,
			"selected_repositories_url": "https://api.github.com/orgs/" + r.PathValue("org") + "/actions/permissions/self-hosted-runners/repositories",
		})
	})))
	m.HandleFunc("PUT "+route, authed(a.withPolicy(func(w http.ResponseWriter, r *http.Request, p *policy) {
		var body struct {
			Enabled string `json:"enabled_repositories"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil || !slices.Contains([]string{valueAll, valueSelected, "none"}, body.Enabled) {
			raw(w, http.StatusUnprocessableEntity, errorBody(http.StatusUnprocessableEntity))
			return
		}
		p.enabled = body.Enabled
		w.WriteHeader(http.StatusNoContent)
	})))
	m.HandleFunc("GET "+route+"/repositories", authed(func(w http.ResponseWriter, r *http.Request) {
		var repoIDs []int64
		found := false
		a.withPolicy(func(_ http.ResponseWriter, _ *http.Request, p *policy) {
			repoIDs, found = slices.Clone(p.repoIDs), true
		})(w, r)
		if found {
			a.f.sendRepos(w, r, repoIDs)
		}
	}))
	m.HandleFunc("PUT "+route+"/repositories", authed(a.withPolicy(func(w http.ResponseWriter, r *http.Request, p *policy) {
		if set, ok := idSet(w, r, keyRepoIDs); ok {
			p.repoIDs = set
			w.WriteHeader(http.StatusNoContent)
		}
	})))
	m.HandleFunc("PUT "+route+"/repositories/{repository_id}", authed(a.policyRepo(true)))
	m.HandleFunc("DELETE "+route+"/repositories/{repository_id}", authed(a.policyRepo(false)))
}

// withPolicy runs do on the policy of the organization the route names
// under the lock, answering 404 where the fake holds none.
func (a *Actions) withPolicy(do func(http.ResponseWriter, *http.Request, *policy)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		defer a.mu.Unlock()
		p := a.policies[r.PathValue("org")]
		if p == nil {
			raw(w, http.StatusNotFound, notFoundBody)
			return
		}
		do(w, r, p)
	}
}

func (a *Actions) policyRepo(add bool) http.HandlerFunc {
	return a.withPolicy(func(w http.ResponseWriter, r *http.Request, p *policy) {
		id, err := strconv.ParseInt(r.PathValue("repository_id"), 10, 64)
		if err != nil {
			raw(w, http.StatusNotFound, notFoundBody)
			return
		}
		p.repoIDs = slices.DeleteFunc(p.repoIDs, func(held int64) bool { return held == id })
		if add {
			p.repoIDs = append(p.repoIDs, id)
		}
		w.WriteHeader(http.StatusNoContent)
	})
}
