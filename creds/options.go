package creds

import "github.com/cplieger/go/sealed/v2"

// Option configures a store as it opens.
type Option interface{ applyOption(*options) }

type optionFunc func(*options)

func (f optionFunc) applyOption(o *options) { f(o) }

type options struct {
	sealer *sealed.Sealer
	oldDir string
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

// sealerHolds reports whether s can seal.
func sealerHolds(s *sealed.Sealer) bool {
	return s != nil && s.KeyIDs().Current != ""
}
