package conformance

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
)

// Each site holds its lists to the last update it is asked for: a closed issue
// is among what changed since its closing, and nothing changed since an hour
// from now.
func TestLiveAListAnswersOnlyWhatChangedSince(t *testing.T) {
	eachLiveSandbox(t, func(t *testing.T, l *lane, c *forgeapi.Client, s subject) {
		openLaneIssue(t, l, &s, "the case closes it")
		closed, err := c.CloseIssue(t.Context(), s.repo, s.issue, forgeapi.IssueClose{})
		if err != nil {
			t.Fatalf("Setup: closing the issue: %v", err)
		}
		all := forgeapi.WithState(forgeapi.ListStateAll)
		holds := func(i forgeapi.Issue) bool {
			return i.Ref.Number == s.issue.Number && i.State == forgeapi.IssueStateClosed && !i.UpdatedAt.Before(closed.UpdatedAt.Truncate(time.Second))
		}
		page, err := c.ListIssues(t.Context(), s.repo, all, forgeapi.WithUpdatedSince(closed.UpdatedAt))
		if err != nil || !slices.ContainsFunc(page.Items, holds) {
			t.Errorf("ListIssues since its closing = %d rows, %v, want the closed issue", len(page.Items), err)
		}
		// A search can lag the record.
		deadline := time.Now().Add(l.settle)
		for {
			page, err = c.ListMyIssues(t.Context(), all, forgeapi.WithUpdatedSince(closed.UpdatedAt))
			if err != nil || slices.ContainsFunc(page.Items, holds) || time.Now().After(deadline) {
				break
			}
			time.Sleep(l.poll)
		}
		if err != nil || !slices.ContainsFunc(page.Items, holds) {
			t.Errorf("ListMyIssues since its closing = %d rows, %v, want the closed issue", len(page.Items), err)
		}
		ahead := forgeapi.WithUpdatedSince(time.Now().Add(time.Hour))
		for name, list := range map[string]func(context.Context) (int, error){
			"ListIssues": func(ctx context.Context) (int, error) {
				p, err := c.ListIssues(ctx, s.repo, all, ahead)
				return len(p.Items), err
			},
			"ListMyIssues": func(ctx context.Context) (int, error) {
				p, err := c.ListMyIssues(ctx, all, ahead)
				return len(p.Items), err
			},
			"ListPRs": func(ctx context.Context) (int, error) {
				p, err := c.ListPRs(ctx, s.repo, all, ahead)
				return len(p.Items), err
			},
			"ListMyPRs": func(ctx context.Context) (int, error) {
				p, err := c.ListMyPRs(ctx, all, ahead)
				return len(p.Items), err
			},
		} {
			if n, err := list(t.Context()); n != 0 || err != nil {
				t.Errorf("%s since an hour from now = %d rows, %v, want none", name, n, err)
			}
		}
	})
}
