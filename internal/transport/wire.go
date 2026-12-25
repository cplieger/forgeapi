package transport

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"sync/atomic"

	"github.com/cplieger/forgeapi/v3/internal/observe"
	"github.com/cplieger/go/outbound/ssrf"
)

// payloadKey carries an exchange's encoded body past every layer above
// [wireBody], so no request above the wire holds a body to replay or rewind.
type payloadKey struct{}

type payload struct {
	method string
	data   []byte
}

func withPayload(ctx context.Context, method string, data []byte) context.Context {
	return context.WithValue(ctx, payloadKey{}, payload{method: method, data: data})
}

// wireBody is the last round tripper above Go's http.Transport. Every request
// above it has Body and GetBody nil, so Go's client offers every 3xx to the
// redirect policy (redirectBehavior in net/http/client.go). The private clone
// it sends carries a one-shot body Go's transport cannot replay (isReplayable
// in net/http/request.go), so each resend is a new attempt with its own Before.
// A POST, PUT or PATCH with no payload keeps Body nil, which Go frames with
// Content-Length: 0 (RFC 9110 §8.6); a one-shot empty body there goes chunked.
type wireBody struct{ next http.RoundTripper }

func (w wireBody) RoundTrip(r *http.Request) (*http.Response, error) {
	out := r.WithContext(context.WithValue(r.Context(), dialsKey{}, new(atomic.Int32)))
	p, _ := r.Context().Value(payloadKey{}).(payload)
	switch {
	case p.data != nil && r.Method == p.method:
		// Go's client keeps the method on a 307 or 308 hop and turns it into
		// a GET on 301, 302 and 303, so the method decides whether a hop
		// carries the payload, as includeBody does in net/http/client.go.
		out.Body, out.ContentLength = io.NopCloser(bytes.NewReader(p.data)), int64(len(p.data))
	case r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodDelete:
		out.Body = io.NopCloser(bytes.NewReader(nil))
	}
	return w.next.RoundTrip(out)
}

// dialsKey carries the count of connections one physical attempt dialed.
type dialsKey struct{}

// errThirdDial ends an attempt whose stream two connections dropped. Go's
// HTTP/2 path resends a stream a GOAWAY placed above its last stream, and
// http.Transport redials when the dead connection leaves the pool
// (shouldRetryRequest in net/http/transport.go), with no bound of its own.
var errThirdDial = errors.New("two connections dropped this attempt's request; a third is not dialed")

// countRefusals counts a dial the address policy refused, from the dial's
// error, because the policy is handed no context and the count must reach the
// batch the request's context carries. Under the connection's own policy ssrf
// reports a policy refusal as [ssrf.KindPolicyDenied] alone.
func countRefusals(dial func(context.Context, string, string) (net.Conn, error), counters *Counters, family Product) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := dial(ctx, network, addr)
		if se, ok := errors.AsType[*ssrf.Error](err); ok && se.Kind == ssrf.KindPolicyDenied && counters.AddressRefusal != nil {
			// The kind is the position rather than the address, because a
			// counter label is a dimension and an address is not one.
			observe.Emit(ctx, func() { counters.AddressRefusal(family, own("dial")) })
		}
		return conn, err
	}
}

// batchHandler hands each line ssrf writes during a dial to the batch the
// dial's context carries, so the consumer's handler, its Enabled included, runs
// once the operation that dialed has released every lock and custody it holds.
// next nil is slog.Default's handler at delivery.
type batchHandler struct{ next slog.Handler }

func dialLogger(l *slog.Logger) *slog.Logger {
	if l == nil {
		return slog.New(batchHandler{})
	}
	return slog.New(batchHandler{next: l.Handler()})
}

func (h batchHandler) handler() slog.Handler {
	if h.next == nil {
		return slog.Default().Handler()
	}
	return h.next
}

func (batchHandler) Enabled(context.Context, slog.Level) bool { return true }

//nolint:gocritic // hugeParam: slog.Handler's signature passes the record by value
func (h batchHandler) Handle(ctx context.Context, r slog.Record) error {
	r = r.Clone()
	observe.Emit(ctx, func() {
		next, detached := h.handler(), context.WithoutCancel(ctx)
		if next.Enabled(detached, r.Level) {
			_ = next.Handle(detached, r)
		}
	})
	return nil
}

// WithAttrs and WithGroup bind the handler they derive from at their call:
// ssrf calls neither.
func (h batchHandler) WithAttrs(as []slog.Attr) slog.Handler {
	return batchHandler{next: h.handler().WithAttrs(as)}
}

func (h batchHandler) WithGroup(name string) slog.Handler {
	return batchHandler{next: h.handler().WithGroup(name)}
}

// boundDials refuses a third dial for one attempt. A dial with no count on its
// context is not one of this library's attempts and passes.
func boundDials(dial func(context.Context, string, string) (net.Conn, error)) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		if n, ok := ctx.Value(dialsKey{}).(*atomic.Int32); ok && n.Add(1) > 2 {
			return nil, errThirdDial
		}
		return dial(ctx, network, addr)
	}
}
