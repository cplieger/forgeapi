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
	"sync/atomic"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/limits"
)

// governor is one client's cost-aware pacing over the account it spends.
// The ledgers, holds and poll intervals are the account's, shared by every
// client of one quota ([quotaAccount]); the figures, reserve, refinements and
// fold bounds are the client's own. It sits UNDER the per-call caps.
//
// Lock order: an account's lock, then mu.
type governor struct {
	counters Counters
	reset    time.Time
	now      func() time.Time
	bound    atomic.Pointer[binding]
	// refined is the pool an answer moved a variant, or a rowless
	// operation, onto ([governor.current]).
	refined   map[string]string
	parent    budgetParent
	handoff   handoff
	fold      foldWindow
	family    Product
	remaining int
	lastCost  int
	reserve   int
	// client keys this client's figures inside each shared pool.
	client int64
	mu     sync.Mutex
}

// binding is the quota a client spends and the account that counts it,
// which change together, only at [governor.join]; from is the pending
// quota a join bound the client from, zero before it, which [handoff]
// reads as "no join" because a pending quota's ID is a serial, never 0.
type binding struct {
	acct  *quotaAccount
	quota Quota
	from  Quota
}

// clients numbers every governor of the process, so no two clients' figures
// share a key in one account.
var clients atomic.Int64

func newGovernor(set *Settings, counters *Counters, family Product, clock func() time.Time, parent budgetParent) *governor {
	if clock == nil {
		clock = time.Now
	}
	reserve := set.MutationReserve
	if set.Anonymous {
		// The reserve keeps a pool for a credential's writes. The one write an
		// anonymous client may send, GitHub's manifest conversion, draws on a
		// pool of its own that no read spends.
		reserve = 0
	}
	g := &governor{
		counters:  *counters,
		now:       clock,
		family:    family,
		remaining: budgetRemainingUnknown,
		reserve:   reserve,
		fold:      foldWindow{cursor: set.RotationCursor, readsCap: set.Bounds.StatusReadsPerInterval, timeCap: set.Bounds.StatusTimePerInterval},
		refined:   map[string]string{},
		parent:    parent,
		client:    clients.Add(1),
	}
	g.bound.Store(&binding{acct: newQuotaAccount()})
	return g
}

// quota is the quota the client spends now.
func (g *governor) quota() Quota { return g.bound.Load().quota }

// lock locks and answers the account the client spends now.
func (g *governor) lock() *quotaAccount {
	for {
		a := g.bound.Load().acct
		a.mu.Lock()
		if a.moved == nil {
			return a
		}
		a.mu.Unlock()
	}
}

// join binds the client to q, spent on known: the pending account moves into
// known in one step under both locks, the pending one first, so no admission
// against known runs before everything the pending account counts is there.
// A client already bound to a known quota keeps it.
func (g *governor) join(q Quota, known *quotaAccount) {
	b := g.bound.Load()
	if b.quota.Kind != QuotaPending || q.Kind == QuotaPending || b.acct == known {
		return
	}
	pending := b.acct
	pending.mu.Lock()
	defer pending.mu.Unlock()
	if pending.moved != nil {
		return
	}
	known.mu.Lock()
	defer known.mu.Unlock()
	known.absorb(pending)
	pending.moved = known
	g.bound.Store(&binding{acct: known, quota: q, from: b.quota})
}

// reservation is one admitted attempt's estimate, held on each pool it
// draws on from admission until [governor.settle] or [governor.release].
type reservation struct {
	sent      time.Time
	giveback  func()
	acct      *quotaAccount
	pools     []string
	units     int
	watermark uint64
}

// lock locks and answers the account res is counted on, following a join
// that moved it, whose watermark it then reads as the join's rebase, 0
// ([quotaAccount.absorb]).
func (res *reservation) lock(g *governor) *quotaAccount {
	if res.acct == nil {
		res.acct = g.bound.Load().acct
	}
	for {
		a := res.acct
		a.mu.Lock()
		if a.moved == nil {
			return a
		}
		a.mu.Unlock()
		res.acct, res.watermark = a.moved, 0
	}
}

// settlement is what an attempt's end establishes: whether its request left
// and, where an answer arrived, its figures, the pool it names and whether
// the forge billed it nothing (a free 304, [billed]).
type settlement struct {
	name     string
	reading  limits.Reading
	wrote    bool
	answered bool
	free     bool
}

// state is the read-only view: each pool this client holds a figure on, less
// the spend the account counted against it. Remaining is what the FORGE
// reported for the credential, which on two of the four products is the
// account's whole quota rather than this client's share of it.
func (g *governor) state() Budget {
	a := g.lock()
	defer a.mu.Unlock()
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	var pools []PoolState
	for name, p := range a.pools {
		h, ok := p.figs[g.client]
		if !ok || (!p.reset.IsZero() && !now.Before(p.reset)) {
			continue
		}
		pools = append(pools, PoolState{Name: name, Remaining: p.remaining(now, h.fig), Limit: h.limit, Reset: p.reset})
	}
	slices.SortFunc(pools, func(a, b PoolState) int { return strings.Compare(a.Name, b.Name) })
	remaining, reset := g.remaining, g.reset
	if !reset.IsZero() && !now.Before(reset) {
		remaining, reset = budgetRemainingUnknown, time.Time{}
	}
	return Budget{
		Remaining:      remaining,
		Reset:          reset,
		LastCost:       g.lastCost,
		Pools:          pools,
		RotationCursor: g.fold.cursor,
	}
}

