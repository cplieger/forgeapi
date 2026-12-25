package forgeapi_test

import (
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/gitlab/gitlabtest"
)

// TestAProjectWithMergeRequestsOffHoldsNobodyUp holds that the merge requests
// of a person are read although GitLab answers 403 for the list of one of
// their projects, which has them switched off, and that the project says
// whether it has runs. Seen on GitLab 19.7.0.
func TestAProjectWithMergeRequestsOffHoldsNobodyUp(t *testing.T) {
	f := gitlabtest.New(t)
	f.SetUser(&gitlabtest.User{ID: 42, NamespaceID: 420, Username: "example-user", Scopes: []string{"read_api"}})
	f.Add(gitlabtest.Namespace{ID: 420, Path: "example-user", UserID: 42, Kind: forgeapi.OwnerUser})
	f.AddProject(&gitlabtest.Project{ID: 1, Path: "example-user/open", Name: "open", DefaultBranch: "main", Visibility: "private", AccessLevel: 50})
	f.AddProject(&gitlabtest.Project{ID: 2, Path: "example-user/bare", Name: "bare", DefaultBranch: "main", Visibility: "private", AccessLevel: 50, NoMergeRequests: true, NoBuilds: true})
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	f.MergeRequests.Add(1, &gitlabtest.MergeRequest{IID: 7, Title: "Example", State: "opened", Author: "example-user", SourceBranch: "topic", TargetBranch: "main", HeadSHA: "0123456789abcdef0123456789abcdef01234567", CreatedAt: at, UpdatedAt: at})
	c := f.Client(t, "token")

	page, err := c.ListMyPRs(t.Context(), forgeapi.WithOwner("example-user"))
	if err != nil || page.Partial != nil || len(page.Items) != 1 || page.Items[0].Ref.Number != 7 {
		t.Errorf("ListMyPRs = %d rows, partial %+v, %v, want the one of the other project", len(page.Items), page.Partial, err)
	}
	repos, err := c.ListRepos(t.Context(), forgeapi.WithOwner("example-user"))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]forgeapi.Support{}
	for i := range repos.Items {
		got[repos.Items[i].Ref.Selector], _ = repos.Items[i].Affordances.Support(forgeapi.CapHasRuns)
	}
	if got["example-user/open"] != forgeapi.SupportYes || got["example-user/bare"] != forgeapi.SupportNo {
		t.Errorf("CapHasRuns = %v, want yes for open and no for bare", got)
	}
}
