package actions_test

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/actions"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
)

const (
	groupsRoute = "/orgs/octo-org/actions/runner-groups"
	groupRoute  = groupsRoute + "/2"
	deployFlow  = "octo-org/octo-repo/.github/workflows/deploy.yaml@refs/heads/main"
)

// documentedGroup is GitHub's "Get a self-hosted runner group for an
// organization" example
// (https://docs.github.com/en/rest/actions/self-hosted-runner-groups#get-a-self-hosted-runner-group-for-an-organization).
const documentedGroup = `{"id":2,"name":"octo-runner-group","visibility":"selected","default":false,` +
	`"selected_repositories_url":"https://api.github.com/orgs/octo-org/actions/runner_groups/2/repositories",` +
	`"runners_url":"https://api.github.com/orgs/octo-org/actions/runner_groups/2/runners",` +
	`"hosted_runners_url":"https://api.github.com/orgs/octo-org/actions/runner_groups/2/hosted-runners",` +
	`"network_configuration_id":"EC486D5D793175D7E3B29C27318D5C1AAE49A7833FC85F2E82C3D2C54AC7D3BA",` +
	`"inherited":false,"allows_public_repositories":true,"restricted_to_workflows":true,` +
	`"selected_workflows":["octo-org/octo-repo/.github/workflows/deploy.yaml@refs/heads/main"],"workflow_restrictions_read_only":false}`

// documentedGroups is GitHub's "List self-hosted runner groups for an
// organization" example.
const documentedGroups = `{"total_count":3,"runner_groups":[` +
	`{"id":1,"name":"Default","visibility":"all","default":true,"runners_url":"https://api.github.com/orgs/octo-org/actions/runner_groups/1/runners","inherited":false,"allows_public_repositories":true,"restricted_to_workflows":false,"selected_workflows":[],"workflow_restrictions_read_only":false},` +
	`{"id":2,"name":"octo-runner-group","visibility":"selected","default":false,"selected_repositories_url":"https://api.github.com/orgs/octo-org/actions/runner_groups/2/repositories","runners_url":"https://api.github.com/orgs/octo-org/actions/runner_groups/2/runners","inherited":true,"allows_public_repositories":true,"restricted_to_workflows":true,"selected_workflows":["octo-org/octo-repo/.github/workflows/deploy.yaml@refs/heads/main"],"workflow_restrictions_read_only":true},` +
	`{"id":3,"name":"expensive-hardware","visibility":"private","default":false,"runners_url":"https://api.github.com/orgs/octo-org/actions/runner_groups/3/runners","inherited":false,"allows_public_repositories":true,"restricted_to_workflows":false,"selected_workflows":["octo-org/octo-repo/.github/workflows/deploy.yaml@refs/heads/main"],"workflow_restrictions_read_only":false}]}`

func TestReadRunnerGroupDecodesTheDocumentedGroup(t *testing.T) {
	c, f := dotCom(t)
	f.Answer("GET "+groupRoute, http.StatusOK, nil, documentedGroup)
	got, err := actions.ReadRunnerGroup(t.Context(), c, "octo-org", 2)
	want := actions.RunnerGroup{
		ID: 2, Name: "octo-runner-group", Visibility: actions.VisibilitySelected, AllowsPublicRepos: true,
		NetworkConfigurationID: "EC486D5D793175D7E3B29C27318D5C1AAE49A7833FC85F2E82C3D2C54AC7D3BA",
		HostedRunnersURL:       "https://api.github.com/orgs/octo-org/actions/runner_groups/2/hosted-runners",
		RestrictedToWorkflows:  true, SelectedWorkflows: []string{deployFlow},
	}
	if err != nil || mustJSON(t, got) != mustJSON(t, want) {
		t.Errorf("ReadRunnerGroup = (%+v, %v), want %+v", got, err, want)
	}
}

