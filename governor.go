package forgeapi

import "time"

// BudgetRemainingUnknown is [BudgetState.Remaining] where the instance sends no
// budget signal, which of the four products is Gitea alone: Forgejo sends a
// structured `ratelimit` header the Gitea family parses like the other two
// families' signals. It is negative rather than zero on purpose: a zero would
// read as a budget spent to its last unit, and a poller that believed it would
// stop.
const BudgetRemainingUnknown = -1

// BudgetState is the governor's state for one connection: what the instance
// last reported its remaining budget to be, when that budget renews and what
// the last call cost.
//
// It is read through one accessor, [Client.BudgetState], which every family
// client implements and [Core] carries, and never written from outside. The
// governor paces the connection's attempts from it: it holds back the reserve
// [WithMutationReserve] sets, so a cycle of reads or background writes never
// spends what the [PersonAction] of a user about to click will need, and DEFERS an
// attempt that would cross the reserve rather than issuing it. A deferred call answers [CodeReserveHeld], and a
// deferred read inside a call that already has rows marks them
// [PartialReserveHeld]; [Counters.ReadDeferred] counts both. The governor sits under the per-interval caps
// [Budget] publishes rather than replacing them, so the work is bounded by
// whichever it reaches first.
//
// The signal is per PRODUCT rather than per family. GitHub, GitLab and Forgejo
// each report remaining and reset on every response, two of them from a
// rate-limit header and GitLab's documents priced by their own complexity;
// Gitea alone sends nothing, so there Remaining is [BudgetRemainingUnknown],
// Reset is the zero time, and LastCost is this library's own per-call price, one
// per request. That is the neutral value in the field rather than a field
// omitted, so a consumer renders one shape for every family.
//
// What the budget belongs to is the USER rather than this library, and that is
// the reading of the whole type. On GitHub and GitLab the quota a response
// reports is the account's primary one, drawn on by every application acting for
// that user, so Remaining moves when something else spends and this library's own
// consumption is not recoverable from it. The reserve [WithMutationReserve] sets
// is therefore measured against that SHARED pool, which is the useful direction:
// the client backs off when anyone has drained the account rather than only when
// it has drained it itself, and it costs nothing, because the number is already
// in hand on every response.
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
	// ReadCache is what this connection's read cache has done and holds now.
	ReadCache ReadCacheState
	// Pools is each rate-limit pool as its own last answer reported it, in name
	// order: empty before any answer carried a figure, and always on Gitea, which
	// sends none. The slice is the caller's own copy.
	Pools []PoolState
}

// PoolState is one rate-limit pool as its last answer reported it, named as
// [Error.Pool] names it (GitHub's X-RateLimit-Resource, GitLab's RateLimit-Name),
// empty for a figure reported under no name, as every Forgejo answer's is.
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
