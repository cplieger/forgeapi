package transport

import (
	"context"
	"net/http"
	"strings"

	"github.com/cplieger/forgeapi/v4/internal/codes"
)

// VersionPin is a product's REST API version header: Header carrying Version
// on every REST request, and Echo the header an answer names the version it
// was served under with. The zero pin sends nothing.
type VersionPin struct {
	Header  string
	Version string
	Echo    string
}

// Pin makes p the header set every later REST request of c carries, and no
// document. The root calls it once, after the instance's versions read.
func (c *Conn) Pin(p VersionPin) {
	c.pin.Store(&p)
}

type pinKey struct{}

// withPin fixes the pin req is sent under for every attempt of its exchange,
// so a pin set while the exchange runs neither rides a later attempt nor
// changes how its answer is read.
func (c *Conn) withPin(ctx context.Context, req *Request) context.Context {
	p := c.pin.Load()
	if p == nil || p.Header == "" || req.Document {
		return ctx
	}
	return context.WithValue(ctx, pinKey{}, p)
}

// pinOn is the pin the exchange under ctx is sent under, nil for none.
func pinOn(ctx context.Context) *VersionPin {
	p, _ := ctx.Value(pinKey{}).(*VersionPin)
	return p
}

// retired reports a pinned request refused 400 or 410 by an answer that does
// not echo the pin: a 400 is a version the instance does not yet serve, a 410
// one past its support window
// (https://docs.github.com/en/rest/about-the-rest-api/api-versions). An
// instance serving the pin echoes it on every answer, refusals included, so an
// echoing answer is the row's own to map.
func retired(ctx context.Context, resp *Response) bool {
	p := pinOn(ctx)
	if p == nil || resp.Status != http.StatusBadRequest && resp.Status != http.StatusGone {
		return false
	}
	return strings.TrimSpace(resp.Header.Get(p.Echo)) != p.Version
}

// retiredVerdict is the answer to a [retired] refusal, which no row's mapping
// reads.
var retiredVerdict = Verdict{Kind: codes.KindUpstream, Code: codes.APIVersionRetired}
