package conformance

import (
	"context"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/spec"
)

// The canonical pull request every pull request fixture carries.
const (
	prTitle      = "Example pull request"
	prBody       = "Example body."
	prWebURL     = "https://forge.example/example/example/pull/1"
	sourceBranch = "example-feature"
)

// The canonical pull request's build and deployment times.
var (
	buildStartedAt  = time.Date(2026, 1, 1, 1, 0, 0, 0, time.UTC)
	buildFinishedAt = time.Date(2026, 1, 1, 2, 0, 0, 0, time.UTC)
	deployedAt      = time.Date(2026, 1, 1, 3, 0, 0, 0, time.UTC)
)

// pullOperations is the contract's pull request reads.
var pullOperations = []operation{
	{
		method:    "Client.ListPRs",
		zero:      forgeapi.Page[forgeapi.PullRequest]{},
		errorArms: []string{"Total, under WithState(ListStateMerged)"},
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			return c.ListPRs(ctx, s.repo)
		},
		items: func(got any) int { return len(got.(forgeapi.Page[forgeapi.PullRequest]).Items) },
		expect: func(p spec.Product, got any) []check {
			g := got.(forgeapi.Page[forgeapi.PullRequest])
			row := first(g.Items)
			return append(pullChecks("Items[].", p, row), []check{
				eq("Items[].LatestBuildStartedAt", row.LatestBuildStartedAt, time.Time{}),
				eq("Items[].LatestBuildFinishedAt", row.LatestBuildFinishedAt, time.Time{}),
				eq("Items[].FirstDeployedToProductionAt", row.FirstDeployedToProductionAt, time.Time{}),
				eq("Next", g.Next, forgeapi.Cursor("")),
				eq("Partial", g.Partial, (*forgeapi.Partial)(nil)),
				eq("Moved", g.Moved, (*forgeapi.Move)(nil)),
				eq("RepoForgeID", g.RepoForgeID, int64(repoForgeID)),
				eq("Total", g.Total, new(1)),
			}...)
		},
	},
	{
		method:    "Client.ListMyPRs",
		zero:      forgeapi.Page[forgeapi.PullRequest]{},
		errorArms: []string{ownerUnresolved, "Total, under a user's owner scope"},
		invoke: func(ctx context.Context, c *forgeapi.Client, _ subject) (any, error) {
			return c.ListMyPRs(ctx)
		},
		items: func(got any) int { return len(got.(forgeapi.Page[forgeapi.PullRequest]).Items) },
		expect: func(p spec.Product, got any) []check {
			g := got.(forgeapi.Page[forgeapi.PullRequest])
			row := first(g.Items)
			return append(pullChecks("Items[].", p, row), []check{
				eq("Items[].LatestBuildStartedAt", row.LatestBuildStartedAt, time.Time{}),
				eq("Items[].LatestBuildFinishedAt", row.LatestBuildFinishedAt, time.Time{}),
				eq("Items[].FirstDeployedToProductionAt", row.FirstDeployedToProductionAt, time.Time{}),
				eq("Next", g.Next, forgeapi.Cursor("")),
				eq("Partial", g.Partial, (*forgeapi.Partial)(nil)),
				eq("Indexed", g.Indexed, p != spec.GitLab),
				eq("Total", g.Total, new(1)),
			}...)
		},
	},
	{
		method:  "Client.ReadPR",
		zero:    forgeapi.PullRequest{},
		resolve: resolvePR,
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			return c.ReadPR(ctx, s.repo, s.pr)
		},
		expect: func(p spec.Product, got any) []check {
			g := got.(forgeapi.PullRequest)
			return append(pullChecks("", p, g),
				eq("LatestBuildStartedAt", g.LatestBuildStartedAt, buildStartedAt),
				eq("LatestBuildFinishedAt", g.LatestBuildFinishedAt, buildFinishedAt),
				eq("FirstDeployedToProductionAt", g.FirstDeployedToProductionAt, deployedAt),
			)
		},
	},
}

// directCancel is the canonical pull request's DirectCancel: a GitLab
// self-managed project whose read carries no merge_trains_enabled answers
// unknown, as its row says.
func directCancel(p spec.Product) forgeapi.Support {
	if p == spec.GitLab {
		return forgeapi.SupportUnknown
	}
	return forgeapi.SupportYes
}

// changesAtHead is the canonical pull request's ChangesAtHead: its one request
// for changes stands on the head commit, which GitLab does not say.
func changesAtHead(p spec.Product) forgeapi.Support {
	if p == spec.GitLab {
		return forgeapi.SupportUnknown
	}
	return forgeapi.SupportYes
}

