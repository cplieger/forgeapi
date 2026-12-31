package forgeapi

import (
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// The budget defaults. A standalone consumer must not have to invent page caps
// and concurrency limits for forges it has not measured, so the library ships
// them and a consumer overrides what its own poller needs.
const (
	// DefaultPageBound is the page size a list asks for when no
	// [WithPageBound] is given. A family whose instance or document serves
	// fewer rows a page asks for at most that many, and its walk still reaches
	// every row.
	DefaultPageBound = 100
	// DefaultListPages is the number of pages one list operation traverses
	// before reporting [PartialPaginationCap].
	DefaultListPages = 3
	// DefaultStatusPages is the number of pages of contexts one commit
	// status folds, a bound of its own because the status routes page at the
	// forge's own size and no fold total reveals a cut.
	DefaultStatusPages = 3
	// DefaultStatusReadsPerInterval is how many folded statuses one client
	// reads per rolling interval ([Budget.StatusReadsPerInterval]).
	DefaultStatusReadsPerInterval = 20
	// DefaultMutationReserve is the budget the governor holds back from reads,
	// in the instance's own units, when no [WithMutationReserve] is given: room
	// for a burst of mutations and their reads, one per cent of GitHub's hourly
	// REST window and two and a half of gitlab.com's per-minute one.
	DefaultMutationReserve = 50
	// DefaultRetries is the per-request retry cap, an upper bound: the
	// per-phase transport bounds sum past [DefaultOperationTimeout], so only a
	// failure that fails fast reaches a retry.
	DefaultRetries = 2
	// DefaultReadConcurrency is the number of concurrent reads per instance.
	// Two, following the upstream guidance to prefer serial over concurrent.
	DefaultReadConcurrency = 2
	// DefaultMutationConcurrency is the number of concurrent mutations per
	// instance. One.
	DefaultMutationConcurrency = 1
)

// The budget's time defaults.
const (
	// DefaultOperationTimeout bounds one operation. It is applied as a context
	// deadline, which is the only bound that can interrupt an attempt already
	// in flight.
	DefaultOperationTimeout = 20 * time.Second
	// DefaultMutationInterval is the minimum gap between consecutive mutations
	// on one instance, following the upstream instruction to pause between
	// mutative requests. It is a library default rather than something a
	// standalone consumer has to discover from a secondary rate limit.
	DefaultMutationInterval = time.Second
	// DefaultStatusTimePerInterval is the rolling interval of folded-status
	// reads and the wall clock they may spend in it
	// ([Budget.StatusTimePerInterval]).
	DefaultStatusTimePerInterval = 60 * time.Second
)

// Budget is what one connection is allowed to spend. It is read and never
// filled: [DefaultBudget] publishes the shipped numbers, and each field names
// the one option that moves it, so a zero passed to that option is the literal
// zero. Its intervals are rolling ones the client keeps; the page size is the
// per-call [WithPageBound], the reserve [WithMutationReserve].
type Budget struct {
	// ListPages is the page cap per list operation. [WithListPages] sets it.
	ListPages int
	// StatusPages is the page cap on one commit status's contexts, which
	// also bounds [Client.ReadPR]'s fold. [WithStatusPages] sets it.
	StatusPages int
	// StatusReadsPerInterval is how many folded statuses one client reads
	// per rolling interval on the forges whose pull request list folds each
	// row with a request of its own, Gitea and Forgejo. A row past it is
	// marked [PartialBudget] and read first in a later interval, which the
	// [RotationCursor] carries across clients. [WithStatusReadsPerInterval]
	// sets it.
	StatusReadsPerInterval int
	// Retries is the per-request retry cap, an upper bound ([DefaultRetries]).
	// [WithRetries] sets it, and a zero there is no retries.
	Retries int
	// ReadConcurrency is the concurrent-read limit per instance.
	// [WithReadConcurrency] sets it.
	ReadConcurrency int
	// MutationConcurrency is the concurrent-mutation limit per instance.
	// [WithMutationConcurrency] sets it.
	MutationConcurrency int
	// OperationTimeout bounds one operation, applied as a context deadline.
	// [WithOperationTimeout] sets it.
	OperationTimeout time.Duration
	// StatusTimePerInterval is the wall clock those folded-status reads may
	// spend in one rolling interval, which is this long; a read that would
	// not fit what remains of it is not sent and its row is marked
	// [PartialBudget]. [WithStatusTimePerInterval] sets it.
	StatusTimePerInterval time.Duration
	// MutationInterval is the minimum gap between mutations.
	// [WithMutationInterval] sets it.
	MutationInterval time.Duration
}

// DefaultBudget returns the budget an unconfigured client resolves, every field
// at its own Default* constant: a record to read, never an input, since a
// consumer moves a number one option at a time. Each call returns a fresh value.
func DefaultBudget() Budget {
	return Budget{
		ListPages:              DefaultListPages,
		StatusPages:            DefaultStatusPages,
		StatusReadsPerInterval: DefaultStatusReadsPerInterval,
		Retries:                DefaultRetries,
		ReadConcurrency:        DefaultReadConcurrency,
		MutationConcurrency:    DefaultMutationConcurrency,
		OperationTimeout:       DefaultOperationTimeout,
		StatusTimePerInterval:  DefaultStatusTimePerInterval,
		MutationInterval:       DefaultMutationInterval,
	}
}

// Counters is how the library's own event counts reach a consumer: a struct of
// functions over this package's own types, so no metrics library appears in any
// signature. Every field is optional; a nil function is not counted. A counter
// runs on the calling goroutine with none of the library's locks held, so it may
// call the client, [Client.BudgetState] included.
type Counters struct {
	// UnknownEnumValue fires for every upstream enumeration value outside a
	// mapping table, by family and field, never the value, which is unbounded.
	// The log line beside it names the value where it has an enumeration
	// member's shape (letters, digits, "_" and "-", at most 64 bytes), else "other".
	UnknownEnumValue func(family Family, field string)
	// RateLimited fires on a throttle refusal.
	RateLimited func(family Family)
	// Retried fires per retried request.
	Retried func(family Family, op string)
	// PartialResult fires per partial result, by reason.
	PartialResult func(family Family, reason PartialReason)
	// EnvelopeError fires per document-envelope error, by upstream's own error
	// type where it has an enumeration member's shape (letters, digits, "_" and
	// "-", at most 64 bytes), "other" for any other type, and "no-type" or
	// "no-extensions" where the error names none.
	EnvelopeError func(family Family, errType string)
	// SunsetSeen fires when an instance announces that a pinned API version is
	// closing down. No pinned version has a closing date yet, so it stays
	// dormant until one does.
	SunsetSeen func(family Family)
	// AddressRefusal fires when the address policy refuses a host, by family and
	// the refusal's kind, so a refusal is counted beside the operation it failed
	// and not only in the refusing library's own log sink.
	AddressRefusal func(family Family, kind string)
	// RedirectHopCapExceeded fires when a redirect chain is refused for length,
	// which tells a redirect loop from an operation that ran out of time.
	RedirectHopCapExceeded func(family Family)
	// RedirectPortRefused fires when a hop's port is outside the connection's
	// allowlist.
	RedirectPortRefused func(family Family)
	// Deferred fires when the governor defers an attempt, a write included, at
	// the mutation reserve, a spent pool or a stated rate-limit hold, by family
	// and operation spelled as [Error.Op]. A poll-interval hold
	// ([CodePollIntervalHeld]) never fires it, nor does Gitea, which sends no
	// budget signal.
	Deferred func(family Family, op string)
	// RefreshOutcome fires once per end of a stored credential's refresh or an
	// App installation token's mint, by the state reached. It runs after the
	// source released its locks, so it may call it.
	RefreshOutcome func(family Family, state CredState)
	// HelperDecline fires for each get the git credential helper declines, by
	// reason: unowned_origin, input_invalid, path_required, ambiguous_owner,
	// reconnect_required, unavailable, no_account or store_unreadable. It names
	// no family: an unowned remote has none.
	HelperDecline func(reason string)
	// HelperErase fires for each erase git sends the credential helper for a
	// remote a record owns, by that record's family. git sends one after any
	// authentication failure; the helper writes nothing, so the record stays.
	HelperErase func(family Family)
}

// Option configures a client. Every option takes a parameter and none signals
// by presence; where two set the same thing, the last one wins. Only this
// package implements it.
type Option interface {
	applyOption(*transport.Settings)
}

// resolveOptions applies defaults and then every option in order, and is what a
// family's constructor calls on the connection and options it was handed.
func resolveOptions(conn *Connection, opts ...Option) transport.Settings {
	b := DefaultBudget()
	s := transport.Settings{
		Anonymous:       conn.Anonymous,
		Bounds:          transport.Bounds(b),
		MutationReserve: DefaultMutationReserve,
		Mutations:       true,
		ReadCacheBytes:  DefaultReadCacheBytes,
	}
	for _, o := range opts {
		if o != nil {
			o.applyOption(&s)
		}
	}
	return s
}

// WithMutations permits or refuses every write this client sends, an
// extension's included. WithMutations(false) refuses each with
// [CodeMutationsDisabled] before any request; reads are unaffected.
//
// Default: true. An embedding that never sets it holds a client that can
// write; read-only is the deliberate posture.
func WithMutations(allowed bool) Option {
	return optionFunc(func(s *transport.Settings) { s.Mutations = allowed })
}

// The budget knobs, one option each and the only door to a [Budget]: an
// option's absence is its default, so a zero passed to one is the literal zero.
// A family's constructor refuses a negative on every knob with
// [CodeBudgetInvalid], and a zero on [WithReadConcurrency] and
// [WithMutationConcurrency], since a client admitting no request runs nothing.

// WithListPages sets the list page budget; each list's documentation says how
// its pages count against it and where it stops, and [PartialPaginationCap]
// how a walk it cut goes on. Zero traverses none.
//
// Default: [DefaultListPages].
func WithListPages(n int) Option {
	return optionFunc(func(s *transport.Settings) { s.Bounds.ListPages = n })
}

// WithStatusPages sets how many pages of contexts one commit status folds
// before reporting [PartialPaginationCap]. Zero traverses none.
//
// Default: [DefaultStatusPages].
func WithStatusPages(n int) Option {
	return optionFunc(func(s *transport.Settings) { s.Bounds.StatusPages = n })
}

// WithStatusReadsPerInterval sets [Budget.StatusReadsPerInterval].
// Zero issues none, which marks every such row [PartialBudget]. The rotation is
// fair within one list: a caller sweeping several repositories' lists gives
// the first ones the reads.
//
// Default: [DefaultStatusReadsPerInterval].
func WithStatusReadsPerInterval(n int) Option {
	return optionFunc(func(s *transport.Settings) { s.Bounds.StatusReadsPerInterval = n })
}

// WithStatusTimePerInterval sets [Budget.StatusTimePerInterval].
// Zero allows none.
//
// Default: [DefaultStatusTimePerInterval].
func WithStatusTimePerInterval(d time.Duration) Option {
	return optionFunc(func(s *transport.Settings) { s.Bounds.StatusTimePerInterval = d })
}

// WithRotationCursor hands this client the [RotationCursor] a previous one
// reported in [BudgetState.RotationCursor], so its folds resume where that
// one stopped. A malformed one, checked as [ValidateCursor] checks a page
// cursor, is refused [CodeCursorInvalid] when the client is opened.
//
// Default: the empty cursor, a first run.
func WithRotationCursor(c RotationCursor) Option {
	return optionFunc(func(s *transport.Settings) { s.RotationCursor = string(c) })
}

// WithRetries sets the per-request retry cap. Zero means no retries, one
// attempt. A published price counts each request once; every attempt is sent,
// so a retried request adds up to n to the call's [BudgetState.LastCost].
//
// Default: [DefaultRetries].
func WithRetries(n int) Option {
	return optionFunc(func(s *transport.Settings) { s.Bounds.Retries = n })
}

// WithReadConcurrency sets the concurrent-read limit per instance. Zero admits
// no read at all, so it is REFUSED by a family's constructor with
// [CodeBudgetInvalid].
//
// Default: [DefaultReadConcurrency].
func WithReadConcurrency(n int) Option {
	return optionFunc(func(s *transport.Settings) { s.Bounds.ReadConcurrency = n })
}

// WithMutationConcurrency sets the concurrent-mutation limit per instance. Zero
// admits no mutation at all, so it is REFUSED by a family's constructor with
// [CodeBudgetInvalid]; a read-only client is [WithMutations](false).
//
// Default: [DefaultMutationConcurrency].
func WithMutationConcurrency(n int) Option {
	return optionFunc(func(s *transport.Settings) { s.Bounds.MutationConcurrency = n })
}

// WithOperationTimeout bounds one operation. It is applied as a context
// deadline, which is the only bound that can interrupt an attempt already in
// flight. Zero is a deadline that has already passed. A bound at or under 13 s
// leaves no room for a retry on a new connection after a silent one.
//
// Default: [DefaultOperationTimeout].
func WithOperationTimeout(d time.Duration) Option {
	return optionFunc(func(s *transport.Settings) { s.Bounds.OperationTimeout = d })
}

// WithMutationInterval sets the minimum gap between consecutive mutations on one
// instance. Zero leaves no gap, the burst a secondary rate limit answers.
//
// Default: [DefaultMutationInterval].
func WithMutationInterval(d time.Duration) Option {
	return optionFunc(func(s *transport.Settings) { s.Bounds.MutationInterval = d })
}

// WithMutationReserve sets the budget kept for a person's action: while a pool an attempt draws on reports
// n or less, in the instance's units, a read, and a write outside [PersonAction], is deferred
// ([CodeReserveHeld], or [PartialReserveHeld] on rows its call has) and counted by [Counters.Deferred];
// under PersonAction a write, its counted preflights and the action's bounded reads pass the reserve.
// An attempt is held against its operation's last-answered pool, and on GitLab the API throttle too; a
// pool whose limit is under 2n keeps half its limit, rounded down, instead, and Gitea reports none. Zero keeps no reserve, and
// neither does any accepted n on a [Connection.Anonymous] connection. A negative n is refused [CodeBudgetInvalid].
// Default: [DefaultMutationReserve].
func WithMutationReserve(n int) Option {
	return optionFunc(func(s *transport.Settings) { s.MutationReserve = n })
}

// WithReadCache bounds the bytes this connection's read cache holds, evicting the
// least recently used entry first. A held answer is served only where the instance
// answers the read's validator with a not-modified status. Zero holds nothing and
// sends every read unconditionally. A negative maxBytes is refused by a family's
// constructor with [CodeBudgetInvalid].
//
// Default: [DefaultReadCacheBytes].
func WithReadCache(maxBytes int64) Option {
	return optionFunc(func(s *transport.Settings) { s.ReadCacheBytes = maxBytes })
}

// WithWireTransport replaces the wire under this client's own HTTP stack, as a
// test does to answer without a network. The replacement owns every setting of
// that wire, which docs/connecting.md lists, the dial-time address and port
// checks among them; the redirect policy still applies. The call's deadline
// reaches it only through the request's context, which it must honour. An error
// of it means that the request may have left, unless the wire is an
// [*http.Transport] or sends everything, with the request's context, through
// one inside httpclient.WitnessSend (github.com/cplieger/go/httpclient/v2).
// [Client.Close] leaves its pool open; docs/read-cache.md says what is cached.
//
// Default: none: the library builds its own transport, never http.DefaultClient.
func WithWireTransport(rt http.RoundTripper) Option {
	return optionFunc(func(s *transport.Settings) { s.WireTransport = rt })
}

// WithLogger routes the library's own lines, the transport's address and port
// refusals included.
//
// Default: slog.Default.
func WithLogger(l *slog.Logger) Option {
	return optionFunc(func(s *transport.Settings) { s.Logger = l })
}

// WithCounters installs the counter seam. See [Counters].
//
// Default: no counters, so every event is logged and none is counted.
func WithCounters(c Counters) Option {
	return optionFunc(func(s *transport.Settings) { s.Counters = c.transport() })
}

// WithPrivateAddresses lets this connection reach a forge at a private-range
// address or a single-label host, the ordinary case for a self-hosted forge,
// for this library's own requests only; every redirect hop is still checked.
//
// Default: false. Each private forge is one deliberate statement, so content
// driving an agent cannot open one unasked; a [Connection.Proxy] is the
// caller's own and is dialled as given.
func WithPrivateAddresses(allowed bool) Option {
	return optionFunc(func(s *transport.Settings) { s.PrivateAddresses = allowed })
}

// WithPlaintextHTTP permits this connection to speak http rather than https.
// The token and every request then travel in cleartext on that network, a
// consequence the consumer names to the user. A redirect from https down to
// http stays refused whatever this is set to.
//
// Default: false.
func WithPlaintextHTTP(allowed bool) Option {
	return optionFunc(func(s *transport.Settings) { s.PlaintextHTTP = allowed })
}

// WithProxy sends a connection that names no [Connection.Proxy] of its own through the proxy
// that fn answers for the scheme and host of each server, or direct where it answers nil. It
// is the way out of the machine and no property of the connection: a stored credential is not
// bound to it, so another proxy or another login asks nobody to sign in again. fn has the form
// of httpclient.ProxyFunc (github.com/cplieger/go/httpclient/v2), which makes it of the app's
// HTTPS_PROXY, HTTP_PROXY and NO_PROXY: this library reads no environment. fn depends on the
// address alone.
//
// Over https the proxy learns the server's name and nothing else. A server over plain http is
// refused with [CodeConnectionInvalid] where fn answers a proxy for it, since that one would
// read the token. The addresses are checked as without a proxy, and an https proxy is verified
// against the system's certificates.
//
// Default: none, so every server is reached direct.
func WithProxy(fn func(*http.Request) (*url.URL, error)) Option {
	return optionFunc(func(s *transport.Settings) { s.Proxy = fn })
}

// ListOption configures one list call. Like [Option] it cannot be implemented
// outside this package, and last one wins.
type ListOption interface {
	applyListOption(*transport.ListSettings)
}

// resolveList applies defaults, then every list option in order, and refuses
// rather than clamps, with a [*Error]: [CodePageBoundInvalid] for a page bound
// not positive, [CodeListOwnerInvalid] for an owner outside [WithOwner]'s form,
// [CodeRequestInvalid] for a visibility, run state or label name outside its
// option's and for [WithPath], which only [Client.ListCommits] takes
// ([resolveHistory]), [CodeListStateInvalid] for a state outside [WithState]'s,
// [CodeListSinceInvalid] for a zero [WithSince] and [CodeCursorInvalid] for a
// malformed cursor. The family method refuses a filter its list cannot take.
func resolveList(opts ...ListOption) (transport.ListSettings, error) {
	s, err := resolveListing(opts)
	if err == nil && s.PathSet {
		return transport.ListSettings{}, localError(CodeRequestInvalid, "only ListCommits takes WithPath")
	}
	return s, err
}

// resolveHistory resolves [Client.ListCommits]'s options as [resolveList]
// does, but takes [WithPath], refused [CodeRequestInvalid] outside the form
// [Client.ReadFile] takes; every other filter is refused ([fixedListing]).
func resolveHistory(opts []ListOption) (transport.ListSettings, error) {
	s, err := resolveListing(opts)
	if err != nil {
		return transport.ListSettings{}, err
	}
	if s.PathSet {
		if fe := transport.CheckFilePath(s.Path); fe != nil {
			return transport.ListSettings{}, fe
		}
	}
	if err := fixedListing(&s, "ListCommits"); err != nil {
		return transport.ListSettings{}, err
	}
	return s, nil
}

// resolveListing is [resolveList] with no judgement of [WithPath].
func resolveListing(opts []ListOption) (transport.ListSettings, error) {
	s := transport.ListSettings{PageBound: DefaultPageBound}
	for _, o := range opts {
		if o != nil {
			o.applyListOption(&s)
		}
	}
	switch {
	case s.PageBound <= 0:
		return transport.ListSettings{}, localError(CodePageBoundInvalid, "page bound is not positive")
	case s.OwnerSet && !ownerInForm(s.Owner):
		return transport.ListSettings{}, localError(CodeListOwnerInvalid, "owner is outside the shared form")
	case s.VisibilitySet && (s.Visibility < transport.VisibilityPrivate || s.Visibility > transport.VisibilityInternal):
		return transport.ListSettings{}, localError(CodeRequestInvalid, "visibility is none of private, public and internal")
	}
	if err := checkRunFilters(&s); err != nil {
		return transport.ListSettings{}, err
	}
	if err := checkItemFilters(&s); err != nil {
		return transport.ListSettings{}, err
	}
	if err := ValidateCursor(Cursor(s.After)); err != nil {
		return transport.ListSettings{}, err
	}
	return s, nil
}

// ValidateOwner refuses, without a request, an owner the family's lists would refuse
// under [WithOwner], with [CodeListOwnerInvalid], the code the list answers, so a
// stored owner can be refused when it is stored. The shared form is one or more
// segments of ASCII letters, digits, '-', '_' and '.', joined by '/', none empty, "."
// or "..", at most 255 bytes. Only GitLab takes a path, a group's full path, and
// [FamilyUnknown] takes the single-name rule, as [ValidateSelector] gives it the
// single-separator one.
func ValidateOwner(family Family, owner string) error {
	if !ownerInForm(owner) {
		return localError(CodeListOwnerInvalid, "owner is outside the shared form")
	}
	if family != FamilyGitLab && strings.Contains(owner, "/") {
		return localError(CodeListOwnerInvalid, "an owner on this family is one user or organization name, never a path")
	}
	return nil
}

// maxOwnerBytes bounds an owner as the shared form states it, separators
// included.
const maxOwnerBytes = 255

// ownerInForm reports whether an owner is in the shared form: one or more
// segments of ASCII letters, digits, '-', '_' and '.', joined by '/', no segment
// empty, "." or "..", and at most maxOwnerBytes in all.
func ownerInForm(owner string) bool {
	if owner == "" || len(owner) > maxOwnerBytes {
		return false
	}
	for segment := range strings.SplitSeq(owner, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return false
		}
		for _, b := range []byte(segment) {
			if !ownerByte(b) {
				return false
			}
		}
	}
	return true
}

