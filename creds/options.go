package creds

import (
	"log/slog"

	"github.com/cplieger/forgeapi/v3"
)

// Option configures a [Custody].
type Option interface{ applyOption(*Custody) }

type optionFunc func(*Custody)

func (f optionFunc) applyOption(c *Custody) { f(c) }

// WithLogger receives a [Custody]'s log lines, naming the family and never a
// key, a path or a token: each refresh's outcome, at Info where it stored a
// new pair and at Warn otherwise; a store failure a source answered, with its
// DiagID; and a new pair dropped because its connection was replaced or
// removed meanwhile. A nil logger, or none, logs to [slog.Default].
func WithLogger(l *slog.Logger) Option {
	return optionFunc(func(c *Custody) { c.logger = l })
}

// WithCounters receives a [Custody]'s event counts: RefreshOutcome at each
// refresh's end.
func WithCounters(n forgeapi.Counters) Option {
	return optionFunc(func(c *Custody) { c.counters = n })
}
