package forgeapi

import (
	"context"
	"net/url"
	"slices"
	"strings"

	"github.com/cplieger/forgeapi/v3/internal/spec"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// PoolService is the Gitea family's one rate-limit pool, the whole service:
// every exchange of a Gitea or Forgejo client is charged to it, and an answer
// stating a figure names it.
const PoolService = spec.PoolService

// call opens operation op on conn with variant v, the variant its inputs
// selected.
func call(ctx context.Context, conn *transport.Conn, op, v string) context.Context {
	return choose(transport.Call(ctx, op), conn, v)
}

// choose names variant v of the call ctx carries, gives the call the
// preflight allowance v's entry counts, and states whether an anonymous
// connection is served it: where v's first row is ([spec.Row.Credential]).
func choose(ctx context.Context, conn *transport.Conn, v string) context.Context {
	ctx = transport.WithVariant(ctx, v)
	e, row, ok := spec.Start(specProduct(conn.Product()), v)
	if ok {
		ctx = transport.Preflights(ctx, e.Preflights)
	}
	return transport.WithAnonymous(ctx, ok && row.Credential != spec.CredentialRequired)
}

// declare is req declared as row name of req.Op on conn's product: the
// row's exchange kind, replay, credential, grant and redirect policies, pool,
// price, query keys and stated literals, and an owner-spanning page sent
// unconditional, which only the GitHub client relaxes, for an App's token. A
// row the spec does not declare leaves req undeclared, which the transport
// refuses before anything is sent.
func declare(conn *transport.Conn, name string, req *transport.Request) *transport.Request {
	p := specProduct(conn.Product())
	row, ok := spec.Physical(p, req.Op, name)
	if !ok {
		return req
	}
	req.Exchange, req.Replay, req.Row = exchanges[row.Exchange], replays[row.Replay], wireRow(&row)
	req.NoRedirect, req.NoCredential = row.Redirect == spec.RedirectNone, row.Credential == spec.CredentialNever
	req.Unconditional, req.WholeGrant = req.Unconditional || row.Spans == spec.SpansOwners, row.WholeGrant
	stated(p, &row, req)
	return req
}

// stated sets on req's query each literal the spec table states req's
// operation sends on product p ([spec.Sent]) whose field row's query takes,
// so the table is the one source of a request default it documents and the
// conformance suite checks.
func stated(p spec.Product, row *spec.Row, req *transport.Request) {
	for i := range spec.Table {
		e := &spec.Table[i]
		if e.Product != p || e.Op() != req.Op {
			continue
		}
		for _, s := range e.Sends {
			if s.Holds != spec.HoldsLiteral || !slices.Contains(row.Query, s.Field) {
				continue
			}
			if req.Query == nil {
				req.Query = url.Values{}
			}
			req.Query.Set(s.Field, s.Value)
		}
	}
}

// wireRow is row as the transport charges and prices it.
func wireRow(row *spec.Row) transport.Row {
	return transport.Row{Name: row.Name, Pool: row.Pool, Query: row.Query, Dropped: row.Dropped, Estimate: row.Estimate, Points: row.Points}
}

var (
	exchanges = map[spec.Exchange]transport.ExchangeKind{
		spec.ExchangeRead: transport.ExchangeRead, spec.ExchangePreflight: transport.ExchangePreflight,
		spec.ExchangeWrite: transport.ExchangeWrite, spec.ExchangeMint: transport.ExchangeMint,
	}
	replays = map[spec.Replay]transport.Replay{
		spec.ReplayNone: transport.ReplayNone, spec.ReplayRead: transport.ReplayRead, spec.ReplayOnce: transport.ReplayOnce,
	}
)

// listVariant is the ListRepos variant s selects ([listVariantOf]).
func listVariant(s *transport.ListSettings) string { return listVariantOf("ListRepos", s) }

// listVariantOf is the variant s selects of op, a list an owner can scope:
// the credential's list, an owner's, or an owner of digits alone, which
// GitLab resolves by name first.
func listVariantOf(op string, s *transport.ListSettings) string {
	switch {
	case !s.OwnerSet:
		return op + ":credential"
	case strings.Trim(s.Owner, "0123456789") == "":
		return op + ":digitowner"
	}
	return op + ":owner"
}

// tagVariant is the ListTags variant s selects: every tag, or the tags
// under a prefix.
func tagVariant(s *transport.ListSettings) string {
	if s.TagPrefixSet {
		return "ListTags:prefix"
	}
	return "ListTags:all"
}

// createVariant is the variant of a creation naming labels: on the Gitea
// family it starts on the label read that resolves them.
func createVariant(op string, labels []string) string {
	if len(labels) > 0 {
		return op + ":labels"
	}
	return op + ":nolabels"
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

// accounts is the process's one registry of quotas: every client of one
// account on one instance spends its one ledger, so two clients never admit
// its last unit twice.
var accounts = transport.NewRegistry()
