package forgewire

import (
	"slices"

	"github.com/cplieger/forgeapi/v3"
)

// Reach is what one connection may do beyond [Config].ClientOptions, by the
// word of the person who sets it up: reach an address of the home network, or
// go over plain HTTP. It is part of the destination a check and its ticket are
// bound to, so a saved secret that would go further than it was saved for is a
// retarget.
type Reach struct {
	PrivateAddresses bool
	PlaintextHTTP    bool
}

// options are the options of every client opened for a connection of reach r.
func (c *Connector) options(r Reach) []forgeapi.Option {
	opts := slices.Clone(c.cfg.ClientOptions)
	if r.PrivateAddresses {
		opts = append(opts, forgeapi.WithPrivateAddresses(true))
	}
	if r.PlaintextHTTP {
		opts = append(opts, forgeapi.WithPlaintextHTTP(true))
	}
	return opts
}
