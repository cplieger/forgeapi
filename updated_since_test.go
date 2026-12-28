package forgeapi_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/gitea/giteatest"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
	"github.com/cplieger/forgeapi/v3/gitlab/gitlabtest"
	"github.com/cplieger/forgeapi/v3/internal/githubwire"
)

var changed = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

// changes are the items of a repository "me/app" on every site: their number,
// state and last update in seconds from changed. The even ones are issues.
var changes = []struct {
	state string
	n, at int
}{
	{"open", 1, -1},
	{"open", 2, -1},
	{"open", 3, 0},
	{"open", 4, 0},
	{"closed", 5, 60},
	{"closed", 6, 60},
	{"merged", 7, 90},
	{"closed", 8, -90},
	{"merged", 9, -90},
	{"open", 10, 3600},
	{"open", 11, 3600},
}

func changedSites(t *testing.T) map[string]*forgeapi.Client {
	t.Helper()
	gh, gl, gt := githubtest.New(t, forgeapi.ProductGitHubCom), gitlabtest.New(t), giteatest.New(t, forgeapi.ProductGitea)
	me := forgeapi.Owner{Login: "me", ForgeID: 1, Kind: forgeapi.OwnerUser}
	gh.SetUser(&githubtest.User{Login: "me", ID: 1})
	gh.AddRepo(&githubtest.Repo{Name: "app", ID: 11, Owner: me, DefaultBranch: "main", HasIssues: true, Push: true})
	gl.SetUser(&gitlabtest.User{Username: "me", ID: 1})
	gl.AddProject(&gitlabtest.Project{ID: 11, Path: "me/app"})
	gt.SetUser(&giteatest.User{Login: "me", ID: 1})
	gt.AddRepo(&giteatest.Repo{Name: "app", ID: 11, Owner: "me", DefaultBranch: "main", HasIssues: true, Push: true})
	gt.Checks.AddCommit("me/app", &giteatest.Commit{SHA: sha40, Branches: []string{"main", "f"}})
	for _, c := range changes {
		id, at := int64(100+c.n), changed.Add(time.Duration(c.at)*time.Second)
		hub, lab := c.state, c.state
		if lab == "open" {
			lab = "opened"
		}
		if c.n%2 == 0 {
			gh.Issues.Add("me/app", &githubtest.Issue{Number: c.n, ID: id, Title: "t", Author: "me", AuthorType: "User", State: hub, CreatedAt: at, UpdatedAt: at})
			gl.Issues.Add(11, &gitlabtest.Issue{IID: c.n, ID: id, Title: "t", Author: "me", State: lab, CreatedAt: at, UpdatedAt: at})
			gt.Issues.Add("me/app", &giteatest.Issue{Number: c.n, ID: id, Title: "t", Author: "me", State: hub, CreatedAt: at, UpdatedAt: at})
			continue
		}
		merged := time.Time{}
		tea := hub
		if hub == "merged" {
			merged, tea = at, "closed"
		}
		doc := map[string]string{"open": "OPEN", "closed": "CLOSED", "merged": "MERGED"}[hub]
		gh.Pulls.Add("me/app", &githubtest.PullRequest{Number: c.n, Title: "t", Author: "me", AuthorType: "User", State: doc, HeadRef: "f", HeadSHA: sha40, BaseRef: "main", CreatedAt: at, UpdatedAt: at, MergedAt: merged})
		gl.MergeRequests.Add(11, &gitlabtest.MergeRequest{IID: c.n, Title: "t", Author: "me", State: lab, SourceBranch: "f", TargetBranch: "main", HeadSHA: sha40, CreatedAt: at, UpdatedAt: at, MergedAt: merged})
		gt.Pulls.Add("me/app", &giteatest.PullRequest{Number: c.n, Title: "t", Author: "me", State: tea, Merged: hub == "merged", HeadRef: "f", HeadSHA: sha40, BaseRef: "main", CreatedAt: at, UpdatedAt: at})
	}
	return map[string]*forgeapi.Client{"github": gh.Client(t, "ghp_test"), "gitlab": gl.Client(t, "glpat-test"), "gitea": gt.Client(t, "test-token")}
}

