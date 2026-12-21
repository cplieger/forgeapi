package giteatest_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/gitea/giteatest"
)

const commitsRoute = "GET /repos/example/example/commits"

// chain seeds repo on p with n commits on main, the first oldest, each a
// minute after the last and each changing docs/a.txt, and answers the ids
// newest first.
func chain(t *testing.T, p forgeapi.Product, n int) (*giteatest.Fake, []string) {
	t.Helper()
	f := giteatest.New(t, p)
	f.SetUser(&user)
	f.AddRepo(&example)
	ids := make([]string, n)
	for i := range n {
		ids[n-1-i] = fmt.Sprintf("%040x", 0xc0+i)
		c := &giteatest.Commit{
			SHA: fmt.Sprintf("%040x", 0xc0+i), Message: "change " + fmt.Sprint(i), Author: "Example User", Branches: []string{"main"},
			AuthoredAt: day.Add(time.Duration(i) * time.Minute), CommittedAt: day.Add(time.Duration(i) * time.Minute),
			Files: map[string]giteatest.File{"docs/a.txt": {Content: []byte(fmt.Sprint(i))}},
		}
		if i > 0 {
			c.Parents = []string{fmt.Sprintf("%040x", 0xc0+i-1)}
		}
		f.Checks.AddCommit(repo, c)
	}
	return f, ids
}

func isCode(err error, code string) bool {
	fe, ok := errors.AsType[*forgeapi.Error](err)
	return ok && fe.Code == code
}

func shas(items []forgeapi.Commit) []string {
	out := make([]string, len(items))
	for i := range items {
		out[i] = items[i].SHA
	}
	return out
}

// pagesSent is the page each commit list request since from asked for.
func pagesSent(f *giteatest.Fake, from int) []string {
	var out []string
	for _, r := range f.Requests()[from:] {
		if r.Route == commitsRoute {
			q, _ := url.ParseQuery(r.Query)
			out = append(out, q.Get("page"))
		}
	}
	return out
}

func TestListCommitsServesTheHistoryInSlicesOfThePageBound(t *testing.T) {
	// serverPagesRead names each page a call read: where a resumed page's rows
	// fit the walk's width and another, page 1 follows it, and under a path
	// the call leaving page 1 reads the last page a stride of its rows leaves.
	type c struct {
		product         forgeapi.Product
		commits, size   int
		bound           int
		path            bool
		want            [][]int
		serverPagesRead []string
	}
	for name, tc := range map[string]c{
		// Under a path both products page at the range size, which caps the limit.
		"gitea_path_two_full_server_pages": {product: forgeapi.ProductGitea, commits: 6, size: 3, bound: 2, path: true, want: [][]int{{0, 1}, {2}, {3, 4}, {5}}, serverPagesRead: []string{"1", "1", "2", "2", "2"}},
		"gitea_path_short_last_page":       {product: forgeapi.ProductGitea, commits: 5, size: 3, bound: 2, path: true, want: [][]int{{0, 1}, {2}, {3, 4}}, serverPagesRead: []string{"1", "1", "2", "2", "1"}},
		"gitea_path_one_full_server_page":  {product: forgeapi.ProductGitea, commits: 3, size: 3, bound: 2, path: true, want: [][]int{{0, 1}, {2}}, serverPagesRead: []string{"1", "1"}},
		"gitea_without_a_path":             {product: forgeapi.ProductGitea, commits: 5, size: 3, bound: 2, want: [][]int{{0, 1}, {2, 3}, {4}}, serverPagesRead: []string{"1", "2", "1", "3", "1"}},
		"forgejo_path":                     {product: forgeapi.ProductForgejo, commits: 5, size: 3, bound: 2, path: true, want: [][]int{{0, 1}, {2}, {3, 4}}, serverPagesRead: []string{"1", "1", "2", "2", "1"}},
		// A range below the bound gives short pages, each with a next one.
		"forgejo_range_below_the_bound": {product: forgeapi.ProductForgejo, commits: 5, size: 2, bound: 3, path: true, want: [][]int{{0, 1}, {2, 3}, {4}}, serverPagesRead: []string{"1", "3", "2", "1", "3", "1"}},
	} {
		t.Run(name, func(t *testing.T) {
			f, ids := chain(t, tc.product, tc.commits)
			f.Checks.SetCommitsRangeSize(tc.size)
			c := f.Client(t, "example-token")
			opts := []forgeapi.ListOption{forgeapi.WithPageBound(tc.bound)}
			if tc.path {
				opts = append(opts, forgeapi.WithPath("docs/a.txt"))
			}
			var after forgeapi.Cursor
			from := len(f.Requests())
			for i, want := range tc.want {
				page, err := c.ListCommits(t.Context(), exampleRef, "main", append(slices.Clip(opts), forgeapi.WithAfter(after))...)
				wantIDs := make([]string, len(want))
				for j, k := range want {
					wantIDs[j] = ids[k]
				}
				if err != nil || !slices.Equal(shas(page.Items), wantIDs) || page.Total == nil || *page.Total != tc.commits {
					t.Fatalf("page %d = (%v, Total %v, %v), want %v of %d", i+1, shas(page.Items), page.Total, err, wantIDs, tc.commits)
				}
				if last := i == len(tc.want)-1; last != (page.Next == "") {
					t.Fatalf("page %d Next = %q, want one on every page but the last", i+1, page.Next)
				}
				after = page.Next
			}
			if got := pagesSent(f, from); !slices.Equal(got, tc.serverPagesRead) {
				t.Errorf("the walk read server pages %v, want %v", got, tc.serverPagesRead)
			}
		})
	}
}

