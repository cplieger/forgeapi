package gitea

import (
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/cplieger/forgeapi/v4"
	"github.com/cplieger/forgeapi/v4/internal/bridge"
	"github.com/cplieger/forgeapi/v4/internal/transport"
)

// Client is one connection to a Gitea-family instance: where it is, what the
// credential is trusted with, and what the budget allows.
//
// It is the concrete type [New] returns, so a consumer declares the narrowest
// role interface it actually uses against it rather than receiving an interface
// this package chose. What it holds is unexported, because the state behind an
// operation is nobody else's contract; the stable connection facts, which product
// of the two answered included, are published through [Client.ConnectionCaps].
type Client struct {
	core    *transport.Conn
	caps    *forgeapi.ConnectionCaps
	swagger *swaggerDoc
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
	product forgeapi.Product
	mu      sync.Mutex
}

// New builds a client for one connection. It performs no I/O: which product the
// instance runs, and every capability its version decides, is resolved by the
// accessor that needs it. It refuses a missing credential source ([forgeapi.CodeAnonymousRefused]),
// a malformed connection ([forgeapi.CodeConnectionInvalid]), a reserved extra
// header ([forgeapi.CodeHeaderReserved]), plaintext without [forgeapi.WithPlaintextHTTP]
// ([forgeapi.CodePlaintextRefused]), a private host without [forgeapi.WithPrivateAddresses]
// ([forgeapi.CodePrivateAddressRefused]), a negative budget value
// ([forgeapi.CodeBudgetInvalid]) and a malformed cursor ([forgeapi.CodeCursorInvalid]).
func New(conn forgeapi.Connection, opts ...forgeapi.Option) (*Client, error) { //nolint:gocritic // hugeParam: the connection record is the published signature's own parameter
	return open(&conn, time.Now, opts...)
}

// open is New with the governor's clock stated rather than taken, which is the one
// thing a test of the rotation needs and no option may carry: the rolling interval
// is a bound only the clock moves, so a case spanning several windows either waits
// out a real one, making its verdict a race against the machine's load, or drives
// time itself. Every consumer reaches this through New, on the real clock.
func open(conn *forgeapi.Connection, clock func() time.Time, opts ...forgeapi.Option) (*Client, error) {
	settings := forgeapi.Resolve(opts...)
	core, err := transport.Open(bridge.Config(conn), &settings, &transport.Options{
		Mapper:        mapper,
		Signal:        signal,
		DeriveAPIBase: deriveAPIBase,
		Clock:         clock,
		Family:        transport.ProductGitea,
	})
	if err != nil {
		return nil, bridge.Err(err)
	}
	return &Client{core: core, resolve: make(chan struct{}, 1)}, nil
}

// deriveAPIBase is this family's API root under the web base, used where the
// connection names no API base of its own.
func deriveAPIBase(web *url.URL) string {
	return strings.TrimSuffix(web.String(), "/") + "/api/v1"
}

// BudgetState implements [forgeapi.Governor]; what it reads depends on the
// PRODUCT. Forgejo's structured `ratelimit` header gives Remaining (its `r`),
// Reset (its `t` seconds) and [forgeapi.BudgetState.Pools] as that one figure
// under no name; Gitea sends none, so Remaining is [forgeapi.BudgetRemainingUnknown],
// Reset the zero time and Pools empty, and the reserve is inert there. LastCost
// is this library's own price, one per request, since neither product prices a
// call; the folded-status work is bounded by [forgeapi.Budget]'s per-interval caps,
// whose rotation [forgeapi.BudgetState.RotationCursor] holds. No I/O; safe concurrently.
func (c *Client) BudgetState() forgeapi.BudgetState {
	b := c.core.BudgetState()
	return bridge.Budget(&b)
}

// PoolOf is the pool the operation req belongs to last drew on, which on this
// family is always empty, the whole service: Forgejo reports its one figure under
// no pool name and Gitea reports none. No I/O; safe concurrently.
func (c *Client) PoolOf(req *http.Request) string { return c.core.PoolOf(req) }

// Close implements [forgeapi.Core]: it releases this client's pool, the idle
// connections of the transport the library built for the connection, at once,
// which a caller that disconnects or re-addresses the connection wants; otherwise
// they close after that transport's idle timeout. A transport supplied through
// [forgeapi.WithWireTransport] stays its author's to release. A call in flight
// keeps its connection until it returns. Close adds no closed state: a call after
// it dials afresh, and a further Close releases that connection too.
func (c *Client) Close() { c.core.Close() }
