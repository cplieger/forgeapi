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
