package forgeapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/relay"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// headerLink is the response header a REST page names its next page in,
// under the next relation (RFC 8288).
const headerLink = "Link"

var errLinkUnread = errors.New("link field unread")

// readNextLink is [parseNextLink] on answer, a field it cannot read refused
// answer_mismatch on op's read: such a field can neither end a walk nor
// name the page after it.
func readNextLink(ctx context.Context, core *transport.Conn, op string, answer *transport.Response) (*url.URL, error) {
	next, _, _, err := parseNextLink(answer.Header)
	if err != nil {
		return nil, core.FailQuoted(ctx, op, transport.REST(http.MethodGet), answer, CodeAnswerMismatch, codes.KindUpstream,
			transport.Own("the page's link field is not one this library reads"))
	}
	return next, nil
}

// readPageInfo is [relay.PageInfo.Next] on info, a connection's position in
// op's document answer, sent the cursors the walk has asked after; a
// position it reads no verdict from is refused answer_mismatch.
func readPageInfo(ctx context.Context, core *transport.Conn, op string, answer *transport.Response, info relay.PageInfo, sent ...string) (string, error) {
	next, ok := info.Next(sent...)
	if !ok {
		return "", core.FailQuoted(ctx, op, transport.Document(http.MethodPost), answer, CodeAnswerMismatch, codes.KindUpstream, transport.Own(relay.Unstated))
	}
	return next, nil
}

// parseNextLink reads a link field, its lines joined, as RFC 8288 section 3
// writes it: the targets of the link whose first rel lists the next relation
// and of the first unanchored one whose first rel lists last, nil where none
// does, and whether an unanchored link's first rel lists first, prev or
// last. It is [errLinkUnread] where the field breaks that grammar, a link
// carries no valid rel, two links or an anchored one name the next relation,
// or a target breaks RFC 3986's bytes or escapes or [url.Parse]; RFC 3986's
// component grammar is not checked.
func parseNextLink(header http.Header) (next, last *url.URL, paged bool, err error) {
	l := linkScanner{s: strings.Join(header.Values(headerLink), ",")}
	for {
		l.space()
		switch {
		case l.done():
			return next, last, paged, nil
		case l.take(','):
			continue
		}
		e, ok := l.link()
		if !ok || e.next && (next != nil || e.anchored) {
			return nil, nil, false, errLinkUnread
		}
		if e.next {
			next = e.target
		}
		if e.last && !e.anchored && last == nil {
			last = e.target
		}
		paged = paged || e.places && !e.anchored
	}
}

// linkToken is the one value key holds in a link's query: empty where the
// query does not parse or holds none, several or the empty one.
func linkToken(link *url.URL, key string) string {
	query, err := url.ParseQuery(link.RawQuery)
	if values := query[key]; err == nil && len(values) == 1 {
		return values[0]
	}
	return ""
}

type linkScanner struct {
	s string
	i int
}

func (l *linkScanner) done() bool { return l.i == len(l.s) }

func (l *linkScanner) peek(b byte) bool { return l.i < len(l.s) && l.s[l.i] == b }

func (l *linkScanner) take(b byte) bool {
	if !l.peek(b) {
		return false
	}
	l.i++
	return true
}

// space skips optional whitespace: spaces and tabs (RFC 9110 section 5.6.3).
func (l *linkScanner) space() {
	for l.peek(' ') || l.peek('\t') {
		l.i++
	}
}

func (l *linkScanner) target() (*url.URL, bool) {
	if !l.take('<') {
		return nil, false
	}
	start := l.i
	for l.i < len(l.s) && uriBytes[l.s[l.i]] {
		l.i++
	}
	ref := l.s[start:l.i]
	if !l.take('>') || !uriReference(ref) {
		return nil, false
	}
	u, err := url.Parse(ref)
	return u, err == nil
}

// linkEntry is one link of a link field: its target, whether it carries an
// anchor, and whether its first rel lists next, lists first, prev or last
// (places), and lists last.
type linkEntry struct {
	target                       *url.URL
	anchored, next, places, last bool
}

// link reads the link at l's position up to the comma or the end after it,
// false where it breaks the grammar or carries no valid rel.
func (l *linkScanner) link() (linkEntry, bool) {
	target, ok := l.target()
	if !ok {
		return linkEntry{}, false
	}
	rel, anchored, ok := l.params()
	l.space()
	next, places, last, valid := relates(rel)
	if !ok || !valid || (!l.done() && !l.peek(',')) {
		return linkEntry{}, false
	}
	return linkEntry{target: target, anchored: anchored, next: next, places: places, last: last}, true
}

// uriBytes are the bytes RFC 3986 lets a URI reference hold.
var uriBytes = byteClass("-._~:/?#[]@!$&'()*+,;=%")

// uriReference reports whether s holds only [uriBytes] and every "%" in it
// opens a two-hex-digit escape (RFC 3986 section 2.1).
func uriReference(s string) bool {
	for i := range len(s) {
		if !uriBytes[s[i]] {
			return false
		}
	}
	_, err := url.PathUnescape(s)
	return err == nil
}

