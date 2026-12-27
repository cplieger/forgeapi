package forgeapi_test

import (
	"errors"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/gitea/giteatest"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
	"github.com/cplieger/forgeapi/v3/gitlab/gitlabtest"
)

// Expected values come from each forge's own contract: GitHub's comments and
// reviews connections (GraphQL schema: PullRequestReview.submittedAt, null on
// a pending one) and "List issue comments", which "are ordered by ascending
// ID"; GitLab v19.6.3-ee lib/api/notes.rb (sort desc, activity_filter); Gitea
// v1.27.3 routers/api/v1/repo/issue_comment.go ListIssueComments and
// pull_review.go ListPullReviews, both the oldest first.

var (
	opened    = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	commented = time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	reviewed  = time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC)
)

// wordForge is a forge whose repository example/one holds items the account
// opened: pull request 1 commented on by talker, then reviewed by judge; pull
// request 3 nobody said a word on; issue 2 commented on by talker; issue 4 by
// nobody.
type wordForge struct {
	open func(t *testing.T) (*forgeapi.Client, func() int)
	name string
	// tellsReviews is whether a review without a comment is a word.
	tellsReviews bool
	// told is the kind of account talker is.
	told forgeapi.AccountKind
	// more is what the last words of the two pull requests and of the two
	// issues cost beside the lists themselves.
	pulls, mine, issues, myIssues int
}

func wordForges() []wordForge {
	return []wordForge{
		{name: "GitHub", tellsReviews: true, told: forgeapi.AccountKindBot, issues: 1, open: func(t *testing.T) (*forgeapi.Client, func() int) {
			f := githubtest.New(t, forgeapi.ProductGitHubCom)
			f.SetUser(&githubtest.User{Login: "me", ID: 5})
			f.AddRepo(&githubtest.Repo{ID: 3, Name: "one", Owner: forgeapi.Owner{Login: "example", ForgeID: 9, Kind: forgeapi.OwnerOrg}})
			talker, judge := &githubtest.Word{At: commented, Author: "talker", AuthorType: "Bot"}, &githubtest.Word{At: reviewed, Author: "judge", AuthorType: "User"}
			f.Pulls.Add("example/one", &githubtest.PullRequest{Number: 1, State: "OPEN", Author: "me", AuthorType: "User", HeadSHA: headNow, CreatedAt: opened, Comments: 3, LastComment: talker, LastReview: judge})
			f.Pulls.Add("example/one", &githubtest.PullRequest{Number: 3, State: "OPEN", Author: "me", AuthorType: "User", HeadSHA: headNow, CreatedAt: opened})
			f.Issues.Add("example/one", &githubtest.Issue{ID: 12, Number: 2, State: "open", Author: "me", AuthorType: "User", CreatedAt: opened, Comments: 3, LastComment: talker})
			f.Issues.Add("example/one", &githubtest.Issue{ID: 14, Number: 4, State: "open", Author: "me", AuthorType: "User", CreatedAt: opened})
			return f.Client(t, "ghp_token"), func() int { return len(f.Requests()) }
		}},
		{name: "GitLab", pulls: 1, mine: 1, issues: 1, myIssues: 1, open: func(t *testing.T) (*forgeapi.Client, func() int) {
			f := gitlabtest.New(t)
			f.SetUser(&gitlabtest.User{Username: "me", ID: 5, NamespaceID: 5})
			f.Add(gitlabtest.Namespace{ID: 9, Path: "example", Name: "example", Kind: forgeapi.OwnerOrg})
			f.AddProject(&gitlabtest.Project{ID: 3, Path: "example/one", Name: "one", IssuesEnabled: true, AccessLevel: 50})
			talker := &gitlabtest.Word{At: commented, Author: "talker"}
			f.MergeRequests.Add(3, &gitlabtest.MergeRequest{IID: 1, State: "opened", Author: "me", HeadSHA: headNow, CreatedAt: opened, Notes: 3, LastNote: talker})
			f.MergeRequests.Add(3, &gitlabtest.MergeRequest{IID: 3, State: "opened", Author: "me", HeadSHA: headNow, CreatedAt: opened})
			f.Issues.Add(3, &gitlabtest.Issue{ID: 12, IID: 2, State: "opened", Author: "me", IssueType: "issue", CreatedAt: opened, Notes: 3, LastNote: talker})
			f.Issues.Add(3, &gitlabtest.Issue{ID: 14, IID: 4, State: "opened", Author: "me", IssueType: "issue", CreatedAt: opened})
			return f.Client(t, "glpat-token"), func() int { return len(f.Requests()) }
		}},
		{name: "Gitea", tellsReviews: true, pulls: 3, mine: 3, issues: 1, myIssues: 1, open: func(t *testing.T) (*forgeapi.Client, func() int) {
			f := giteatest.New(t, forgeapi.ProductGitea)
			f.SetUser(&giteatest.User{Login: "me", ID: 5})
			f.AddRepo(&giteatest.Repo{ID: 3, Name: "one", Owner: "example", HasIssues: true})
			f.Checks.AddCommit("example/one", &giteatest.Commit{SHA: headNow, Branches: []string{"main"}})
			talker := &giteatest.Word{At: commented, Author: "talker"}
			f.Pulls.Add("example/one", &giteatest.PullRequest{
				Number: 1, State: "open", Author: "me", HeadSHA: headNow, CreatedAt: opened, Comments: 3, LastComment: talker,
				Reviews: []giteatest.Review{
					{ID: 80, ReviewerID: 7, Reviewer: "judge", State: "COMMENT", SubmittedAt: reviewed},
					{ID: 81, ReviewerID: 8, Reviewer: "asked", State: "REQUEST_REVIEW", SubmittedAt: reviewed.Add(time.Hour)},
					{ID: 82, ReviewerID: 5, Reviewer: "me", State: "PENDING", SubmittedAt: reviewed.Add(time.Hour)},
				},
			})
			f.Pulls.Add("example/one", &giteatest.PullRequest{Number: 3, State: "open", Author: "me", HeadSHA: headNow, CreatedAt: opened})
			f.Issues.Add("example/one", &giteatest.Issue{ID: 12, Number: 2, State: "open", Author: "me", CreatedAt: opened, Comments: 3, LastComment: talker})
			f.Issues.Add("example/one", &giteatest.Issue{ID: 14, Number: 4, State: "open", Author: "me", CreatedAt: opened})
			return f.Client(t, "token"), func() int { return len(f.Requests()) }
		}},
	}
}

