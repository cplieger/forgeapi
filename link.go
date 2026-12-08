package forgeapi

import (
	"context"

	"github.com/cplieger/forgeapi/v4/internal/link"
	"github.com/cplieger/forgeapi/v4/internal/spec"
	"github.com/cplieger/forgeapi/v4/internal/transport"
)

func init() {
	link.ConnOf = linkConnOf
	link.ErrorOf = linkErrorOf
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