// params reads a link's parameters, each a token with an optional token or
// quoted-string value: the first rel's value, empty where it has none or
// no rel came, and whether an anchor came.
func (l *linkScanner) params() (rel string, anchored, ok bool) {
	related := false
	for {
		l.space()
		if !l.take(';') {
			return rel, anchored, true
		}
		l.space()
		name := l.token()
		if name == "" {
			return "", false, false
		}
		l.space()
		value := ""
		if l.take('=') {
			l.space()
			if value, ok = l.value(); !ok {
				return "", false, false
			}
		}
		switch {
		case strings.EqualFold(name, "anchor"):
			anchored = true
		case strings.EqualFold(name, "rel") && !related:
			rel, related = value, true
		}
	}
}

// value is a parameter's token, or its quoted string with each quoted-pair
// decoded (RFC 9110 section 5.6.4).
func (l *linkScanner) value() (string, bool) {
	if !l.take('"') {
		v := l.token()
		return v, v != ""
	}
	var b strings.Builder
	for ; l.i < len(l.s); l.i++ {
		c := l.s[l.i]
		switch {
		case c == '"':
			l.i++
			return b.String(), true
		case c == '\\' && l.i+1 < len(l.s):
			l.i++
			c = l.s[l.i]
		case c == '\\':
			return "", false
		}
		if (c < ' ' && c != '\t') || c == 0x7f {
			return "", false
		}
		b.WriteByte(c)
	}
	return "", false
}

// token is the RFC 9110 token starting at i, empty where none does.
func (l *linkScanner) token() string {
	start := l.i
	for l.i < len(l.s) && tokenBytes[l.s[l.i]] {
		l.i++
	}
	return l.s[start:l.i]
}

var tokenBytes = byteClass("!#$%&'*+-.^_`|~")

// relates reports whether a rel value lists the next relation, whether it
// lists first, prev or last, whether it lists last, and whether it is one:
// at least one relation type, spaces between them alone, compared without
// case (RFC 8288 section 3.3).
func relates(rel string) (next, places, last, valid bool) {
	if strings.HasPrefix(rel, " ") || strings.HasSuffix(rel, " ") {
		return false, false, false, false
	}
	for relation := range strings.SplitSeq(rel, " ") {
		switch {
		case relation == "":
			continue
		case !relationType(relation):
			return false, false, false, false
		}
		next = next || strings.EqualFold(relation, "next")
		last = last || strings.EqualFold(relation, "last")
		places = places || last || strings.EqualFold(relation, "first") || strings.EqualFold(relation, "prev")
	}
	return next, places, last, rel != ""
}

var relationBytes = byteClass(".-")

// relationType reports whether s is a registered relation type, a letter
// then letters, digits, "." and "-", or an extension one, an absolute URI.
func relationType(s string) bool {
	if u, err := url.Parse(s); err == nil && u.Scheme != "" && uriReference(s) {
		return true
	}
	if s == "" || (s[0]|0x20) < 'a' || (s[0]|0x20) > 'z' {
		return false
	}
	for i := range len(s) {
		if !relationBytes[s[i]] {
			return false
		}
	}
	return true
}

// Cursor is an opaque forward continuation: the library's own encoding, which
// a consumer hands back to the next call unchanged and never parses.
//
// A cursor names a position and grants nothing: the call it resumes reads with
// the client's own credential, so a consumer that takes cursors from its own
// users holds each user to what that user may read itself, and resumes a list
// of the credential's own account, such as [Client.ListRepos] without
// [WithOwner], under that same account.
type Cursor string

// ValidateCursor refuses, with [CodeCursorInvalid] and no request, a [Cursor]
// over 4,096 bytes or holding a byte other than an ASCII letter, a digit or
// one of "-_.=:", for a cursor that comes back as untrusted input. No list
// hands out a longer one. A URL path segment carries a valid one unescaped,
// and a query string escapes its "=" and ":". The empty Cursor is valid and
// means the first page; the call it resumes checks the rest ([WithAfter]).
func ValidateCursor(c Cursor) error {
	switch {
	case len(c) > transport.MaxCursorBytes:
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
	// PartialPaginationCap means a page budget stopped the read. On
	// [Page.Partial] that is [WithListPages]: go on from [Page.Next]. On an item
	// or a single read, a collection inside it stopped at its own budget, such
	// as [WithStatusPages], with no cursor.
	PartialPaginationCap
	// PartialResultWindow means rows remain, or may remain, that no
	// continuation reaches. It arrives with no [Cursor], on the page where the
	// walk ends. Each list that answers it says when, and what its [Partial]
	// counts.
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
	// Fetched is the count of items the marker covers; the operation that
	// answers it says what it counts, such as one page's rows or a walk's.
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
	// Next is the continuation [WithAfter] takes, empty where this page names
	// none, which ends the walk. Read Partial on every page: a page can mark
	// rows left out and still carry Next.
	Next Cursor
	// Partial is the incompleteness the list detected, nil where it detected
	// none.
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
	// Total is the count of rows the list supplies for the whole list, as its
	// documentation says, nil where it supplies none.
	Total *int
	// Indexed reports a page served from the forge's search index, which can
	// lag, so an item missing here is unconfirmed until a single read
	// ([Client.ReadIssue]) reads it. The per-forge block of each list says
	// where it is true.
	Indexed bool
}
