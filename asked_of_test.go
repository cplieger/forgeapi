package forgeapi_test

import (
	"slices"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/gitea/giteatest"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
	"github.com/cplieger/forgeapi/v3/gitlab/gitlabtest"
)

// TestWhoIsAsked holds that a pull request and an issue name who they are
// assigned to and whose review is asked, on every product and in every read,
// and that a review which was given is not asked for any more.
func TestWhoIsAsked(t *testing.T) {
	const repo = "example-user/example"
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	gitea := func(product forgeapi.Product) func(*testing.T) *forgeapi.Client {
		return func(t *testing.T) *forgeapi.Client {
			f := giteatest.New(t, product)
			f.SetUser(&giteatest.User{ID: 42, Login: "example-user"})
			f.AddRepo(&giteatest.Repo{ID: 1, Owner: "example-user", Name: "example", DefaultBranch: "main", Push: true, HasIssues: true})
			f.Pulls.AddBranch(repo, &giteatest.Branch{Name: "main"})
			f.Checks.AddCommit(repo, &giteatest.Commit{SHA: "0123456789abcdef0123456789abcdef01234567"})
			f.Pulls.Add(repo, &giteatest.PullRequest{
				Number: 7, State: "open", Author: "example-user", HeadRef: "topic", HeadSHA: "0123456789abcdef0123456789abcdef01234567", BaseRef: "main",
				Requested: []string{"bob"}, Assignees: []string{"ann", "bob"}, CreatedAt: at, UpdatedAt: at,
			})
			f.Issues.Add(repo, &giteatest.Issue{ID: 8, Number: 8, State: "open", Author: "example-user", Assignees: []string{"bob"}, CreatedAt: at, UpdatedAt: at})
			return f.Client(t, "token")
		}
	}
	for name, c := range map[string]struct {
		open   func(*testing.T) *forgeapi.Client
		family forgeapi.Family
		across []string // the reviewers a list across repositories names
		closed []string // and those the answer of a write names
	}{
		"github": {func(t *testing.T) *forgeapi.Client {
			f := githubtest.New(t, forgeapi.ProductGitHubCom)
			f.AddRepo(&githubtest.Repo{ID: 1, Name: "example", Owner: forgeapi.Owner{Login: "example-user", ForgeID: 42, Kind: forgeapi.OwnerUser}, DefaultBranch: "main"})
			f.Commits.Add(repo, &githubtest.Commit{SHA: "0123456789abcdef0123456789abcdef01234567"})
			f.Pulls.Add(repo, &githubtest.PullRequest{
				Number: 7, State: "OPEN", Author: "example-user", AuthorType: "User", HeadRef: "topic", HeadRepo: repo, BaseRef: "main", HeadSHA: "0123456789abcdef0123456789abcdef01234567",
				Mergeable: "MERGEABLE", MergeState: "CLEAN", Requested: []string{"bob"}, Assignees: []string{"ann", "bob"}, CreatedAt: at, UpdatedAt: at,
			})
			f.Issues.Add(repo, &githubtest.Issue{ID: 8, Number: 8, State: "open", Author: "example-user", AuthorType: "User", Assignees: []string{"bob"}, CreatedAt: at, UpdatedAt: at})
			return f.Client(t, "token")
		}, forgeapi.FamilyGitHub, []string{"bob"}, []string{"bob"}},
		"gitlab": {func(t *testing.T) *forgeapi.Client {
			f := gitlabtest.New(t)
			f.SetUser(&gitlabtest.User{ID: 42, NamespaceID: 420, Username: "example-user", Scopes: []string{"api"}})
			f.Add(gitlabtest.Namespace{ID: 420, Path: "example-user", UserID: 42, Kind: forgeapi.OwnerUser})
			f.AddProject(&gitlabtest.Project{ID: 1, Path: repo, Name: "example", DefaultBranch: "main", Visibility: "private", AccessLevel: 50, IssuesEnabled: true})
			f.MergeRequests.Add(1, &gitlabtest.MergeRequest{
				IID: 7, State: "opened", Author: "example-user", SourceBranch: "topic", TargetBranch: "main", HeadSHA: "0123456789abcdef0123456789abcdef01234567",
				Reviewers: []gitlabtest.Reviewer{{UserID: 5, Username: "bob", State: "UNREVIEWED"}, {UserID: 6, Username: "carl", State: "APPROVED"}},
				Assignees: []string{"ann", "bob"}, CreatedAt: at, UpdatedAt: at,
			})
			f.Issues.Add(1, &gitlabtest.Issue{ID: 8, IID: 8, State: "opened", IssueType: "issue", Author: "example-user", Assignees: []string{"bob"}, CreatedAt: at, UpdatedAt: at})
			return f.Client(t, "token")
		}, forgeapi.FamilyGitLab, []string{"bob", "carl"}, nil},
		"gitea":   {gitea(forgeapi.ProductGitea), forgeapi.FamilyGitea, nil, []string{"bob"}},
		"forgejo": {gitea(forgeapi.ProductForgejo), forgeapi.FamilyGitea, nil, []string{"bob"}},
	} {
		t.Run(name, func(t *testing.T) {
			client := c.open(t)
			ref, err := forgeapi.RepoAt(c.family, repo)
			if err != nil {
				t.Fatal(err)
			}
			pull := func(read string, p *forgeapi.PullRequest, err error, reviewers []string) {
				t.Helper()
				if err != nil || p.Ref.Number != 7 || !slices.Equal(p.Assignees, []string{"ann", "bob"}) || !slices.Equal(p.Reviewers, reviewers) {
					t.Errorf("%s: number %d, assignees %q, reviewers %q, %v, want ann and bob, and %q", read, p.Ref.Number, p.Assignees, p.Reviewers, err, reviewers)
				}
			}
			issue := func(read string, i *forgeapi.Issue, err error) {
				t.Helper()
				if err != nil || i.Ref.Number != 8 || !slices.Equal(i.Assignees, []string{"bob"}) {
					t.Errorf("%s: number %d, assignees %q, %v, want bob", read, i.Ref.Number, i.Assignees, err)
				}
			}
			one, err := client.ReadPR(t.Context(), ref, forgeapi.PRRef{Number: 7})
			pull("ReadPR", &one, err, []string{"bob"})
			page, err := client.ListPRs(t.Context(), ref)
			pull("ListPRs", first(page.Items), err, []string{"bob"})
			page, err = client.ListMyPRs(t.Context(), forgeapi.WithOwner("example-user"))
			pull("ListMyPRs", first(page.Items), err, c.across)
			single, err := client.ReadIssue(t.Context(), ref, forgeapi.IssueRef{Number: 8})
			issue("ReadIssue", &single, err)
			issues, err := client.ListIssues(t.Context(), ref)
			issue("ListIssues", first(issues.Items), err)
			issues, err = client.ListMyIssues(t.Context(), forgeapi.WithOwner("example-user"))
			issue("ListMyIssues", first(issues.Items), err)
			one, err = client.ClosePR(t.Context(), ref, forgeapi.PRRef{Number: 7})
			pull("ClosePR", &one, err, c.closed)
		})
	}
}

// first is the first of rows, a zero one where there is none.
func first[T any](rows []T) *T {
	if len(rows) == 0 {
		return new(T)
	}
	return &rows[0]
}
