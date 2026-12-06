package gitlab

import (
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/cplieger/forgeapi/v4"
	"github.com/cplieger/forgeapi/v4/internal/bridge"
	"github.com/cplieger/forgeapi/v4/internal/gitlablimit"
	"github.com/cplieger/forgeapi/v4/internal/transport"
)

// Client is one GitLab connection: where the instance is, what the credential is
// trusted with, and what the budget allows.
//
// It is the concrete type [New] returns, so a consumer declares the narrowest
// role interface it actually uses against it rather than receiving an interface
// this package chose. What it holds is unexported, because the state behind an
// operation is nobody else's contract.
type Client struct {
	core *transport.Conn
	caps *forgeapi.ConnectionCaps
	// refused is the evidence of the latest request on this connection the
	// instance refused for a permission or scope the credential lacks, nil while
	// none has been.
	refused *forgeapi.Evidence
	mu      sync.Mutex
}

// New builds a client for one connection. It performs no I/O: every capability
// this instance's version decides is resolved by the accessor that needs it. It
// refuses a missing credential source ([forgeapi.CodeAnonymousRefused]),
// a malformed connection ([forgeapi.CodeConnectionInvalid]), a reserved extra
// header ([forgeapi.CodeHeaderReserved]), plaintext without [forgeapi.WithPlaintextHTTP]
// ([forgeapi.CodePlaintextRefused]), a private host without [forgeapi.WithPrivateAddresses]
// ([forgeapi.CodePrivateAddressRefused]), a negative budget value
// ([forgeapi.CodeBudgetInvalid]) and a malformed cursor ([forgeapi.CodeCursorInvalid]).
func New(conn forgeapi.Connection, opts ...forgeapi.Option) (*Client, error) { //nolint:gocritic // hugeParam: the connection record is the published signature's own parameter
	return open(&conn, time.Now, opts...)
}

// open is New with the governor's clock stated rather than taken, which is what a
// test of the rolling interval needs and no option may carry. Every consumer
// reaches this through New, on the real clock.
func open(conn *forgeapi.Connection, clock func() time.Time, opts ...forgeapi.Option) (*Client, error) {
	settings := forgeapi.Resolve(opts...)
	core, err := transport.Open(bridge.Config(conn), &settings, &transport.Options{
		Mapper:        mapper,
		Signal:        gitlablimit.Signal,
		Pool:          gitlablimit.Pool,
		PoolParent:    parentPool,
		DeriveAPIBase: deriveAPIBase,
		Clock:         clock,
		Family:        transport.ProductGitLab,
	})
	if err != nil {
		return nil, bridge.Err(err)
	}
	return &Client{core: core}, nil
}

// deriveAPIBase is this product's API root under the web base, used where the
// connection names no API base of its own.
func deriveAPIBase(web *url.URL) string {
	return strings.TrimSuffix(web.String(), "/") + "/api/v4"
}

// rememberRefusal records a request the instance refused for a permission or scope
// the credential lacks, naming the operation and the instance's own text of what is
// missing, which arrives sanitized and bounded on the error.
func (c *Client) rememberRefusal(fe *transport.Failure) {
	ev := &forgeapi.Evidence{
		Source: forgeapi.EvidenceResponseBody,
		Detail: fe.Op + " was refused for a permission the credential lacks: " + fe.Message.String(),
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.refused = ev
}

// heldRefusal is the evidence of the latest scope refusal on this connection, with
// false while none has been.
func (c *Client) heldRefusal() (forgeapi.Evidence, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.refused == nil {
		return forgeapi.Evidence{}, false
	}
	return *c.refused, true
}

// BudgetState implements [forgeapi.Governor]: the credential's own quota, shared
// with every application acting for it, as the rate-limit headers report it, with
// Pools holding each throttle by its RateLimit-Name. LastCost is 1 per REST
// request and a document's reported complexity after a document read.
// RotationCursor is empty: the folded verdict is one scalar the list's document
// already selects, so no row costs a read of its own and nothing rotates. No I/O;
// safe concurrently.
func (c *Client) BudgetState() forgeapi.BudgetState {
	b := c.core.BudgetState()
	return bridge.Budget(&b)
}

// PoolOf is the RateLimit-Name the operation req belongs to last drew on, for a
// request this client built as its hooks and wire transport receive it: empty
// before that operation's first answer named a throttle, and for any other
// request. The governor holds the operation's next read against this pool and the
// API-wide throttle it overlaps. No I/O; safe concurrently.
func (c *Client) PoolOf(req *http.Request) string { return c.core.PoolOf(req) }

// Close implements [forgeapi.Core]: it releases this client's pool, the idle
// connections of the transport the library built for the connection, at once,
// which a caller that disconnects or re-addresses the connection wants; otherwise
// they close after that transport's idle timeout. A transport supplied through
// [forgeapi.WithWireTransport] stays its author's to release. A call in flight
// keeps its connection until it returns. Close adds no closed state: a call after
// it dials afresh, and a further Close releases that connection too.
func (c *Client) Close() { c.core.Close() }
