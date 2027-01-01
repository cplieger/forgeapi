package forgewire

import (
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/go/core/sealed"
)

// ErrConfigInvalid is a [Config] that [New] refuses.
var ErrConfigInvalid = errors.New("forgewire: invalid config")

// Connector serves the connection flow over one [Config].
type Connector struct {
	// tickets seals check tickets under a key held in memory alone, and k
	// keys the fingerprints they carry: a ticket outlives no restart, so the
	// person checks again after one.
	tickets *sealed.Sealer
	// now is the clock a ticket's expiry and a kept token's are judged by.
	now func() time.Time
	// within is [answerTimeout], shorter in a test.
	within  time.Duration
	cfg     Config
	devices devices
	// removed are the keys whose connection was removed, so a ticket from before
	// that brings none back.
	removed lately
	// written are the requests that wrote or may have, a save by its ticket and a
	// removal by [removalOf], so one sent again never says that nothing was written.
	written lately
	k       [32]byte
}

// New validates cfg and answers its Connector: a Custody is required, each Check
// needs a unique non-empty Name and a Run, and each Require entry is one of
// forgeapi.GrantCapabilities. A refusal wraps [ErrConfigInvalid].
func New(cfg Config) (*Connector, error) {
	if cfg.Custody == nil {
		return nil, fmt.Errorf("%w: no Custody", ErrConfigInvalid)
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
	cfg.ClientOptions = slices.Clone(cfg.ClientOptions)
	cfg.Require = slices.Clone(cfg.Require)
	c := &Connector{cfg: cfg, tickets: sealed.NewEphemeral(), now: time.Now, within: answerTimeout}
	_, _ = rand.Read(c.k[:]) // crypto/rand.Read never answers an error
	return c, nil
}

// Close ends every device sign-in the Connector holds and returns once each
// one's poller has returned. Every later call that answers an error answers
// [ErrClosed]; a second Close does nothing. A call already running at Close
// is neither waited for nor cancelled, so shut the custody down only once the
// rows stopped being served.
func (c *Connector) Close() {
	for _, h := range c.devices.close() {
		h.mu.Lock()
		h.endLocked(ErrClosed)
		h.mu.Unlock()
	}
	c.devices.pollers.Wait()
}

// answerTimeout bounds what one call waits for the forge, all its requests
// together. A proxy in front of the app often gives up after 60 seconds, and
// the person then reads its error page and not what went wrong.
const answerTimeout = 45 * time.Second

// open answers [ErrClosed] once Close ran.
func (c *Connector) open() error {
	c.devices.mu.Lock()
	defer c.devices.mu.Unlock()
	if c.devices.closed {
		return ErrClosed
	}
	return nil
}