// pullChecks is the canonical pull request's fields at prefix.
func pullChecks(prefix string, p spec.Product, g forgeapi.PullRequest) []check {
	label := first(g.Labels)
	return []check{
		eq(prefix+"Ref", g.Ref, forgeapi.PRRef{Number: prNumber}),
		eq(prefix+"Repo", g.Repo, repoRef(p)),
		eq(prefix+"RepoForgeID", g.RepoForgeID, int64(repoForgeID)),
		eq(prefix+"Title", g.Title, prTitle),
		eq(prefix+"Body", g.Body, prBody),
		eq(prefix+"Author", g.Author, author),
		eq(prefix+"AuthorKind", g.AuthorKind, forgeapi.AccountKindUser),
		eq(prefix+"SourceBranch", g.SourceBranch, sourceBranch),
		eq(prefix+"SourceRepo", g.SourceRepo, repoRef(p)),
		eq(prefix+"TargetBranch", g.TargetBranch, targetBranch),
		eq(prefix+"WebURL", g.WebURL, prWebURL),
		eq(prefix+"HeadSHA", g.HeadSHA, headSHA),
		eq(prefix+"Labels[].Name", label.Name, labelName),
		eq(prefix+"Labels[].Color", label.Color, labelColor),
		eq(prefix+"Labels[].Description", label.Description, labelDesc),
		eq(prefix+"Assignees", g.Assignees, []string{author}),
		eq(prefix+"AssigneesCut", g.AssigneesCut, false),
		eq(prefix+"Comments", g.Comments, commentCount),
		eq(prefix+"CreatedAt", g.CreatedAt, createdAt),
		eq(prefix+"UpdatedAt", g.UpdatedAt, updatedAt),
		eq(prefix+"MergedAt", g.MergedAt, time.Time{}),
		eq(prefix+"ClosedAt", g.ClosedAt, time.Time{}),
		eq(prefix+"BodyEditedAt", g.BodyEditedAt, updatedAt),
		eq(prefix+"PublishedAt", g.PublishedAt, createdAt),
		eq(prefix+"DueDate", g.DueDate, dueDate),
		eq(prefix+"PreparedAt", g.PreparedAt, createdAt),
		eq(prefix+"MergeAfter", g.MergeAfter, dueDate),
		eq(prefix+"State", g.State, forgeapi.PRStateOpen),
		eq(prefix+"Draft", g.Draft, false),
		eq(prefix+"ReviewRequested", g.ReviewRequested, true),
		eq(prefix+"Action.Mergeable", g.Action.Mergeable, forgeapi.SupportYes),
		eq(prefix+"Action.Checks", g.Action.Checks, forgeapi.CheckPassing),
		eq(prefix+"Action.ChecksPassing", g.Action.ChecksPassing, 2),
		eq(prefix+"Action.ChecksFailing", g.Action.ChecksFailing, 0),
		eq(prefix+"Action.ChecksUnknown", g.Action.ChecksUnknown, 0),
		eq(prefix+"Action.ChecksTotal", g.Action.ChecksTotal, 2),
		eq(prefix+"Action.AutoMergeArmed", g.Action.AutoMergeArmed, forgeapi.SupportNo),
		eq(prefix+"Action.MergeBlocked", g.Action.MergeBlocked, forgeapi.MergeBlockNone),
		eq(prefix+"Action.DirectMerge", g.Action.DirectMerge, forgeapi.SupportYes),
		eq(prefix+"Action.DirectMergeRefusal", g.Action.DirectMergeRefusal, ""),
		eq(prefix+"Action.DirectCancel", g.Action.DirectCancel, directCancel(p)),
		eq(prefix+"Action.DirectCancelRefusal", g.Action.DirectCancelRefusal, ""),
		absent(prefix+"Action.Approvals", g.Action.Approvals, 2, forgeapi.CountUnknown),
		absent(prefix+"Action.ChangesRequested", g.Action.ChangesRequested, 1, forgeapi.CountUnknown),
		eq(prefix+"Action.ChangesAtHead", g.Action.ChangesAtHead, changesAtHead(p)),
		eq(prefix+"Partial", g.Partial, (*forgeapi.Partial)(nil)),
	}
}

// resolvePR points a live read at the newest pull request the live
// repository holds.
func resolvePR(t *testing.T, c *forgeapi.Client, s *subject) {
	t.Helper()
	page, err := c.ListPRs(t.Context(), s.repo, forgeapi.WithState(forgeapi.ListStateAll), forgeapi.WithPageBound(1))
	if err != nil {
		t.Fatalf("Setup: listing %s's pull requests to name one: %v", s.repo.Selector, err)
	}
	if len(page.Items) == 0 {
		t.Skipf("%s holds no pull request to read", s.repo.Selector)
	}
	s.pr = page.Items[0].Ref
}