// A resume into server page 2 recorded at width 3 is refused once the range
// size moves: narrowed, page 1 read once more shows the new width; widened
// to 5, page 2 starts past the history, which only a wider width explains.
func TestListCommitsRefusesAResumeTheServerNowPagesAtAnotherWidth(t *testing.T) {
	for name, c := range map[string]struct {
		size  int
		pages []string
	}{
		"narrowed": {size: 2, pages: []string{"2", "1"}},
		"widened":  {size: 5, pages: []string{"2"}},
	} {
		t.Run(name, func(t *testing.T) {
			f, _ := chain(t, forgeapi.ProductGitea, 5)
			f.Checks.SetCommitsRangeSize(3)
			client := f.Client(t, "example-token")
			opts := []forgeapi.ListOption{forgeapi.WithPageBound(2), forgeapi.WithPath("docs/a.txt")}
			first, err := client.ListCommits(t.Context(), exampleRef, "main", opts...)
			if err != nil {
				t.Fatalf("Setup: page 1 = %v", err)
			}
			second, err := client.ListCommits(t.Context(), exampleRef, "main", append(opts, forgeapi.WithAfter(first.Next))...)
			if err != nil || second.Next == "" {
				t.Fatalf("Setup: page 2 = (%+v, %v), want a continuation into server page 2", second, err)
			}
			f.Checks.SetCommitsRangeSize(c.size)
			from := len(f.Requests())
			page, err := client.ListCommits(t.Context(), exampleRef, "main", append(opts, forgeapi.WithAfter(second.Next))...)
			if !isCode(err, forgeapi.CodeCursorInvalid) || len(page.Items) != 0 {
				t.Errorf("a resume after the range size moved from 3 to %d = (%v, %v), want %s and no row", c.size, shas(page.Items), err, forgeapi.CodeCursorInvalid)
			}
			if got := pagesSent(f, from); !slices.Equal(got, c.pages) {
				t.Errorf("the refused resume read server pages %v, want %v", got, c.pages)
			}
		})
	}
}

// The list page budget counts the pages a walk returns, each slice of a
// server page one, and never a read of page 1 that confirms a width or of
// the last page that tells a path's range: under WithListPages(n) the n-th
// slice is the first capped.
func TestListCommitsCountsTheListPageBudgetInPagesReturned(t *testing.T) {
	for name, c := range map[string]struct {
		commits, budget int
		capped          []bool
		serverPagesRead []string
	}{
		"six_commits_budget_2": {commits: 6, budget: 2, capped: []bool{false, true, true, false}, serverPagesRead: []string{"1", "1", "2", "2", "2"}},
		"six_commits_budget_3": {commits: 6, budget: 3, capped: []bool{false, false, true, false}, serverPagesRead: []string{"1", "1", "2", "2", "2"}},
		// Server pages 2 and 3 each fit two widths, so every resume into one
		// reads page 1 again.
		"seven_commits_budget_4": {
			commits: 7, budget: 4, capped: []bool{false, false, false, true, false}, serverPagesRead: []string{"1", "1", "3", "2", "1", "2", "1", "3", "1"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			f, _ := chain(t, forgeapi.ProductGitea, c.commits)
			f.Checks.SetCommitsRangeSize(3)
			client := f.Client(t, "example-token", forgeapi.WithListPages(c.budget))
			var after forgeapi.Cursor
			from := len(f.Requests())
			for i, capped := range c.capped {
				page, err := client.ListCommits(t.Context(), exampleRef, "main", forgeapi.WithPageBound(2), forgeapi.WithPath("docs/a.txt"), forgeapi.WithAfter(after))
				if err != nil {
					t.Fatalf("page %d = %v", i+1, err)
				}
				if got := page.Partial != nil && page.Partial.Reason == forgeapi.PartialPaginationCap; got != capped {
					t.Errorf("page %d Partial = %+v, want pagination_cap %v", i+1, page.Partial, capped)
				}
				after = page.Next
			}
			if got := pagesSent(f, from); !slices.Equal(got, c.serverPagesRead) {
				t.Errorf("the walk read server pages %v, want %v", got, c.serverPagesRead)
			}
		})
	}
}

