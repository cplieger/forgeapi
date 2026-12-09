package transport

import (
	"context"

	"github.com/cplieger/forgeapi/v4/internal/limits"
)

// variantKey carries the name of the variant a call's inputs selected, which
// [WithVariant] puts on the call's context.
type variantKey struct{}

// Row is the spec row an exchange sends: its name, the pool it names for this
// product, the units one exchange reserves (zero reads as 1), its
// secondary-point price, the query keys its route declares, which alone a
// followed redirect hop may carry beside the keys the request sent, and the
// answer member names its spec row drops, which [Conn.Do] refuses, before
// sending, an answer type that can fill.
type Row struct {
	Name     string
	Pool     string
	Query    []string
	Dropped  []string
	Estimate int
	Points   int
}

// WithVariant names the variant of the call ctx carries, before the call's
// first exchange; every attempt of the call carries it.
func WithVariant(ctx context.Context, name string) context.Context {
	return context.WithValue(ctx, variantKey{}, name)
}

// servedKey carries whether the call's variant is served to an anonymous
// connection.
type servedKey struct{}

// WithAnonymous states whether the forge serves the call ctx carries to an
// anonymous connection, which refuses every call not stated served before
// anything is sent. A call nested in one not served is not served either, so
// a nested read never sends before the outer call's refusal.
func WithAnonymous(ctx context.Context, served bool) context.Context {
	if outer, ok := ctx.Value(servedKey{}).(bool); ok {
		served = served && outer
	}
	return context.WithValue(ctx, servedKey{}, served)
}

func servedAnonymously(ctx context.Context) bool {
	served, _ := ctx.Value(servedKey{}).(bool)
	return served
}

func variantOf(ctx context.Context) string {
	v, _ := ctx.Value(variantKey{}).(string)
	return v
}

// charge is the refinement key and row pool of an exchange of op on row. An
// exchange no row declares is keyed by op and starts on no pool, save on the
// Gitea family, whose one pool is the whole service.
func (c *Conn) charge(op string, row *Row) (key, pool string) {
	key, pool = op, row.Pool
	if row.Name != "" {
		key = op + " " + row.Name
	}
	if pool == "" && c.family == ProductGitea {
		pool = limits.PoolService
	}
	return key, pool
}

// PoolOf is the pool op's row is charged to now: the row's, or the pool
// constant an answer refined it to. No I/O.
func (c *Conn) PoolOf(op string, row *Row) string { return c.gov.current(c.charge(op, row)) }

// Anonymous reports a connection opened with no credential.
func (c *Conn) Anonymous() bool { return c.credential == nil }

// Product is the product family this connection serves.
func (c *Conn) Product() Product { return c.family }
