package conformance

import (
	"context"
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
		all, since := forgeapi.WithState(forgeapi.ListStateAll), forgeapi.WithUpdatedSince(closed.UpdatedAt)
		for name, list := range map[string]func() (forgeapi.Page[forgeapi.Issue], error){
			"ListIssues":   func() (forgeapi.Page[forgeapi.Issue], error) { return c.ListIssues(t.Context(), s.repo, all, since) },
			"ListMyIssues": func() (forgeapi.Page[forgeapi.Issue], error) { return c.ListMyIssues(t.Context(), all, since) },
		} {
			held := func() (forgeapi.Page[forgeapi.Issue], error) {
				page, err := list()
				for i := range page.Items {
					if item := &page.Items[i]; item.UpdatedAt.Before(closed.UpdatedAt.Truncate(time.Second)) {
						t.Errorf("%s since %v holds issue %d, last updated at %v", name, closed.UpdatedAt, item.Ref.Number, item.UpdatedAt)
					}
				}
				return page, err
			}
			awaitListed(t, name, held, s, func(item *forgeapi.Issue) bool { return item.State == forgeapi.IssueStateClosed })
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
