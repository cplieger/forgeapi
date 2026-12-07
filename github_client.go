package forgeapi

import (
	"net/http"
	"sync"
	"time"

	"github.com/cplieger/forgeapi/v4/internal/githubwire"
	"github.com/cplieger/forgeapi/v4/internal/transport"
)

// githubClient is the GitHub driver: github.com and Enterprise Server, served by the same code.
type githubClient struct { //nolint:govet // fieldalignment: the field order is this type's own reading order, the connection first and the flags it learns about its instance after, and no value of it is allocated per request
	core *transport.Conn
	// documentURL is where this connection's documents are posted, derived once
	// from the API root: this product serves them beside the REST routes rather
	// than under them.
	documentURL string
	caps        *ConnectionCaps
	grant       *GrantCaps
	// witness records that a response on this connection named this product,
	// which is the cheapest family evidence and rides traffic already sent.
	witness bool
	// pinned records that this instance serves the version this family pins, read
	// once at connection setup. False is the OMIT arm rather than an unresolved
	// one: a connection that sends no pin takes the instance's own default, which
	// is the answer for an appliance below the pinned version and for a connection
	// whose setup has not run.
	pinned bool
	mu     sync.Mutex
}

// githubNew builds the driver on the real clock; [Open] states its refusals.
func githubNew(conn *Connection, opts ...Option) (*githubClient, error) {
	return githubOpen(conn, time.Now, opts...)
}

// githubOpen is New with the governor's clock stated rather than taken, which is what a
// test of the rolling interval needs and no option may carry. Every consumer
// reaches this through New, on the real clock.
func githubOpen(conn *Connection, clock func() time.Time, opts ...Option) (*githubClient, error) {
	settings := resolveOptions(opts...)
	// The client is allocated before the transport because the error mapping is
	// ITS: one cell of that mapping turns on whether this connection sends the
	// version pin, which is a fact the connection learns and not one the mapping
	// can read off a response.
	client := &githubClient{}
	core, err := transport.Open(configOf(conn), &settings, &transport.Options{
		Mapper:        client.mapper,
		Limit:         githubwire.Limit,
		DeriveAPIBase: githubwire.APIRoot,
		Clock:         clock,
		Registry:      accounts,
		Family:        transport.ProductGitHub,
		MessageClass:  githubwire.MessageClass,
		// A not-modified answer to an authorized conditional request bills
		// nothing here, which the transport checks per request:
		// spec.Revalidations owns the fact.
		FreeNotModified: true,
	})
	if err != nil {
		return nil, errOf(err)
	}
	client.core = core
	client.documentURL = githubwire.DocumentURL(core.APIBase())
	return client, nil
}

// noteResponse records what a response tells this connection for free: that this
// product answered, the family witness, and an announced window closing, counted
// because the remedy is moving the pin in a release. The version an answer came
// under is read per response by the error mapping, not held here.
func (c *githubClient) noteResponse(resp *transport.Response) {
	if resp == nil || resp.Header == nil {
		return
	}
	if resp.Header.Get(githubHeaderSunset) != "" {
		if counters := c.core.Counters(); counters.SunsetSeen != nil {
			counters.SunsetSeen(transport.ProductGitHub)
		}
	}
	if resp.Header.Get(githubHeaderRequestID) == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.witness = true
}

// restHeaders is this family's header set for one REST request: the version pin
// where this connection's instance serves it, nothing where it does not. The pin
// is the REST surface's alone, since documents are versioned by their schema, so
// [githubClient.execute] sets no header on a document request.
func (c *githubClient) restHeaders() http.Header {
	if !c.sendsPin() {
		return nil
	}
	return http.Header{githubwire.APIVersionHeader: {githubwire.APIVersion}}
}

// holdPin records whether this instance serves the version this family pins, which
// is what every later REST request of this connection carries or omits.
func (c *githubClient) holdPin(served bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pinned = served
}

// sendsPin reports whether this connection sends the version pin. A connection whose
// setup has not run answers no, which is the same arm an instance that serves no such
// version takes: the request goes out unpinned and the instance answers under its own
// default.
func (c *githubClient) sendsPin() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.pinned
}

// sawWitness reports whether a response on this connection has named this product,
// which is the cheapest family evidence and the reason the connection read can answer
// at no request on a connection that has already been used.
func (c *githubClient) sawWitness() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.witness
}

func (c *githubClient) wire() *transport.Conn { return c.core }
