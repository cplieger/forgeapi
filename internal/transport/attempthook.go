package transport

import (
	"context"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/cplieger/forgeapi/v4/internal/callmark"
	"github.com/cplieger/forgeapi/v4/internal/limits"
)

// Attempt is one physical attempt as the attempt hook is told of it. It is a
// copy: nothing the hook writes to it reaches the exchange.
type Attempt struct {
	Op     string
	Family Product
	Try    int
	Seq    uint64
	Write  bool
}

// Answer is how one attempt ended, as [AttemptHook.After] is told of it: the
// wire's own status, 0 where no answer arrived, and the answer's figures.
type Answer struct {
	Pool        Quoted
	Reading     limits.Reading
	Elapsed     time.Duration
	Status      int
	NotModified bool
}

// AttemptHook is the consumer's hook on every physical attempt. A non-nil
// error from Before refuses the attempt: it is not sent, has no After and is
// never retried. After runs once for each attempt Before admitted.
type AttemptHook struct {
	Before func(ctx context.Context, a Attempt) error
	After  func(ctx context.Context, a Attempt, ans Answer)
}

// seq numbers every attempt of the process, so Before and After of one attempt
// carry the same number and no two attempts share one.
var seq atomic.Uint64

// triesKey carries one exchange's attempt count, which [Conn.Do] opens so a
// retry and a 401 replay of the exchange number on from its first attempt.
type triesKey struct{}

func withTries(ctx context.Context) context.Context {
	return context.WithValue(ctx, triesKey{}, new(atomic.Int32))
}

func nextTry(ctx context.Context) int {
	tries, ok := ctx.Value(triesKey{}).(*atomic.Int32)
	if !ok {
		return 1
	}
	return int(tries.Add(1))
}

// hooked runs the hook around each attempt next sends. It sits beneath the
// retry layer and above the cache guard, so a 304 the cache serves is still the
// wire's 304 here; a refusal comes back as a [*refusedAttemptError].
type hooked struct {
	next http.RoundTripper
	conn *Conn
	hook AttemptHook
}

func (h hooked) RoundTrip(r *http.Request) (*http.Response, error) {
	ctx := r.Context()
	a := Attempt{
		Op: opFrom(r), Family: h.conn.family, Write: callmark.IsWrite(ctx),
		Try: nextTry(ctx), Seq: seq.Add(1),
	}
	if h.hook.Before != nil {
		if err := h.hook.Before(ctx, a); err != nil {
			return nil, &refusedAttemptError{err: err}
		}
	}
	started := time.Now()
	resp, err := h.next.RoundTrip(r)
	if err == nil {
		bodyCheckOn(ctx).validate(resp)
	}
	if h.hook.After != nil {
		ans := Answer{Elapsed: time.Since(started)}
		if err == nil {
			ans.Status, ans.NotModified = resp.StatusCode, resp.StatusCode == http.StatusNotModified
			reading, pool := limits.Read(limits.Product(h.conn.family), resp.StatusCode, resp.Header, nil)
			ans.Reading, ans.Pool = reading, h.conn.orAmbient(quoterOn(ctx)).quote(pool)
		}
		h.hook.After(ctx, a, ans)
	}
	return resp, err
}

// refusedAttemptError is the attempt hook's own error for an attempt it sent nowhere,
// which [retryCheck] never retries and [Conn.transportError] answers as
// [codes.AttemptRefused].
type refusedAttemptError struct{ err error }

func (e *refusedAttemptError) Error() string { return e.err.Error() }

func (e *refusedAttemptError) Unwrap() error { return e.err }
