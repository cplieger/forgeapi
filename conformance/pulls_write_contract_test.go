package conformance

import (
	"context"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/spec"
)

// pullWriteOperations is the contract's pull request writes.
var pullWriteOperations = []operation{
	{
		method:   "Client.CreatePR",
		zero:     forgeapi.PullRequest{},
		mutation: true,
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			return c.CreatePR(ctx, s.repo, forgeapi.NewPullRequest{
				SourceBranch: s.source, TargetBranch: s.target, Title: s.prefix + prTitle, Body: prBody, Labels: []string{s.label},
			})
		},
		expect: func(p spec.Product, got any) []check {
			return writtenPullChecks(p, got.(forgeapi.PullRequest), false)
		},
	},
	{
		method:   "Client.ClosePR",
		zero:     forgeapi.PullRequest{},
		mutation: true,
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			return c.ClosePR(ctx, s.repo, s.pr)
		},
		expect: func(p spec.Product, got any) []check {
			g := got.(forgeapi.PullRequest)
			return replaced(writtenPullChecks(p, g, true),
				eq("State", g.State, forgeapi.PRStateClosed),
				eq("ClosedAt", g.ClosedAt, closedAt))
		},
	},
	{
		method:   "Client.ReopenPR",
		zero:     forgeapi.PullRequest{},
		mutation: true,
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			return c.ReopenPR(ctx, s.repo, s.pr)
		},
		expect: func(p spec.Product, got any) []check {
			return writtenPullChecks(p, got.(forgeapi.PullRequest), true)
		},
	},
	{
		method:    "Client.RerunFailedChecks",
		mutation:  true,
		errorArms: []string{rerunJobs, verbAbsentBefore17},
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			return nil, c.RerunFailedChecks(ctx, s.repo, s.pr, s.ref)
		},
	},
}

// writtenPullChecks is the canonical open pull request as a write answers
// it, its build and deployment times read where built is set.
func writtenPullChecks(p spec.Product, g forgeapi.PullRequest, built bool) []check {
	started, finished, deployed := time.Time{}, time.Time{}, time.Time{}
	if built {
		started, finished, deployed = buildStartedAt, buildFinishedAt, deployedAt
	}
	return append(pullChecks("", p, g),
		eq("LatestBuildStartedAt", g.LatestBuildStartedAt, started),
		eq("LatestBuildFinishedAt", g.LatestBuildFinishedAt, finished),
		eq("FirstDeployedToProductionAt", g.FirstDeployedToProductionAt, deployed),
	)
}

// pullEditOperations is the contract's pull request edits, draft, review
// and branch writes.
var pullEditOperations = []operation{
	{
		method:   "Client.EditPR",
		zero:     forgeapi.PullRequest{},
		mutation: true,
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			return c.EditPR(ctx, s.repo, s.pr, forgeapi.PREdit{Title: new(s.prefix + prTitle), Body: new(prBody)})
		},
		expect: func(p spec.Product, got any) []check {
			return writtenPullChecks(p, got.(forgeapi.PullRequest), true)
		},
	},
	{
		method:   "Client.SetDraft",
		mutation: true,
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			return nil, c.SetDraft(ctx, s.repo, s.pr, true)
		},
	},
	{
		method:   "Client.SubmitReview",
		mutation: true,
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			return nil, c.SubmitReview(ctx, s.repo, s.pr, forgeapi.NewReview{Event: forgeapi.ReviewComment, Body: commentBody})
		},
	},
	{
		method:   "Client.RequestReview",
		mutation: true,
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			return nil, c.RequestReview(ctx, s.repo, s.pr, []string{s.reviewer})
		},
	},
	{
		method:   "Client.UpdateBranch",
		mutation: true,
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			return nil, c.UpdateBranch(ctx, s.repo, s.pr, forgeapi.BranchUpdate{Rebase: s.product == spec.GitLab})
		},
	},
}

// mergeOperations is the contract's merge.
var mergeOperations = []operation{
	{
		method:   "Client.MergePR",
		zero:     forgeapi.MergeOutcome{},
		mutation: true,
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			return c.MergePR(ctx, s.repo, s.pr, forgeapi.MergeRequest{RepoForgeID: s.forgeID, HeadSHA: s.ref, BaseRef: s.target, Intent: forgeapi.IntentNoSquash})
		},
		expect: func(_ spec.Product, got any) []check {
			g := got.(forgeapi.MergeOutcome)
			return []check{eq("State", g.State, forgeapi.MergeMerged), eq("Attributed", g.Attributed, true), eq("Refusal", g.Refusal == nil, true)}
		},
	},
	{
		method:   "Client.MergeResult",
		zero:     forgeapi.MergeOutcome{},
		mutation: true,
		dotcom:   true,
		prelude:  "Client.MergePR",
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			return c.MergeResult(ctx, s.repo, s.pr, s.ticket)
		},
		expect: func(_ spec.Product, got any) []check {
			g := got.(forgeapi.MergeOutcome)
			return []check{eq("State", g.State, forgeapi.MergeMerged), eq("Attributed", g.Attributed, true), eq("Refusal", g.Refusal == nil, true)}
		},
	},
	{
		method: "Client.MergeStatus",
		zero:   forgeapi.MergeStatus{},
		// A merged or armed merge request's fields, which the canonical open
		// one leaves unset, are asserted by the GitLab merge state test.
		errorArms: []string{"MergedByKind", "AutoMerge.EnabledAt", "AutoMerge.Method"},
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			return c.MergeStatus(ctx, s.repo, s.pr, s.forgeID)
		},
		resolve: resolveMerge,
		expect: func(_ spec.Product, got any) []check {
			g := got.(forgeapi.MergeStatus)
			return []check{
				eq("State", g.State, forgeapi.PRStateOpen), eq("WebURL", g.WebURL, prWebURL), eq("MergeCommit", g.MergeCommit, ""),
				eq("MergedBy", g.MergedBy, ""), eq("AutoMergeArmed", g.AutoMergeArmed, forgeapi.SupportNo), eq("Moved", g.Moved, (*forgeapi.Move)(nil)),
				eq("AutoMerge", g.AutoMerge, (*forgeapi.AutoMergeRequest)(nil)),
			}
		},
	},
	{
		method:   "Client.CancelAutoMerge",
		mutation: true,
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			return nil, c.CancelAutoMerge(ctx, s.repo, s.pr, forgeapi.CancelRequest{RepoForgeID: s.forgeID, HeadSHA: s.ref, BaseRef: s.target})
		},
	},
}

// resolveMerge points a live merge state read at the newest pull request
// of the live repository and that repository's forge id.
func resolveMerge(t *testing.T, c *forgeapi.Client, s *subject) {
	t.Helper()
	resolvePR(t, c, s)
	r, err := c.ReadRepo(t.Context(), forgeapi.ByRef(s.repo))
	if err != nil {
		t.Fatalf("Setup: reading %s for its forge id: %v", s.repo.Selector, err)
	}
	s.forgeID = r.ForgeID
}
