package transport

import (
	"crypto/rand"
	"encoding/base32"
	"encoding/binary"
	"encoding/json"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cplieger/forgeapi/v4/internal/limits"
)

// governor is one connection's cost-aware pacing.
//
// It is per CONNECTION, because a budget is per token per instance and a shared
// one would starve one forge for another's spending, and it sits UNDER the
// per-call caps rather than replacing them, so a cycle is bounded by whichever it
// reaches first. What it can do that no cap can is see how much budget upstream
// has left, because that signal rides every response and never crosses the
// library's surface.
type governor struct {
	counters Counters
	now      func() time.Time
	// pools is each rate-limit pool's ledger by the name the product gives
	// it; refined is the pool an answer moved a variant, or a rowless
	// operation, onto ([governor.current]).
	pools   map[string]*pool
	refined map[string]string
	// holds is each pool held whole until its deadline by an answer's stated
	// wait; every is the deadline of a hold on every pool. A hold admits
	// nothing, a write or an ActionReads read included.
	holds map[string]time.Time
	every time.Time
	// polls is each read's poll hold by [pollKey], until the deadline its
	// last answer's X-Poll-Interval set.
	polls map[string]time.Time
	// labels is the diagnostic entries: pools an answer named that are no
	// constant of the product, at most maxLabels.
	labels map[string]struct{}
	// marks counts the attempts in flight by the watermark each was admitted
	// at: a late answer's figure is stamped there, so spend settled after it
	// is kept until that answer arrives.
	marks  map[uint64]int
	parent budgetParent
	reset  time.Time
	window time.Time
	// step is the last hold of a secondary limit stating no wait, begun at
	// stepped: the next within the hour doubles it.
	stepped   time.Time
	cursor    string
	budget    Bounds
	step      time.Duration
	windowLen time.Duration
	spent     time.Duration
	foldCost  time.Duration
	family    Product
	remaining int
	lastCost  int
	reserve   int
	reads     int
	folds     int
	// pos is the ledger's position: one more for each attempt settled.
	pos uint64
	mu  sync.Mutex
}

func newGovernor(set *Settings, counters *Counters, family Product, clock func() time.Time, parent budgetParent) *governor {
	if clock == nil {
		clock = time.Now
	}
	return &governor{
		counters:  *counters,
		now:       clock,
		cursor:    set.RotationCursor,
		budget:    set.Bounds,
		windowLen: windowLength(set.Bounds.StatusTimePerInterval),
		family:    family,
		remaining: BudgetRemainingUnknown,
		reserve:   set.MutationReserve,
		pools:     map[string]*pool{},
		marks:     map[uint64]int{},
		refined:   map[string]string{},
		holds:     map[string]time.Time{},
		polls:     map[string]time.Time{},
		labels:    map[string]struct{}{},
		parent:    parent,
	}
}

// reservation is one admitted attempt's estimate, held on each pool it
// draws on from admission until [governor.settle] or [governor.release].
type reservation struct {
	sent      time.Time
	giveback  func()
	pools     []string
	units     int
	watermark uint64
}

// settlement is what an attempt's end establishes: whether its request left
// and, where an answer arrived, its figures and the pool it names.
type settlement struct {
	name     string
	reading  limits.Reading
	wrote    bool
	answered bool
}

// windowLength is the rolling interval's own LENGTH, held separately from the
// wall-clock allowance spent inside it.
//
// A zero allowance is the case the two must not share a field for. Read as the
// interval's length it rolls the window on every single call, which resets the COUNT
// cap too, so a zero on one knob switches the other off; read as the allowance it
// means what the option says it means, that no fold is admitted. So a zero takes the
// library's own interval and states nothing about its length.
func windowLength(clock time.Duration) time.Duration {
	if clock > 0 {
		return clock
	}
	return DefaultStatusTimePerInterval
}

// state is the read-only view. Remaining is what the FORGE reported for the
// credential, which on two of the four products is the account's whole quota
// rather than this client's share of it.
func (g *governor) state() Budget {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	var pools []PoolState
	for name, p := range g.pools {
		if !p.known || (!p.reset.IsZero() && !now.Before(p.reset)) {
			continue
		}
		pools = append(pools, PoolState{Name: name, Remaining: p.remaining(now), Limit: p.limit, Reset: p.reset})
	}
	slices.SortFunc(pools, func(a, b PoolState) int { return strings.Compare(a.Name, b.Name) })
	return Budget{
		Remaining:      g.remaining,
		Reset:          g.reset,
		LastCost:       g.lastCost,
		RotationCursor: g.cursor,
		Pools:          pools,
	}
}

// refine moves key's exchanges onto the pool an answer named: on a row, only
// onto another of the product's pool constants, and back to the row's own
// where the answer names it or none; with no row, onto whatever it named. The
// caller holds mu.
func (g *governor) refine(key, row, name string) {
	switch {
	case row == "":
		g.refined[key] = name
	case name == "" || name == row:
		delete(g.refined, key)
	case limits.Known(limits.Product(g.family), name):
		g.refined[key] = name
	}
}

