package forgeapi

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// ErrorKind is the class of a mapped failure: what a caller can do about it.
type ErrorKind int

// String returns the member's spelling, which is what a log line carries:
// "unknown", "unauthorized", "forbidden", "not_found", "not_mergeable",
// "conflict", "rate_limited", "deferred", "transient", "upstream", "moved" or
// "unsupported".
func (k ErrorKind) String() string { return codes.Kind(k).String() }

var _ fmt.Stringer = ErrorKind(0)

// DiagIDLength is the rendered length of [Error.DiagID]: 13 base32 characters,
// because base32 carries 5 bits per character and 64 random bits need 13.
const DiagIDLength = 13

// Error is one failure, mapped by family, operation, status and selected
// headers, never by status alone, which is why Code exists beside Kind.
// Every operation answers nil, a *Error, or context.Canceled or
// context.DeadlineExceeded unchanged where its context ended, the library's
// own per-operation deadline included, except after a write was sent: that is
// [CodeOutcomeUnknown] with the context's error in [Error.Refusal], the only
// error it wraps, never a dependency's. Recover it with errors.As on a *Error
// and branch on Code and Kind, never on Message.
type Error struct {
	// Op is the operation that failed, spelled as the method that names it,
	// such as "Whoami" or "ListRepos", and "Open" for detection's reads and a
	// pinned family's witness. The set is closed because [Counters.Retried]
	// and [Counters.Deferred] take it as a label. It is empty where the
	// library refused before any operation began, the local refusals, except
	// for [CodeCapabilityUnsupported], whose operation began, and on a
	// [ListAll] walk's own refusals.
	Op string
	// Code is the machine-readable cause, one of the Code* constants, which a
	// consumer branches on. Code is empty where no code says more than Kind.
	// A hold this library made carries [CodeReserveHeld] or
	// [CodePollIntervalHeld] and [KindDeferred]: read a local hold from those,
	// never from Status or an empty Code. [Codes] lists only the nonempty codes.
	Code string
	// Family is the family that answered, or [FamilyUnknown] where nothing
	// answered or no family was in hand, [ValidateCursor]'s refusals among them.
	// [CodeCapabilityUnsupported] sends nothing and still carries the family
	// detection identified.
	Family Family
	// Status is the real HTTP status of the answer the failure reports, a
	// source's own request to the forge included, and zero exactly where it
	// reports none. A credential source's repeat of a refusal it holds reports
	// that refusal's answer again. A document error arriving at HTTP 200 keeps
	// the 200.
	Status int
	// Source reports that the credential source answered this failure and the
	// operation was not sent. A source's own hold before any refusal has Status
	// zero. A call inside the hold of a refusal the source gave answers that
	// refusal whole, its Status and figures included, under its own Op and
	// RetryAfter. A forge's refusal of the token an attempt presented is the
	// only [KindUnauthorized] with Source false.
	Source bool
	// Anonymous reports that the client that built this error was opened with
	// [Connection.Anonymous]: it sends no credential, and its limits are the
	// instance's anonymous ones. It is false on an error of a client that sends
	// a credential, and on an error no client built: [ValidateCursor]'s
	// refusals, [ListAll]'s own, creds' standalone exchanges and [Open]'s
	// refusals of its arguments. Open's detection and witness reads are a
	// client's.
	Anonymous bool
	// Kind is the class of failure.
	Kind ErrorKind
	// Retryable reports whether another attempt may succeed, not that this
	// library made one: a transport failure other than a TLS or
	// address-policy refusal, a throttle, a deferral, a merge refused while
	// the forge is still working out whether it can merge or while another
	// merge is pending, a merge ticket not yet visible, a list that changed
	// under its walk, and a 408, 429 or 5xx status other than 501, 505, 506,
	// 508, 510 and 511, whose answer repeats.
	// A credential source's refusal that ended its credential is never
	// retryable, whatever its status. Whether to try again, and when, is the
	// caller's decision.
	Retryable bool
	// Message is this library's words for the failure, on one line and
	// bounded. A refusal the forge answered is worded by its Kind, never in
	// the forge's own text, which can name the request it refused; where the
	// library quotes what an answer stated (a version it read), every secret
	// the exchange carried (the request's credential, the connection's own
	// header values, its proxy password) is redacted. Branch on Code and Kind,
	// never on it.
	Message string
	// RetryAfter is the wait upstream asked for, zero when it named none. On a
	// hold that passes, a deferral's or a credential source's, it is the time
	// the hold has left.
	RetryAfter time.Duration
	// Pool is the rate-limit pool the failing answer names, always one of the
	// product's own pool names ([Client.PoolOf]'s): GitHub's
	// X-RateLimit-Resource or GitLab's RateLimit-Name where it is one, the
	// Gitea family's [PoolService] where the answer states a figure, empty
	// where the answer names none or a name the library does not list. A secondary
	// limit names its pool too; that it holds every pool is [Error.Secondary]'s
	// to say. The governor's deferral names the pool it held the read against.
	Pool string
	// Remaining is the remaining figure of the failing answer's own budget
	// signal, read as [BudgetState.Remaining] is, on every error carrying a
	// Status, an OAuth endpoint's included: [BudgetRemainingUnknown] where the
	// answer carries none. The governor's deferral carries the held pool's. On
	// a credential source's repeat of a refusal it holds, Remaining and Reset
	// are the held answer's, as they stood when it came: pace requests from
	// [Client.BudgetState], not from a repeated error. On any other error it is
	// zero and states nothing.
	Remaining int
	// Reset is when the budget window the failing answer reports renews, as
	// that answer's own reset states it (GitHub's X-RateLimit-Reset, GitLab's
	// RateLimit-Reset, Forgejo's RateLimit t), whatever Remaining reads: the
	// zero time where the answer carries none, as Gitea's never does, and where
	// no answer arrived. A deferral carries the held pool's reset, or the end
	// of the hold an answer set or of the poll interval.
	Reset time.Time
	// Secondary reports a GitHub secondary rate limit: a 403 or 429 carrying
	// Retry-After or GitHub's secondary-limit message, whatever its remaining
	// figure reads, and a document's errors-only answer at 200 carrying either
	// (https://docs.github.com/en/rest/using-the-rest-api/rate-limits-for-the-rest-api#about-secondary-rate-limits).
	// On a [CodeReserveHeld] error it reports that the hold whose end Reset
	// reads was set to that end by a secondary limit. Only the GitHub family
	// sets it.
	Secondary bool
	// DiagID is a per-failure random identifier, [DiagIDLength] characters,
	// carried in the user-visible error and in every log line for that
	// operation; never a session identifier or a lookup key, and not stable
	// across retries. A local refusal names no operation and carries none.
	DiagID string
	// Moved is the repository's move, carried on [CodeRepoRefStale] under
	// [KindMoved] and nil everywhere else. It is filled as [Page.Moved] is.
	Moved *Move
	// Capability is the capability the refused operation required, carried on
	// [CodeCapabilityUnsupported] and empty everywhere else.
	Capability ConnectionCap
	// Evidence is what detection reached that verdict on, carried on
	// [CodeCapabilityUnsupported] and zero everywhere else: the value
	// [Client.Caps] renders beside a disabled control.
	Evidence Evidence
	// Needs is what the forge says the call needs, one permission or scope
	// label each, as the forge spells it: a scope ("repo", "read:org"), a
	// GitHub permission ("pull_requests=write") or a GitLab permission whose
	// resource and action GitLab's catalog names ("Merge Request: Read"). Any
	// other text is dropped, so Needs is
	// empty where the answer names nothing a label can hold. It is carried on
	// [CodeScopeInsufficient].
	Needs []string
	// Refusal is the error [Error.Unwrap] answers: an [AttemptHook.Before]'s
	// refusal of an attempt, on [CodeAttemptRefused] or beside the previous
	// attempt's answer it refused to retry; a credential source's own
	// failure; on [CodeOutcomeUnknown], the context's error that ended the
	// call after its write was sent; on a lost revoke from creds.RevokeRecord
	// ([CodeUnreachable]), the context's error where it ended the revoke after
	// its write was sent. It is nil everywhere else. A hook's or a
	// source's error is kept for errors.Is alone, rendered as fixed text, and
	// JSON encodes none of it.
	Refusal error `json:"-"`

	// origin is errorOf's own copy of the failure it built this error from;
	// nil on an error the module did not build from the transport.
	origin *transport.Failure
}

