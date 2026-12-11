package forgeapi

import (
	"context"
	"log/slog"

	"github.com/cplieger/forgeapi/v3/internal/link"
	"github.com/cplieger/forgeapi/v3/internal/spec"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

func init() {
	link.ConnOf = linkConnOf
	link.ErrorOf = linkErrorOf
	link.DestinationAtRest = linkDestinationAtRest
	link.Core = linkCore
	link.AppConnection = linkAppConnection
	link.Observers = linkObservers
}

// linkObservers is the logger and the counters opts, a []Option, resolve to.
// Any other opts is a bug in this module.
func linkObservers(opts any) (*slog.Logger, transport.Counters) {
	o, ok := opts.([]Option)
	if !ok {
		panic("forgeapi: link.Observers takes a []Option")
	}
	set := resolveOptions(&Connection{}, o...)
	if set.Logger == nil {
		return slog.Default(), set.Counters
	}
	return set.Logger, set.Counters
}

// linkAppConnection is checkAppConnection behind link.AppConnection's type.
// conn is a Connection and opts a []Option; any other is a bug in this
// module.
func linkAppConnection(conn, opts any) error {
	c, okConn := conn.(Connection)
	o, okOpts := opts.([]Option)
	if !okConn || !okOpts {
		panic("forgeapi: link.AppConnection takes a Connection and a []Option")
	}
	return checkAppConnection(&c, o)
}

// linkDestinationAtRest is destinationAtRest behind link.DestinationAtRest's
// type. conn is a Connection and opts a []Option; any other is a bug in this
// module.
func linkDestinationAtRest(conn, opts any) ([32]byte, error) {
	c, okConn := conn.(Connection)
	o, okOpts := opts.([]Option)
	if !okConn || !okOpts {
		panic("forgeapi: link.DestinationAtRest takes a Connection and a []Option")
	}
	return destinationAtRest(&c, o)
}

// linkConnOf is c's connection as the seam sends on it. c is a *Client, the
// only value seam.Of passes; any other is a bug in this module.
func linkConnOf(c any) link.Conn {
	client, ok := c.(*Client)
	if !ok {
		panic("forgeapi: link.ConnOf takes a *Client")
	}
	return seamConn{c: client}
}

// seamConn is a client's [link.Conn].
type seamConn struct{ c *Client }

func (s seamConn) Wire() *transport.Conn { return s.c.d.wire() }

func (s seamConn) Product() spec.Product { return specProduct(s.c.d.wire().Product()) }

func (s seamConn) Held() (version string, read bool, held *transport.Failure) {
	version, state, held := s.c.d.holder().settled()
	return version, state == VersionRead, held
}

func (s seamConn) Version(ctx context.Context) (context.Context, string, error) {
	return s.c.d.holder().need(ctx)
}

func (s seamConn) Send(ctx context.Context, variant, row string, req *transport.Request) (*transport.Response, error) {
	return s.c.d.send(call(ctx, s.c.d.wire(), req.Op, variant), row, req)
}

var _ link.Conn = seamConn{}