const sha40 = "1f0e7b3c9a5d84620ef1c3b7a6d5948e2f0b1c3d"

func TestAnItemListAnswersOnlyWhatChangedSince(t *testing.T) {
	ref := forgeapi.RepoRef{Selector: "me/app"}
	since := forgeapi.WithUpdatedSince(changed)
	// Each row is told as its number, below zero for a closed one and a thousand
	// more for a merged one.
	pulls := func(p forgeapi.PullRequest) int {
		return map[forgeapi.PRState]int{forgeapi.PRStateOpen: p.Ref.Number, forgeapi.PRStateClosed: -p.Ref.Number, forgeapi.PRStateMerged: 1000 + p.Ref.Number}[p.State]
	}
	issues := func(i forgeapi.Issue) int {
		return map[forgeapi.IssueState]int{forgeapi.IssueStateOpen: i.Ref.Number, forgeapi.IssueStateClosed: -i.Ref.Number}[i.State]
	}
	for site, c := range changedSites(t) {
		closed := []int{-5}
		if site == "gitea" {
			closed = []int{-5, 1007} // its route counts a merged one among the closed
		}
		for name, tc := range map[string]struct {
			opts          []forgeapi.ListOption
			pulls, issues []int
		}{
			"open":             {opts: []forgeapi.ListOption{since}, pulls: []int{3, 11}, issues: []int{4, 10}},
			"every_state":      {opts: []forgeapi.ListOption{since, forgeapi.WithState(forgeapi.ListStateAll)}, pulls: []int{-5, 3, 11, 1007}, issues: []int{-6, 4, 10}},
			"a_page_at_a_time": {opts: []forgeapi.ListOption{since, forgeapi.WithState(forgeapi.ListStateAll), forgeapi.WithPageBound(1)}, pulls: []int{-5, 3, 11, 1007}, issues: []int{-6, 4, 10}},
			"no_time":          {opts: []forgeapi.ListOption{forgeapi.WithState(forgeapi.ListStateAll)}, pulls: []int{-5, 1, 3, 11, 1007, 1009}, issues: []int{-8, -6, 2, 4, 10}},
			"merged":           {opts: []forgeapi.ListOption{since, forgeapi.WithState(forgeapi.ListStateMerged)}, pulls: []int{1007}},
			"merged_by_ones":   {opts: []forgeapi.ListOption{since, forgeapi.WithState(forgeapi.ListStateMerged), forgeapi.WithPageBound(1)}, pulls: []int{1007}},
			"closed":           {opts: []forgeapi.ListOption{since, forgeapi.WithState(forgeapi.ListStateClosed)}, pulls: closed, issues: []int{-6}},
			"under_its_owner":  {opts: []forgeapi.ListOption{since, forgeapi.WithState(forgeapi.ListStateAll)}, pulls: []int{-5, 3, 11, 1007}, issues: []int{-6, 4, 10}},
		} {
			t.Run(site+"_"+name, func(t *testing.T) {
				across := tc.opts
				if name == "under_its_owner" {
					across = append(slices.Clone(tc.opts), forgeapi.WithOwner("me"))
				}
				numbers(t, "ListPRs", tc.pulls, pulls, func(ctx context.Context, more ...forgeapi.ListOption) (forgeapi.Page[forgeapi.PullRequest], error) {
					return c.ListPRs(ctx, ref, append(slices.Clone(tc.opts), more...)...)
				})
				numbers(t, "ListMyPRs", tc.pulls, pulls, func(ctx context.Context, more ...forgeapi.ListOption) (forgeapi.Page[forgeapi.PullRequest], error) {
					return c.ListMyPRs(ctx, append(slices.Clone(across), more...)...)
				})
				if tc.issues == nil {
					return
				}
				numbers(t, "ListIssues", tc.issues, issues, func(ctx context.Context, more ...forgeapi.ListOption) (forgeapi.Page[forgeapi.Issue], error) {
					return c.ListIssues(ctx, ref, append(slices.Clone(tc.opts), more...)...)
				})
				numbers(t, "ListMyIssues", tc.issues, issues, func(ctx context.Context, more ...forgeapi.ListOption) (forgeapi.Page[forgeapi.Issue], error) {
					return c.ListMyIssues(ctx, append(slices.Clone(across), more...)...)
				})
			})
		}
	}
}

