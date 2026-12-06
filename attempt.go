package forgeapi

import (
	"context"
	"time"

	"github.com/cplieger/forgeapi/v4/internal/limits"
	"github.com/cplieger/forgeapi/v4/internal/transport"
)

// Attempt is one physical attempt a client is about to send, as
// [AttemptHook.Before] and [AttemptHook.After] receive it. It is a copy:
// nothing the hook writes to it reaches the exchange.
type Attempt struct {
	// Op is the operation's name, "ListRepos" or "Whoami".
	Op string
	// Family is the connection's forge family.
	Family Family
	// Try is 1 for an exchange's first attempt and one more for each retry
	// or 401 replay of that exchange.
	Try int
	// Seq is unique in the process; Before and After of one attempt carry
	// the same Seq, so a gate completes the reservation it made.
	Seq uint64
	// Write is true exactly on an attempt that changes forge state, never
	// from the HTTP method or the call's context.
	Write bool
}

// Answer is how one attempt ended, as [AttemptHook.After] receives it. It is
// a copy: nothing the hook writes to it reaches the caller or the read cache.
type Answer struct {
	// Limit is [ReadLimit] of this answer, its zero value where none arrived.
	Limit Limit
	// Elapsed is the time from the attempt's send to its answer or failure.
	Elapsed time.Duration
	// Status is the wire's own status, 0 where no answer arrived. A read
	// the cache serves is still the instance's 304 here.
	Status int
	// NotModified reports a 304 from the instance.
	NotModified bool
}

// AttemptHook sees every physical attempt a client sends, a retry and a 401
// replay included, beneath the retry layer and above the read cache.
type AttemptHook struct {
	// Before is called before the attempt is sent. A non-nil error refuses
	// it: it is not sent, has no After, and is never retried; the call
	// answers [CodeAttemptRefused] holding the error in [Error.Refusal].
	Before func(ctx context.Context, a Attempt) error
	// After is called exactly once for each attempt Before admitted, before
	// any retry is judged.
	After func(ctx context.Context, a Attempt, ans Answer)
}

// WithAttemptHook installs h on every attempt the client sends; a second one
// replaces the first. Either function may be nil.
//
// Default: none.
func WithAttemptHook(h AttemptHook) Option {
	return optionFunc(func(s *transport.Settings) {
		var hook transport.AttemptHook
		if h.Before != nil {
			hook.Before = func(ctx context.Context, a transport.Attempt) error { return h.Before(ctx, attemptOf(a)) }
		}
		if h.After != nil {
			hook.After = func(ctx context.Context, a transport.Attempt, ans transport.Answer) {
				h.After(ctx, attemptOf(a), answerOf(&ans))
			}
		}
		s.AttemptHook = hook
	})
}

func attemptOf(a transport.Attempt) Attempt {
	return Attempt{Op: a.Op, Family: Family(a.Family), Try: a.Try, Seq: a.Seq, Write: a.Write}
}

// answerOf is the only builder of an [Answer] from the transport's.
func answerOf(ans *transport.Answer) Answer {
	return Answer{
		Limit: Limit{
			Reset: limits.ResetAt(ans.Reading.Reset), Pool: ans.Pool.String(), RetryAfter: ans.Reading.RetryAfter,
			Remaining: ans.Reading.Remaining, Limit: ans.Reading.Limit, Limited: ans.Reading.Limited,
			Secondary: ans.Reading.Secondary,
		},
		Elapsed: ans.Elapsed, Status: ans.Status, NotModified: ans.NotModified,
	}
}