// Page 2 of a 5-commit history holding 2 rows is a full page of width 2 or the
// short last page of width 3; page 1 decides, read once more beside the serving
// read even where the list page budget is 1.
func TestListCommitsReadsPageOneOnceMoreWhereTwoWidthsFit(t *testing.T) {
	f, ids := chain(t, forgeapi.ProductGitea, 5)
	f.Checks.SetCommitsRangeSize(3)
	opts := []forgeapi.ListOption{forgeapi.WithPageBound(2), forgeapi.WithPath("docs/a.txt")}
	c := f.Client(t, "example-token")
	first, err := c.ListCommits(t.Context(), exampleRef, "main", opts...)
	if err != nil {
		t.Fatalf("Setup: page 1 = %v", err)
	}
	second, err := c.ListCommits(t.Context(), exampleRef, "main", append(opts, forgeapi.WithAfter(first.Next))...)
	if err != nil {
		t.Fatalf("Setup: page 2 = %v", err)
	}
	from := len(f.Requests())
	page, err := f.Client(t, "example-token", forgeapi.WithListPages(1)).ListCommits(t.Context(), exampleRef, "main", append(opts, forgeapi.WithAfter(second.Next))...)
	if err != nil || !slices.Equal(shas(page.Items), ids[3:]) || page.Next != "" {
		t.Errorf("the resume into server page 2 under WithListPages(1) = (%v, Next %q, %v), want %v and no continuation", shas(page.Items), page.Next, err, ids[3:])
	}
	if got := pagesSent(f, from); !slices.Equal(got, []string{"2", "1"}) {
		t.Errorf("the resume read server pages %v, want 2, then 1 to confirm the width", got)
	}
}

// Each release answers a path no commit touched 404 with its own body
// (services/context/api.go at each tag), and the client reads each as an
// empty history.
func TestListCommitsOfAPathNoCommitTouchedIsAnEmptyHistory(t *testing.T) {
	for name, c := range map[string]struct {
		product forgeapi.Product
		version string
		members map[string]any
	}{
		"gitea_1_26_0":   {forgeapi.ProductGitea, "1.26.0", map[string]any{"errors": nil, "message": "FileCommitsCount", "url": "/api/swagger"}},
		"gitea_1_27_3":   {forgeapi.ProductGitea, "1.27.3", map[string]any{"message": "not found", "url": "/api/swagger"}},
		"forgejo_17_0_3": {forgeapi.ProductForgejo, "17.0.3+gitea-1.22.0", map[string]any{"errors": []any{}, "message": "FileCommitsCount", "url": "/api/swagger"}},
	} {
		t.Run(name, func(t *testing.T) {
			f, _ := chain(t, c.product, 2)
			f.SetVersion(c.version)
			status, _, body := fetch(t, f.APIURL()+"/repos/"+repo+"/commits?path=docs/none.txt")
			var members map[string]any
			if err := json.Unmarshal(body, &members); status != http.StatusNotFound || err != nil || !reflect.DeepEqual(members, c.members) {
				t.Errorf("the list under a path no commit touched = %d %s, want 404 with members %v", status, body, c.members)
			}
			page, err := f.Client(t, "example-token").ListCommits(t.Context(), exampleRef, "main", forgeapi.WithPath("docs/none.txt"))
			if err != nil || len(page.Items) != 0 || page.Total == nil || *page.Total != 0 || page.Next != "" {
				t.Errorf("ListCommits under a path no commit touched = (%+v, %v), want no row, Total 0 and no continuation", page, err)
			}
		})
	}
}

