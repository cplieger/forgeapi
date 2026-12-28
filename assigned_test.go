package forgeapi_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/gitea/giteatest"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
	"github.com/cplieger/forgeapi/v3/gitlab/gitlabtest"
)

// Expected values come from each forge's own contract: GitHub's assignees
// connection and PullRequestReview.commit (GraphQL schema) and its search
// qualifier assignee:@me; GitLab v19.6.3-ee lib/api/issues.rb:94 and
// lib/api/helpers/merge_requests_helpers.rb:90 (scope assigned_to_me); Gitea
// v1.27.3 routers/api/v1/repo/issue.go:76 (assigned) and
// services/convert/pull_review.go:29 (commit_id).

const (
	headNow    = "1f0e7b3c9a5d84620ef1c3b7a6d5948e2f0b1c3d"
	headBefore = "0a1b2c3d4e5f60718293a4b5c6d7e8f901234567"
)

// assignedForge is a forge whose repository example/one, id 3, holds open
// items of somebody else: pull request 1 and issue 2 assigned to me and
// another, pull request 3 and issue 4 to nobody. request, where set, is the
// commit a reviewer of 1 requested changes for.
type assignedForge struct {
	open func(t *testing.T, request string) *forgeapi.Client
	name string
	// tellsCommit is whether a request for changes names its commit.
	tellsCommit bool
}

func assignedForges() []assignedForge {
	both := []string{"me", "other"}
	return []assignedForge{
		{name: "GitHub", tellsCommit: true, open: func(t *testing.T, request string) *forgeapi.Client {
			f := githubtest.New(t, forgeapi.ProductGitHubCom)
			f.SetUser(&githubtest.User{Login: "me", ID: 5})
			f.AddRepo(&githubtest.Repo{ID: 3, Name: "one", Owner: forgeapi.Owner{Login: "example", ForgeID: 9, Kind: forgeapi.OwnerOrg}})
			one := githubtest.PullRequest{Number: 1, State: "OPEN", Author: "somebody", AuthorType: "User", HeadSHA: headNow, Assignees: both}
			if request != "" {
				one.Reviews, one.ReviewSHA = []string{"CHANGES_REQUESTED"}, request
			}
			f.Pulls.Add("example/one", &one)
			f.Pulls.Add("example/one", &githubtest.PullRequest{Number: 3, State: "OPEN", Author: "somebody", AuthorType: "User", HeadSHA: headNow})
			f.Issues.Add("example/one", &githubtest.Issue{ID: 12, Number: 2, State: "open", Author: "somebody", AuthorType: "User", Assignees: both})
			f.Issues.Add("example/one", &githubtest.Issue{ID: 14, Number: 4, State: "open", Author: "somebody", AuthorType: "User"})
			return f.Client(t, "ghp_token")
		}},
		{name: "GitLab", open: func(t *testing.T, request string) *forgeapi.Client {
			f := gitlabtest.New(t)
			f.SetUser(&gitlabtest.User{Username: "me", ID: 5, NamespaceID: 5})
			f.Add(gitlabtest.Namespace{ID: 9, Path: "example", Name: "example", Kind: forgeapi.OwnerOrg})
			f.AddProject(&gitlabtest.Project{ID: 3, Path: "example/one", Name: "one", IssuesEnabled: true, AccessLevel: 50})
			one := gitlabtest.MergeRequest{IID: 1, State: "opened", Author: "somebody", HeadSHA: headNow, Assignees: both}
			if request != "" {
				one.Reviewers = []gitlabtest.Reviewer{{UserID: 7, State: "REQUESTED_CHANGES"}}
			}
			f.MergeRequests.Add(3, &one)
			f.MergeRequests.Add(3, &gitlabtest.MergeRequest{IID: 3, State: "opened", Author: "somebody", HeadSHA: headNow})
			f.Issues.Add(3, &gitlabtest.Issue{ID: 12, IID: 2, State: "opened", Author: "somebody", IssueType: "issue", Assignees: both})
			f.Issues.Add(3, &gitlabtest.Issue{ID: 14, IID: 4, State: "opened", Author: "somebody", IssueType: "issue"})
			return f.Client(t, "glpat-token")
		}},
		{name: "Gitea", tellsCommit: true, open: func(t *testing.T, request string) *forgeapi.Client {
			f := giteatest.New(t, forgeapi.ProductGitea)
			f.SetUser(&giteatest.User{Login: "me", ID: 5})
			f.AddRepo(&giteatest.Repo{ID: 3, Name: "one", Owner: "example", HasIssues: true})
			f.Checks.AddCommit("example/one", &giteatest.Commit{SHA: headNow, Branches: []string{"main"}})
			one := giteatest.PullRequest{Number: 1, State: "open", Author: "somebody", HeadSHA: headNow, Assignees: both}
			if request != "" {
				one.Reviews = []giteatest.Review{{ID: 80, ReviewerID: 7, State: "REQUEST_CHANGES", CommitID: request}}
			}
			f.Pulls.Add("example/one", &one)
			f.Pulls.Add("example/one", &giteatest.PullRequest{Number: 3, State: "open", Author: "somebody", HeadSHA: headNow})
			f.Issues.Add("example/one", &giteatest.Issue{ID: 12, Number: 2, State: "open", Author: "somebody", Assignees: both})
			f.Issues.Add("example/one", &giteatest.Issue{ID: 14, Number: 4, State: "open", Author: "somebody"})
			return f.Client(t, "token")
		}},
	}
}