func TestListRunnerGroupsAnswersTheDocumentedPage(t *testing.T) {
	c, f := dotCom(t)
	f.Answer("GET "+groupsRoute, http.StatusOK, nil, documentedGroups)
	page, err := actions.ListRunnerGroups(t.Context(), c, "octo-org")
	if err != nil || len(page.Items) != 3 || page.Total == nil || *page.Total != 3 {
		t.Fatalf("ListRunnerGroups = (%+v, %v), want the three documented groups", page, err)
	}
	g := page.Items
	if !g[0].Default || g[0].Visibility != actions.VisibilityAll || g[1].Visibility != actions.VisibilitySelected ||
		g[2].Visibility != actions.VisibilityPrivate || !g[1].Inherited || !g[1].WorkflowRestrictionsReadOnly ||
		g[2].WorkflowRestrictionsReadOnly || !g[1].RestrictedToWorkflows || len(g[0].SelectedWorkflows) != 0 {
		t.Errorf("groups = %+v, want the documented members", g)
	}
}

func TestARunnerGroupVisibilityOutsideTheTableIsCounted(t *testing.T) {
	var u unknowns
	c, f := dotCom(t, forgeapi.WithCounters(u.counters()))
	f.Actions.AddRunnerGroup("octo-org", &githubtest.RunnerGroup{ID: 1, Name: "Default", Visibility: "brand_new", Default: true})
	all, err := forgeapi.ListAll(t.Context(), func(ctx context.Context, opts ...forgeapi.ListOption) (forgeapi.Page[actions.RunnerGroup], error) {
		return actions.ListRunnerGroups(ctx, c, "octo-org", opts...)
	}, func(g actions.RunnerGroup) int64 { return g.ID })
	if err != nil || len(all) != 1 || all[0].Visibility != actions.VisibilityUnknown {
		t.Errorf("ListAll = (%+v, %v), want one group of unknown visibility", all, err)
	}
	if got := u.seen(); !slices.Equal(got, []string{"runner group visibility (rest)"}) {
		t.Errorf("counted %q, want the visibility once", got)
	}
}

// body is the JSON body of the last request route received.
func body(t *testing.T, f *githubtest.Fake, route string) map[string]any {
	t.Helper()
	var got map[string]any
	for _, r := range f.Requests() {
		if r.Route == route {
			got = nil
			if err := json.Unmarshal([]byte(r.Body), &got); err != nil {
				t.Fatalf("%s body %q: %v", route, r.Body, err)
			}
		}
	}
	return got
}

func TestCreateRunnerGroupSendsEveryMemberOfItsBody(t *testing.T) {
	c, f := dotCom(t)
	f.Actions.AddRunnerGroup("octo-org", &githubtest.RunnerGroup{ID: 1, Name: "Default", Visibility: "all", Default: true})
	f.Actions.AddRunner("octo-org", &githubtest.Runner{ID: 23, Name: "MBP", OS: "macos", Status: "online", GroupID: 1})
	got, err := actions.CreateRunnerGroup(t.Context(), c, "octo-org", &actions.NewRunnerGroup{
		Name: "octo-runner-group", Visibility: actions.VisibilitySelected, RepoIDs: []int64{1296269}, RunnerIDs: []int64{23},
		AllowsPublicRepos: true, RestrictedToWorkflows: true, SelectedWorkflows: []string{deployFlow},
		NetworkConfigurationID: "EC486D5D793175D7E3B29C27318D5C1AAE49A7833FC85F2E82C3D2C54AC7D3BA",
	})
	if err != nil || got.ID != 2 || got.Name != "octo-runner-group" || got.Visibility != actions.VisibilitySelected ||
		!got.RestrictedToWorkflows || got.NetworkConfigurationID == "" {
		t.Errorf("CreateRunnerGroup = (%+v, %v), want the group GitHub created", got, err)
	}
	sent := body(t, f, "POST "+groupsRoute)
	want := map[string]any{
		"name": "octo-runner-group", "visibility": "selected", "selected_repository_ids": []any{1296269.0},
		"runners": []any{23.0}, "allows_public_repositories": true, "restricted_to_workflows": true,
		"selected_workflows":       []any{deployFlow},
		"network_configuration_id": "EC486D5D793175D7E3B29C27318D5C1AAE49A7833FC85F2E82C3D2C54AC7D3BA",
	}
	if j, w := mustJSON(t, sent), mustJSON(t, want); j != w {
		t.Errorf("sent %s, want %s", j, w)
	}
	if r, _ := f.Actions.Runner("octo-org", 23); r.GroupID != 2 {
		t.Errorf("runner 23 in group %d, want the new group 2", r.GroupID)
	}
}

