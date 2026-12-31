package forgeapi

import (
	"cmp"
	"context"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/limits"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// Attempt is one physical attempt a client is about to send, as
// [AttemptHook.Before] and [AttemptHook.After] receive it. It is a copy:
// nothing the hook writes to it reaches the exchange.
type Attempt struct {
	// Op is the operation's name, "ListRepos" or "Whoami".
	Op string
	// Variant is the variant the call's inputs selected, the name
	// [Client.PoolOf] takes: the operation's own name where it has one,
	// "ListRepos:owner" where its inputs choose between several.
	Variant string
	// Pool is the pool this exchange is charged to: its row's for the
	// product, or the known pool an answer refined it to.
	Pool string
	// Instance is the instance's web origin and mount, as Quota.Instance.
	Instance string
	// Quota is the account this attempt spends, from the client's binding
	// when Before is called. Its Kind is QuotaPending until the client knows
	// its account.
	Quota Quota
	// Joined is, once the client's pending quota became known, that pending
	// quota, on every attempt until one Before carrying it has returned,
	// whatever it answered; zero on every other attempt. A gate keyed by
	// Quota merges what it kept for Joined into Quota, idempotently, before
	// admitting anything against Quota. While Joined is set the client calls
	// Before for one attempt at a time, and only once no Before carrying the
	// pending quota is still running.
	Joined Quota
	// Family is the connection's forge family.
	Family Family
	// Try is 1 for an exchange's first attempt and one more for each retry
	// or 401 replay of that exchange; a followed redirect hop keeps the Try
	// of the attempt answered with the redirect.
	Try int
	// Seq is unique in the process; Before and After of one attempt carry
	// the same Seq, so a gate completes the reservation it made.
	Seq uint64
	// Estimate is the units this attempt reserved in its pool before it was
	// sent: 1 for a REST request, a document's predicted points.
	Estimate int
	// Points is the secondary-point price GitHub publishes for this kind of
	// request, 1 for a read and 5 for a write, an estimate on GitHub's terms;
	// 0 on a product that publishes none.
	Points int
	// Write is true exactly on an attempt its row declares a write, never
	// from the HTTP method or the call's context: a write operation's own
	// reads and a credential source's mint are false.
	Write bool
	// Person is true on every attempt sent under [PersonAction], whatever
	// its exchange.
	Person bool
}

// Quota names the account an attempt spends, comparable so a gate can key
// its state by it. Two clients of one installation on one account share a
// Quota whatever API base form they name; two installations under sibling
// paths of one host never do.
type Quota struct {
	// Instance is the instance's web origin, scheme and host lowercased and
	// a default port dropped, followed by its web base's mount path. A
	// client of a github/githubtest fake carries a path naming that fake
	// after it.
	Instance string
	// Kind is what ID names.
	Kind QuotaKind
	// ID is the account's, the installation's or the App's numeric id; for
	// QuotaPending the client's own serial, and 0 for QuotaAnonymous.
	ID int64
}

// QuotaKind is what a [Quota]'s ID names. The zero value is QuotaPending.
type QuotaKind int

// The QuotaKind members.
const (
	// QuotaPending is a client whose account is not yet known: its attempts
	// spend an account of its own, keyed by the client's serial.
	QuotaPending = QuotaKind(transport.QuotaPending)
	// QuotaAccount is a user account.
	QuotaAccount = QuotaKind(transport.QuotaAccount)
	// QuotaInstallation is an App installation.
	QuotaInstallation = QuotaKind(transport.QuotaInstallation)
	// QuotaApp is an App acting as itself.
	QuotaApp = QuotaKind(transport.QuotaApp)
	// QuotaAnonymous is every unauthenticated client of one instance.
	QuotaAnonymous = QuotaKind(transport.QuotaAnonymous)
)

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
	// Cost is the units this answer drew from Limit.Pool, measured, never
	// an estimate: 1 for a billed REST request, 0 for one not billed, a
	// GitHub query's own rateLimit.cost. Meaningful only where CostKnown.
	Cost int
	// Dispatch is whether the request left, set before After: a gate
	// refunds a DispatchUnsent attempt and keeps a DispatchPossible one.
	Dispatch Dispatch
	// Result is how the attempt reads, set before After. It is never a
	// merge count: ResultOK says only that one exchange read as success.
	Result Result
	// NotModified reports a 304 from the instance.
	NotModified bool
	// Billed reports whether the product counts this answer against its
	// budget: a GitHub 304 to an authorized conditional read is not billed.
	// Meaningful only where CostKnown.
	Billed bool
	// CostKnown is false where the exchange does not establish its cost: a
	// GitHub mutation, which cannot select rateLimit, and an attempt no
	// answer arrived for, which GitHub may still charge.
	CostKnown bool
}