// current is the pool key's next exchange is charged to: its refinement, else
// its row's pool.
func (g *governor) current(key, row string) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	if pool, ok := g.refined[key]; ok {
		return pool
	}
	return row
}

func (g *governor) parentOf(name string) string {
	if g.parent == nil {
		return ""
	}
	if p := g.parent(name); p != name {
		return p
	}
	return ""
}

// expire forgets each window whose reported reset has passed, and each pool
// left holding nothing. Only a response can report the new budget, so a stale
// figure left in place would defer every read that could refresh it. The
// caller holds mu.
func (g *governor) expire(now time.Time) {
	if !g.reset.IsZero() && !now.Before(g.reset) {
		g.remaining, g.reset = BudgetRemainingUnknown, time.Time{}
	}
	low := g.low()
	for name, p := range g.pools {
		p.expire(now, low)
		if p.idle() {
			delete(g.pools, name)
			delete(g.labels, name)
		}
	}
	for name, until := range g.holds {
		if !now.Before(until) {
			delete(g.holds, name)
		}
	}
	for key, until := range g.polls {
		if !now.Before(until) {
			delete(g.polls, key)
		}
	}
}

// chain is name and the known parent it overlaps.
func (g *governor) chain(name string) []string {
	if parent := g.parentOf(name); parent != "" {
		return []string{name, parent}
	}
	return []string{name}
}

// low is the lowest watermark of an attempt in flight. The caller holds mu.
func (g *governor) low() mark {
	var m mark
	for w := range g.marks {
		if !m.set || w < m.at {
			m = mark{at: w, set: true}
		}
	}
	return m
}

func (g *governor) ledger(name string) *pool {
	p, ok := g.pools[name]
	if !ok {
		p = &pool{}
		g.pools[name] = p
	}
	return p
}

// price publishes what the call in flight has SENT so far, counted at the wire and
// carried on that call's own context. It is a call's price, not a request's: on
// this family a list costs one request plus one per row. The figure resets with
// each call, counts a failed attempt (the rule every published price obeys, so the
// counter sits at the wire), is zero for a call refused before the wire, and where
// two calls interleave on one connection is the more recent one's.
func (g *governor) price(cost int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.lastCost = cost
}

// heldPool is the pool an admission held an attempt against, by name, with
// its figure and reset; spent where the attempt needed only room above zero;
// until where an answer's stated wait holds it.
type heldPool struct {
	reset     time.Time
	until     time.Time
	name      string
	remaining int
	spent     bool
}

// take admits one attempt of op charged to name: it reserves units on name
// and its known parent where the whole estimate fits above each pool's
// effective reserve of floor, and holds it otherwise. After an ambiguous
// charge a pool admits one attempt at a time until a later figure bounds it.
// A pool with no figure promises nothing, so it holds nothing.
func (g *governor) take(op, name string, units, floor int) (*reservation, heldPool, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	g.expire(now)
	names := g.chain(name)
	if held, ok := g.check(op, names, units, floor, now); !ok {
		return nil, held, false
	}
	for _, n := range names {
		g.ledger(n).outstanding += units
	}
	g.marks[g.pos]++
	return &reservation{pools: names, units: units, watermark: g.pos, sent: now}, heldPool{}, true
}

// check is take's verdict with nothing reserved. The caller holds mu.
func (g *governor) check(op string, names []string, units, floor int, now time.Time) (heldPool, bool) {
	for _, n := range names {
		until := g.holds[n]
		if now.Before(g.every) && g.every.After(until) {
			until = g.every
		}
		if !now.Before(until) {
			continue
		}
		g.deferred(op)
		return heldPool{name: n, remaining: BudgetRemainingUnknown, until: until, spent: true}, false
	}
	for _, n := range names {
		p, ok := g.pools[n]
		if !ok || !p.known {
			continue
		}
		serial := p.conservative != 0 && p.outstanding > 0
		if !serial && p.balance(now)-units >= p.reserveOf(floor) {
			continue
		}
		g.remaining, g.reset = p.remaining(now), p.reset
		g.deferred(op)
		return heldPool{name: n, remaining: g.remaining, reset: p.reset, spent: floor == 0}, false
	}
	return heldPool{}, true
}

func (g *governor) deferred(op string) {
	if g.counters.ReadDeferred != nil {
		g.counters.ReadDeferred(g.family, own(op))
	}
}

// release rolls back an attempt [governor.take] admitted and that was not
// sent, as a refusal by the attempt hook's Before is.
func (g *governor) release(res *reservation) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.unreserve(res)
}

func (g *governor) unreserve(res *reservation) {
	for _, n := range res.pools {
		if p, ok := g.pools[n]; ok {
			p.outstanding -= res.units
		}
	}
	g.marks[res.watermark]--
	if g.marks[res.watermark] <= 0 {
		delete(g.marks, res.watermark)
	}
}

