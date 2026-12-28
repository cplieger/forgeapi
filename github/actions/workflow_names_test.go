package actions_test

import (
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/actions"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
)

// TestAWorkflowIsReadByAFileWithSpaces: the fake finds a workflow by its file
// as git names it, so a character sent unescaped names another or none.
func TestAWorkflowIsReadByAFileWithSpaces(t *testing.T) {
	const file, path = "Build & Test; #1.yml", ".github/workflows/Build & Test; #1.yml"
	f := githubtest.New(t, forgeapi.ProductGitHubCom)
	f.AddRepo(&githubtest.Repo{ID: 3, Owner: forgeapi.Owner{Login: "example", ForgeID: 1, Kind: forgeapi.OwnerUser}, Name: "one", Push: true})
	f.Actions.AddWorkflow("example/one", &githubtest.Workflow{ID: 7, Name: "build", Path: path, State: "active"})
	ref := forgeapi.RepoRef{Selector: "example/one", DisplayPath: "example/one"}
	if w, err := actions.ReadWorkflow(t.Context(), f.Client(t, "ghp_token"), ref, file); err != nil || w.Path != path {
		t.Errorf("ReadWorkflow = (%+v, %v), want the workflow", w, err)
	}
}
