package forgeapi

import (
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/cplieger/forgeapi/v4/internal/transport"
)

// giteaClient is the Gitea-family driver, serving Gitea and Forgejo; which of the
// two answered is [ConnectionCaps.Product].
type giteaClient struct {
	core    *transport.Conn
	caps    *ConnectionCaps
	swagger *giteaSwaggerDoc
	// versionAnswer is the answer the version body came on.
	versionAnswer *transport.Response
	// resolve is the connection's one resolution owner, a capacity-one channel
	// so a caller waits for it under its own context (takeResolve). It is held
	// across the version, swagger and settings READS, not only across the cache
	// checks around them, because the price this family publishes is one read of
	// each per connection rather than one per caller: two first callers that each
	// pass a mutex-protected check before either writes fetch a near-megabyte
	// document twice, which race freedom alone does not prevent.
	resolve chan struct{}
	version string
	namedBy string
	// maxItems is the instance's stated max_response_items, zero while the
	// connection holds none.
	maxItems int
	forgejo  bool
	// product is the one the detection witness named, unknown until the family
	// is established.
	product Product
	mu      sync.Mutex
}

// giteaNew builds the driver on the real clock; [Open] states its refusals.
func giteaNew(conn *Connection, opts ...Option) (*giteaClient, error) {
	return giteaOpen(conn, time.Now, opts...)
}

// giteaOpen is New with the governor's clock stated rather than taken, which is the one
// thing a test of the rotation needs and no option may carry: the rolling interval
// is a bound only the clock moves, so a case spanning several windows either waits
// out a real one, making its verdict a race against the machine's load, or drives
// time itself. Every consumer reaches this through New, on the real clock.
func giteaOpen(conn *Connection, clock func() time.Time, opts ...Option) (*giteaClient, error) {
	settings := resolveOptions(opts...)
	core, err := transport.Open(configOf(conn), &settings, &transport.Options{
		Mapper:        giteaMapper,
		DeriveAPIBase: giteaDeriveAPIBase,
		Clock:         clock,
		Family:        transport.ProductGitea,
	})
	if err != nil {
		return nil, errOf(err)
	}
	return &giteaClient{core: core, resolve: make(chan struct{}, 1)}, nil
}

// giteaDeriveAPIBase is this family's API root under the web base, used where the
// connection names no API base of its own.
func giteaDeriveAPIBase(web *url.URL) string {
	return strings.TrimSuffix(web.String(), "/") + "/api/v1"
}

func (c *giteaClient) wire() *transport.Conn { return c.core }