// refine moves key's exchanges onto the pool an answer named, one of the
// product's constants or none ([limits.Read]): on a row, back to the row's
// own where the answer names it or none; with no row, onto whatever it named.
// The caller holds mu.
func (g *governor) refine(key, row, name string) {
	if row != "" && (name == "" || name == row) {
		delete(g.refined, key)
		return
	}
	g.refined[key] = name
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
// caller holds a's lock.
func (g *governor) expire(a *quotaAccount, now time.Time) {
	g.mu.Lock()
	if !g.reset.IsZero() && !now.Before(g.reset) {
		g.remaining, g.reset = budgetRemainingUnknown, time.Time{}
	}
	g.mu.Unlock()
	low := a.low()
	for name, p := range a.pools {
		p.expire(now, low)
		if p.idle() {
			delete(a.pools, name)
		}
	}
	for name, until := range a.holds {
		if !now.Before(until) {
			delete(a.holds, name)
		}
	}
	for key, until := range a.polls {
		if !now.Before(until) {
			delete(a.polls, key)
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
// serial where the pool admits one attempt at a time; until where an answer's
// stated wait holds it, and secondary where a secondary limit set that end.
type heldPool struct {
	reset     time.Time
	until     time.Time
	name      string
	remaining int
	spent     bool
	serial    bool
	secondary bool
}

// take admits one attempt charged to name: it reserves units on name
// and its known parent where the whole estimate fits above each pool's
// effective reserve of floor, and holds it otherwise. After an ambiguous
// charge a pool admits one attempt at a time until a later figure bounds it.
// A pool this client holds no figure on promises nothing, so it holds nothing.
// It calls no counter: the caller reports a hold with [governor.deferred] once
// the account's lock is released, since a consumer's callback may read
// BudgetState, which takes that lock.
func (g *governor) take(name string, units, floor int) (*reservation, heldPool, bool) {
	a := g.lock()
	now := g.now()
	g.expire(a, now)
	names := g.chain(name)
	if held, ok := g.check(a, names, units, floor, now); !ok {
		a.mu.Unlock()
		return nil, held, false
	}
	for _, n := range names {
		a.ledger(n).outstanding += units
	}
	a.marks[a.pos]++
	res := &reservation{acct: a, pools: names, units: units, watermark: a.pos, sent: now}
	a.mu.Unlock()
	return res, heldPool{}, true
}

// check is take's verdict with nothing reserved. The caller holds a's lock.
func (g *governor) check(a *quotaAccount, names []string, units, floor int, now time.Time) (heldPool, bool) {
	if held, ok := a.holding(names, now); ok {
		return held, false
	}
	for _, n := range names {
		p, ok := a.pools[n]
		if !ok {
			continue
		}
		h, ok := p.figs[g.client]
		if !ok {
			continue
		}
		serial := p.conservative != 0 && p.outstanding > 0
		if !serial && p.balance(now, h)-units >= h.reserveOf(floor) {
			continue
		}
		remaining := p.remaining(now, h.fig)
		g.mu.Lock()
		g.remaining, g.reset = remaining, p.reset
		g.mu.Unlock()
		return heldPool{name: n, remaining: remaining, reset: p.reset, spent: floor == 0, serial: serial}, false
	}
	return heldPool{}, true
}

// holding is the hold an answer stated that stands at now on the first of
// names it holds: the later of that pool's own and the every-pool hold, the
// pool's own on a tie. The caller holds a's lock.
func (a *quotaAccount) holding(names []string, now time.Time) (heldPool, bool) {
	for _, n := range names {
		held := heldPool{name: n, remaining: budgetRemainingUnknown, until: a.holds[n], spent: true}
		if now.Before(a.every.until) && a.every.until.After(held.until) {
			held.until, held.secondary = a.every.until, a.every.secondary
		}
		if now.Before(held.until) {
			return held, true
		}
	}
	return heldPool{}, false
}

// standing is the hold that stands, at the send, on a pool res reserved, on
// the account res counts on then: a join since its admission may have moved
// it onto an account an earlier answer holds.
func (g *governor) standing(res *reservation) (heldPool, bool) {
	a := res.lock(g)
	defer a.mu.Unlock()
	return a.holding(res.pools, g.now())
}

func (g *governor) deferred(op string) {
	if g.counters.Deferred != nil {
		g.counters.Deferred(g.family, own(op))
	}
}

// release rolls back an attempt [governor.take] admitted and that was not
// sent, as a refusal by the attempt hook's Before is.
func (g *governor) release(res *reservation) {
	a := res.lock(g)
	defer a.mu.Unlock()
	a.unreserve(res)
}

func (a *quotaAccount) unreserve(res *reservation) {
	for _, n := range res.pools {
		if p, ok := a.pools[n]; ok {
			p.outstanding -= res.units
		}
	}
	a.marks[res.watermark]--
	if a.marks[res.watermark] <= 0 {
		delete(a.marks, res.watermark)
	}
}

// settle completes an admitted attempt of the exchange keyed by key, whose
// row names row. An answer's figure replaces the estimate on the pool it
// names, and its parent counts the estimate as spent. An answer with no
// figure, or a request that left and was never answered, keeps the estimate
// spent on every pool it reserved through the billing window, since the
// forge may have billed it; an unanswered one also makes those pools
// admit one attempt at a time. A request that never left, and an answer the
// forge billed nothing, spend nothing.
func (g *governor) settle(res *reservation, key, row string, out settlement) {
	a := res.lock(g)
	defer a.mu.Unlock()
	a.unreserve(res)
	if !out.answered && !out.wrote {
		return
	}
	now := g.now()
	a.pos++
	pos := a.pos
	if out.answered {
		g.hold(a, res, out, now)
	}
	if r := out.reading; out.answered && r.Known && !r.Unlisted {
		g.figured(a, res, key, row, out, pos, now)
		return
	}
	if out.free {
		return
	}
	var until time.Time
	if g.family == ProductGitHub {
		// GitHub deducts a timed-out query's points "for the next hour"
		// (GraphQL "Rate limits and query limits", "Timeouts").
		until = res.sent.Add(time.Hour)
	}
	for _, n := range res.pools {
		p, ok := a.pools[n]
		if (!ok || len(p.figs) == 0) && until.IsZero() {
			// With no window known the charge has no end but a figure, and
			// the first figure read after it is the first to count it.
			continue
		}
		p = a.ledger(n)
		p.entries = append(p.entries, spend{pos: pos, units: res.units, until: until, retained: true})
		if !out.answered {
			p.conservative = pos
		}
	}
}

// figured settles an answer carrying a figure on a pool it names: the figure
// replaces the estimate there, and the chain counts the estimate as spent
// unless the forge billed the answer nothing. The caller holds a's lock.
func (g *governor) figured(a *quotaAccount, res *reservation, key, row string, out settlement, pos uint64, now time.Time) {
	r := out.reading
	reset := limits.ResetAt(r.Reset)
	g.mu.Lock()
	g.remaining, g.reset = r.Remaining, reset
	g.refine(key, row, out.name)
	g.mu.Unlock()
	if !out.free {
		for _, n := range g.chain(out.name) {
			p := a.ledger(n)
			p.entries = append(p.entries, spend{pos: pos, units: res.units})
		}
	}
	a.ledger(out.name).record(now, g.client, figure{remaining: r.Remaining, watermark: res.watermark, own: pos}, reset, r.Limit, a.low())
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

// DiagID is a fresh diagnostic id, for a failure a credential source builds
// outside any call.
func DiagID() string { return diagID() }

// jsonEncoder is the request-body encoder. It is a function rather than an inline
// construction so the one place a body is encoded is the one place its settings
// live.
func jsonEncoder(w io.Writer) *json.Encoder {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return enc
}

// foldWindow is the rolling interval that bounds one client's folded-status
// reads, the reads a list pays one request per row for: how many it admits,
// the wall clock they spend, and where the rotation over its rows stands.
type foldWindow struct {
	start    time.Time
	cursor   string
	readsCap int
	reads    int
	folds    int
	timeCap  time.Duration
	spent    time.Duration
	cost     time.Duration
}

// admitFold reports whether one folded-status read fits the current
// interval: under the count cap, under the clock allowance, and, once a read
// has been measured, with room left for one more of its mean cost. A zero
// allowance rolls the interval at the default length, so it holds the count
// cap rather than resetting it on every call.
func (g *governor) admitFold() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	f, now := &g.fold, g.now()
	length := f.timeCap
	if length <= 0 {
		length = DefaultStatusTimePerInterval
	}
	if f.start.IsZero() || now.Sub(f.start) >= length {
		f.start, f.reads, f.spent = now, 0, 0
	}
	if f.reads >= f.readsCap || f.spent >= f.timeCap {
		return false
	}
	if f.folds > 0 && f.cost/time.Duration(f.folds) > length-now.Sub(f.start) {
		return false
	}
	f.reads++
	return true
}

// spendFold charges one admitted read's measured wall clock to the interval
// and to the running mean.
func (g *governor) spendFold(d time.Duration) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.fold.spent += d
	g.fold.cost += d
	g.fold.folds++
}

// rotate records the row the rotation reached, which [Budget.RotationCursor]
// reports so a consumer resumes it in its next client.
func (g *governor) rotate(cursor string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.fold.cursor = cursor
}
