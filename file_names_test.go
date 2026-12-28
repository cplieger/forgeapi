package forgeapi_test

import (
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/gitea/giteatest"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
	"github.com/cplieger/forgeapi/v3/gitlab/gitlabtest"
)

// oddFile is a name git holds with every character an address reads as its own.
const oddFile = "docs/a #1?ref=x;é 50%.txt"

// TestAFileIsReadByANameAnAddressWouldReadOtherwise: the fakes hold a file by
// its name as git does, so a character that reaches them unescaped names
// another file or none.
func TestAFileIsReadByANameAnAddressWouldReadOtherwise(t *testing.T) {
	const sha, repo, body = "0a1b2c3d4e5f60718293a4b5c6d7e8f901234567", "example/one", "hello"
	gitea := func(p forgeapi.Product) *forgeapi.Client {
		f := giteatest.New(t, p)
		f.AddRepo(&giteatest.Repo{ID: 3, Owner: "example", Name: "one"})
		f.Checks.AddCommit(repo, &giteatest.Commit{SHA: sha, Branches: []string{"main"}, Files: map[string]giteatest.File{oddFile: {Content: []byte(body)}}})
		return f.Client(t, "token")
	}
	for name, open := range map[string]func() *forgeapi.Client{
		"GitHub": func() *forgeapi.Client {
			f := githubtest.New(t, forgeapi.ProductGitHubCom)
			f.AddRepo(&githubtest.Repo{ID: 3, Owner: forgeapi.Owner{Login: "example", ForgeID: 1, Kind: forgeapi.OwnerUser}, Name: "one"})
			f.Commits.Add(repo, &githubtest.Commit{SHA: sha, Branches: []string{"main"}, Files: map[string]githubtest.File{oddFile: {Content: []byte(body)}}})
			return f.Client(t, "ghp_token")
		},
		"GitLab": func() *forgeapi.Client {
			f := gitlabtest.New(t)
			f.AddProject(&gitlabtest.Project{ID: 3, Path: repo, Name: "one", AccessLevel: 50})
			f.Pipelines.AddCommit(3, &gitlabtest.Commit{SHA: sha, Branches: []string{"main"}, Files: map[string]gitlabtest.File{oddFile: {Content: []byte(body)}}})
			return f.Client(t, "glpat-token")
		},
		"Gitea":   func() *forgeapi.Client { return gitea(forgeapi.ProductGitea) },
		"Forgejo": func() *forgeapi.Client { return gitea(forgeapi.ProductForgejo) },
	} {
		t.Run(name, func(t *testing.T) {
			c, ref := open(), forgeapi.RepoRef{Selector: repo, DisplayPath: repo}
			file, err := c.ReadFile(t.Context(), ref, forgeapi.TreePath{Ref: "main", Path: oddFile})
			if err != nil || string(file.Content) != body {
				t.Errorf("ReadFile = (%q, %v), want its content", file.Content, err)
			}
			page, err := c.ListDir(t.Context(), ref, forgeapi.TreePath{Ref: "main", Path: "docs"})
			if err != nil || len(page.Items) != 1 || page.Items[0].Path != oddFile {
				t.Errorf("ListDir = (%+v, %v), want the one file by its name", page.Items, err)
			}
		})
	}
}

func TestAWorkflowIsNamedByAFileWithSpaces(t *testing.T) {
	const file, path = "Build & Test; #1.yml", ".github/workflows/Build & Test; #1.yml"
	f := githubtest.New(t, forgeapi.ProductGitHubCom)
	f.AddRepo(&githubtest.Repo{ID: 3, Owner: forgeapi.Owner{Login: "example", ForgeID: 1, Kind: forgeapi.OwnerUser}, Name: "one", Push: true})
	f.Actions.AddWorkflow("example/one", &githubtest.Workflow{ID: 7, Name: "build", Path: path, State: "active"})
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	f.Actions.AddRun(&githubtest.WorkflowRun{ID: 1, RunNumber: 1, Repo: "example/one", RepoID: 3, WorkflowID: 7, Path: path, HeadBranch: "main", HeadSHA: "0a1b2c3d4e5f60718293a4b5c6d7e8f901234567", Status: "completed", Conclusion: "success", Event: "push", CreatedAt: at, UpdatedAt: at})
	c, ref := f.Client(t, "ghp_token"), forgeapi.RepoRef{Selector: "example/one", DisplayPath: "example/one"}
	for name, opts := range map[string][]forgeapi.ListOption{
		"plain": {forgeapi.WithWorkflow(path)}, "since": {forgeapi.WithWorkflow(file), forgeapi.WithSince(at)}, "completed": {forgeapi.WithWorkflow(file), forgeapi.WithRunState(forgeapi.RunCompleted)},
	} {
		if page, err := c.ListRuns(t.Context(), ref, opts...); err != nil || len(page.Items) != 1 {
			t.Errorf("%s: ListRuns = (%d runs, %v), want the workflow's one", name, len(page.Items), err)
		}
	}
}
