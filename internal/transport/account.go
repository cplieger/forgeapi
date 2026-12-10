package transport

import (
	"slices"
	"sync"
	"time"
)

// quotaAccount is what every client spending one [Quota] shares: each pool's
// ledger, the holds, the poll intervals, the diagnostic labels and the
// attempts in flight by watermark, under one lock. A client keeps its own
// figures (inside each pool), reserve and bounds.
type quotaAccount struct {
	pools map[string]*pool
	holds map[string]time.Time
	polls map[string]time.Time
	// labels is the diagnostic entries: pools an answer named that are no
	// constant of the product, at most maxLabels.
	labels map[string]struct{}
	// marks counts the attempts in flight by the watermark each was admitted
	// at: a late answer's figure is stamped there, so spend settled after it
	// is kept until that answer arrives.
	marks map[uint64]int
	// moved is the known account a join moved this pending one into: a
	// lock taken on a moved account is let go and taken on moved.
	moved *quotaAccount
	// every is the deadline of a hold on every pool.
	every time.Time
	// step is the last hold of a secondary limit stating no wait, begun at
	// stepped: the next within the hour doubles it.
	stepped time.Time
	step    time.Duration
	// pos is the ledger's position: one more for each attempt settled.
	pos uint64
	mu  sync.Mutex
}

func newQuotaAccount() *quotaAccount {
	return &quotaAccount{
		pools:  map[string]*pool{},
		holds:  map[string]time.Time{},
		polls:  map[string]time.Time{},
		labels: map[string]struct{}{},
		marks:  map[uint64]int{},
	}
}

// Registry is the process's accounts, one per known [Quota]. The zero value
// is not usable; build one with [NewRegistry].
type Registry struct {
	accounts map[Quota]*quotaAccount
	mu       sync.Mutex
}

// NewRegistry is an empty registry.
func NewRegistry() *Registry { return &Registry{accounts: map[Quota]*quotaAccount{}} }

// account is q's account, made at its first use. A nil registry, a
// connection built by hand, answers an account of its own.
func (r *Registry) account(q Quota) *quotaAccount {
	if r == nil {
		return newQuotaAccount()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	a, ok := r.accounts[q]
	if !ok {
		a = newQuotaAccount()
		r.accounts[q] = a
	}
	return a
}

// absorb moves everything the pending account p counts into a, after every
// entry a had committed. The caller holds p's lock, then a's. No position
// orders p's ledger against a's, so p's figures, marks and in-flight
// watermarks are rebased to a's window start, 0 ([reservation.lock]): every
// unit either account committed counts against them, which can count a unit
// twice and never not at all.
func (a *quotaAccount) absorb(p *quotaAccount) {
	moved := a.renumber(p)
	for name, pp := range p.pools {
		a.absorbPool(a.ledger(name), pp, moved)
	}
	for _, c := range p.marks {
		a.marks[0] += c
	}
	for n, until := range p.holds {
		a.holds[n] = later(a.holds[n], until)
	}
	a.every = later(a.every, p.every)
	for key, until := range p.polls {
		a.polls[key] = later(a.polls[key], until)
	}
	for n := range p.labels {
		if len(a.labels) < maxLabels {
			a.labels[n] = struct{}{}
		}
	}
	if p.stepped.After(a.stepped) {
		a.step, a.stepped = p.step, p.stepped
	}
}

// absorbPool moves pending pool pp into known pool kp, its positions
// renumbered by moved. A pp of an older window keeps only the retained
// spend whose billing outlasts it.
func (a *quotaAccount) absorbPool(kp, pp *pool, moved map[uint64]uint64) {
	current := pp.reset.IsZero() || kp.window(pp.reset)
	kp.outstanding += pp.outstanding
	for _, e := range pp.entries {
		if current || (e.retained && !e.until.IsZero()) {
			e.pos = moved[e.pos]
			kp.entries = append(kp.entries, e)
		}
	}
	if pp.conservative != 0 {
		kp.conservative = a.pos
	}
	if !current {
		return
	}
	for client, h := range pp.figs {
		kp.figs[client] = &held{fig: figure{remaining: h.fig.remaining, own: moved[h.fig.own]}, limit: h.limit}
	}
}

// renumber gives each position p's entries settled at a position of a's
// own, in p's order, after every entry a had committed, plus one more for
// the join itself, and answers the old position's new one.
func (a *quotaAccount) renumber(p *quotaAccount) map[uint64]uint64 {
	var old []uint64
	for _, pp := range p.pools {
		for _, e := range pp.entries {
			old = append(old, e.pos)
		}
	}
	slices.Sort(old)
	moved := map[uint64]uint64{}
	for _, pos := range slices.Compact(old) {
		a.pos++
		moved[pos] = a.pos
	}
	a.pos++
	return moved
}

func (a *quotaAccount) ledger(name string) *pool {
	p, ok := a.pools[name]
	if !ok {
		p = newPool()
		a.pools[name] = p
	}
	return p
}

// low is the lowest watermark of an attempt in flight. The caller holds mu.
func (a *quotaAccount) low() mark {
	var m mark
	for w := range a.marks {
		if !m.set || w < m.at {
			m = mark{at: w, set: true}
		}
	}
	return m
}