func TestCreateRunnerGroupSendsEmptyListsAsEmptyArrays(t *testing.T) {
	c, f := dotCom(t)
	f.Actions.AddRunnerGroup("octo-org", &githubtest.RunnerGroup{ID: 1, Name: "Default", Visibility: "all", Default: true})
	if _, err := actions.CreateRunnerGroup(t.Context(), c, "octo-org", &actions.NewRunnerGroup{Name: "ci", Visibility: actions.VisibilityPrivate}); err != nil {
		t.Fatalf("CreateRunnerGroup = %v, want nil", err)
	}
	sent := body(t, f, "POST "+groupsRoute)
	if _, network := sent["network_configuration_id"]; network {
		t.Errorf("sent %v, want no network configuration member", sent)
	}
	for _, key := range []string{"selected_repository_ids", "runners", "selected_workflows"} {
		if list, ok := sent[key].([]any); !ok || len(list) != 0 {
			t.Errorf("sent %s = %#v, want []", key, sent[key])
		}
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestUpdateRunnerGroupSendsTheNameAndOnlyWhatChanges(t *testing.T) {
	c, f := dotCom(t, forgeapi.WithMutationInterval(0))
	f.Actions.AddRunnerGroup("octo-org", &githubtest.RunnerGroup{
		ID: 2, Name: "octo-runner-group", Visibility: "selected", NetworkConfigurationID: "EC48", RestrictedToWorkflows: true,
		SelectedWorkflows: []string{deployFlow},
	})
	private, open, cleared := actions.VisibilityPrivate, false, ""
	got, err := actions.UpdateRunnerGroup(t.Context(), c, "octo-org", 2, &actions.RunnerGroupChange{
		Name: "renamed", Visibility: &private, RestrictedToWorkflows: &open, NetworkConfigurationID: &cleared,
	})
	if err != nil || got.Name != "renamed" || got.Visibility != actions.VisibilityPrivate || got.RestrictedToWorkflows ||
		got.NetworkConfigurationID != "" || !slices.Equal(got.SelectedWorkflows, []string{deployFlow}) {
		t.Errorf("UpdateRunnerGroup = (%+v, %v), want the changed group", got, err)
	}
	want := `{"name":"renamed","network_configuration_id":null,"restricted_to_workflows":false,"visibility":"private"}`
	if sent := mustJSON(t, body(t, f, "PATCH "+groupRoute)); sent != want {
		t.Errorf("sent %s, want %s", sent, want)
	}
	if _, err := actions.UpdateRunnerGroup(t.Context(), c, "octo-org", 2, &actions.RunnerGroupChange{
		Name: "renamed", SelectedWorkflows: &[]string{},
	}); err != nil {
		t.Fatalf("UpdateRunnerGroup = %v, want nil", err)
	}
	if sent := mustJSON(t, body(t, f, "PATCH "+groupRoute)); sent != `{"name":"renamed","selected_workflows":[]}` {
		t.Errorf("sent %s, want the name and an empty workflow list", sent)
	}
}

func TestTheRunnerGroupFunctionsRefuseAnInputTheyCannotSend(t *testing.T) {
	c, f := dotCom(t)
	unknown, outOfRange := actions.VisibilityUnknown, actions.Visibility(7)
	for name, call := range map[string]func() error{
		"no_org": func() error { _, err := actions.ListRunnerGroups(t.Context(), c, ""); return err },
		"no_id":  func() error { _, err := actions.ReadRunnerGroup(t.Context(), c, "octo-org", 0); return err },
		"no_name": func() error {
			_, err := actions.CreateRunnerGroup(t.Context(), c, "octo-org", &actions.NewRunnerGroup{Visibility: actions.VisibilityAll})
			return err
		},
		"no_visibility": func() error {
			_, err := actions.CreateRunnerGroup(t.Context(), c, "octo-org", &actions.NewRunnerGroup{Name: "ci"})
			return err
		},
		"visibility_out_of_range": func() error {
			_, err := actions.CreateRunnerGroup(t.Context(), c, "octo-org", &actions.NewRunnerGroup{Name: "ci", Visibility: outOfRange})
			return err
		},
		"no_group": func() error { _, err := actions.CreateRunnerGroup(t.Context(), c, "octo-org", nil); return err },
		"no_change": func() error {
			_, err := actions.UpdateRunnerGroup(t.Context(), c, "octo-org", 2, nil)
			return err
		},
		"change_visibility_out_of_range": func() error {
			_, err := actions.UpdateRunnerGroup(t.Context(), c, "octo-org", 2, &actions.RunnerGroupChange{Name: "ci", Visibility: &outOfRange})
			return err
		},
		"bad_repo_id": func() error {
			_, err := actions.CreateRunnerGroup(t.Context(), c, "octo-org", &actions.NewRunnerGroup{Name: "ci", Visibility: actions.VisibilityAll, RepoIDs: []int64{-1}})
			return err
		},
		"bad_runner_id": func() error {
			_, err := actions.CreateRunnerGroup(t.Context(), c, "octo-org", &actions.NewRunnerGroup{Name: "ci", Visibility: actions.VisibilityAll, RunnerIDs: []int64{0}})
			return err
		},
		"change_no_name": func() error {
			_, err := actions.UpdateRunnerGroup(t.Context(), c, "octo-org", 2, &actions.RunnerGroupChange{})
			return err
		},
		"change_unknown_visibility": func() error {
			_, err := actions.UpdateRunnerGroup(t.Context(), c, "octo-org", 2, &actions.RunnerGroupChange{Name: "ci", Visibility: &unknown})
			return err
		},
		"set_repos_bad_id": func() error { return actions.SetRunnerGroupRepos(t.Context(), c, "octo-org", 2, []int64{0}) },
		"add_runner_bad_id": func() error {
			return actions.AddRunnerGroupRunner(t.Context(), c, "octo-org", actions.GroupRunner{Group: 2})
		},
		"delete_no_org": func() error { return actions.DeleteRunnerGroup(t.Context(), c, "", 2) },
	} {
		t.Run(name, func(t *testing.T) {
			if e := asError(t, call()); e.Code != forgeapi.CodeRequestInvalid {
				t.Errorf("code = %q, want %q", e.Code, forgeapi.CodeRequestInvalid)
			}
		})
	}
	if got := f.Requests(); len(got) != 0 {
		t.Errorf("sent %v, want nothing", got)
	}
}

func TestDeleteRunnerGroupReadsAGroupAlreadyDeletedAsDeleted(t *testing.T) {
	c, f := dotCom(t, forgeapi.WithMutationInterval(0))
	f.Actions.AddRunnerGroup("octo-org", &githubtest.RunnerGroup{ID: 1, Name: "Default", Visibility: "all", Default: true})
	f.Actions.AddRunnerGroup("octo-org", &githubtest.RunnerGroup{ID: 2, Name: "octo-runner-group", Visibility: "all"})
	f.Actions.AddRunner("octo-org", &githubtest.Runner{ID: 23, Name: "MBP", GroupID: 2})
	for range 2 {
		if err := actions.DeleteRunnerGroup(t.Context(), c, "octo-org", 2); err != nil {
			t.Errorf("DeleteRunnerGroup = %v, want nil", err)
		}
	}
	if _, held := f.Actions.RunnerGroup("octo-org", 2); held || f.Sent("DELETE "+groupRoute) != 2 {
		t.Errorf("group held %t after %d deletes, want deleted", held, f.Sent("DELETE "+groupRoute))
	}
	if r, _ := f.Actions.Runner("octo-org", 23); r.GroupID != 1 {
		t.Errorf("runner 23 in group %d, want the default group 1", r.GroupID)
	}
}

func TestARunnerGroupsRepositoriesAreReadAndSetWhole(t *testing.T) {
	c, f := dotCom(t, forgeapi.WithMutationInterval(0))
	octocat := forgeapi.Owner{ForgeID: 1, Login: "octocat", Kind: forgeapi.OwnerUser}
	f.AddRepo(&githubtest.Repo{ID: 1296269, Name: "Hello-World", Owner: octocat})
	f.AddRepo(&githubtest.Repo{ID: 1296270, Name: "Spoon-Knife", Owner: octocat})
	f.Actions.AddRunnerGroup("octo-org", &githubtest.RunnerGroup{ID: 2, Name: "octo-runner-group", Visibility: "selected"})
	if err := actions.SetRunnerGroupRepos(t.Context(), c, "octo-org", 2, []int64{1296270, 1296269}); err != nil {
		t.Fatalf("SetRunnerGroupRepos = %v, want nil", err)
	}
	all, err := forgeapi.ListAll(t.Context(), func(ctx context.Context, opts ...forgeapi.ListOption) (forgeapi.Page[forgeapi.Repository], error) {
		return actions.ListRunnerGroupRepos(ctx, c, "octo-org", 2, opts...)
	}, func(r forgeapi.Repository) int64 { return r.ForgeID }, forgeapi.WithPageBound(1))
	if err != nil || len(all) != 2 || all[0].Ref.Selector != "octocat/Hello-World" || all[1].ForgeID != 1296270 {
		t.Errorf("ListAll = (%+v, %v), want both repositories", all, err)
	}
	if err := actions.SetRunnerGroupRepos(t.Context(), c, "octo-org", 2, nil); err != nil {
		t.Fatalf("SetRunnerGroupRepos(nil) = %v, want nil", err)
	}
	if sent := mustJSON(t, body(t, f, "PUT "+groupRoute+"/repositories")); sent != `{"selected_repository_ids":[]}` {
		t.Errorf("sent %s, want an empty set", sent)
	}
	if g, _ := f.Actions.RunnerGroup("octo-org", 2); len(g.RepoIDs) != 0 {
		t.Errorf("group holds %v, want no repository", g.RepoIDs)
	}
}

func TestARunnerGroupsRunnersAreReadSetAddedAndRemoved(t *testing.T) {
	c, f := dotCom(t, forgeapi.WithMutationInterval(0))
	f.Actions.AddRunnerGroup("octo-org", &githubtest.RunnerGroup{ID: 1, Name: "Default", Visibility: "all", Default: true})
	f.Actions.AddRunnerGroup("octo-org", &githubtest.RunnerGroup{ID: 2, Name: "octo-runner-group", Visibility: "all"})
	for _, id := range []int64{23, 24, 25} {
		f.Actions.AddRunner("octo-org", &githubtest.Runner{ID: id, Name: "runner", OS: "linux", Status: "online", GroupID: 1})
	}
	members := func() []int64 {
		t.Helper()
		all, err := forgeapi.ListAll(t.Context(), func(ctx context.Context, opts ...forgeapi.ListOption) (forgeapi.Page[actions.Runner], error) {
			return actions.ListRunnerGroupRunners(ctx, c, "octo-org", 2, opts...)
		}, func(r actions.Runner) int64 { return r.ID })
		if err != nil {
			t.Fatalf("ListAll = %v", err)
		}
		var out []int64
		for _, r := range all {
			out = append(out, r.ID)
		}
		return out
	}
	if err := actions.SetRunnerGroupRunners(t.Context(), c, "octo-org", 2, []int64{23, 24}); err != nil {
		t.Fatalf("SetRunnerGroupRunners = %v", err)
	}
	if got := members(); !slices.Equal(got, []int64{23, 24}) {
		t.Errorf("after set, group holds %v, want [23 24]", got)
	}
	if err := actions.AddRunnerGroupRunner(t.Context(), c, "octo-org", actions.GroupRunner{Group: 2, Runner: 25}); err != nil {
		t.Fatalf("AddRunnerGroupRunner = %v", err)
	}
	if err := actions.RemoveRunnerGroupRunner(t.Context(), c, "octo-org", actions.GroupRunner{Group: 2, Runner: 23}); err != nil {
		t.Fatalf("RemoveRunnerGroupRunner = %v", err)
	}
	if got := members(); !slices.Equal(got, []int64{24, 25}) {
		t.Errorf("after add and remove, group holds %v, want [24 25]", got)
	}
	if sent := mustJSON(t, body(t, f, "PUT "+groupRoute+"/runners")); sent != `{"runners":[23,24]}` {
		t.Errorf("sent %s, want the whole set", sent)
	}
	if f.Sent("PUT "+groupRoute+"/runners/25") != 1 || f.Sent("DELETE "+groupRoute+"/runners/23") != 1 {
		t.Errorf("sent %v, want one add and one remove", f.Requests())
	}
}
