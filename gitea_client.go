package forgeapi

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/cplieger/forgeapi/v4/internal/giteawire"
	"github.com/cplieger/forgeapi/v4/internal/transport"
)

// giteaClient is the Gitea-family driver, serving Gitea and Forgejo; which of the
// two answered is [ConnectionCaps.Product].
type giteaClient struct {
	core     *transport.Conn
	caps     *ConnectionCaps
	swagger  *giteaSwaggerDoc
	versions *versionHolder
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
	settings := resolveOptions(conn, opts...)
	settings.Credential = adapt(conn.Credential, transport.ProductGitea)
	core, err := transport.Open(configOf(conn), &settings, &transport.Options{
		Mapper:        giteawire.Mapper,
		DeriveAPIBase: giteawire.APIRoot,
		Clock:         clock,
		Registry:      accounts,
		Family:        transport.ProductGitea,
	})
	if err != nil {
		return nil, errOf(err)
	}
	c := &giteaClient{core: core, resolve: make(chan struct{}, 1)}
	c.versions = newVersionHolder(core, clock, c.readVersion)
	return c, nil
}

func (c *giteaClient) holder() *versionHolder { return c.versions }

// readVersion is the version read, GET /version's body, sent as the read or the preflight.
func (c *giteaClient) readVersion(ctx context.Context, preflight bool) (versionAnswer, error) {
	op := versionOp(preflight)
	ctx = call(ctx, c.core, op, op)
	var body giteawire.Version
	resp, err := c.core.Do(ctx, declare(c.core, "GET /version", &transport.Request{
		Op: op, Method: http.MethodGet, Path: "/version", Into: &body,
	}))
	return giteaVersionAnswer(resp, body.Version), err
}

// giteaVersionAnswer is the version body's release on resp, none where the
// body opens with no release this family's products report.
func giteaVersionAnswer(resp *transport.Response, body string) versionAnswer {
	version := strings.TrimSpace(body)
	if !giteaNumericRelease(version) {
		version = ""
	}
	return versionAnswer{resp: resp, raw: version, shown: resp.Quote(version).String()}
}

func (c *giteaClient) wire() *transport.Conn { return c.core }