func TestTheLastWord(t *testing.T) {
	for _, forge := range wordForges() {
		t.Run(forge.name, func(t *testing.T) {
			talker := forgeapi.LastWord{At: commented, Author: "talker", AuthorKind: forge.told}
			judge := talker
			if forge.tellsReviews {
				judge = forgeapi.LastWord{At: reviewed, Author: "judge"}
				if forge.name == "GitHub" {
					judge.AuthorKind = forgeapi.AccountKindUser
				}
			}
			c, sent := forge.open(t)
			repo, asked := repoOne(t, forge.name), forgeapi.WithLastWord(true)
			// Each list once first, so what a connection reads once is no cost
			// of the option.
			pulls := func(opts ...forgeapi.ListOption) map[int]*forgeapi.LastWord {
				page, err := c.ListPRs(t.Context(), repo, opts...)
				return pullWords(t, page.Items, err)
			}
			mine := func(opts ...forgeapi.ListOption) map[int]*forgeapi.LastWord {
				page, err := c.ListMyPRs(t.Context(), opts...)
				return pullWords(t, page.Items, err)
			}
			issues := func(opts ...forgeapi.ListOption) map[int]*forgeapi.LastWord {
				page, err := c.ListIssues(t.Context(), repo, opts...)
				return issueWords(t, page.Items, err)
			}
			myIssues := func(opts ...forgeapi.ListOption) map[int]*forgeapi.LastWord {
				page, err := c.ListMyIssues(t.Context(), opts...)
				return issueWords(t, page.Items, err)
			}
			for name, test := range map[string]struct {
				list             func(...forgeapi.ListOption) map[int]*forgeapi.LastWord
				spoken, unspoken int
				want             forgeapi.LastWord
				costs            int
			}{
				"ListPRs":      {pulls, 1, 3, judge, forge.pulls},
				"ListMyPRs":    {mine, 1, 3, judge, forge.mine},
				"ListIssues":   {issues, 2, 4, talker, forge.issues},
				"ListMyIssues": {myIssues, 2, 4, talker, forge.myIssues},
			} {
				for number, word := range test.list() {
					if word != nil {
						t.Errorf("%s without the option names %+v on %d, want nothing asked", name, *word, number)
					}
				}
				before := sent()
				test.list()
				plain := sent() - before
				before = sent()
				got := test.list(asked)
				if cost := sent() - before - plain; cost != test.costs {
					t.Errorf("%s: the last words cost %d requests, want %d", name, cost, test.costs)
				}
				if w := got[test.spoken]; w == nil || *w != test.want {
					t.Errorf("%s: the last word on %d = %+v, want %+v", name, test.spoken, w, test.want)
				}
				if w := got[test.unspoken]; w == nil || *w != (forgeapi.LastWord{}) {
					t.Errorf("%s: the last word on %d = %+v, want nobody's", name, test.unspoken, w)
				}
			}
			pr, err := c.ReadPR(t.Context(), repo, forgeapi.PRRef{Number: 1}, asked)
			if err != nil || pr.LastWord == nil || *pr.LastWord != judge {
				t.Errorf("ReadPR = %+v, %v, want %+v", pr.LastWord, err, judge)
			}
			issue, err := c.ReadIssue(t.Context(), repo, forgeapi.IssueRef{Number: 2}, asked)
			if err != nil || issue.LastWord == nil || *issue.LastWord != talker {
				t.Errorf("ReadIssue = %+v, %v, want %+v", issue.LastWord, err, talker)
			}
			if plain, err := c.ReadIssue(t.Context(), repo, forgeapi.IssueRef{Number: 2}); err != nil || plain.LastWord != nil {
				t.Errorf("ReadIssue without the option = %+v, %v, want nothing asked", plain.LastWord, err)
			}
		})
	}
}

