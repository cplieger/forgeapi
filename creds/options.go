package creds

import (
	"log/slog"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/go/sealed/v2"
)

// Option configures a store as it opens.
type Option interface{ applyOption(*options) }

type optionFunc func(*options)

func (f optionFunc) applyOption(o *options) { f(o) }

type options struct {
	counters forgeapi.Counters
	floor    Floor
	sealer   *sealed.Sealer
	logger   *slog.Logger
	oldDir   string
}

func resolve(opts []Option) options {
	var o options
	for _, opt := range opts {
		if opt != nil {
			opt.applyOption(&o)
		}
	}
	return o
}

// WithSealer is the key every secret a store holds is sealed under. A store
// requires it: opened without one, or with a Sealer holding no key, it
// answers [ErrNoSealer] and writes nothing in clear instead.
func WithSealer(s *sealed.Sealer) Option {
	return optionFunc(func(o *options) { o.sealer = s })
}

// WithOldRecordDir names the directory an earlier release of this package
// kept its credentials.json in, so [FileStore.OldRecordFile] can report that
// file to the person. The store only looks for it: it never reads, moves or
// deletes it. An empty dir asks for no check, as does leaving the option out.
func WithOldRecordDir(dir string) Option {
	return optionFunc(func(o *options) { o.oldDir = dir })
}

// WithLogger receives the log lines of the store and of every
// [StoredSource] over it, each naming the family, and for a refresh the
// instance, and no key, path or secret: each refresh's outcome, at Info
// where it stored a successor and at Warn otherwise; a store failure a source
// answered, with its DiagID; a refreshed pair dropped because its record was
// replaced or removed meanwhile; once per store, the first write that could
// not be proved durable; at the open, before [OpenFileStore] returns, a
// directory others can reach. A nil logger, or leaving the option out, logs to
// [slog.Default].
func WithLogger(l *slog.Logger) Option {
	return optionFunc(func(o *options) { o.logger = l })
}

// WithCounters receives the event counts of the store and of every
// [StoredSource] over it: NonDurableCredentialWrite, and RefreshOutcome at
// each refresh's end, a claim a writer that has ended left included.
//
//nolint:gocritic // hugeParam: the counter set is the published signature's own parameter
func WithCounters(c forgeapi.Counters) Option {
	return optionFunc(func(o *options) { o.counters = c })
}

// sealerHolds reports whether s can seal.
func sealerHolds(s *sealed.Sealer) bool {
	return s != nil && s.KeyIDs().Current != ""
}
