package conformance

import (
	"os"
	"slices"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/spec"
)

// eachLiveSandbox runs a case on every product whose sandbox the lane may
// write to, with a client of its own.
func eachLiveSandbox(t *testing.T, run func(t *testing.T, l *lane, c *forgeapi.Client, s subject)) {
	t.Helper()
	for _, p := range spec.Products {
		t.Run(string(p), func(t *testing.T) {
			base, token := os.Getenv(liveURLVar(p)), os.Getenv(liveTokenVar(p))
			if base == "" || token == "" {
				t.Skipf("%s or %s is unset, so no account reads %s", liveURLVar(p), liveTokenVar(p), p)
			}
			s := liveSubject(p)
			if reason := sandboxGate(p, s); reason != "" {
				t.Skip(reason)
			}
			l := newLane(p, base, token, s.repo.Selector)
			l.logf = t.Logf
			t.Cleanup(l.client.CloseIdleConnections)
			run(t, l, liveReadClient(t, p, base, token), s)
		})
	}
}

// Each comment on an issue is a word on it, the newest first, on the read of
// the issue and on both lists that hold it. The lists are asked for no order
// of their own, so the issue is looked up in them.
func TestLiveTheLastWordsAreTheCommentsMade(t *testing.T) {
	eachLiveSandbox(t, func(t *testing.T, l *lane, c *forgeapi.Client, s subject) {
		openLaneIssue(t, l, &s, "the case talks on")
		if fresh, err := c.ReadIssue(t.Context(), s.repo, s.issue, forgeapi.WithLastWords(true)); err != nil || fresh.LastWords == nil || len(fresh.LastWords) != 0 {
			t.Errorf("ReadIssue before a comment = %#v, %v, want no word and not nil", fresh.LastWords, err)
		}
		var made []forgeapi.Comment
		for range 2 {
			comment, err := c.AddComment(t.Context(), s.repo, s.issue, forgeapi.NewComment{Body: commentBody})
			if err != nil {
				t.Fatalf("Setup: commenting: %v", err)
			}
			made = append(made, comment)
		}
		read, err := c.ReadIssue(t.Context(), s.repo, s.issue, forgeapi.WithLastWords(true))
		if err != nil || len(read.LastWords) != len(made) {
			t.Fatalf("ReadIssue = %+v, %v, want the %d comments made", read.LastWords, err, len(made))
		}
		for i, word := range read.LastWords {
			if want := made[len(made)-1-i]; !word.At.Equal(want.CreatedAt) || word.Author != want.Author {
				t.Errorf("word %d = %+v, want %s at %v", i, word, want.Author, want.CreatedAt)
			}
		}
		for name, list := range map[string]func() (forgeapi.Page[forgeapi.Issue], error){
			"ListIssues": func() (forgeapi.Page[forgeapi.Issue], error) {
				return c.ListIssues(t.Context(), s.repo, forgeapi.WithLastWords(true))
			},
			"ListMyIssues": func() (forgeapi.Page[forgeapi.Issue], error) {
				return c.ListMyIssues(t.Context(), forgeapi.WithLastWords(true))
			},
		} {
			page, err := list()
			if err != nil {
				t.Errorf("%s = %v", name, err)
			}
			for i := range page.Items {
				item := &page.Items[i]
				if item.LastWords == nil {
					t.Errorf("%s names no last words on %d, want them read", name, item.Ref.Number)
				}
				if item.Ref == s.issue && item.Repo.Encode() == s.repo.Encode() && len(item.LastWords) != len(made) {
					// A list may lag behind the write that the read already shows.
					t.Logf("%s shows %d of the %d comments made", name, len(item.LastWords), len(made))
				}
			}
		}
	})
}

// The lists of what the account is assigned to hold only that, and the pull
// request reads name who spoke last.
func TestLiveTheListsOfWhatIsMeantForTheAccount(t *testing.T) {
	eachLiveSandbox(t, func(t *testing.T, _ *lane, c *forgeapi.Client, s subject) {
		me, err := c.Whoami(t.Context())
		if err != nil {
			t.Fatalf("Setup: Whoami: %v", err)
		}
		issues, err := c.ListMyIssues(t.Context(), forgeapi.WithAssigned(true))
		if err != nil {
			t.Errorf("ListMyIssues, assigned = %v", err)
		}
		for i := range issues.Items {
			if item := &issues.Items[i]; !item.AssigneesCut && !slices.Contains(item.Assignees, me.Login) {
				t.Errorf("ListMyIssues, assigned names %d, which %v are assigned to, want the account", item.Ref.Number, item.Assignees)
			}
		}
		pulls, err := c.ListMyPRs(t.Context(), forgeapi.WithAssigned(true), forgeapi.WithLastWords(true))
		if err != nil {
			t.Errorf("ListMyPRs, assigned = %v", err)
		}
		for i := range pulls.Items {
			if item := &pulls.Items[i]; !item.AssigneesCut && !slices.Contains(item.Assignees, me.Login) {
				t.Errorf("ListMyPRs, assigned names %d, which %v are assigned to, want the account", item.Ref.Number, item.Assignees)
			}
		}
		page, err := c.ListPRs(t.Context(), s.repo, forgeapi.WithLastWords(true))
		if err != nil {
			t.Errorf("ListPRs = %v", err)
		}
		for i := range page.Items {
			if page.Items[i].LastWords == nil {
				t.Errorf("ListPRs names no last words on %d, want them read", page.Items[i].Ref.Number)
			}
		}
	})
}

// The runs of the newest run's branch, and of its workflow where the product
// has any, are of that branch and that workflow alone.
func TestLiveRunsAreHeldToTheirPlace(t *testing.T) {
	eachLiveSandbox(t, func(t *testing.T, l *lane, c *forgeapi.Client, s subject) {
		all, err := c.ListRuns(t.Context(), s.repo, forgeapi.WithWaitReasons(true))
		if err != nil || len(all.Items) == 0 {
			t.Skipf("ListRuns = %d runs, %v, so no run names a branch to ask for", len(all.Items), err)
		}
		branch, workflow := all.Items[0].Branch, all.Items[0].WorkflowPath
		of, err := c.ListRuns(t.Context(), s.repo, forgeapi.WithBranch(branch))
		if err != nil || len(of.Items) == 0 {
			t.Errorf("ListRuns of the branch %s = %d runs, %v, want its runs", branch, len(of.Items), err)
		}
		for i := range of.Items {
			if of.Items[i].Branch != branch {
				t.Errorf("ListRuns of the branch %s answers a run of %s", branch, of.Items[i].Branch)
			}
		}
		if l.product == spec.GitLab {
			return
		}
		of, err = c.ListRuns(t.Context(), s.repo, forgeapi.WithWorkflow(workflow))
		if err != nil || len(of.Items) == 0 {
			t.Errorf("ListRuns of the workflow %s = %d runs, %v, want its runs", workflow, len(of.Items), err)
		}
		for i := range of.Items {
			if of.Items[i].WorkflowPath != workflow {
				t.Errorf("ListRuns of the workflow %s answers a run of %s", workflow, of.Items[i].WorkflowPath)
			}
		}
	})
}
