package transport

import (
	"slices"
	"time"
)

// pool is one rate-limit pool's ledger: the lowest figure an answer stated,
// stamped with the ledger position at which its attempt was admitted (its
// watermark), the spend settled since, and the estimates reserved by attempts
// in flight.
//
// One figure is enough: every unit settled later counts against every figure
// held, so the order between two figures never changes and only the lowest
// can bound the balance.
type pool struct {
	reset       time.Time
	entries     []spend
	fig         figure
	limit       int
	outstanding int
	// conservative is the position at which an ambiguous charge settled, 0 for
	// none: until a figure from an attempt admitted after it, the pool admits
	// one attempt at a time.
	conservative uint64
	known        bool
}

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
func (p *pool) value(f figure) int {
	v := f.remaining
	for _, e := range p.entries {
		if !e.retained && e.pos > f.watermark && e.pos != f.own {
			v -= e.units
		}
	}
	return v
}

// remaining is the pool's figure less every unit counted against it, the
// estimates in flight aside. The caller checks known.
func (p *pool) remaining(now time.Time) int {
	v := p.value(p.fig)
	for _, e := range p.entries {
		if e.retained && (e.until.IsZero() || now.Before(e.until)) {
			v -= e.units
		}
	}
	return v
}

// balance is what an admission may spend: remaining less every reservation.
func (p *pool) balance(now time.Time) int { return p.remaining(now) - p.outstanding }

// reserveOf is the pool's effective reserve: floor, or half the pool's limit
// where that is smaller, so a small pool holds reads before it is spent.
func (p *pool) reserveOf(floor int) int {
	if p.limit > 0 {
		return min(floor, p.limit/2)
	}
	return floor
}

// record keeps f, answering an attempt of the window ending at reset, where it
// bounds the pool no higher than the figure held: lower, or equal with a
// later watermark, which lets the settled spend before it go.
func (p *pool) record(now time.Time, f figure, reset time.Time, limit int, low mark) {
	if !p.window(reset) {
		return
	}
	if limit > 0 {
		p.limit = limit
	}
	if p.conservative != 0 && f.watermark >= p.conservative {
		p.conservative = 0
	}
	if v, held := p.value(f), p.value(p.fig); !p.known || v < held || (v == held && f.watermark >= p.fig.watermark) {
		p.fig, p.known = f, true
	}
	p.prune(now, low)
}

// window places an answer whose window ends at reset, and reports false for
// one of an older window, which is dropped. A newer window starts the ledger
// again, keeping only the retained estimates whose billing outlasts the old.
func (p *pool) window(reset time.Time) bool {
	switch {
	case reset.IsZero():
	case p.known && reset.Before(p.reset.Add(-sameWindow)):
		return false
	case !p.reset.IsZero() && reset.After(p.reset.Add(sameWindow)):
		p.known = false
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
	if p.known && (!floor.set || p.fig.watermark < floor.at) {
		floor = mark{at: p.fig.watermark, set: true}
	}
	p.entries = slices.DeleteFunc(p.entries, func(e spend) bool {
		if e.retained {
			return !e.until.IsZero() && !now.Before(e.until)
		}
		return !floor.set || e.pos <= floor.at
	})
}

// expire forgets the window once its reset has passed, since only an answer
// can report the new one.
func (p *pool) expire(now time.Time, low mark) {
	if !p.reset.IsZero() && !now.Before(p.reset) {
		p.known, p.reset, p.conservative = false, time.Time{}, 0
		p.entries = slices.DeleteFunc(p.entries, func(e spend) bool { return e.retained && e.until.IsZero() })
	}
	p.prune(now, low)
}

// idle reports a pool that holds nothing worth keeping.
func (p *pool) idle() bool {
	return !p.known && len(p.entries) == 0 && p.outstanding == 0
}