// A list whose walk reaches a parent the repository holds no commit of answers
// 500 naming it, and the fake answers the next list.
func TestListCommitsOfAHistoryMissingAParentAnswers500(t *testing.T) {
	f, ids := chain(t, forgeapi.ProductGitea, 2)
	orphan, missing := fmt.Sprintf("%040x", 0xee), fmt.Sprintf("%040x", 0xef)
	f.Checks.AddCommit(repo, &giteatest.Commit{SHA: orphan, Parents: []string{missing}, CommittedAt: day.Add(time.Hour)})
	status, _, body := fetch(t, f.APIURL()+"/repos/"+repo+"/commits?sha="+orphan)
	var answer map[string]any
	if want := "giteatest: commit " + orphan + " names parent " + missing + ", which the fake holds no commit of"; status != http.StatusInternalServerError || json.Unmarshal(body, &answer) != nil || answer["message"] != want {
		t.Errorf("the list of a history missing a parent = %d %s, want 500 with message %q", status, body, want)
	}
	page, err := f.Client(t, "example-token").ListCommits(t.Context(), exampleRef, "main")
	if err != nil || !slices.Equal(shas(page.Items), ids) {
		t.Errorf("ListCommits after the refused list = (%v, %v), want %v", shas(page.Items), err, ids)
	}
}

func TestListCommitsOfAnEmptyRepositoryAnswers409(t *testing.T) {
	for dir, p := range products {
		t.Run(dir, func(t *testing.T) {
			f := giteatest.New(t, p)
			f.SetUser(&user)
			empty := example
			empty.Empty = true
			f.AddRepo(&empty)
			if status, _, body := fetch(t, f.APIURL()+"/repos/"+repo+"/commits"); status != http.StatusConflict || !strings.Contains(string(body), "Git Repository is empty.") {
				t.Errorf("the commit list of an empty repository = %d %s, want the products' 409", status, body)
			}
		})
	}
}

func TestSetCommitsRangeSizeTakesZeroAsTheDefaultAndPanicsBelowIt(t *testing.T) {
	f, _ := chain(t, forgeapi.ProductGitea, 51)
	f.Checks.SetCommitsRangeSize(3)
	f.Checks.SetCommitsRangeSize(0)
	page, err := f.Client(t, "example-token").ListCommits(t.Context(), exampleRef, "main", forgeapi.WithPageBound(100), forgeapi.WithPath("docs/a.txt"))
	if err != nil || len(page.Items) != 50 {
		t.Errorf("ListCommits after the range size went from 3 to 0 = (%d rows, %v), want the default's 50", len(page.Items), err)
	}
	defer func() {
		if recover() == nil {
			t.Error("SetCommitsRangeSize(-1) returned, want a panic")
		}
	}()
	f.Checks.SetCommitsRangeSize(-1)
}

func TestListCommitsResumesInsideThePinnedHistory(t *testing.T) {
	f, ids := chain(t, forgeapi.ProductForgejo, 3)
	c := f.Client(t, "example-token")
	first, err := c.ListCommits(t.Context(), exampleRef, "main", forgeapi.WithPageBound(2))
	if err != nil {
		t.Fatalf("Setup: page 1 = %v", err)
	}
	pushed := fmt.Sprintf("%040x", 0xff)
	f.Checks.AddCommit(repo, &giteatest.Commit{SHA: pushed, Branches: []string{"main"}, Parents: []string{ids[0]}, CommittedAt: day.Add(time.Hour)})
	from := len(f.Requests())
	rest, err := c.ListCommits(t.Context(), exampleRef, "main", forgeapi.WithPageBound(2), forgeapi.WithAfter(first.Next))
	if err != nil || !slices.Equal(shas(rest.Items), ids[2:]) || rest.Next != "" {
		t.Errorf("the resume after a push = (%v, %v), want %v alone", shas(rest.Items), err, ids[2:])
	}
	for _, r := range f.Requests()[from:] {
		if r.Route != commitsRoute {
			t.Errorf("the resume sent %s, want the pinned history's page alone", r.Route)
		}
	}
	again, err := c.ListCommits(t.Context(), exampleRef, "main", forgeapi.WithPageBound(2))
	if err != nil || !slices.Equal(shas(again.Items), []string{pushed, ids[0]}) {
		t.Errorf("a new walk after the push = (%v, %v), want the pushed commit first", shas(again.Items), err)
	}
}

