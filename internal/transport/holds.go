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
// or one is free. The caller holds mu.
func (g *governor) labelled(name string) bool {
	if name == "" || limits.Known(limits.Product(g.family), name) {
		return true
	}
	if _, ok := g.labels[name]; ok {
		return true
	}
	if len(g.labels) >= maxLabels {
		return false
	}
	g.labels[name] = struct{}{}
	return true
}

// hold installs the wait an answer to res states, before the next admission:
// a limited answer's Retry-After, or a remaining figure at zero with its
// reset. A secondary limit, and on GitHub and GitLab an answer naming no
// pool, holds every pool, since its scope is unknown; a label that is no pool
// constant holds the pools res was charged to, the ones the forge refused; a
// pool constant holds itself and its parent. The caller holds mu.
func (g *governor) hold(res *reservation, out settlement, now time.Time) {
	r := out.reading
	var until time.Time
	switch {
	case r.Limited && r.RetryAfter > 0:
		until = now.Add(r.RetryAfter)
	case r.Known && r.Remaining <= 0 && r.Reset > 0:
		until = limits.ResetAt(r.Reset)
	case r.Secondary:
		until = now.Add(g.backoff(now))
	}
	if !until.After(now) {
		return
	}
	names := g.chain(out.name)
	switch {
	case r.Secondary, out.name == "" && g.family != ProductGitea:
		g.every = later(g.every, until)
		return
	case out.name == "" || !limits.Known(limits.Product(g.family), out.name):
		names = res.pools
	}
	for _, n := range names {
		g.holds[n] = later(g.holds[n], until)
	}
}

// backoff is the hold of a secondary limit stating no wait: a minute, doubled
// on each recurrence within the hour since the first, up to an hour
// (https://docs.github.com/en/rest/using-the-rest-api/rate-limits-for-the-rest-api#exceeding-the-rate-limit).
// The caller holds mu.
func (g *governor) backoff(now time.Time) time.Duration {
	if g.step == 0 || now.Sub(g.stepped) >= time.Hour {
		g.step, g.stepped = time.Minute, now
	} else {
		g.step = min(2*g.step, time.Hour)
	}
	return g.step
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}
