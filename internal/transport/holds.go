package transport

import (
	"time"

	"github.com/cplieger/forgeapi/v4/internal/limits"
)

// maxLabels bounds the diagnostic entries: an answer naming a ninth pool that
// is no constant of the product has its figure dropped, never its wait.
const maxLabels = 8

// labelled reports whether a figure under name is recorded: a product's pool
// constant or no name always, another name while it holds a diagnostic entry
// or one is free. The caller holds a's lock.
func (a *quotaAccount) labelled(family Product, name string) bool {
	if name == "" || limits.Known(limits.Product(family), name) {
		return true
	}
	if _, ok := a.labels[name]; ok {
		return true
	}
	if len(a.labels) >= maxLabels {
		return false
	}
	a.labels[name] = struct{}{}
	return true
}

// hold installs the wait an answer to res states, before the next admission:
// a limited answer's Retry-After, or a remaining figure at zero with its
// reset. A secondary limit, and on GitHub and GitLab an answer naming no
// pool, holds every pool, since its scope is unknown; a label that is no pool
// constant holds the pools res was charged to, the ones the forge refused; a
// pool constant holds itself and its parent. The caller holds a's lock.
func (g *governor) hold(a *quotaAccount, res *reservation, out settlement, now time.Time) {
	r := out.reading
	var until time.Time
	switch {
	case r.Limited && r.RetryAfter > 0:
		until = now.Add(r.RetryAfter)
	case r.Known && r.Remaining <= 0 && r.Reset > 0:
		until = limits.ResetAt(r.Reset)
	case r.Secondary:
		until = now.Add(a.backoff(now))
	}
	if !until.After(now) {
		return
	}
	names := g.chain(out.name)
	switch {
	case r.Secondary, out.name == "" && g.family != ProductGitea:
		a.every = later(a.every, until)
		return
	case out.name == "" || !limits.Known(limits.Product(g.family), out.name):
		names = res.pools
	}
	for _, n := range names {
		a.holds[n] = later(a.holds[n], until)
	}
}

// backoff is the hold of a secondary limit stating no wait: a minute, doubled
// on each recurrence within the hour since the first, up to an hour
// (https://docs.github.com/en/rest/using-the-rest-api/rate-limits-for-the-rest-api#exceeding-the-rate-limit).
// The caller holds a's lock.
func (a *quotaAccount) backoff(now time.Time) time.Duration {
	if a.step == 0 || now.Sub(a.stepped) >= time.Hour {
		a.step, a.stepped = time.Minute, now
	} else {
		a.step = min(2*a.step, time.Hour)
	}
	return a.step
}

// pollKey is what a poll interval holds: one operation on one route, whose
// path names the repository, whatever page or query it asks for.
func pollKey(op, path string) string { return op + " " + path }

// poll holds the next read of op on path for the whole interval an answer
// stated, never clamped: GitHub says the interval "may increase" under load
// (https://docs.github.com/en/rest/activity/events#about-github-events).
func (g *governor) poll(op, path string, interval time.Duration) {
	if interval <= 0 {
		return
	}
	a := g.lock()
	defer a.mu.Unlock()
	key := pollKey(op, path)
	a.polls[key] = later(a.polls[key], g.now().Add(interval))
}

// polled is the end of the poll hold on a read of op on path, and false
// where none is in force.
func (g *governor) polled(op, path string) (time.Time, bool) {
	a := g.lock()
	defer a.mu.Unlock()
	until, ok := a.polls[pollKey(op, path)]
	if !ok || !g.now().Before(until) {
		return time.Time{}, false
	}
	return until, true
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}
