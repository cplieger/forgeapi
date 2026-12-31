package forgewire

import (
	"context"

	"github.com/cplieger/forgeapi/v3"
)

// Detected is the forge a connection's web base names.
type Detected struct {
	// WebBaseURL and APIBaseURL are the canonical bases; APIBaseURL is empty
	// where the family derives its API roots under the web base.
	WebBaseURL string
	APIBaseURL string
	Version    string
	Family     forgeapi.Family
	Product    forgeapi.Product
}

// Detect reads, anonymously, which forge conn's web base names, and answers
// its family, product, version and bases. conn's Credential is never sent.
// An anonymous connection carries no header, client certificate or proxy
// login, so a conn holding one is refused [forgeapi.CodeConnectionInvalid]
// with nothing sent: such a draft names its family and is checked instead.
// It asks the forge for 45 seconds at most.
func (c *Connector) Detect(ctx context.Context, conn forgeapi.Connection, reach Reach) (Detected, error) {
	if err := c.open(); err != nil {
		return Detected{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, c.within)
	defer cancel()
	conn.Credential, conn.Anonymous = nil, true
	opts := c.options(reach)
	cl, err := forgeapi.Open(ctx, conn, opts...)
	if err != nil {
		return Detected{}, err
	}
	caps := cl.Caps()
	cl.Close()
	conn.Family = caps.Family
	dest, err := forgeapi.DestinationOf(conn, opts...)
	if err != nil {
		return Detected{}, err
	}
	return Detected{
		WebBaseURL: dest.Web(), APIBaseURL: dest.API(), Version: caps.Version,
		Family: caps.Family, Product: caps.Product,
	}, nil
}