// ownerByte is the byte class an owner segment is made of.
func ownerByte(b byte) bool {
	return ownerBytes[b]
}

var ownerBytes = byteClass("-_.")

// WithPageBound asks for n items per page. Where a list records the bound in
// its continuation, as its documentation says, a resume under another bound
// is refused with [CodeCursorInvalid].
//
// Default: [DefaultPageBound]. A zero or negative n is refused with
// [CodePageBoundInvalid] before any request.
func WithPageBound(n int) ListOption {
	return listOptionFunc(func(s *transport.ListSettings) { s.PageBound = n })
}

// WithAfter resumes a list from the [Page.Next] an earlier page of the same
// call answered: the same method, arguments and filters, on a client for the
// same API base. Once its other options pass, a list refuses with
// [CodeCursorInvalid] a cursor [ValidateCursor] refuses or, paged, one of
// another call ([WithPageBound] says where the bound must match), and a list
// answered as one page any other nonempty one, with the code it documents.
//
// Default: the first page, which the empty Cursor also names.
func WithAfter(c Cursor) ListOption {
	return listOptionFunc(func(s *transport.ListSettings) { s.After = transport.Cursor(c) })
}

// WithOwner scopes [Client.ListRepos] to one owner's repositories, and
// [Client.ListMyPRs] and [Client.ListMyIssues] to every open pull request or
// issue in them: a login, or on GitLab a group's full path. An unresolved owner answers [CodeOwnerUnresolved], or an
// empty page where the per-forge block says so; one outside [ValidateOwner]'s
// form is [CodeListOwnerInvalid] before any request, and [Client.ListOwners]
// refuses the option [CodeRequestInvalid].
//
// Default: the credential's own reach, and the items its account opened.
func WithOwner(owner string) ListOption {
	return listOptionFunc(func(ls *transport.ListSettings) {
		ls.Owner = owner
		ls.OwnerSet = true
	})
}

// WithVisibility holds [Client.ListRepos] to the rows whose
// [Repository.Visibility] is v, a known member. Rows the forge cannot filter
// to v are dropped after the read, so a page can hold fewer rows than its
// bound, none included, with a [Page.Next] and no [Page.Total]. Any other v,
// or the option on another list, is refused with [CodeRequestInvalid] before
// any request, and a continuation of another filter with [CodeCursorInvalid].
//
// Default: every visibility.
func WithVisibility(v Visibility) ListOption {
	return listOptionFunc(func(ls *transport.ListSettings) {
		ls.Visibility = transport.Visibility(v)
		ls.VisibilitySet = true
	})
}

// WithPath holds [Client.ListCommits] to the commits that changed path, a
// file or a directory, whether or not the listed ref's own tree still holds
// it, in the form [Client.ReadFile] takes. A path outside that form, the
// empty one included, is refused with [CodeRequestInvalid] before any
// request, as is the option on another list; a continuation names its path,
// and a call with another refuses it with [CodeCursorInvalid].
//
// Default: every commit the ref reaches.
func WithPath(path string) ListOption {
	return listOptionFunc(func(ls *transport.ListSettings) {
		ls.Path, ls.PathSet = path, true
	})
}
