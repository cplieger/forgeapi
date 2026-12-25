package actions_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/actions"
	"github.com/cplieger/forgeapi/v3/internal/leaktest"
)

// plantedToken is the clone token GitHub sends a caller with push access
// in a repository record's temp_clone_token, which no output may carry.
const plantedToken = "planted-clone-token"

func TestARepositorysCloneTokenReachesNoOutput(t *testing.T) {
	page := `{"total_count":1,"repositories":[{"id":3,"name":"c","full_name":"octo-org/c","temp_clone_token":"` + plantedToken + `",` +
		`"owner":{"login":"octo-org","id":7,"type":"Organization"}}]}`
	c, f := dotCom(t)
	scope := actions.OrgVariables("octo-org")
	for _, test := range []struct {
		list        func() (forgeapi.Page[forgeapi.Repository], error)
		name, route string
	}{
		{name: "runner_group", route: groupRoute + "/repositories", list: func() (forgeapi.Page[forgeapi.Repository], error) {
			return actions.ListRunnerGroupRepos(t.Context(), c, "octo-org", 2)
		}},
		{name: "self_hosted", route: "/orgs/octo-org/actions/permissions/self-hosted-runners/repositories", list: func() (forgeapi.Page[forgeapi.Repository], error) {
			return actions.ListSelfHostedRepos(t.Context(), c, "octo-org")
		}},
		{name: "variable", route: "/orgs/octo-org/actions/variables/USERNAME/repositories", list: func() (forgeapi.Page[forgeapi.Repository], error) {
			return actions.ListVariableRepos(t.Context(), c, &scope, "USERNAME")
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			f.Answer("GET "+test.route, http.StatusOK, nil, page)
			got, err := test.list()
			if err != nil || len(got.Items) != 1 || got.Items[0].ForgeID != 3 {
				t.Fatalf("Setup: the list = (%+v, %v), want repository 3", got, err)
			}
			value, _ := json.Marshal(got)
			if text := fmt.Sprintf("%+v", got) + string(value); leaktest.Leak(text, plantedToken) {
				t.Errorf("an output carries the clone token:\n%s", text)
			}
		})
	}
}
