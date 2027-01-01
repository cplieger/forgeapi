package transport

import (
	"bytes"
	"context"
	"crypto/tls"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/cplieger/go/httpclient/v2"
)

// initialEnv records whether Go's HTTP/2 debug log may be on. Go's HTTP/2
// package latches GODEBUG's http2debug in its own initializer, before this
// package's (net/http/internal/http2/http2.go:49-60, Go 1.27.4), and a later
// os.Setenv cannot unlatch it, so only the environment the process started
// with, which /proc/self/environ keeps, says whether it latched.
var initialEnv = readInitialEnv()

type envRecord struct {
	// read is whether the process's initial environment was read.
	read bool
	// traced is whether it, or GODEBUG as this package's initializer saw it,
	// asks for the HTTP/2 debug log.
	traced bool
}

func readInitialEnv() envRecord {
	rec := envRecord{traced: http2Traced(os.Getenv("GODEBUG"))}
	raw, err := os.ReadFile("/proc/self/environ")
	if err != nil {
		return rec
	}
	rec.read = true
	for entry := range bytes.SplitSeq(raw, []byte{0}) {
		if value, ok := bytes.CutPrefix(entry, []byte("GODEBUG=")); ok && http2Traced(string(value)) {
			rec.traced = true
		}
	}
	return rec
}

// http2Traced matches a GODEBUG value as Go's HTTP/2 initializer does, by
// substring.
func http2Traced(godebug string) bool {
	return strings.Contains(godebug, "http2debug=1") || strings.Contains(godebug, "http2debug=2")
}

// http2Untraced reports whether Go's HTTP/2 debug log is known to be off: the
// initial environment was read and neither it nor any reading of GODEBUG asks
// for it.
func http2Untraced() bool {
	return initialEnv.read && !initialEnv.traced && !http2Traced(os.Getenv("GODEBUG"))
}

// secretBearing reports whether every request on this connection's wire
// carries a secret: a credential, a connection header or a proxy login, or,
// on a credential's own connection, the form or answer of a sign-in.
func secretBearing(conn *Config, set *Settings, opts *Options) bool {
	return set.Credential != nil || len(conn.Headers) > 0 || conn.ProxyUsername != "" || opts.Credentialless
}

// wires are a connection's two wires. On a connection whose every request
// carries a secret the open wire is protected and is the only one; on any
// other, an exchange declaring a secret of its own ([Request.Secrets]) takes a
// protected wire built from the same settings on the first such exchange, so
// the open wire keeps HTTP/2 for the rest. A substitute wire takes every
// exchange, and neither is used.
type wires struct {
	open    *http.Transport
	build   func() *http.Transport
	guarded atomic.Pointer[http.Transport]
	once    sync.Once
}

func newWires(conn *Config, set *Settings, opts *Options, ports []uint16, tlsCfg *tls.Config, proxy func(*http.Request) (*url.URL, error)) *wires {
	bearing := secretBearing(conn, set, opts)
	w := &wires{open: newWire(set, opts, ports, tlsCfg, proxy, set.WireTransport == nil && bearing)}
	if set.WireTransport == nil && !bearing {
		s, o := *set, *opts
		w.build = func() *http.Transport { return newWire(&s, &o, ports, tlsCfg, proxy, true) }
	}
	return w
}

func (w *wires) RoundTrip(r *http.Request) (*http.Response, error) {
	if w.build == nil || !exchangeOf(r.Context()).secret {
		return httpclient.WitnessSend(w.open).RoundTrip(r)
	}
	w.once.Do(func() { w.guarded.Store(w.build()) })
	return httpclient.WitnessSend(w.guarded.Load()).RoundTrip(r)
}

// CloseIdleConnections closes both wires' idle connections.
func (w *wires) CloseIdleConnections() {
	w.open.CloseIdleConnections()
	if p := w.guarded.Load(); p != nil {
		p.CloseIdleConnections()
	}
}

// protectWire keeps a secret-bearing wire's requests out of Go's own log. Go's
// HTTP/2 debug log prints every request header (writeHeader,
// net/http/internal/http2/transport.go:1879-1881), so the wire speaks HTTP/1
// alone unless that log is known off; Go's HTTP/1 client logs the bytes an idle
// connection receives (readLoopPeekFailLocked, net/http/transport.go:2653-2663),
// so no HTTP/1 connection of it is kept idle (tryPutIdleConn,
// net/http/transport.go:1130).
func protectWire(wire *http.Transport, logger *slog.Logger) {
	wire.MaxIdleConnsPerHost = -1
	if http2Untraced() {
		return
	}
	wire.Protocols = new(http.Protocols)
	wire.Protocols.SetHTTP1(true)
	logger.Log(context.Background(), slog.LevelInfo, "forgeapi.http2.off",
		"detail", "Go's debug log for HTTP/2 may print request headers, so this connection uses HTTP/1")
}