// Error renders the operation, code, status and message. The separator after
// the operation belongs to the code, so a failure carrying none leaves no gap.
func (e *Error) Error() string {
	var b strings.Builder
	if e.Op != "" {
		b.WriteString(e.Op)
		if e.Code != "" {
			b.WriteString(": ")
		}
	}
	b.WriteString(e.Code)
	if e.Status != 0 {
		fmt.Fprintf(&b, " (status %d)", e.Status)
	}
	if e.Message != "" {
		b.WriteString(": ")
		b.WriteString(e.Message)
	}
	return b.String()
}

// Unwrap answers [Error.Refusal], so errors.Is reaches the error it holds
// and errors.As reaches the context's error on [CodeOutcomeUnknown] and on a
// lost revoke from creds.RevokeRecord.
func (e *Error) Unwrap() error { return e.Refusal }

// Describe is one sentence for a person on what went wrong with the call, as
// [httpclient.Describe] has it for every other server: what the network did, or
// what the forge's status means. It names no host and quotes nothing the forge
// sent. It is empty for a refusal of the library's own, where Code says more.
func (e *Error) Describe() string {
	if e.origin != nil && e.origin.Why != "" {
		return e.origin.Why
	}
	status := e.Status
	if status == 0 {
		return ""
	}
	switch e.Kind { // a forge can answer these with another status, a document with 200
	case KindUnauthorized:
		status = http.StatusUnauthorized
	case KindRateLimited:
		status = http.StatusTooManyRequests
	case KindForbidden:
		status = http.StatusForbidden
	case KindNotFound:
		status = http.StatusNotFound
	default:
		if status < http.StatusMultipleChoices {
			status = http.StatusBadRequest // which says that the request was refused
		}
	}
	return transport.StatusWhy(status)
}

