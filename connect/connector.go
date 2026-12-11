package connect

import (
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/go/sealed/v2"
)

// ErrConfigInvalid is a [Config] that [New] refuses.
var ErrConfigInvalid = errors.New("connect: invalid config")

// Connector serves the connection flow over one [Config].
type Connector struct {
	// tickets seals check tickets under a key held in memory alone, and k
	// keys the fingerprints they carry: a ticket outlives no restart, so the
	// person checks again after one.
	tickets *sealed.Sealer
	// now is the clock a ticket's expiry is set and judged by.
	now     func() time.Time
	locks   keyLocks
	devices devices
	cfg     Config
	k       [32]byte
}

// New validates cfg and answers its Connector: a Store is required, each Check
// needs a unique non-empty Name and a Run, and each Require entry is one of
// forgeapi.GrantCapabilities. A refusal wraps [ErrConfigInvalid].
func New(cfg Config) (*Connector, error) { //nolint:gocritic // hugeParam: read once at construction, and a value keeps the caller's config unshared
	if cfg.Store == nil {
		return nil, fmt.Errorf("%w: no Store", ErrConfigInvalid)
	}
	seen := make(map[string]bool, len(cfg.Checks))
	for i, c := range cfg.Checks {
		switch {
		case c.Name == "":
			return nil, fmt.Errorf("%w: Checks[%d] has no Name", ErrConfigInvalid, i)
		case c.Run == nil:
			return nil, fmt.Errorf("%w: check %q has no Run", ErrConfigInvalid, c.Name)
		case seen[c.Name]:
			return nil, fmt.Errorf("%w: check %q is named twice", ErrConfigInvalid, c.Name)
		}
		seen[c.Name] = true
	}
	known := forgeapi.GrantCapabilities()
	for _, g := range cfg.Require {
		if !slices.Contains(known, g) {
			return nil, fmt.Errorf("%w: Require names unknown grant %q", ErrConfigInvalid, g)
		}
	}
	cfg.Checks = slices.Clone(cfg.Checks)
	cfg.Omit = slices.Clone(cfg.Omit)
	cfg.ClientOptions = slices.Clone(cfg.ClientOptions)
	cfg.Require = slices.Clone(cfg.Require)
	c := &Connector{cfg: cfg, tickets: sealed.NewEphemeral(), now: time.Now}
	_, _ = rand.Read(c.k[:]) // crypto/rand.Read never answers an error
	return c, nil
}