func TestListMyItemsUnderWithAssigned(t *testing.T) {
	for _, forge := range assignedForges() {
		t.Run(forge.name, func(t *testing.T) {
			c := forge.open(t, "")
			for name, opts := range map[string][]forgeapi.ListOption{
				"everywhere":  {forgeapi.WithAssigned(true)},
				"in an owner": {forgeapi.WithAssigned(true), forgeapi.WithOwner("example")},
			} {
				pulls, err := c.ListMyPRs(t.Context(), opts...)
				if err != nil || len(pulls.Items) != 1 || pulls.Items[0].Ref.Number != 1 || !slices.Equal(pulls.Items[0].Assignees, []string{"me", "other"}) {
					t.Errorf("ListMyPRs %s = %+v, %v, want pull request 1 of me and other", name, pulls.Items, err)
				}
				issues, err := c.ListMyIssues(t.Context(), opts...)
				if err != nil || len(issues.Items) != 1 {
					t.Fatalf("ListMyIssues %s = %+v, %v, want issue 2", name, issues.Items, err)
				}
				if got := issues.Items[0]; got.Ref.Number != 2 || got.RepoForgeID != 3 || !slices.Equal(got.Assignees, []string{"me", "other"}) || got.AssigneesCut {
					t.Errorf("ListMyIssues %s = %+v, want issue 2 of repository 3, of me and other", name, got)
				}
			}
			own, err := c.ListMyPRs(t.Context(), forgeapi.WithAssigned(false))
			if err != nil || len(own.Items) != 0 {
				t.Errorf("ListMyPRs without the filter = %+v, %v, want the account's own, none", own.Items, err)
			}
		})
	}
}

func TestAContinuationHoldsItsAssignmentFilter(t *testing.T) {
	for _, forge := range assignedForges() {
		t.Run(forge.name, func(t *testing.T) {
			c := forge.open(t, "")
			page, err := c.ListMyIssues(t.Context(), forgeapi.WithOwner("example"), forgeapi.WithPageBound(1))
			if err != nil || page.Next == "" {
				t.Fatalf("Setup: ListMyIssues = %+v, %v, want a first page of two", page, err)
			}
			_, err = c.ListMyIssues(t.Context(), forgeapi.WithOwner("example"), forgeapi.WithPageBound(1), forgeapi.WithAssigned(true), forgeapi.WithAfter(page.Next))
			if e, ok := errors.AsType[*forgeapi.Error](err); !ok || e.Code != forgeapi.CodeCursorInvalid {
				t.Errorf("the page after it under WithAssigned = %v, want %s", err, forgeapi.CodeCursorInvalid)
			}
		})
	}
}

func TestAnItemOfNobodyNamesNobody(t *testing.T) {
	for _, forge := range assignedForges() {
		t.Run(forge.name, func(t *testing.T) {
			c, repo := forge.open(t, ""), repoOne(t, forge.name)
			pr, err := c.ReadPR(t.Context(), repo, forgeapi.PRRef{Number: 3})
			if err != nil || pr.Assignees == nil || len(pr.Assignees) != 0 || pr.AssigneesCut {
				t.Errorf("ReadPR = assignees %#v, %v, want an empty list", pr.Assignees, err)
			}
			issue, err := c.ReadIssue(t.Context(), repo, forgeapi.IssueRef{Number: 4})
			if err != nil || issue.Assignees == nil || len(issue.Assignees) != 0 {
				t.Errorf("ReadIssue = assignees %#v, %v, want an empty list", issue.Assignees, err)
			}
		})
	}
}