// settle completes an admitted attempt of the exchange keyed by key, whose
// row names row. An answer's figure replaces the estimate on the pool it
// names, and its parent counts the estimate as spent. An answer with no
// figure, or a request that left and was never answered, keeps the estimate
// spent on every pool it reserved through the billing window, since the
// forge may have billed it; an unanswered one also makes those pools
// admit one attempt at a time. A request that never left spends nothing.
func (g *governor) settle(res *reservation, key, row string, out settlement) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.unreserve(res)
	if !out.answered && !out.wrote {
		return
	}
	now := g.now()
	g.pos++
	pos := g.pos
	if out.answered {
		g.hold(res, out, now)
	}
	if r := out.reading; out.answered && r.Known && g.labelled(out.name) {
		reset := limits.ResetAt(r.Reset)
		g.remaining, g.reset = r.Remaining, reset
		g.refine(key, row, out.name)
		for _, n := range g.chain(out.name) {
			p := g.ledger(n)
			p.entries = append(p.entries, spend{pos: pos, units: res.units})
		}
		g.ledger(out.name).record(now, figure{remaining: r.Remaining, watermark: res.watermark, own: pos}, reset, r.Limit, g.low())
		return
	}
	var until time.Time
	if g.family == ProductGitHub {
		// GitHub deducts a timed-out query's points "for the next hour"
		// (GraphQL "Rate limits and query limits", "Timeouts").
		until = res.sent.Add(time.Hour)
	}
	for _, n := range res.pools {
		p, ok := g.pools[n]
		if (!ok || !p.known) && until.IsZero() {
			// With no window known the charge has no end but a figure, and
			// the first figure read after it is the first to count it.
			continue
		}
		p = g.ledger(n)
		p.entries = append(p.entries, spend{pos: pos, units: res.units, until: until, retained: true})
		if !out.answered {
			p.conservative = pos
		}
	}
}

// admitFold reports whether one folded-status read may be issued inside the
// current rolling interval, which is what the two per-interval knobs bound: how
// MANY such reads it may issue and how much wall clock they may spend. A read past
// either is not sent and its row is marked with the budget reason. reserve is what
// the read must leave of its pool, as [governor.take] takes its floor.
func (g *governor) admitFold(op, pool string, reserve int) (Partial, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	g.expire(now)
	if _, ok := g.check(op, g.chain(pool), 1, reserve, now); !ok {
		return PartialRateLimited, false
	}
	if g.window.IsZero() || now.Sub(g.window) >= g.windowLen {
		g.window, g.reads, g.spent = now, 0, 0
	}
	if g.reads >= g.budget.StatusReadsPerInterval || g.spent >= g.budget.StatusTimePerInterval {
		return PartialBudget, false
	}
	// A read that does not FIT in the interval's remaining clock is not sent
	// either, which is the bound as the option states it. What one costs is
	// measured rather than assumed, so the first fold on a connection is admitted
	// and every later one is held to what its predecessors took.
	if cost := g.meanFoldCost(); cost > 0 && cost > g.windowLen-now.Sub(g.window) {
		return PartialBudget, false
	}
	g.reads++
	return PartialUnknown, true
}

// meanFoldCost is what one folded-status read has cost on this connection so far,
// zero before the first one has been measured.
func (g *governor) meanFoldCost() time.Duration {
	if g.folds == 0 {
		return 0
	}
	return g.foldCost / time.Duration(g.folds)
}

// spendFold charges one folded-status read's measured wall clock to the current
// interval and to the running cost of such a read, which is the half of the clock
// bound no cap can supply for itself: the knob is time SPENT, so something has to
// report what was spent.
func (g *governor) spendFold(d time.Duration) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.spent += d
	g.foldCost += d
	g.folds++
}

// rotate records the row the rotation reached, so the next interval starts after it
// rather than at the first and no row starves under a poller that always presents
// the same lists in the same order. Which LIST that row was in is the family's own
// state, because this cursor is the one value that crosses the surface and a
// consumer persists it across a restart where no list exists.
func (g *governor) rotate(cursor string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.cursor = cursor
}

// diagID mints the diagnostic id one failed operation carries: 64 random bits
// rendered as base32, in the user-visible error and in every log line for that
// operation, retained only in the log. It is not a session id, not stable across
// retries and never a lookup key for state.
func diagID() string {
	var raw [8]byte
	if _, err := io.ReadFull(rand.Reader, raw[:]); err != nil {
		binary.BigEndian.PutUint64(raw[:], uint64(time.Now().UnixNano()))
	}
	return base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw[:])
}

// jsonEncoder is the request-body encoder. It is a function rather than an inline
// construction so the one place a body is encoded is the one place its settings
// live.
func jsonEncoder(w io.Writer) *json.Encoder {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return enc
}