func TestListCommitsAnswersTheHistoryOfAPathTheTipDeleted(t *testing.T) {
	for dir, p := range products {
		t.Run(dir, func(t *testing.T) {
			f := giteatest.New(t, p)
			f.SetUser(&user)
			f.AddRepo(&example)
			id := func(i int) string { return fmt.Sprintf("%040x", 0xd0+i) }
			files := []map[string]giteatest.File{
				{"x.txt": {Content: []byte("1")}},
				{"x.txt": {Content: []byte("2")}},
				{"docs/a.txt": {Content: []byte("3")}},
				{"docs/a.txt": {Content: []byte("4")}},
			}
			for i, fs := range files {
				c := &giteatest.Commit{SHA: id(i), Branches: []string{"main"}, CommittedAt: day.Add(time.Duration(i) * time.Minute), Files: fs}
				if i > 0 {
					c.Parents = []string{id(i - 1)}
				}
				f.Checks.AddCommit(repo, c)
			}
			page, err := f.Client(t, "example-token").ListCommits(t.Context(), exampleRef, "main", forgeapi.WithPath("x.txt"))
			if want := []string{id(2), id(1), id(0)}; err != nil || !slices.Equal(shas(page.Items), want) {
				t.Errorf("ListCommits under a path the tip deleted = (%v, %v), want its deletion, change and addition %v", shas(page.Items), err, want)
			}
		})
	}
}

func TestListCommitsRefusesAContinuationOfAnotherRefOrPathUnsent(t *testing.T) {
	f, _ := chain(t, forgeapi.ProductGitea, 3)
	c := f.Client(t, "example-token")
	first, err := c.ListCommits(t.Context(), exampleRef, "main", forgeapi.WithPageBound(1), forgeapi.WithPath("docs/a.txt"))
	if err != nil || first.Next == "" {
		t.Fatalf("Setup: page 1 = (%+v, %v), want a continuation", first, err)
	}
	for name, call := range map[string]func() error{
		"another_path": func() error {
			_, err := c.ListCommits(t.Context(), exampleRef, "main", forgeapi.WithPageBound(1), forgeapi.WithPath("docs"), forgeapi.WithAfter(first.Next))
			return err
		},
		"no_path": func() error {
			_, err := c.ListCommits(t.Context(), exampleRef, "main", forgeapi.WithPageBound(1), forgeapi.WithAfter(first.Next))
			return err
		},
		"another_ref": func() error {
			_, err := c.ListCommits(t.Context(), exampleRef, "heads/main", forgeapi.WithPageBound(1), forgeapi.WithPath("docs/a.txt"), forgeapi.WithAfter(first.Next))
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			from := len(f.Requests())
			if err := call(); !isCode(err, forgeapi.CodeCursorInvalid) {
				t.Errorf("the resume = %v, want %s", err, forgeapi.CodeCursorInvalid)
			}
			if sent := f.Requests()[from:]; len(sent) != 0 {
				t.Errorf("the refused resume sent %v, want nothing", sent)
			}
		})
	}
}

func TestResolveRefReadsACommitWhileCommitsAreAdded(t *testing.T) {
	f, ids := chain(t, forgeapi.ProductGitea, 1)
	c := f.Client(t, "example-token")
	// A client's first call takes locks that could order the adds before the
	// reads, so it resolves once before they start.
	if _, err := c.ResolveRef(t.Context(), exampleRef, ids[0]); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	added := make(chan struct{})
	go func() {
		defer close(added)
		for i := range 20 {
			f.Checks.AddCommit(repo, &giteatest.Commit{SHA: fmt.Sprintf("%040x", 0xa0+i), Parents: []string{ids[0]}, CommittedAt: day.Add(time.Duration(i+1) * time.Minute)})
		}
	}()
	for range 20 {
		if got, err := c.ResolveRef(t.Context(), exampleRef, ids[0]); err != nil || got.SHA != ids[0] {
			t.Errorf("ResolveRef(%s) while commits are added = (%s, %v), want %s", ids[0], got.SHA, err, ids[0])
			break
		}
	}
	<-added
}

