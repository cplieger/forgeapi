package transport

import (
	"context"
	"net/http"

	"github.com/cplieger/forgeapi/v4/internal/limits"
)

// variantKey carries the variant a call's inputs selected and the pool its row
// names, which [WithVariant] puts on the call's context.
type variantKey struct{}

type variant struct{ name, pool string }

// WithVariant names the variant of the call ctx carries and the pool its row
// names for this product, before the call's first exchange. Every attempt of
// the call carries both, the pool refined by an answer naming another of the
// product's pool constants.
func WithVariant(ctx context.Context, name, pool string) context.Context {
	return context.WithValue(ctx, variantKey{}, variant{name: name, pool: pool})
}

// charge is the refinement key and row pool of an exchange of op on ctx. An
// exchange no row declares is keyed by op and starts on no pool, save on the
// Gitea family, whose one pool is the whole service.
func (c *Conn) charge(ctx context.Context, op string) (key, row string) {
	v, _ := ctx.Value(variantKey{}).(variant)
	key, row = v.name, v.pool
	if key == "" {
		key = op
	}
	if row == "" && c.family == ProductGitea {
		row = limits.PoolService
	}
	return key, row
}

// poolOn is the pool an exchange of op on ctx is charged to now.
func (c *Conn) poolOn(ctx context.Context, op string) string {
	return c.gov.current(c.charge(ctx, op))
}

// PoolOf is the pool variant v, whose row names row, is charged to now: row,
// or the pool constant an answer refined it to. No I/O.
func (c *Conn) PoolOf(v, row string) string { return c.gov.current(v, row) }

// observe records one answer's figures, its pool name quoted by q, against
// the exchange of op on ctx.
func (c *Conn) observe(ctx context.Context, op string, header http.Header, q *quoter) {
	r, pool := limits.Read(limits.Product(c.family), 0, header, nil)
	key, row := c.charge(ctx, op)
	c.gov.observe(key, row, r, q.quote(pool).String())
}

// Product is the product family this connection serves.
func (c *Conn) Product() Product { return c.family }
