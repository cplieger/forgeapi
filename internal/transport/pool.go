package transport

import (
	"context"

	"github.com/cplieger/forgeapi/v4/internal/limits"
)

// variantKey carries the row of the variant a call's inputs selected, which
// [WithVariant] puts on the call's context.
type variantKey struct{}

// Variant is the row a call's inputs selected: its name, the pool it names
// for this product, the units one exchange reserves (zero reads as 1) and
// its secondary-point price.
type Variant struct {
	Name     string
	Pool     string
	Estimate int
	Points   int
}

// WithVariant names the row of the call ctx carries, before the call's first
// exchange. Every attempt of the call carries it, the pool refined by an
// answer naming another of the product's pool constants.
func WithVariant(ctx context.Context, v Variant) context.Context {
	return context.WithValue(ctx, variantKey{}, v)
}

func variantOf(ctx context.Context) Variant {
	v, _ := ctx.Value(variantKey{}).(Variant)
	return v
}

// charge is the refinement key and row pool of an exchange of op on ctx. An
// exchange no row declares is keyed by op and starts on no pool, save on the
// Gitea family, whose one pool is the whole service.
func (c *Conn) charge(ctx context.Context, op string) (key, row string) {
	v := variantOf(ctx)
	key, row = v.Name, v.Pool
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

// Product is the product family this connection serves.
func (c *Conn) Product() Product { return c.family }