// Dispatch is whether an attempt's request left. The zero value is
// DispatchPossible, the reading that keeps an attempt counted as sent.
type Dispatch int

// The Dispatch members.
const (
	// DispatchPossible is a request written in part or whole with no
	// complete status line read: a reset, a timeout, a cancellation after
	// the write.
	DispatchPossible = Dispatch(transport.DispatchPossible)
	// DispatchUnsent is a request of which no byte was written: the context
	// ended, the dial failed, or the address policy or the proxy refused.
	DispatchUnsent = Dispatch(transport.DispatchUnsent)
	// DispatchAnswered is a request whose status line was read.
	DispatchAnswered = Dispatch(transport.DispatchAnswered)
)

// Result is the bounded reading of how an attempt ended. The zero value is
// ResultUnknown.
type Result int

// The Result members.
const (
	// ResultUnknown is an answer that can follow an executed write: a write
	// answered 5xx or with a status no row maps, answered success with a
	// body cut short or refused by the whole-body validation, or a GraphQL
	// mutation answered errors beside its data entry.
	ResultUnknown = Result(transport.ResultUnknown)
	// ResultOK is an answer the exchange reads as success: a 2xx, a 304, or
	// a status its row lists as an answer, a declared absence among them.
	ResultOK = Result(transport.ResultOK)
	// ResultError is an answer mapped to an error that proves no change.
	ResultError = Result(transport.ResultError)
	// ResultLimited is a rate-limited answer that proves the exchange did
	// not run.
	ResultLimited = Result(transport.ResultLimited)
	// ResultLost is a request that may have left with no answer read
	// ([DispatchPossible]).
	ResultLost = Result(transport.ResultLost)
	// ResultUnsent is a request that never left ([DispatchUnsent]).
	ResultUnsent = Result(transport.ResultUnsent)
)

// AttemptHook sees every physical attempt a client sends, a retry, a 401
// replay and a followed redirect hop included, beneath the retry layer and
// above the read cache. A hop the redirect policy refuses is never sent and
// has no Before.
type AttemptHook struct {
	// Before is called before the attempt is sent. A non-nil error refuses
	// it: it is not sent, has no After, and is never retried; the call
	// answers [CodeAttemptRefused], or, on a retry or a 401 replay, the
	// previous attempt's error, with [Error.Refusal] set. errors.Is reaches
	// the hook's error through Refusal; errors.As and every rendering do not.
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
			hook.Before = func(ctx context.Context, a transport.Attempt) error { return h.Before(ctx, attemptOf(&a)) }
		}
		if h.After != nil {
			hook.After = func(ctx context.Context, a transport.Attempt, ans transport.Answered) {
				h.After(ctx, attemptOf(&a), answerOf(&a, &ans))
			}
		}
		s.AttemptHook = hook
	})
}

func attemptOf(a *transport.Attempt) Attempt {
	return Attempt{
		Op: a.Op, Variant: a.Variant, Pool: a.Pool, Family: Family(a.Family), Instance: a.Instance,
		Quota: quotaOf(a.Quota), Joined: quotaOf(a.Joined), Try: a.Try, Seq: a.Seq, Estimate: a.Estimate, Points: a.Points, Write: a.Write,
		Person: a.Person,
	}
}

func quotaOf(q transport.Quota) Quota {
	return Quota{Instance: q.Instance, Kind: QuotaKind(q.Kind), ID: q.ID}
}

// answerOf is the only builder of an [Answer] from the transport's.
func answerOf(a *transport.Attempt, ans *transport.Answered) Answer {
	var per time.Duration
	if ans.Reading.Limit > 0 {
		per = perOf(Family(a.Family), cmp.Or(ans.Pool.String(), a.Pool))
	}
	return Answer{
		Limit: Limit{
			Reset: limits.ResetAt(ans.Reading.Reset), Pool: ans.Pool.String(), RetryAfter: ans.Reading.RetryAfter, PollInterval: ans.Reading.PollInterval,
			Remaining: ans.Reading.Remaining, Limit: ans.Reading.Limit, Per: per, Limited: ans.Reading.Limited,
			Secondary: ans.Reading.Secondary,
		},
		Elapsed: ans.Elapsed, Status: ans.Status, NotModified: ans.NotModified,
		Billed: ans.Billed, Cost: ans.Cost, CostKnown: ans.CostKnown,
		Dispatch: Dispatch(ans.Dispatch), Result: Result(ans.Result),
	}
}
