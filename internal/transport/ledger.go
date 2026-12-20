package transport

import (
	"slices"
	"time"
)

// pool is one rate-limit pool's ledger on one account: each client's lowest
// figure stamped with its admission's position (its watermark), the spend
// settled since and the estimates in flight. Every later unit counts against
// every figure, so only a client's lowest bounds it; figures stay per client
// because one account's limits differ by credential form.
type pool struct {
	figs        map[int64]*held
	reset       time.Time
	entries     []spend
	outstanding int
	// pruned is the units of the window's settled spend [pool.prune]
	// dropped, which only a figure rebased by a join, at watermark 0,
	// had not counted ([pool.value]).
	pruned int
	// conservative is the position at which an ambiguous charge settled, 0 for
	// none: until a figure from an attempt admitted after it, the pool admits
	// one attempt at a time.
	conservative uint64
}

// held is one client's figure on a pool and the limit its answer stated.
type held struct {
	fig   figure
	limit int
}

func newPool() *pool { return &pool{figs: map[int64]*held{}} }

// figure is one answer's remaining figure. own is the position of the
// answering attempt's own settled entry, which the figure already counts.
type figure struct {
	remaining int
	watermark uint64
	own       uint64
}

// spend is units settled at position pos. A retained spend is an estimate the
// forge may have billed with no figure to show it, counted against every
// figure until until, or to the window's end where until is zero.
type spend struct {
	until    time.Time
	pos      uint64
	units    int
	retained bool
}

// sameWindow is how far apart two answers' resets may read and still name one
// window: Forgejo states its reset relative to the answer, which rounding to
// the second can move by one ([limits.Read]).
const sameWindow = time.Second

// value is f less the settled spend its answer could not have counted.
// Spend is pruned only below every figure's watermark, so the one figure
// below a pruned entry is one a join rebased to 0, which counts it.
func (p *pool) value(f figure) int {
	v := f.remaining
	if f.watermark == 0 {
		v -= p.pruned
	}
	for _, e := range p.entries {
		if !e.retained && e.pos > f.watermark && e.pos != f.own {
			v -= e.units
		}
	}
	return v
}

// remaining is f less every unit counted against it, the estimates in
// flight aside.
func (p *pool) remaining(now time.Time, f figure) int {
	v := p.value(f)
	for _, e := range p.entries {
		if e.retained && (e.until.IsZero() || now.Before(e.until)) {
			v -= e.units
		}
	}
	return v
}

// balance is what an admission against h may spend: remaining less every
// reservation.
func (p *pool) balance(now time.Time, h *held) int { return p.remaining(now, h.fig) - p.outstanding }

// reserveOf is the effective reserve: floor, or half the pool's limit,
// rounded down, where that is smaller, so a pool no larger than floor still
// serves reads.
func (h *held) reserveOf(floor int) int {
	if h.limit > 0 {
		return min(floor, h.limit/2)
	}
	return floor
}

// record keeps client's f, answering an attempt of the window ending at
// reset, where it bounds the pool no higher than the client's figure held:
// lower, or equal with a later watermark, which lets the settled spend before
// it go.
func (p *pool) record(now time.Time, client int64, f figure, reset time.Time, limit int, low mark) {
	if !p.window(reset) {
		return
	}
	h, ok := p.figs[client]
	if !ok {
		h = &held{fig: f}
		p.figs[client] = h
	}
	if limit > 0 {
		h.limit = limit
	}
	if p.conservative != 0 && f.watermark >= p.conservative {
		p.conservative = 0
	}
	if v, was := p.value(f), p.value(h.fig); v < was || (v == was && f.watermark >= h.fig.watermark) {
		h.fig = f
	}
	p.prune(now, low)
}

// window places an answer whose window ends at reset, and reports false for
// one of an older window, which is dropped. A newer window starts the ledger
// again, keeping only the retained estimates whose billing outlasts the old.
func (p *pool) window(reset time.Time) bool {
	switch {
	case reset.IsZero():
	case len(p.figs) > 0 && reset.Before(p.reset.Add(-sameWindow)):
		return false
	case !p.reset.IsZero() && reset.After(p.reset.Add(sameWindow)):
		clear(p.figs)
		p.pruned = 0
		p.entries = slices.DeleteFunc(p.entries, func(e spend) bool { return !e.retained || e.until.IsZero() })
		p.reset = reset
	case reset.After(p.reset):
		p.reset = reset
	}
	return true
}

// mark is the lowest watermark of an attempt in flight, which a late answer's
// figure will be stamped with; set is false where none is in flight.
type mark struct {
	at  uint64
	set bool
}

// prune drops each settled spend no figure held or awaited can count, and
// each retained estimate whose billing window has ended.
func (p *pool) prune(now time.Time, low mark) {
	floor := low
	for _, h := range p.figs {
		if !floor.set || h.fig.watermark < floor.at {
			floor = mark{at: h.fig.watermark, set: true}
		}
	}
	p.entries = slices.DeleteFunc(p.entries, func(e spend) bool {
		if e.retained {
			return !e.until.IsZero() && !now.Before(e.until)
		}
		if floor.set && e.pos > floor.at {
			return false
		}
		p.pruned += e.units
		return true
	})
}

// expire forgets the window once its reset has passed, since only an answer
// can report the new one.
func (p *pool) expire(now time.Time, low mark) {
	if !p.reset.IsZero() && !now.Before(p.reset) {
		clear(p.figs)
		p.reset, p.conservative, p.pruned = time.Time{}, 0, 0
		p.entries = slices.DeleteFunc(p.entries, func(e spend) bool { return e.retained && e.until.IsZero() })
	}
	p.prune(now, low)
}

// idle reports a pool that holds nothing worth keeping.
func (p *pool) idle() bool {
	return len(p.figs) == 0 && len(p.entries) == 0 && p.outstanding == 0
}
