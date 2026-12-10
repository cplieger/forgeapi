package transport

import (
	"cmp"
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"net/url"
	"time"
)

// proxyHandshakeTimeoutError stands in for net/http's unexported
// tlsHandshakeTimeoutError (net/http/transport.go, go1.27.4) on the https
// proxy's handshake, which TLSHandshakeTimeout no longer bounds once
// DialTLSContext is set. It has no Is method, so it matches no context
// sentinel and the retry layer retries it as it retries a stalled origin.
type proxyHandshakeTimeoutError struct{}

func (proxyHandshakeTimeoutError) Timeout() bool   { return true }
func (proxyHandshakeTimeoutError) Temporary() bool { return true }
func (proxyHandshakeTimeoutError) Error() string   { return "proxy TLS handshake timeout" }

var errNotTheProxy = errors.New("the proxy's TLS dialer was asked for an address other than the proxy's")

// proxyTLS handshakes an https proxy with the connection's anchors and no
// client certificate. With a proxy set, Go hands DialTLSContext the proxy's
// handshake (dialConn and connectMethod.scheme in net/http/transport.go,
// go1.27.4) and would otherwise run it on TLSClientConfig, which holds the
// forge's certificate. The origin's handshake inside the tunnel stays Go's,
// on TLSClientConfig and TLSHandshakeTimeout.
type proxyTLS struct {
	wire *http.Transport
	cfg  *tls.Config
	addr string
}

// proxyDialTLS answers the wire's DialTLSContext for an https proxy and nil
// for any other connection, so a direct dial keeps Go's own handshake.
func proxyDialTLS(proxy string, origin *tls.Config, wire *http.Transport) func(context.Context, string, string) (net.Conn, error) {
	u, err := url.Parse(proxy)
	if proxy == "" || err != nil || u.Scheme != schemeHTTPS {
		return nil
	}
	p := proxyTLS{
		wire: wire,
		cfg:  &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: origin.RootCAs, ServerName: u.Hostname()},
		addr: net.JoinHostPort(u.Hostname(), cmp.Or(u.Port(), proxyDefaultPort(u.Scheme))),
	}
	return p.dial
}

func (p proxyTLS) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	if addr != p.addr {
		return nil, errNotTheProxy
	}
	// The wire's own dialer, read at each dial: the address policy and
	// [boundDials] bound the proxy's socket as they bound a direct one.
	raw, err := p.wire.DialContext(ctx, network, addr)
	if err != nil {
		return nil, err
	}
	// A timer, as addTLS keeps one, never a derived context: crypto/tls answers
	// a fired context with ctx.Err() (crypto/tls/conn.go, HandshakeContext),
	// a sentinel retryCheck does not retry while the operation is live.
	timer := time.AfterFunc(handshakeTimeout, func() { _ = raw.Close() })
	tc := tls.Client(raw, p.cfg)
	err = tc.HandshakeContext(ctx)
	if !timer.Stop() {
		_ = raw.Close()
		return nil, proxyHandshakeTimeoutError{}
	}
	if err != nil {
		_ = raw.Close()
		return nil, err
	}
	return tc, nil
}
