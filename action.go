package forgeapi

import (
	"context"

	"github.com/cplieger/forgeapi/v3/internal/callmark"
)

// PersonAction marks ctx as one person's action, the only calls the
// [WithMutationReserve] reserve is kept for: under it a write, its operation's
// counted preflights and up to reads plain reads, counted across goroutines,
// pass the reserve, and outside it a write is held there with [CodeReserveHeld]
// as a read is. A pool at zero or a hold in force still holds every attempt, a
// WithMutations(false) client passes no plain read for the mark, a nested call
// keeps the outer bound, and reads is clamped to 0..20. [Attempt.Person]
// reports the mark on every attempt sent under it.
func PersonAction(ctx context.Context, reads int) context.Context {
	return callmark.WithPersonAction(ctx, reads)
}
