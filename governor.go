package forgeapi

import "time"

// BudgetRemainingUnknown is [BudgetState.Remaining] where the instance sends no
// budget signal, which of the four products is Gitea alone: Forgejo sends a
// structured `ratelimit` header the Gitea family parses like the other two
// families' signals. It is negative rather than zero on purpose: a zero would
// read as a budget spent to its last unit, and a poller that believed it would
// stop.
const BudgetRemainingUnknown = -1

// RotationCursor is where the rotation of one client's folded-status reads
// stopped ([Budget.StatusReadsPerInterval]), which a consumer stores and
// hands to its next client's [WithRotationCursor], so that client's lists
// fold the rows after the last one served first. It is this library's own
// opaque encoding, never interpreted, and empty on a first run and on a
// forge with nothing to rotate.
type RotationCursor string

// BudgetState is the governor's state for one connection, read through
// [Client.BudgetState]: the remaining budget the instance last reported, when
// it renews and what the last call cost. The governor holds back the reserve
// [WithMutationReserve] sets for a [PersonAction], deferring an attempt that
// would cross it: [CodeReserveHeld] for a whole call, [PartialReserveHeld]
// inside one, each counted by [Counters.Deferred]. On GitHub and GitLab
// the figures are the account's shared quota, which other applications spend
// too; on Gitea, which reports none, Remaining is [BudgetRemainingUnknown].
type BudgetState struct { //nolint:govet // fieldalignment: field order is the reading order this type documents, remaining first
	// Remaining is the budget left in the current window, in the instance's own units:
	// requests on a REST endpoint, points on a document endpoint, and on a product with
	// more than one pool the pool the last response drew on, or the one a read was
	// last deferred against where that came later. It is
	// [BudgetRemainingUnknown] where the instance reports none. On GitHub and GitLab it
	// is the user's own quota, which every application acting for that user draws on,
	// so it falls while this client sends nothing: render it as the account's remaining
	// budget. The mutation reserve is held against the pool each read draws on (see
	// [WithMutationReserve]) until that pool's reset, after which the next read is sent
	// and its response reports the renewed window.
	Remaining int
	// Reset is when the window renews, or the zero time where the instance
	// reports none.
	Reset time.Time
	// LastCost is what the last call spent, in the same units as Remaining. A
	// not-modified answer the product bills nothing for counts zero, so a call
	// the read cache answered whole can cost nothing.
	LastCost int
	// RotationCursor is where the fold rotation stands now: the value to
	// store and hand to the next client's [WithRotationCursor].
	RotationCursor RotationCursor
	// ReadCache is what this connection's read cache has done and holds now.
	ReadCache ReadCacheState
	// Pools is each rate-limit pool as its own last answer reported it, in name
	// order: empty before any answer carried a figure, and always on Gitea, which
	// sends none. The slice is the caller's own copy.
	Pools []PoolState
}

// PoolState is one rate-limit pool as its last answer reported it, named as
// [Error.Pool] names it, empty for a figure reported under no name. A figure
// reported under a name the library does not list is not kept.
// Remaining is the figure the pool's own last answer reported, less the requests
// counted since then by answers that named only a narrower pool overlapping it.
// Limit and Reset are zero where the answer stated none. A pool whose window has renewed is left out, because only
// an answer can report its new figure.
type PoolState struct {
	Reset     time.Time
	Name      string
	Remaining int
	Limit     int
}