// Every release strides a path's history by its range size; Gitea and
// Forgejo before 16 serve the whole range and Forgejo from 16 cuts it to the
// limit (modules/git/repo_commit.go CommitsByFileAndRange at Gitea v1.27.3
// and v28.0.0, Forgejo v15.0.9, v16.0.0 and v17.0.3). Under the default
// range of 50, which max_response_items covers, a walk at a bound of 10 reads
// every commit once, in order. A range of 60 is served whole where the
// release serves whole ranges; Forgejo from 16 cuts it to 50 and the walk
// ends on row 49, marked result_window.
func TestListCommitsWalksAPathHistoryAsEachReleaseStridesIt(t *testing.T) {
	for _, test := range []struct {
		name, version string
		p             forgeapi.Product
		cut           bool
	}{
		{"gitea_1.27", "1.27.3", forgeapi.ProductGitea, false},
		{"gitea_28", "28.0.0", forgeapi.ProductGitea, false},
		{"forgejo_15", "15.0.9+gitea-1.22.0", forgeapi.ProductForgejo, false},
		{"forgejo_16", "16.0.0+gitea-1.22.0", forgeapi.ProductForgejo, true},
		{"forgejo_17", "17.0.3+gitea-1.22.0", forgeapi.ProductForgejo, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			for _, size := range []int{0, 60} {
				t.Run(fmt.Sprint("range_", size), func(t *testing.T) {
					f, ids := chain(t, test.p, 120)
					f.SetVersion(test.version)
					f.Checks.SetCommitsRangeSize(size)
					c := f.Client(t, "example-token")
					var got []string
					var last forgeapi.Page[forgeapi.Commit]
					for after := forgeapi.Cursor(""); ; after = last.Next {
						page, err := c.ListCommits(t.Context(), exampleRef, "main", forgeapi.WithPageBound(10), forgeapi.WithPath("docs/a.txt"), forgeapi.WithAfter(after))
						if err != nil || page.Total == nil || *page.Total != 120 {
							t.Fatalf("page after %d rows = (Total %v, %v), want Total 120", len(got), page.Total, err)
						}
						got, last = append(got, shas(page.Items)...), page
						if page.Next == "" {
							break
						}
					}
					want, partial := ids, (*forgeapi.Partial)(nil)
					if test.cut && size == 60 {
						want, partial = ids[:50], &forgeapi.Partial{Reason: forgeapi.PartialResultWindow, Fetched: 50, OmittedAtLeast: 70}
					}
					if !slices.Equal(got, want) || !reflect.DeepEqual(last.Partial, partial) {
						t.Errorf("the walk read %d commits ending %+v, want %d in order ending %+v", len(got), last.Partial, len(want), partial)
					}
				})
			}
		})
	}
}

// Read off the route, with the client's limit of 50 over a range of 60:
// under a path page 2 starts at row 60 on every release, the whole range on
// Gitea and Forgejo before 16 and its first 50 rows from Forgejo 16; without
// a path page 2 is rows 50 to 99 (modules/git/repo_commit.go
// CommitsByFileAndRange at Gitea v1.27.3, Forgejo v15.0.9 and v16.0.0).
func TestTheFakeStridesAPathHistoryAsEachReleaseDoes(t *testing.T) {
	for _, test := range []struct {
		name, version string
		p             forgeapi.Product
		rows          int
	}{
		{"gitea_1.27", "1.27.3", forgeapi.ProductGitea, 60},
		{"forgejo_15", "15.0.9+gitea-1.22.0", forgeapi.ProductForgejo, 60},
		{"forgejo_16", "16.0.0+gitea-1.22.0", forgeapi.ProductForgejo, 50},
	} {
		t.Run(test.name, func(t *testing.T) {
			f, ids := chain(t, test.p, 150)
			f.SetVersion(test.version)
			f.Checks.SetCommitsRangeSize(60)
			for _, read := range []struct {
				query      string
				from, rows int
			}{{"&path=docs/a.txt", 60, test.rows}, {"", 50, 50}} {
				status, _, body := fetch(t, f.APIURL()+"/repos/"+repo+"/commits?sha="+ids[0]+"&limit=50&page=2"+read.query)
				var rows []struct {
					SHA string `json:"sha"`
				}
				if err := json.Unmarshal(body, &rows); status != http.StatusOK || err != nil || len(rows) != read.rows || len(rows) > 0 && rows[0].SHA != ids[read.from] {
					t.Errorf("page 2%s = %d, %d rows (%v), want %d rows from row %d", read.query, status, len(rows), err, read.rows, read.from)
				}
			}
		})
	}
}
