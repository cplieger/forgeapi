package conformance

import (
	"context"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/spec"
)

// The canonical commit's message and parent, beside headSHA.
const (
	commitMessage = "Example commit.\n\nThe example body."
	parentSHA     = "9e8d7c6b5a4f3e2d1c0b9a8f7e6d5c4b3a2f1e0d"
)

// repoReadOperations is the contract's repository reads.
var repoReadOperations = []operation{
	{
		method: "Client.ResolveRef",
		zero:   forgeapi.Commit{},
		invoke: func(ctx context.Context, c *forgeapi.Client, s subject) (any, error) {
			return c.ResolveRef(ctx, s.repo, s.ref)
		},
		expect: func(_ spec.Product, got any) []check {
			g := got.(forgeapi.Commit)
			return []check{
				eq("SHA", g.SHA, headSHA),
				eq("Message", g.Message, commitMessage),
				eq("Author", g.Author, accountName),
				eq("AuthoredAt", g.AuthoredAt, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)),
				eq("CommittedAt", g.CommittedAt, updatedAt),
				eq("WebURL", g.WebURL, repoWebURL+"/commit/"+headSHA),
				eq("Parents", g.Parents, []string{parentSHA}),
			}
		},
	},
}