// GitHub's list of a repository ends at the first older row, which holds only
// while the document asks for the newest update first.
func TestGitHubsPullRequestsAreAskedForByTheirLastUpdate(t *testing.T) {
	for _, doc := range []githubwire.Document{githubwire.PRList, githubwire.PRListEnterprise} {
		if !strings.Contains(doc.Text, "orderBy: {field: UPDATED_AT, direction: DESC}") {
			t.Errorf("%s does not ask for the newest update first", doc.Name)
		}
	}
}

func numbers[T any](t *testing.T, list string, want []int, number func(T) int, call func(context.Context, ...forgeapi.ListOption) (forgeapi.Page[T], error)) {
	t.Helper()
	rows, err := forgeapi.ListAll(t.Context(), call, number)
	if err != nil {
		t.Errorf("%s = %v", list, err)
		return
	}
	var got []int
	for i := range rows {
		got = append(got, number(rows[i]))
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("%s = %v, want %v", list, got, want)
	}
}

func TestTheTimeOfTheLastUpdateIsHeldToItsLists(t *testing.T) {
	ref := forgeapi.RepoRef{Selector: "me/app"}
	since := forgeapi.WithUpdatedSince(changed)
	for site, c := range changedSites(t) {
		t.Run(site, func(t *testing.T) {
			code := func(what, want string, err error) {
				t.Helper()
				if fe, ok := errors.AsType[*forgeapi.Error](err); !ok || fe.Code != want {
					t.Errorf("%s = %v, want %s", what, err, want)
				}
			}
			_, err := c.ListRuns(t.Context(), ref, since)
			code("ListRuns", forgeapi.CodeListSinceInvalid, err)
			_, err = c.ListLabels(t.Context(), ref, since)
			code("ListLabels", forgeapi.CodeListSinceInvalid, err)
			_, err = c.ListMyPRs(t.Context(), forgeapi.WithUpdatedSince(time.Time{}))
			code("ListMyPRs since the zero time", forgeapi.CodeListSinceInvalid, err)
			_, err = c.ListMyIssues(t.Context(), forgeapi.WithState(forgeapi.ListStateMerged))
			code("ListMyIssues of merged ones", forgeapi.CodeListStateInvalid, err)
			page, err := c.ListMyIssues(t.Context(), since, forgeapi.WithPageBound(1))
			if err != nil || page.Next == "" {
				t.Fatalf("Setup: ListMyIssues = %+v, %v, want a second page", page, err)
			}
			_, err = c.ListMyIssues(t.Context(), forgeapi.WithUpdatedSince(changed.Add(time.Second)), forgeapi.WithPageBound(1), forgeapi.WithAfter(page.Next))
			code("a continuation under another time", forgeapi.CodeCursorInvalid, err)
			if _, err = c.ListMyIssues(t.Context(), since, forgeapi.WithState(forgeapi.ListStateOpen), forgeapi.WithPageBound(1), forgeapi.WithAfter(page.Next)); err != nil {
				t.Errorf("a continuation under the state it had by default = %v, want its page", err)
			}
			_, err = c.ListMyIssues(t.Context(), since, forgeapi.WithState(forgeapi.ListStateAll), forgeapi.WithPageBound(1), forgeapi.WithAfter(page.Next))
			code("a continuation under another state", forgeapi.CodeCursorInvalid, err)
		})
	}
}
