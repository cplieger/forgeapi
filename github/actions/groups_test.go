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

func TestARunnerGroupDecodesTheDocumentedGroup(t *testing.T) {
	c, f := dotCom(t)
	f.Answer("GET "+groupsRoute, http.StatusOK, nil, `{"total_count":1,"runner_groups":[`+documentedGroup+`]}`)
	page, err := actions.ListRunnerGroups(t.Context(), c, "octo-org")
	want := []actions.RunnerGroup{{
		ID: 2, Name: "octo-runner-group", Visibility: actions.VisibilitySelected, AllowsPublicRepos: true,
		NetworkConfigurationID: "EC486D5D793175D7E3B29C27318D5C1AAE49A7833FC85F2E82C3D2C54AC7D3BA",
		HostedRunnersURL:       "https://api.github.com/orgs/octo-org/actions/runner_groups/2/hosted-runners",
		RestrictedToWorkflows:  true, SelectedWorkflows: []string{deployFlow},
	}}
	if err != nil || mustJSON(t, page.Items) != mustJSON(t, want) {
		t.Errorf("ListRunnerGroups = (%+v, %v), want %+v", page.Items, err, want)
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

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestTheRunnerGroupFunctionsRefuseAnInputTheyCannotSend(t *testing.T) {
	c, f := dotCom(t)
	for name, call := range map[string]func() error{
		"no_org": func() error { _, err := actions.ListRunnerGroups(t.Context(), c, ""); return err },
		"no_id": func() error {
			_, err := actions.ListRunnerGroupRepos(t.Context(), c, "octo-org", 0)
			return err
		},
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

func TestARunnerGroupsRepositoriesAreListed(t *testing.T) {
	c, f := dotCom(t, forgeapi.WithMutationInterval(0))
	octocat := forgeapi.Owner{ForgeID: 1, Login: "octocat", Kind: forgeapi.OwnerUser}
	f.AddRepo(&githubtest.Repo{ID: 1296270, Name: "Spoon-Knife", Owner: octocat})
	f.Actions.AddRunnerGroup("octo-org", &githubtest.RunnerGroup{ID: 2, Name: "octo-runner-group", Visibility: "selected", RepoIDs: []int64{1296270, 1296269}})
	all, err := forgeapi.ListAll(t.Context(), func(ctx context.Context, opts ...forgeapi.ListOption) (forgeapi.Page[forgeapi.Repository], error) {
		return actions.ListRunnerGroupRepos(ctx, c, "octo-org", 2, opts...)
	}, func(r forgeapi.Repository) int64 { return r.ForgeID }, forgeapi.WithPageBound(1))
	if err != nil || len(all) != 2 || all[0].Ref.Selector != "octocat/Hello-World" || all[1].ForgeID != 1296270 {
		t.Errorf("ListAll = (%+v, %v), want both repositories", all, err)
	}
}
