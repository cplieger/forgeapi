package conformance

import (
	"context"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/spec"
)

// repoReadOperations is the contract's repository reads: the commit a ref
// names.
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
				present("SHA", g.SHA, ""),
				present("Message", g.Message, ""),
				present("Author", g.Author, ""),
				present("AuthoredAt", g.AuthoredAt, time.Time{}),
				present("CommittedAt", g.CommittedAt, time.Time{}),
				present("WebURL", g.WebURL, ""),
				present("Parents", g.Parents, []string(nil)),
			}
		},
	},
}