func pullWords(t *testing.T, items []forgeapi.PullRequest, err error) map[int]*forgeapi.LastWord {
	t.Helper()
	if err != nil || len(items) != 2 {
		t.Fatalf("the pull request list = %+v, %v, want two", items, err)
	}
	return map[int]*forgeapi.LastWord{items[0].Ref.Number: items[0].LastWord, items[1].Ref.Number: items[1].LastWord}
}

func issueWords(t *testing.T, items []forgeapi.Issue, err error) map[int]*forgeapi.LastWord {
	t.Helper()
	if err != nil || len(items) != 2 {
		t.Fatalf("the issue list = %+v, %v, want two", items, err)
	}
	return map[int]*forgeapi.LastWord{items[0].Ref.Number: items[0].LastWord, items[1].Ref.Number: items[1].LastWord}
}

// TestTheLastReviewIsOnTheLastPage has more reviews than Gitea serves on a
// page.
func TestTheLastReviewIsOnTheLastPage(t *testing.T) {
	f := giteatest.New(t, forgeapi.ProductGitea)
	f.SetUser(&giteatest.User{Login: "me", ID: 5})
	f.AddRepo(&giteatest.Repo{ID: 3, Name: "one", Owner: "example"})
	f.Checks.AddCommit("example/one", &giteatest.Commit{SHA: headNow, Branches: []string{"main"}})
	pr := giteatest.PullRequest{Number: 1, State: "open", Author: "me", HeadSHA: headNow}
	for i := range 120 {
		pr.Reviews = append(pr.Reviews, giteatest.Review{ID: int64(i + 1), ReviewerID: 7, Reviewer: "judge", State: "COMMENT", SubmittedAt: opened.Add(time.Duration(i) * time.Hour)})
	}
	f.Pulls.Add("example/one", &pr)
	got, err := f.Client(t, "token").ReadPR(t.Context(), repoOne(t, "Gitea"), forgeapi.PRRef{Number: 1}, forgeapi.WithLastWord(true), forgeapi.WithReviews(false))
	if want := opened.Add(119 * time.Hour); err != nil || got.LastWord == nil || !got.LastWord.At.Equal(want) {
		t.Errorf("ReadPR = %+v, %v, want the word of %v", got.LastWord, err, want)
	}
}

func TestTheLastWordIsAskedOfItemsAlone(t *testing.T) {
	for _, forge := range wordForges() {
		t.Run(forge.name, func(t *testing.T) {
			c, sent := forge.open(t)
			repo, asked, before := repoOne(t, forge.name), forgeapi.WithLastWord(true), sent()
			for name, call := range map[string]func() error{
				"ListRuns":  func() error { _, err := c.ListRuns(t.Context(), repo, asked); return err },
				"ListRepos": func() error { _, err := c.ListRepos(t.Context(), asked); return err },
				"ReadFile": func() error {
					_, err := c.ReadFile(t.Context(), repo, forgeapi.TreePath{Path: "README.md"}, asked)
					return err
				},
				"ReadIssue with reviews": func() error {
					_, err := c.ReadIssue(t.Context(), repo, forgeapi.IssueRef{Number: 2}, forgeapi.WithReviews(true))
					return err
				},
			} {
				if e, ok := errors.AsType[*forgeapi.Error](call()); !ok || e.Code != forgeapi.CodeRequestInvalid {
					t.Errorf("%s = %v, want %s", name, e, forgeapi.CodeRequestInvalid)
				}
			}
			if n := sent() - before; n != 0 {
				t.Errorf("the refusals sent %d requests, want none", n)
			}
		})
	}
}
