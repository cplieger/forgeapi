package conformance

import (
	"context"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/spec"
)

// archivedAt is when the canonical repository's archive fixtures archived
// it.
var archivedAt = time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC)

// repoWriteOperations is the contract's repository writes. The edit sets the
// canonical repository's own values, so its answer is the canonical record.
var repoWriteOperations = []operation{
	{
		method:   "Client.EditRepo",
		zero:     forgeapi.Repository{},
		mutation: true,
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			return c.EditRepo(ctx, s.repo, forgeapi.RepoEdit{
				Description: new(repoDesc), Visibility: new(forgeapi.VisibilityPublic), Topics: &[]string{repoTopic}, DefaultBranch: new(targetBranch),
			})
		},
		expect: func(p spec.Product, got any) []check { return repoChecks(p, got.(forgeapi.Repository)) },
	},
	{
		method:   "Client.ArchiveRepo",
		zero:     forgeapi.Repository{},
		mutation: true,
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			return c.ArchiveRepo(ctx, s.repo)
		},
		expect: func(p spec.Product, got any) []check {
			g := got.(forgeapi.Repository)
			return replaced(repoChecks(p, g),
				eq("Archived", g.Archived, true),
				eq("ArchivedAt", g.ArchivedAt, archivedAt),
				eq("Affordances.Support(CapCanPush)", verdictOf(g.Affordances.Support(forgeapi.CapCanPush)), forgeapi.SupportNo))
		},
	},
	{
		method:   "Client.UnarchiveRepo",
		zero:     forgeapi.Repository{},
		mutation: true,
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			return c.UnarchiveRepo(ctx, s.repo)
		},
		expect: func(p spec.Product, got any) []check { return repoChecks(p, got.(forgeapi.Repository)) },
	},
}
