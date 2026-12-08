package forgeapi

import (
	"fmt"

	"github.com/cplieger/forgeapi/v4/internal/transport"
)

// Cursor is an opaque forward continuation. It is the library's own encoding and
// a consumer never interprets it: it is handed back to the next call unchanged,
// and a consumer that puts it in a URL validates it as opaque rather than
// parsing it. The empty Cursor means the list is complete.
type Cursor string

// ValidateCursor refuses a [Cursor] that is not a well-formed continuation: a
// byte cap and the allowed character class of this library's own encoding,
// checked WITHOUT interpreting it. A failure is [CodeCursorInvalid] and never a
// request.
//
// It is exported for the same reason [ValidateSelector] is, and it is the half of
// [Cursor]'s contract a consumer cannot write for itself: a cursor comes back
// from a client as untrusted input on its way into an upstream request, the
// library owns the encoding, and a consumer that validated by parsing would be
// interpreting a value this type says it must not. Every list performs the
// same check on [WithAfter].
//
// The empty Cursor is valid and means the first page.
func ValidateCursor(c Cursor) error {
	if c == "" {
		return nil
	}
	if len(c) > transport.MaxPathValueBytes {
		return localError(CodeCursorInvalid, "continuation is over the byte cap")
	}
	for i := range len(c) {
		if !isCursorByte(c[i]) {
			return localError(CodeCursorInvalid, "continuation carries a byte outside this library's encoding")
		}
	}
	return nil
}

// isCursorByte reports whether one byte is in the class this library's own
// continuation encoding uses. The check is over the class alone: a cursor is
// opaque by contract, so validating it by parsing would be interpreting a value
// this type says nobody interprets.
func isCursorByte(b byte) bool {
	return cursorBytes[b]
}

var cursorBytes = byteClass("-_.=:")

// PartialReason is why a result is incomplete.
type PartialReason int

// The PartialReason members.
const (
	// PartialUnknown is the zero value: a result marked partial for a reason
	// nothing recorded, which is a defect rather than an outcome.
	PartialUnknown PartialReason = iota
	// PartialBudget means a per-operation bound, or one of the two per-interval
	// bounds the client keeps over its own rolling window, stopped the work.
	PartialBudget
	// PartialRateLimited means the instance throttled a read the call needed,
	// and the rows that read would have filled are marked. A hold the
	// library made itself is never this reason: it is [PartialReserveHeld].
	PartialRateLimited
	// PartialGraphQLPartial means a document answered with data AND errors, so
	// the data is returned beside this marker rather than silently truncated or
	// failed outright.
	PartialGraphQLPartial
	// PartialPaginationCap means a page bound was reached. On [Page.Partial] it is
	// the list's page cap and always arrives with a [Cursor]: ask for the next page.
	// On an item or a single read a collection inside it stopped short, with no
	// cursor: a list row's checks had a further page (read that pull request alone;
	// ActionState.Checks states the verdict beside it per product); a complete fold
	// on CommitChecks.Partial or a single read reached [Budget.StatusPages] (widen
	// it); or a GitLab label connection named a further page, [Partial.Fetched]
	// counting the labels held and [Partial.OmittedAtLeast] its count less them, at least one.
	PartialPaginationCap
	// PartialLabelsNotApplied means a creation made its object and the second
	// request that applies the labels the call named did not succeed, so the
	// object exists without them. It is set on the created object's own marker,
	// which arrives beside the error naming what was not done, because an error
	// alone would have the caller create a second object on the retry. Its
	// [Partial.Fetched] is zero and its [Partial.OmittedAtLeast] is the number
	// of labels the call named, since that request applies them all or none.
	// Only a product whose creation route declares no labels produces it.
	PartialLabelsNotApplied
	// PartialResultWindow means the route stopped serving rows while its own stated
	// total says more, and no continuation reaches them. It rides [Page.Partial] on
	// the page where the walk ends, the one response-level reason that arrives
	// WITHOUT a [Cursor]. [Partial.Fetched] counts the rows the whole walk answered,
	// and [Partial.OmittedAtLeast] is a lower bound on the stated rows it did not
	// answer. A consumer renders it as a list holding more rows than the route
	// serves, never as a complete one; docs/pagination.md names its lists.
	PartialResultWindow
	// PartialForbidden means the product refused part of an item to this
	// credential and answered the rest of it. It rides the item's own marker,
	// never a page's, so the list beside it is whole; the per-forge block of
	// each operation that produces it names the field. A consumer renders that
	// part as not readable with this credential, which a retry does not change.
	PartialForbidden
	// PartialSSOWithheld means GitHub left out the rows of organizations
	// whose SAML single sign-on the token is not authorized for, as its
	// X-GitHub-SSO header said on that page. The rows read and [Page.Next]
	// are kept; [Partial.Fetched] counts the page's rows and
	// [Partial.OmittedAtLeast] is zero, since the header counts
	// organizations, not rows. Authorizing the token is the remedy.
	PartialSSOWithheld
	// PartialTokenScoped means the credential reaches only part of what the
	// account belongs to, so the list cannot be whole for it: a fine-grained
	// token or an App's user token listing owners. A retry does not change it.
	PartialTokenScoped
	// PartialReserveHeld means the governor held a read inside a call that
	// already had rows, rather than spend the reserve [WithMutationReserve]
	// keeps, so nothing was sent for it and the rows it would have filled are
	// marked. [Partial.Pool] names the held pool. A whole call held answers
	// [CodeReserveHeld] instead.
	PartialReserveHeld
)

