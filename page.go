package forgeapi

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// headerLink is the response header a REST page names its next page in,
// under the next relation (RFC 8288).
const headerLink = "Link"

// nextLinkQuery is the query of the next page a response's link header
// names, and whether it names a next page at all: a field carrying the next
// relation names one, and one whose target is not a bracketed URL that
// parses (RFC 8288 section 3) answers an empty query.
func nextLinkQuery(header http.Header) (url.Values, bool) {
	for _, value := range header.Values(headerLink) {
		for field := range strings.SplitSeq(value, ",") {
			if !strings.Contains(field, `rel="next"`) {
				continue
			}
			target, _, _ := strings.Cut(field, ";")
			inner, bracketed := strings.CutPrefix(strings.TrimSpace(target), "<")
			inner, closed := strings.CutSuffix(inner, ">")
			u, err := url.Parse(inner)
			if !bracketed || !closed || err != nil {
				return url.Values{}, true
			}
			return u.Query(), true
		}
	}
	return url.Values{}, false
}

// Cursor is an opaque forward continuation. It is the library's own encoding and
// a consumer never interprets it: it is handed back to the next call unchanged,
// and a consumer that puts it in a URL validates it as opaque rather than
// parsing it. The empty Cursor means the list is complete.
//
// A cursor names a position and grants nothing: the call it resumes reads with
// the client's own credential, so a consumer that takes cursors from its own
// users holds each user to what that user may read itself.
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
	switch {
	case len(c) > transport.MaxPathValueBytes:
		return localError(CodeCursorInvalid, "continuation is over the byte cap")
	case !transport.ValidCursor(transport.Cursor(c)):
		return localError(CodeCursorInvalid, "continuation carries a byte outside this library's encoding")
	}
	return nil
}

// PartialReason is why a result is incomplete.
type PartialReason int

// The PartialReason members.
const (
	// PartialUnknown is the zero value: a result marked partial for a reason
	// nothing recorded, which is a defect rather than an outcome.
	PartialUnknown PartialReason = iota
	// PartialBudget means a per-operation bound stopped the work.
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
	// cursor.
	PartialPaginationCap
	// PartialResultWindow means the route stopped serving rows while its own stated
	// total says more, or said it cut the list without an exact total, and no
	// continuation reaches them: [Client.ListDir] on a GitHub tree the forge
	// marks truncated. It rides [Page.Partial] on the page where the walk ends,
	// the one response-level reason that arrives WITHOUT a [Cursor].
	// [Partial.Fetched] counts the rows the route served over the whole walk,
	// and [Partial.OmittedAtLeast] is a lower bound on the rows it did not
	// serve, at least 1 where the forge stated no total. A consumer renders it
	// as a list holding more rows than the route serves, never as a complete
	// one; docs/pagination.md names its lists.
	PartialResultWindow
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
	// PartialProfileHidden means GitLab answered an empty list of a user's
	// projects, which is also its answer for a user whose profile is private,
	// so the empty page is not proven empty. Listing with the credential's own
	// membership reads such a user's projects.
	PartialProfileHidden
	// PartialLabelsNotApplied means a creation made its item without some of
	// the labels it named, which every forge drops with no error where the
	// account may not set them. It rides the created item: [Partial.Fetched]
	// counts the names applied and [Partial.OmittedAtLeast] those missing.
	PartialLabelsNotApplied
	// PartialForbidden means the forge refused part of an item to this
	// credential and answered the rest, as GitHub refuses a commit's checks
	// to a fine-grained token without the Checks permission. It rides the
	// item's own marker; the operation's per-forge block names the part.
	PartialForbidden
)

// String returns the member's wire spelling: "unknown", "budget",
// "rate_limited", "graphql_partial", "pagination_cap", "result_window",
// "sso_withheld", "token_scoped", "reserve_held", "profile_hidden",
// "labels_not_applied" or "forbidden".
func (p PartialReason) String() string {
	return nameOf([]string{nameUnknown, "budget", "rate_limited", "graphql_partial", "pagination_cap", "result_window", "sso_withheld", "token_scoped", "reserve_held", "profile_hidden", "labels_not_applied", "forbidden"}, p)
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
	// it counts every row the route served over the whole walk, one the list
	// dropped or met twice included, rather than one page.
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
	// RepoForgeID is the forge id of the repository that answered a
	// repository's page ([Client.ListPRs]), taken from the answer, rows or
	// none; zero on a list spanning repositories and on a page that sent no
	// request. A caller joining the page to a repository it holds by id
	// compares the two, since a list read by path answers whatever
	// repository holds the path now.
	RepoForgeID int64
	// Total is the count of rows the forge states for the whole list, nil
	// where it states none or the list answers other rows than it counts.
	Total *int
	// Indexed reports a page served from the forge's search index, which can
	// lag, so an item missing here is unconfirmed until a single read
	// ([Client.ReadIssue]) reads it. The per-forge block of each list says
	// where it is true.
	Indexed bool
}
