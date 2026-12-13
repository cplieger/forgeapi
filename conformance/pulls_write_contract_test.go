package conformance

import (
	"context"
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
		errorArms: []string{rerunJobs, rerunVerbBefore17},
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
}
