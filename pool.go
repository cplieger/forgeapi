package forgeapi

import (
	"context"
	"strings"

	"github.com/cplieger/forgeapi/v4/internal/spec"
	"github.com/cplieger/forgeapi/v4/internal/transport"
)

// PoolService is the Gitea family's one rate-limit pool, the whole service:
// every exchange of a Gitea or Forgejo client is charged to it, and an answer
// stating a figure names it.
const PoolService = spec.PoolService

// call opens operation op on conn with variant v, the variant its inputs
// selected, charged from its first exchange to the pool v's row names.
func call(ctx context.Context, conn *transport.Conn, op, v string) context.Context {
	return choose(transport.Call(ctx, op), conn, v)
}

// choose names variant v of the call ctx carries, with its row's pool and
// price.
func choose(ctx context.Context, conn *transport.Conn, v string) context.Context {
	row, _ := spec.RowOf(specProduct(conn.Product()), v)
	return transport.WithVariant(ctx, transport.Variant{Name: v, Pool: row.Pool, Estimate: row.Estimate, Points: row.Points})
}

// listVariant is the ListRepos variant s selects: the credential's list, an
// owner's, or an owner of digits alone, which GitLab resolves by name first.
func listVariant(s *transport.ListSettings) string {
	switch {
	case !s.OwnerSet:
		return "ListRepos:credential"
	case strings.Trim(s.Owner, "0123456789") == "":
		return "ListRepos:digitowner"
	}
	return "ListRepos:owner"
}

// specProduct is the spec column whose variants a connection of product p
// sends; the Gitea family's two products share theirs.
func specProduct(p transport.Product) spec.Product {
	switch p {
	case transport.ProductGitHub:
		return spec.GitHub
	case transport.ProductGitLab:
		return spec.GitLab
	case transport.ProductGitea:
		return spec.Gitea
	}
	return ""
}