// CauseWord is one word for a log line beside that sentence: what the network
// did, else Code, else Kind.
func (e *Error) CauseWord() string {
	if e.origin != nil && e.origin.Word != "" {
		return e.origin.Word
	}
	if e.Code == "" && e.Kind != KindUnknown {
		return e.Kind.String()
	}
	return e.Code
}

// of is e as a client of posture anonymous answers it, built again from its
// origin, so it shares nothing a caller can edit.
func (e *Error) of(anonymous bool) *Error {
	f := *e.origin
	f.Anonymous = anonymous
	var to *Repository
	if e.Moved != nil {
		to = e.Moved.To.clone()
	}
	return errorOf(&f, to)
}

// localError builds a refusal reached before any operation began: no
// operation, family, status or diagnostic id exists to report.
func localError(code, message string) *Error {
	return errorOf(transport.Local(code, message), nil)
}

var _ error = (*Error)(nil)

// Move is a repository that moved, named as far as the answer named it. With
// To nil, reconnect and relist; a consumer holding ForgeID re-finds the
// repository by it.
type Move struct {
	// ForgeID is the repository's own forge id, which a rename and a transfer
	// keep; 0 where the answer named none.
	ForgeID int64
	// To is where it now lives; nil where the credential cannot read it or
	// the answer named no repository this family addresses.
	To *Repository
}

// clone is a copy of r whose slices are its own; nil stays nil.
func (r *Repository) clone() *Repository {
	if r == nil {
		return nil
	}
	out := *r
	out.Topics = slices.Clone(r.Topics)
	out.Affordances.MergeStrategies = slices.Clone(r.Affordances.MergeStrategies)
	return &out
}