func TestARequestForChangesSaysWhetherItIsOfTheHead(t *testing.T) {
	for _, forge := range assignedForges() {
		t.Run(forge.name, func(t *testing.T) {
			for name, test := range map[string]struct {
				request     string
				told, blind forgeapi.Support
			}{
				"nobody asks":           {"", forgeapi.SupportNo, forgeapi.SupportNo},
				"asked for the head":    {headNow, forgeapi.SupportYes, forgeapi.SupportUnknown},
				"asked before the push": {headBefore, forgeapi.SupportNo, forgeapi.SupportUnknown},
			} {
				want := test.blind
				if forge.tellsCommit {
					want = test.told
				}
				c, repo := forge.open(t, test.request), repoOne(t, forge.name)
				pr, err := c.ReadPR(t.Context(), repo, forgeapi.PRRef{Number: 1})
				if err != nil || pr.Action.ChangesAtHead != want {
					t.Errorf("%s: ReadPR = %v, %v, want %v", name, pr.Action.ChangesAtHead, err, want)
				}
				page, err := c.ListPRs(t.Context(), repo)
				if err != nil || len(page.Items) != 2 || page.Items[slices.IndexFunc(page.Items, func(p forgeapi.PullRequest) bool { return p.Ref.Number == 1 })].Action.ChangesAtHead != want {
					t.Errorf("%s: ListPRs = %+v, %v, want %v", name, page.Items, err, want)
				}
				unread, err := c.ReadPR(t.Context(), repo, forgeapi.PRRef{Number: 1}, forgeapi.WithReviews(false))
				if err != nil || unread.Action.ChangesAtHead != forgeapi.SupportUnknown {
					t.Errorf("%s: ReadPR without its reviews = %v, %v, want unknown", name, unread.Action.ChangesAtHead, err)
				}
				if got, _ := c.Caps().Field(forgeapi.FieldChangesAtHead); (got == forgeapi.SupportYes) != forge.tellsCommit {
					t.Errorf("FieldChangesAtHead = %v, want yes: %t", got, forge.tellsCommit)
				}
			}
		})
	}
}

// TestMoreAssigneesThanADocumentServesAreMarked holds the mark to the first
// 10 of GitHub's and the first 100 of GitLab's.
func TestMoreAssigneesThanADocumentServesAreMarked(t *testing.T) {
	many := func(n int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = "person"
		}
		return out
	}
	gh := githubtest.New(t, forgeapi.ProductGitHubCom)
	gh.SetUser(&githubtest.User{Login: "me", ID: 5})
	gh.AddRepo(&githubtest.Repo{ID: 3, Name: "one", Owner: forgeapi.Owner{Login: "example", ForgeID: 9, Kind: forgeapi.OwnerOrg}})
	gh.Pulls.Add("example/one", &githubtest.PullRequest{Number: 1, State: "OPEN", AuthorType: "User", HeadSHA: headNow, Assignees: many(11)})
	gl := gitlabtest.New(t)
	gl.SetUser(&gitlabtest.User{Username: "me", ID: 5, NamespaceID: 5})
	gl.Add(gitlabtest.Namespace{ID: 9, Path: "example", Name: "example", Kind: forgeapi.OwnerOrg})
	gl.AddProject(&gitlabtest.Project{ID: 3, Path: "example/one", Name: "one", AccessLevel: 50})
	gl.MergeRequests.Add(3, &gitlabtest.MergeRequest{IID: 1, State: "opened", HeadSHA: headNow, Assignees: many(101)})
	for name, test := range map[string]struct {
		c    *forgeapi.Client
		want int
	}{"GitHub": {gh.Client(t, "ghp_token"), 10}, "GitLab": {gl.Client(t, "glpat-token"), 100}} {
		pr, err := test.c.ReadPR(t.Context(), repoOne(t, name), forgeapi.PRRef{Number: 1})
		if err != nil || len(pr.Assignees) != test.want || !pr.AssigneesCut {
			t.Errorf("%s: ReadPR = %d assignees, cut %t, %v, want %d and the mark", name, len(pr.Assignees), pr.AssigneesCut, err, test.want)
		}
	}
}

// repoOne is example/one on the forge called name.
func repoOne(t *testing.T, name string) forgeapi.RepoRef {
	t.Helper()
	family := map[string]forgeapi.Family{"GitHub": forgeapi.FamilyGitHub, "GitLab": forgeapi.FamilyGitLab, "Gitea": forgeapi.FamilyGitea}[name]
	ref, err := forgeapi.RepoAt(family, "example/one")
	if err != nil {
		t.Fatalf("Setup: RepoAt = %v", err)
	}
	return ref
}
