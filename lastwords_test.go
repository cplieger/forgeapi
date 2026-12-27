package forgeapi_test

import (
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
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
// nobody. asker wrote before talker.
type wordForge struct {
	open func(t *testing.T) (*forgeapi.Client, func() int, answerFunc)
	name string
	// tellsReviews is whether a review without a comment is a word.
	tellsReviews bool
	// told is the kind of account talker is.
	told forgeapi.AccountKind
	// more is what the last words of the two pull requests and of the two
	// issues cost beside the lists themselves.
	pulls, mine, issues, myIssues int
}

// answerFunc is a fake's Answer: one route answered as given from then on.
type answerFunc func(route string, status int, header http.Header, body string)

func wordForges() []wordForge {
	return []wordForge{
		{name: "GitHub", tellsReviews: true, told: forgeapi.AccountKindBot, issues: 1, open: func(t *testing.T) (*forgeapi.Client, func() int, answerFunc) {
			f := githubtest.New(t, forgeapi.ProductGitHubCom)
			f.SetUser(&githubtest.User{Login: "me", ID: 5})
			f.AddRepo(&githubtest.Repo{ID: 3, Name: "one", Owner: forgeapi.Owner{Login: "example", ForgeID: 9, Kind: forgeapi.OwnerOrg}})
			talk := []githubtest.Word{{At: opened, Author: "asker", AuthorType: "User"}, {At: commented, Author: "talker", AuthorType: "Bot"}}
			judge := []githubtest.Word{{At: reviewed, Author: "judge", AuthorType: "User"}}
			f.Pulls.Add("example/one", &githubtest.PullRequest{Number: 1, State: "OPEN", Author: "me", AuthorType: "User", HeadSHA: headNow, CreatedAt: opened, Comments: 2, LastComments: talk, LastReviews: judge})
			f.Pulls.Add("example/one", &githubtest.PullRequest{Number: 3, State: "OPEN", Author: "me", AuthorType: "User", HeadSHA: headNow, CreatedAt: opened})
			f.Issues.Add("example/one", &githubtest.Issue{ID: 12, Number: 2, State: "open", Author: "me", AuthorType: "User", CreatedAt: opened, Comments: 2, LastComments: talk})
			f.Issues.Add("example/one", &githubtest.Issue{ID: 14, Number: 4, State: "open", Author: "me", AuthorType: "User", CreatedAt: opened})
			return f.Client(t, "ghp_token"), func() int { return len(f.Requests()) }, f.Answer
		}},
		{name: "GitLab", pulls: 1, mine: 1, issues: 1, myIssues: 1, open: func(t *testing.T) (*forgeapi.Client, func() int, answerFunc) {
			f := gitlabtest.New(t)
			f.SetUser(&gitlabtest.User{Username: "me", ID: 5, NamespaceID: 5})
			f.Add(gitlabtest.Namespace{ID: 9, Path: "example", Name: "example", Kind: forgeapi.OwnerOrg})
			f.AddProject(&gitlabtest.Project{ID: 3, Path: "example/one", Name: "one", IssuesEnabled: true, AccessLevel: 50})
			talk := []gitlabtest.Word{{At: opened, Author: "asker"}, {At: commented, Author: "talker"}}
			f.MergeRequests.Add(3, &gitlabtest.MergeRequest{IID: 1, State: "opened", Author: "me", HeadSHA: headNow, CreatedAt: opened, Notes: 2, LastNotes: talk})
			f.MergeRequests.Add(3, &gitlabtest.MergeRequest{IID: 3, State: "opened", Author: "me", HeadSHA: headNow, CreatedAt: opened})
			f.Issues.Add(3, &gitlabtest.Issue{ID: 12, IID: 2, State: "opened", Author: "me", IssueType: "issue", CreatedAt: opened, Notes: 2, LastNotes: talk})
			f.Issues.Add(3, &gitlabtest.Issue{ID: 14, IID: 4, State: "opened", Author: "me", IssueType: "issue", CreatedAt: opened})
			return f.Client(t, "glpat-token"), func() int { return len(f.Requests()) }, f.Answer
		}},
		{name: "Gitea", tellsReviews: true, pulls: 3, mine: 3, issues: 1, myIssues: 1, open: func(t *testing.T) (*forgeapi.Client, func() int, answerFunc) {
			f := giteatest.New(t, forgeapi.ProductGitea)
			f.SetUser(&giteatest.User{Login: "me", ID: 5})
			f.AddRepo(&giteatest.Repo{ID: 3, Name: "one", Owner: "example", HasIssues: true})
			f.Checks.AddCommit("example/one", &giteatest.Commit{SHA: headNow, Branches: []string{"main"}})
			talk := []giteatest.Word{{At: opened, Author: "asker"}, {At: commented, Author: "talker"}}
			f.Pulls.Add("example/one", &giteatest.PullRequest{
				Number: 1, State: "open", Author: "me", HeadSHA: headNow, CreatedAt: opened, Comments: 2, LastComments: talk,
				Reviews: []giteatest.Review{
					{ID: 80, ReviewerID: 7, Reviewer: "judge", State: "COMMENT", SubmittedAt: reviewed},
					{ID: 81, ReviewerID: 8, Reviewer: "asked", State: "REQUEST_REVIEW", SubmittedAt: reviewed.Add(time.Hour)},
					{ID: 82, ReviewerID: 5, Reviewer: "me", State: "PENDING", SubmittedAt: reviewed.Add(time.Hour)},
				},
			})
			f.Pulls.Add("example/one", &giteatest.PullRequest{Number: 3, State: "open", Author: "me", HeadSHA: headNow, CreatedAt: opened})
			f.Issues.Add("example/one", &giteatest.Issue{ID: 12, Number: 2, State: "open", Author: "me", CreatedAt: opened, Comments: 2, LastComments: talk})
			f.Issues.Add("example/one", &giteatest.Issue{ID: 14, Number: 4, State: "open", Author: "me", CreatedAt: opened})
			return f.Client(t, "token"), func() int { return len(f.Requests()) }, f.Answer
		}},
	}
}

func TestTheLastWords(t *testing.T) {
	for _, forge := range wordForges() {
		t.Run(forge.name, func(t *testing.T) {
			talk := []forgeapi.Word{{At: commented, Author: "talker", AuthorKind: forge.told}, {At: opened, Author: "asker"}}
			judged := talk
			if forge.name == "GitHub" {
				talk[1].AuthorKind = forgeapi.AccountKindUser
			}
			if forge.tellsReviews {
				judge := forgeapi.Word{At: reviewed, Author: "judge"}
				if forge.name == "GitHub" {
					judge.AuthorKind = forgeapi.AccountKindUser
				}
				judged = append([]forgeapi.Word{judge}, talk...)
			}
			c, sent, _ := forge.open(t)
			repo, asked := repoOne(t, forge.name), forgeapi.WithLastWords(true)
			pulls := func(opts ...forgeapi.ListOption) map[int][]forgeapi.Word {
				page, err := c.ListPRs(t.Context(), repo, opts...)
				return pullWords(t, page.Items, err)
			}
			mine := func(opts ...forgeapi.ListOption) map[int][]forgeapi.Word {
				page, err := c.ListMyPRs(t.Context(), opts...)
				return pullWords(t, page.Items, err)
			}
			issues := func(opts ...forgeapi.ListOption) map[int][]forgeapi.Word {
				page, err := c.ListIssues(t.Context(), repo, opts...)
				return issueWords(t, page.Items, err)
			}
			myIssues := func(opts ...forgeapi.ListOption) map[int][]forgeapi.Word {
				page, err := c.ListMyIssues(t.Context(), opts...)
				return issueWords(t, page.Items, err)
			}
			for name, test := range map[string]struct {
				list             func(...forgeapi.ListOption) map[int][]forgeapi.Word
				want             []forgeapi.Word
				spoken, unspoken int
				costs            int
			}{
				"ListPRs":      {pulls, judged, 1, 3, forge.pulls},
				"ListMyPRs":    {mine, judged, 1, 3, forge.mine},
				"ListIssues":   {issues, talk, 2, 4, forge.issues},
				"ListMyIssues": {myIssues, talk, 2, 4, forge.myIssues},
			} {
				// Each list once first, so what a connection reads once is no
				// cost of the option.
				for number, words := range test.list() {
					if words != nil {
						t.Errorf("%s without the option names %+v on %d, want nothing asked", name, words, number)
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
				if words := got[test.spoken]; !sameWords(words, test.want) {
					t.Errorf("%s: the last words on %d = %+v, want %+v", name, test.spoken, words, test.want)
				}
				if words := got[test.unspoken]; words == nil || len(words) != 0 {
					t.Errorf("%s: the last words on %d = %#v, want none and not nil", name, test.unspoken, words)
				}
			}
			pr, err := c.ReadPR(t.Context(), repo, forgeapi.PRRef{Number: 1}, asked)
			if err != nil || !sameWords(pr.LastWords, judged) {
				t.Errorf("ReadPR = %+v, %v, want %+v", pr.LastWords, err, judged)
			}
			issue, err := c.ReadIssue(t.Context(), repo, forgeapi.IssueRef{Number: 2}, asked)
			if err != nil || !sameWords(issue.LastWords, talk) {
				t.Errorf("ReadIssue = %+v, %v, want %+v", issue.LastWords, err, talk)
			}
			if plain, err := c.ReadIssue(t.Context(), repo, forgeapi.IssueRef{Number: 2}); err != nil || plain.LastWords != nil {
				t.Errorf("ReadIssue without the option = %+v, %v, want nothing asked", plain.LastWords, err)
			}
		})
	}
}

func sameWords(got, want []forgeapi.Word) bool {
	return slices.EqualFunc(got, want, func(a, b forgeapi.Word) bool {
		return a.At.Equal(b.At) && a.Author == b.Author && a.AuthorKind == b.AuthorKind
	})
}

func pullWords(t *testing.T, items []forgeapi.PullRequest, err error) map[int][]forgeapi.Word {
	t.Helper()
	if err != nil || len(items) != 2 {
		t.Fatalf("the pull request list = %+v, %v, want two", items, err)
	}
	return map[int][]forgeapi.Word{items[0].Ref.Number: items[0].LastWords, items[1].Ref.Number: items[1].LastWords}
}

func issueWords(t *testing.T, items []forgeapi.Issue, err error) map[int][]forgeapi.Word {
	t.Helper()
	if err != nil || len(items) != 2 {
		t.Fatalf("the issue list = %+v, %v, want two", items, err)
	}
	return map[int][]forgeapi.Word{items[0].Ref.Number: items[0].LastWords, items[1].Ref.Number: items[1].LastWords}
}

// One item whose comments the forge refuses keeps its row and names no words,
// where a throttle, which holds for every item, ends the list.
func TestOneRefusedItemCostsTheListNothing(t *testing.T) {
	routes := map[string][]string{
		"GitHub": {"GET /repos/example/one/issues/2/comments"},
		"GitLab": {"GET /projects/3/issues/2/notes", "GET /projects/3/merge_requests/1/notes"},
		"Gitea":  {"GET /repos/example/one/issues/2/comments", "GET /repos/example/one/issues/1/comments"},
	}
	for _, forge := range wordForges() {
		t.Run(forge.name, func(t *testing.T) {
			c, _, answer := forge.open(t)
			repo, asked := repoOne(t, forge.name), forgeapi.WithLastWords(true)
			for _, route := range routes[forge.name] {
				answer(route, http.StatusNotFound, nil, `{"message":"404 Not Found"}`)
			}
			issues, err := c.ListIssues(t.Context(), repo, asked)
			got := issueWords(t, issues.Items, err)
			if words, listed := got[2]; !listed || words != nil || got[4] == nil {
				t.Errorf("ListIssues = %#v, want no words read on 2 and none said on 4", got)
			}
			if len(routes[forge.name]) > 1 {
				pulls, err := c.ListPRs(t.Context(), repo, asked)
				if got := pullWords(t, pulls.Items, err); got[1] != nil || got[3] == nil || pulls.Items[0].Ref.Number+pulls.Items[1].Ref.Number != 4 {
					t.Errorf("ListPRs = %#v, want no words read on 1 and none said on 3", got)
				}
			}
			if _, err := c.ReadIssue(t.Context(), repo, forgeapi.IssueRef{Number: 2}, asked); err == nil {
				t.Error("ReadIssue = nil, want the refusal of its own comments")
			}
			for _, route := range routes[forge.name] {
				answer(route, http.StatusTooManyRequests, nil, `{"message":"slow down"}`)
			}
			if page, err := c.ListIssues(t.Context(), repo, asked); err == nil {
				t.Errorf("ListIssues under a throttle = %d items, want its error", len(page.Items))
			}
		})
	}
}

// A reply on a line of code joins the review it answers on Gitea and Forgejo,
// so it is read there, however old the review is. What the reviewer wrote up
// to the submission is the review, and no word of its own. Of a dismissed
// review the forge keeps only when it was begun.
func TestAReplyInsideAReviewIsAWord(t *testing.T) {
	hour := func(i int) time.Time { return opened.Add(time.Duration(i) * time.Hour) }
	for _, product := range []forgeapi.Product{forgeapi.ProductGitea, forgeapi.ProductForgejo} {
		t.Run(product.String(), func(t *testing.T) {
			f := giteatest.New(t, product)
			f.SetUser(&giteatest.User{Login: "me", ID: 5})
			f.AddRepo(&giteatest.Repo{ID: 3, Name: "one", Owner: "example"})
			f.Checks.AddCommit("example/one", &giteatest.Commit{SHA: headNow, Branches: []string{"main"}})
			f.Pulls.Add("example/one", &giteatest.PullRequest{
				Number: 1, State: "open", Author: "me", HeadSHA: headNow, CreatedAt: opened,
				Reviews: []giteatest.Review{
					{ID: 79, ReviewerID: 9, Reviewer: "third", State: "APPROVED", SubmittedAt: hour(1)},
					{ID: 80, ReviewerID: 7, Reviewer: "judge", State: "COMMENT", BegunAt: hour(0), SubmittedAt: hour(3), Thread: []giteatest.Word{
						{At: hour(0), Author: "judge"}, {At: hour(2), Author: "judge"}, {At: hour(5), Author: "asker"}, {At: hour(6), Author: "judge"},
					}},
					{ID: 81, ReviewerID: 8, Reviewer: "other", State: "APPROVED", BegunAt: hour(4), SubmittedAt: hour(9), Dismissed: true},
				},
			})
			many := giteatest.PullRequest{Number: 2, State: "open", Author: "me", HeadSHA: headNow, CreatedAt: opened}
			for i := range 11 {
				many.Reviews = append(many.Reviews, giteatest.Review{ID: int64(100 + i), ReviewerID: 7, Reviewer: "judge", State: "COMMENT", SubmittedAt: hour(i), Thread: []giteatest.Word{{At: hour(100 - i), Author: "asker"}}})
			}
			f.Pulls.Add("example/one", &many)
			c := f.Client(t, "token")
			read := func(n int) forgeapi.PullRequest {
				pr, err := c.ReadPR(t.Context(), repoOne(t, "Gitea"), forgeapi.PRRef{Number: n}, forgeapi.WithLastWords(true))
				if err != nil {
					t.Fatalf("ReadPR(%d) = %v", n, err)
				}
				return pr
			}
			want := []forgeapi.Word{{At: hour(6), Author: "judge"}, {At: hour(5), Author: "asker"}, {At: hour(4), Author: "other"}, {At: hour(3), Author: "judge"}, {At: hour(1), Author: "third"}}
			if pr := read(1); !sameWords(pr.LastWords, want) || pr.LastWordsCut {
				t.Errorf("the last words = %+v, cut %t, want %+v whole", pr.LastWords, pr.LastWordsCut, want)
			}
			// Of five pages the first and the last two are read.
			long := giteatest.PullRequest{Number: 3, State: "open", Author: "me", HeadSHA: headNow, CreatedAt: opened}
			for i := range 201 {
				long.Reviews = append(long.Reviews, giteatest.Review{ID: int64(1000 + i), ReviewerID: 7, Reviewer: "judge", State: "COMMENT", SubmittedAt: hour(i)})
			}
			f.Pulls.Add("example/one", &long)
			newest := make([]forgeapi.Word, 0, 10)
			for i := range 10 {
				newest = append(newest, forgeapi.Word{At: hour(200 - i), Author: "judge"})
			}
			if pr, sent := read(3), f.Sent("GET /repos/example/one/pulls/3/reviews"); !sameWords(pr.LastWords, newest) || !pr.LastWordsCut || sent != 4 {
				t.Errorf("the last words of 201 reviews = %+v, cut %t, in %d requests, want %+v, cut, in three beside the count of approvals", pr.LastWords, pr.LastWordsCut, sent, newest)
			}
			// A full page that does not say how many there are may be one of many.
			full := make([]string, 0, 50)
			for i := range 50 {
				full = append(full, `{"id":`+strconv.Itoa(i+1)+`,"state":"COMMENT","user":{"id":7,"login":"judge"},"submitted_at":"2026-01-01T00:00:00Z"}`)
			}
			f.Answer("GET /repos/example/one/pulls/3/reviews", http.StatusOK, nil, "["+strings.Join(full, ",")+"]")
			if pr := read(3); !pr.LastWordsCut {
				t.Error("a full page of reviews with no count reads as all of them, want cut")
			}
			// The oldest of eleven threads holds the newest reply.
			if pr := read(2); len(pr.LastWords) != 10 || !pr.LastWords[0].At.Equal(hour(99)) || !pr.LastWordsCut {
				t.Errorf("the last words of eleven threads = %+v, cut %t, want the newest of ten and cut", pr.LastWords, pr.LastWordsCut)
			}
		})
	}
}

// TestTheLastTenWordsAreAllOfThem has an item with more words than an answer
// holds, so many that the last page would be short: 101 comments on GitHub, 13
// on GitLab, 101 reviews and four requests for one on Gitea, which serves 50 on
// a page.
func TestTheLastTenWordsAreAllOfThem(t *testing.T) {
	at := func(i int) time.Time { return opened.Add(time.Duration(i) * time.Hour) }
	reads := map[string]func(t *testing.T) ([]forgeapi.Word, int, error){
		"GitHub": func(t *testing.T) ([]forgeapi.Word, int, error) {
			f := githubtest.New(t, forgeapi.ProductGitHubCom)
			f.AddRepo(&githubtest.Repo{ID: 3, Name: "one", Owner: forgeapi.Owner{Login: "example", ForgeID: 9, Kind: forgeapi.OwnerOrg}})
			is := githubtest.Issue{ID: 12, Number: 1, State: "open", Author: "me", AuthorType: "User", CreatedAt: opened, Comments: 101}
			for i := range is.Comments {
				is.LastComments = append(is.LastComments, githubtest.Word{At: at(i), Author: "talker", AuthorType: "User"})
			}
			f.Issues.Add("example/one", &is)
			got, err := f.Client(t, "ghp_token").ReadIssue(t.Context(), repoOne(t, "GitHub"), forgeapi.IssueRef{Number: 1}, forgeapi.WithLastWords(true))
			return got.LastWords, 100, err
		},
		"GitHub, a pull request": func(t *testing.T) ([]forgeapi.Word, int, error) {
			f := githubtest.New(t, forgeapi.ProductGitHubCom)
			f.AddRepo(&githubtest.Repo{ID: 3, Name: "one", Owner: forgeapi.Owner{Login: "example", ForgeID: 9, Kind: forgeapi.OwnerOrg}})
			pr := githubtest.PullRequest{Number: 1, State: "OPEN", Author: "me", AuthorType: "User", HeadSHA: headNow, CreatedAt: opened}
			for i := range 20 {
				pr.LastComments = append(pr.LastComments, githubtest.Word{At: at(2 * i), Author: "talker", AuthorType: "User"})
				pr.LastReviews = append(pr.LastReviews, githubtest.Word{At: at(2*i + 1), Author: "judge", AuthorType: "User"})
			}
			f.Pulls.Add("example/one", &pr)
			got, err := f.Client(t, "ghp_token").ReadPR(t.Context(), repoOne(t, "GitHub"), forgeapi.PRRef{Number: 1}, forgeapi.WithLastWords(true))
			sent := f.Requests()
			for _, part := range []string{"comments(last: 10)", "reviews(last: 10,"} {
				if !strings.Contains(sent[len(sent)-1].Body, part) {
					t.Errorf("the document asks for no %q, and the fake answers ten whatever it asks", part)
				}
			}
			return got.LastWords, 39, err
		},
		"GitLab": func(t *testing.T) ([]forgeapi.Word, int, error) {
			f := gitlabtest.New(t)
			f.Add(gitlabtest.Namespace{ID: 9, Path: "example", Name: "example", Kind: forgeapi.OwnerOrg})
			f.AddProject(&gitlabtest.Project{ID: 3, Path: "example/one", Name: "one", IssuesEnabled: true, AccessLevel: 50})
			is := gitlabtest.Issue{ID: 12, IID: 1, State: "opened", Author: "me", IssueType: "issue", CreatedAt: opened, Notes: 13}
			for i := range is.Notes {
				is.LastNotes = append(is.LastNotes, gitlabtest.Word{At: at(i), Author: "talker"})
			}
			f.Issues.Add(3, &is)
			got, err := f.Client(t, "glpat-token").ReadIssue(t.Context(), repoOne(t, "GitLab"), forgeapi.IssueRef{Number: 1}, forgeapi.WithLastWords(true))
			return got.LastWords, 12, err
		},
		"Gitea": func(t *testing.T) ([]forgeapi.Word, int, error) {
			f := giteatest.New(t, forgeapi.ProductGitea)
			f.SetUser(&giteatest.User{Login: "me", ID: 5})
			f.AddRepo(&giteatest.Repo{ID: 3, Name: "one", Owner: "example"})
			f.Checks.AddCommit("example/one", &giteatest.Commit{SHA: headNow, Branches: []string{"main"}})
			pr := giteatest.PullRequest{Number: 1, State: "open", Author: "me", HeadSHA: headNow}
			for i := range 101 {
				pr.Reviews = append(pr.Reviews, giteatest.Review{ID: int64(i + 1), ReviewerID: 7, Reviewer: "judge", State: "COMMENT", SubmittedAt: at(i)})
			}
			for i := range 4 {
				pr.Reviews = append(pr.Reviews, giteatest.Review{ID: int64(i + 200), ReviewerID: 8, Reviewer: "asked", State: "REQUEST_REVIEW", SubmittedAt: at(200 + i)})
			}
			f.Pulls.Add("example/one", &pr)
			got, err := f.Client(t, "token").ReadPR(t.Context(), repoOne(t, "Gitea"), forgeapi.PRRef{Number: 1}, forgeapi.WithLastWords(true), forgeapi.WithReviews(false))
			return got.LastWords, 100, err
		},
		"Gitea, two pages": func(t *testing.T) ([]forgeapi.Word, int, error) {
			f := giteatest.New(t, forgeapi.ProductGitea)
			f.SetUser(&giteatest.User{Login: "me", ID: 5})
			f.AddRepo(&giteatest.Repo{ID: 3, Name: "one", Owner: "example"})
			f.Checks.AddCommit("example/one", &giteatest.Commit{SHA: headNow, Branches: []string{"main"}})
			pr := giteatest.PullRequest{Number: 1, State: "open", Author: "me", HeadSHA: headNow}
			for i := range 52 {
				pr.Reviews = append(pr.Reviews, giteatest.Review{ID: int64(i + 1), ReviewerID: 7, Reviewer: "judge", State: "COMMENT", SubmittedAt: at(i)})
			}
			for i := range 4 {
				pr.Reviews = append(pr.Reviews, giteatest.Review{ID: int64(i + 200), ReviewerID: 8, Reviewer: "asked", State: "REQUEST_REVIEW", SubmittedAt: at(200 + i)})
			}
			f.Pulls.Add("example/one", &pr)
			got, err := f.Client(t, "token").ReadPR(t.Context(), repoOne(t, "Gitea"), forgeapi.PRRef{Number: 1}, forgeapi.WithLastWords(true), forgeapi.WithReviews(false))
			return got.LastWords, 51, err
		},
	}
	for name, read := range reads {
		t.Run(name, func(t *testing.T) {
			got, last, err := read(t)
			if err != nil || len(got) != 10 {
				t.Fatalf("%d words, %v, want ten: %+v", len(got), err, got)
			}
			for i := range got {
				if !got[i].At.Equal(at(last - i)) {
					t.Errorf("word %d is of %v, want %v", i, got[i].At, at(last-i))
				}
			}
		})
	}
}

func TestTheLastWordsAreAskedOfItemsAlone(t *testing.T) {
	for _, forge := range wordForges() {
		t.Run(forge.name, func(t *testing.T) {
			c, sent, _ := forge.open(t)
			repo, asked, before := repoOne(t, forge.name), forgeapi.WithLastWords(true), sent()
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