// String returns the member's wire spelling: "unknown", "budget",
// "rate_limited", "graphql_partial", "pagination_cap", "labels_not_applied",
// "result_window", "forbidden", "sso_withheld", "token_scoped" or
// "reserve_held".
func (p PartialReason) String() string {
	return nameOf([]string{nameUnknown, "budget", "rate_limited", "graphql_partial", "pagination_cap", "labels_not_applied", "result_window", "forbidden", "sso_withheld", "token_scoped", "reserve_held"}, p)
}

var _ fmt.Stringer = PartialReason(0)

// Partial describes an incomplete result. A complete result carries no Partial
// at all, which is why every field on it is meaningful only when it is present.
type Partial struct {
	// Pool is the held pool's name on [PartialReserveHeld], empty on every
	// other reason.
	Pool string
	// Reason is why the result stopped short.
	Reason PartialReason
	// Fetched is how many items were actually read. On [PartialResultWindow]
	// it counts the whole walk rather than one page.
	Fetched int
	// OmittedAtLeast is a lower bound on what was left, because upstream
	// rarely says how much remains.
	OmittedAtLeast int
}

// Page is one page of a list operation, with the continuation and the partiality
// beside the items.
//
// No list operation returns a bare slice. A caller told "there is a remainder"
// with no way to ask for it has only one recourse, which is to re-run the same
// capped call, and adding the continuation after the tag would mean a second
// method for an operation that already has one.
type Page[T any] struct { //nolint:govet // fieldalignment: the items come first because that is the reading order this type documents
	// Items are the rows read, in the order upstream returned them.
	Items []T
	// Next is the continuation, empty when the list is complete.
	Next Cursor
	// Partial is nil when the page is everything that was asked for.
	Partial *Partial
	// Moved names the repository the one this list addressed had moved to,
	// where the read followed the redirect: the rows are the new home's, and a
	// consumer re-points its stored reference to [Move.To]. It is nil on every
	// ordinary read. It is the value [Error.Moved] carries on the refusal arm.
	Moved *Move
	// Indexed reports a page served from the forge's search index, true on
	// every page of GitHub's ListMyPRs and ListMyIssues.
	// The index can lag, so an item missing here is unconfirmed until
	// ReadPR or ReadIssue reads it.
	Indexed bool
	// Total is the count of rows the forge states for the whole list, nil
	// where it states none or the list answers other rows than it counts.
	Total *int
}
