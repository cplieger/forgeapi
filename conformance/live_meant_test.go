package conformance

import (
	"os"
	"slices"
	"strings"
	"testing"
	"time"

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
// the issue and on both lists that hold it.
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
			awaitListed(t, name, list, s, func(item *forgeapi.Issue) bool { return len(item.LastWords) == len(made) })
		}
	})
}

// awaitListed reads list until it holds the subject's issue as shown says it
// should be: an index lags a write by some seconds.
func awaitListed(t *testing.T, name string, list func() (forgeapi.Page[forgeapi.Issue], error), s subject, shown func(*forgeapi.Issue) bool) {
	t.Helper()
	for deadline := time.Now().Add(resultWait); ; {
		page, err := list()
		if err != nil {
			t.Errorf("%s = %v", name, err)
			return
		}
		if slices.ContainsFunc(page.Items, func(item forgeapi.Issue) bool {
			return item.Ref == s.issue && strings.EqualFold(item.Repo.Selector, s.repo.Selector) && shown(&item)
		}) {
			return
		}
		if time.Now().After(deadline) {
			t.Errorf("%s does not show issue %d as it was written after %s, in %d rows", name, s.issue.Number, resultWait, len(page.Items))
			return
		}
		if err := sleepCtx(t.Context(), lanePoll); err != nil {
			t.Fatalf("waiting for %s: %v", name, err)
		}
	}
}

// The lists of what the account is assigned to hold an issue once it is, and
// nothing the account is not assigned to. The pull request list names who
// spoke last on each row.
func TestLiveTheListsOfWhatIsMeantForTheAccount(t *testing.T) {
	eachLiveSandbox(t, func(t *testing.T, l *lane, c *forgeapi.Client, s subject) {
		me, err := c.Whoami(t.Context())
		if err != nil {
			t.Fatalf("Setup: Whoami: %v", err)
		}
		mine := func(cut bool, assignees []string) bool { return cut || slices.Contains(assignees, me.Login) }
		openLaneIssue(t, l, &s, "the case assigns")
		if err := l.assignIssue(t.Context(), s.issue.Number, me); err != nil {
			t.Fatalf("Setup: assigning issue %d: %v", s.issue.Number, err)
		}
		assigned := func() (forgeapi.Page[forgeapi.Issue], error) {
			page, err := c.ListMyIssues(t.Context(), forgeapi.WithAssigned(true))
			for i := range page.Items {
				if item := &page.Items[i]; !mine(item.AssigneesCut, item.Assignees) {
					t.Errorf("ListMyIssues, assigned names %d, which %v are assigned to, want the account", item.Ref.Number, item.Assignees)
				}
			}
			return page, err
		}
		awaitListed(t, "ListMyIssues, assigned", assigned, s, func(item *forgeapi.Issue) bool { return mine(item.AssigneesCut, item.Assignees) })
		pulls, err := c.ListMyPRs(t.Context(), forgeapi.WithAssigned(true))
		if err != nil {
			t.Errorf("ListMyPRs, assigned = %v", err)
		}
		for i := range pulls.Items {
			if item := &pulls.Items[i]; !mine(item.AssigneesCut, item.Assignees) {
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
		if err != nil {
			t.Fatalf("ListRuns with its wait reasons = %v", err)
		}
		// A run GitHub makes itself has no workflow file, and one for a pull
		// request on Gitea and Forgejo names its number in the branch's place.
		at := slices.IndexFunc(all.Items, func(r forgeapi.Run) bool {
			return r.Branch != "" && forgeapi.ValidateRef(r.Branch) == nil && !strings.HasPrefix(r.WorkflowPath, "dynamic/")
		})
		if at < 0 {
			t.Skipf("none of the %d newest runs names a branch and a file to ask for", len(all.Items))
		}
		branch, workflow := all.Items[at].Branch, all.Items[at].WorkflowPath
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
