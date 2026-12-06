package forgeapi

import (
	"context"

	"github.com/cplieger/forgeapi/v4/internal/callmark"
)

// ActionReads marks ctx for the reads one consumer action makes around its
// write. Up to n reads under the returned context, across goroutines, pass the
// [WithMutationReserve] reserve; later ones are governed as any read. A pool at
// zero still defers, a client built with WithMutations(false) ignores the mark,
// a nested ActionReads keeps the outer bound, and n is clamped to 1..20.
func ActionReads(ctx context.Context, n int) context.Context {
	return callmark.WithActionReads(ctx, n)
}
