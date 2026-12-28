// Package codes declares every error code and kind once, importing nothing of
// the module. The root's Code* constants, Codes and ErrorKind members are
// generated from this file by internal/gen, so the transport and the root
// answer the same values.
package codes

// Kind is the class of a mapped failure. Its members are the root ErrorKind's,
// in the same order.
type Kind int

// The Kind members, each the twin of the root ErrorKind member of its name.
const (
	// KindUnknown is the zero value, never a mapping outcome: an unmapped
	// combination is KindUpstream.
	KindUnknown Kind = iota
	// KindUnauthorized is a dead credential. A probe separates it from
	// KindTransient, which is a dead network.
	KindUnauthorized
	// KindForbidden is a live credential without the permission, or an
	// instance refusing the operation outright.
	KindForbidden
	// KindNotFound is a resource this credential cannot see, which is what one
	// product answers instead of KindForbidden by design.
	KindNotFound
	// KindNotMergeable is a refusal to merge; Retryable says whether the
	// forge's own pending work can clear it.
	KindNotMergeable
	// KindConflict is optimistic concurrency on two families and a content
	// conflict on the third, which is why Code exists beside Kind.
	KindConflict
	// KindRateLimited is a throttle an instance answered, failed fast rather
	// than retried; RetryAfter carries the wait where upstream stated one.
	KindRateLimited
	// KindDeferred is a request this library's governor chose not to send,
	// at status zero: no instance answered or refused it. RetryAfter is when
	// the hold ends, and when to try again is the caller's own schedule.
	KindDeferred
	// KindTransient is a transport-level failure worth retrying.
	KindTransient
	// KindUpstream is a failure whose family, operation, status and headers
	// are not in the mapping table, never guessed into another kind.
	KindUpstream
	// KindMoved is a repository that moved: the call was addressed to its old
	// home, and Error.Moved names the new one where the answer did.
	KindMoved
	// KindUnsupported is a product, plan, version or feature that does not
	// serve the call; no retry and no other credential changes it.
	KindUnsupported
)

// kindNames holds each Kind member's spelling at the member's value.
var kindNames = [...]string{
	"unknown", "unauthorized", "forbidden", "not_found", "not_mergeable",
	"conflict", "rate_limited", "deferred", "transient", "upstream", "moved",
	"unsupported",
}

// String returns the member's spelling, which is what a log line carries:
// "unknown", "unauthorized", "forbidden", "not_found", "not_mergeable",
// "conflict", "rate_limited", "deferred", "transient", "upstream", "moved" or
// "unsupported". A value no member holds is "unknown".
func (k Kind) String() string {
	if !k.Known() {
		return kindNames[0]
	}
	return kindNames[k]
}

// Known reports whether k is one of the declared members.
func (k Kind) Known() bool { return k >= 0 && int(k) < len(kindNames) }

// The machine-readable codes. A code is issued where something proves it and
// never where it would be inferred: two conditions a status cannot separate get
// the wider code, not a guess.
//
// Every refusal a consumer must branch on carries a code declared in this
// block, so no driver or extension mints its own, and its wire spelling is the
// constant's string. api/forgeapi.txt lists every constant and fails the
// build on any movement: a spelling is added, never changed or removed.
const (
	// RepoRefInvalid is a decoded repository selector that failed
	// validation. It is answered before any request.
	RepoRefInvalid = "repo_ref_invalid"
	// RepoRefStale is a repository that moved, detected from the redirect
	// so a stale identifier never keeps working silently. It rides KindMoved,
	// never KindNotFound. [Error.Moved] carries the repository's forge id and
	// its new home where the answer named them; with neither, reconnect and
	// relist rather than re-point.
	RepoRefStale = "repo_ref_stale"
	// RepoOrPRNotVisible is the union answer where the status cannot tell a
	// stale identifier, an invisible repository and a missing pull request apart.
	RepoOrPRNotVisible = "repo_or_pr_not_visible"
	// PRNotFound is a pull request missing from a repository that exists,
	// answered only where the answer separates the two. Kind is
	// [KindNotFound].
	PRNotFound = "pr_not_found"
	// OwnerUnresolved is an owner the instance does not resolve for this
	// credential, named to [Client.ResolveOwner] or to a list scoped by
	// [WithOwner]: absent, invisible, or of a kind with no owner route. A
	// product that cannot tell no such owner from nothing open answers a list
	// an empty page, as its per-forge block says.
	OwnerUnresolved = "owner_unresolved"
	// AnswerMismatch is an answer that names another resource than the
	// request selected, or none: an owner whose path or kind is not the one
	// asked for; or a file's address outside the host the forge keeps its
	// files on. Kind is [KindUpstream] and it is never retryable.
	AnswerMismatch = "answer_mismatch"
	// NotMergeable is a refusal whose cause upstream did not name.
	NotMergeable = "not_mergeable"
	// Validation is a request upstream rejected as invalid, or a response
	// body this library could not decode, or a label name a write could not
	// resolve on a read that answered the whole label list. Kind and Status
	// say which end the shape came from.
	Validation = "validation"
	// LabelPageTruncated is that unresolved label name where the label page
	// read, at the most rows the instance serves on one page, came back full,
	// so the name may exist past it. The message names the page size.
	LabelPageTruncated = "label_page_truncated"
	// BranchCannotMerge is one product's refusal naming the branch rather
	// than the request.
	BranchCannotMerge = "branch_cannot_merge"
	// RepoArchived is a mutation against an archived repository: permanent
	// until an operator unarchives it, so never retried or reported as a conflict.
	// GitHub answers it with its read-only message and Gitea and Forgejo with
	// 423; GitLab's 403 names no cause, so there it is the plain forbidden.
	RepoArchived = "repo_archived"
	// ScopeInsufficient is a credential the instance authenticated and refused
	// for a permission or scope the operation needs. It rides [KindForbidden],
	// and its remedy is the credential's permission set, never a role or a
	// reconnect. It is issued only where the product names the cause in a
	// machine-readable form: GitLab's insufficient_scope member, GitHub's
	// permission refusal beside X-Accepted-GitHub-Permissions, or
	// X-Accepted-OAuth-Scopes naming no scope X-OAuth-Scopes holds. [Error.Needs]
	// carries those labels, and [Error.Message] this library's words and them.
	ScopeInsufficient = "scope_insufficient"
	// APIVersionRetired is a pinned REST API version the instance does not
	// serve, retired or not yet present. The remedy is a release of this library
	// pinning a version the instance serves.
	APIVersionRetired = "api_version_retired"
	// MutationsDisabled is a write refused, before any request, by a client
	// built with mutations off.
	MutationsDisabled = "mutations_disabled"
	// RedirectHopCap is a redirect chain longer than the hop cap, so a
	// loop reads apart from an operation that ran out of time.
	RedirectHopCap = "redirect_hop_cap"
	// RedirectPortRefused is a redirect hop or a dial to a port outside
	// the connection's allowlist. It is not retried.
	RedirectPortRefused = "redirect_port_refused"
	// RedirectRefused is a redirect hop its exchange may not follow, refused
	// before it is sent: off the exchange's origin and endpoint root, on a
	// read whose row follows none, carrying userinfo or a query key the row
	// does not declare, or that would drop the request's body. Kind is
	// [KindUpstream] and Status zero.
	RedirectRefused = "redirect_refused"
	// TLSRefused is a forge handshake that cannot succeed as configured: the
	// certificate did not verify, the peer does not speak TLS, or it sent a
	// fatal alert. It is not retryable; a proxy's is [CodeProxyRefused].
	TLSRefused = "tls_refused"
	// Unreachable is an instance or proxy the request could not reach, a
	// proxy that could not reach the forge or failed on its side, or a peer
	// that dropped the connection before answering a read. It is
	// retryable, and its message names the failure's class, never the host.
	Unreachable = "instance_unreachable"
	// ProxyRefused is a [Connection.Proxy] answer whose remedy is the proxy
	// setting or the proxy: credentials asked for or refused, a refused tunnel
	// (an answer other than 2xx, 407 and 5xx, or a SOCKS5 failure reply other
	// than 1, 3, 4, 5 and 6), a malformed answer, a failed TLS handshake or a
	// refused proxy URL. A proxy's 5xx or one of those SOCKS5 replies is
	// [CodeUnreachable], since a retry may pass. Kind is [KindUpstream],
	// Status zero and Retryable false, and its message never names the
	// proxy's URL, host or login.
	ProxyRefused = "proxy_refused"
	// ResponseTooLarge is an answer whose body passed this library's bound
	// for it. It carries the status the instance answered with.
	ResponseTooLarge = "response_too_large"
	// OutcomeUnknown is a write the forge may have acted on: it was sent and
	// no answer arrived, its call ended after the send or while its answer
	// was read, or its answer's status can follow an executed write and its
	// body was cut short, over its bound or undecodable. Kind is
	// [KindTransient] and Retryable false: the library never sends it again,
	// so read the object before resending. Status is the answer's, zero where
	// none arrived.
	OutcomeUnknown = "outcome_unknown"

	// The codes below are this library's own refusals, answered before any
	// request, in the same namespace because the contract is the same: a caller
	// branches on Code, never on Message, and names the remedy for the refusal
	// it got. [CodeCapabilityUnsupported] is here by remedy, but its remedy
	// belongs to whoever wrote the call.

	// ConnectionInvalid is a [Connection], or a credential source built for
	// one, that a client cannot serve, as the doc of the field or function at
	// fault states: a base URL, Family, CA bundle or client-certificate pair,
	// a [Connection.Proxy] (a host whose last label is a number, such as
	// 127.1, among its refusals) or its login, a [Header] entry, the
	// credential's binding or kind, neither or both of Credential and
	// Anonymous, or an anonymous connection's header, client certificate or
	// proxy login; also a redirect hop with no host or a refused scheme.
	ConnectionInvalid = "connection_invalid"
	// AnonymousRefused is an operation the forge does not serve to an
	// [Connection.Anonymous] connection, refused before any request. The
	// remedy is a credential.
	AnonymousRefused = "anonymous_refused"
	// PlaintextRefused is a plaintext http connection built without
	// [WithPlaintextHTTP], over which the token would travel in cleartext.
	PlaintextRefused = "plaintext_refused"
	// PrivateAddressRefused is a web or API base on a private-range or
	// single-label host built without [WithPrivateAddresses], or a hop or a
	// dial whose address the connection's address policy refused.
	PrivateAddressRefused = "private_address_refused"
	// BudgetInvalid is a negative value passed to one of the budget
	// options, [WithMutationReserve] and [WithReadCache] included. A zero is
	// never this refusal: each option's godoc says what its zero does.
	BudgetInvalid = "budget_invalid"
	// PageBoundInvalid is a page bound of zero or less, refused by
	// every list before any request, because one upstream answers a zero with an empty page that
	// says there is more.
	PageBoundInvalid = "page_bound_invalid"
	// ListOwnerInvalid is an owner that cannot be sent, under [WithOwner] or to
	// [Client.ResolveOwner]: an empty owner or one outside the shared form,
	// refused before any request, and an owner on a list with no owner scope,
	// or a path where the family's owner is one name, refused by the list.
	ListOwnerInvalid = "list_owner_invalid"
	// ListStateInvalid is a [WithState] filter no list takes, refused before
	// any request, or one this list has no state for, such as
	// [ListStateMerged] on [Client.ListIssues], refused by the list.
	ListStateInvalid = "list_state_invalid"
	// ListSinceInvalid is a [WithSince] bound of the zero time, refused
	// before any request, or the bound on a list of something other than
	// runs, refused by the list.
	ListSinceInvalid = "list_since_invalid"
	// ListMergeStateInvalid is a [WithMergeState] named on a list of
	// something other than pull requests, refused by the list at either
	// value before any request.
	ListMergeStateInvalid = "list_merge_state_invalid"
	// ListReviewsInvalid is a [WithReviews] named on a list of something
	// other than pull requests, refused by the list at either value before
	// any request.
	ListReviewsInvalid = "list_reviews_invalid"
	// RunUndated is a run row with no creation time on a run list held to a
	// [WithSince] bound, which cannot be held to it. Read with no bound, the
	// row answers a zero [Run.CreatedAt]. Kind is [KindUpstream].
	RunUndated = "run_undated"
	// RunNotFailed is a re-run refused before any write because the run it
	// addresses neither failed nor was cancelled, where the forge would start
	// it again whatever its result. It rides [KindConflict], and the remedy
	// is reading the run again.
	RunNotFailed = "run_not_failed"
	// RunPageTruncated is a re-run of a pull request's failed checks refused
	// before any write: no run on the pages it read, at the most rows the
	// instance serves on one, failed or was cancelled, and the last came back
	// full, so such a run may sit past it. The message names the page count
	// and size; [Client.ListRuns] and [Client.RerunFailedRun] reach a run past
	// it. Kind is [KindUpstream].
	RunPageTruncated = "run_page_truncated"
	// StaleHead is a head that moved after the caller read it: a re-run whose
	// pinned head no run carries, or whose pull request's head is no longer
	// the pin. It rides [KindConflict], and the remedy is reading the pull
	// request again.
	StaleHead = "stale_head"
	// MissingSHA is a pull request the forge answered with no head commit,
	// where the write needs one, refused before any write. Kind is
	// [KindUpstream].
	MissingSHA = "missing_sha"
	// QueueRequired is a base merge write that took no effect because a
	// merge queue or train decides the pull request's merge, found by the
	// call's read before any write or refused by the forge itself; the
	// message names the extension function that merges through it. Kind is
	// [KindNotMergeable].
	QueueRequired = "queue_required"
	// StackRequired is a base merge write on a pull request in a stack,
	// whose merge takes the open pull requests below it, refused before any
	// write; the message names the extension function that merges it. Kind
	// is [KindNotMergeable].
	StackRequired = "stack_required"
	// MergeTargetChanged is a merge whose pull request now merges into a
	// branch other than the one the caller confirmed, found by the call's
	// own read before any write. Kind is [KindConflict]; the remedy is a
	// fresh read and a new confirmation.
	MergeTargetChanged = "merge_target_changed"
	// MergePathChanged is a merge queue turned on or off for a pull request
	// since the caller read it, found by the call's own read before any
	// write, so a confirmation to join a queue never merges directly and a
	// confirmed direct merge never joins one. Kind is [KindConflict].
	MergePathChanged = "merge_path_changed"
	// MergesWithChanged is a stack whose pull requests below the one merged
	// or cancelled differ from those the caller confirmed: grown, shrunk,
	// reordered, moved to another trunk, a member pushed to, or the stack
	// appeared or gone. Kind is [KindConflict].
	MergesWithChanged = "merges_with_changed"
	// StackTooDeep is a stacked pull request whose own entry lies past what
	// one read of its stack answers, so what its merge takes with it cannot
	// be confirmed; it is merged on the forge's page. Kind is
	// [KindUnsupported].
	StackTooDeep = "stack_too_deep"
	// StackUnreadable is a stack the read answered with the pull request's
	// own entry or a member below it missing, hidden or repeated, so what its
	// merge takes with it cannot be confirmed. Kind is [KindUnsupported].
	StackUnreadable = "stack_unreadable"
	// MergePending is a merge the forge refused because another client's
	// request to merge the pull request is pending with other options; the
	// message quotes them. Kind is [KindConflict] and Retryable true.
	MergePending = "merge_pending"
	// ChecksPending is a GitLab merge refused before any write because the
	// merge request's pipeline has not passed and no auto-merge is set; the
	// remedy is merging when checks pass. Kind is [KindNotMergeable].
	ChecksPending = "checks_pending"
	// AlreadyArmed is a GitLab merge refused before any write because the
	// merge request is already set to merge when its checks pass. Kind is
	// [KindNotMergeable].
	AlreadyArmed = "already_armed"
	// MergeRefused is a merge the forge accepted and then refused when it
	// ran, a background merge's failed result; the message quotes the
	// forge's. Kind is [KindNotMergeable].
	MergeRefused = "merge_refused"
	// TicketExpired is a merge ticket whose result the forge no longer
	// holds: past its retention, on a pull request read open or closed and
	// unmerged. Kind is [KindNotFound]; the ticket has ended.
	TicketExpired = "ticket_expired"
	// TicketNotVisible is a merge ticket whose result the forge did not
	// show inside its retention, on a pull request read open or closed and
	// unmerged, so the credential may have lost sight of it. Kind is
	// [KindNotFound] and Retryable true; the caller keeps the ticket.
	TicketNotVisible = "ticket_not_visible"
	// TierRequired is a call the forge refused because the repository's
	// plan or tier does not include the feature, where its answer says so:
	// GitHub code scanning without Code Security. Kind is
	// [KindUnsupported].
	TierRequired = "tier_required"
	// FeatureOff is a call the forge refused because the repository turned
	// the feature off or never ran it, where its answer says so: GitHub code
	// scanning with no analysis. Kind is [KindUnsupported].
	FeatureOff = "feature_off"
	// SchemaRefused is a GitLab GraphQL document the instance's schema
	// refuses: an answer with no data whose every error entry carries a
	// static-validation code for a name the schema lacks, as Community
	// Edition and an instance older than the document answer; the evidence
	// quotes the entries. Kind is [KindUnsupported].
	SchemaRefused = "schema_refused"
	// RoleRequired is a credential that holds the scope the route needs on
	// an account whose role on the repository is below the route's;
	// [Error.Needs] names the forge's lowest role that suffices. Kind is
	// [KindForbidden].
	RoleRequired = "role_required"
	// AnswerAmbiguous is an answer the forge documents with several
	// meanings the library cannot tell apart; the message names them. Kind
	// is [KindNotFound].
	AnswerAmbiguous = "answer_ambiguous"
	// StrategyNotAllowed is a merge strategy outside the family's own set,
	// refused before any request. Kind is [KindUnknown].
	StrategyNotAllowed = "strategy_not_allowed"
	// StrategyRequired is a merge at [IntentDefault] on a repository whose
	// record names no one configured merge: on GitHub one allowing several
	// methods or none, on Gitea and Forgejo one whose default style is
	// unset or not allowed. It is refused after the record read and before
	// any write, the message naming what the record allows. Kind is
	// [KindNotMergeable].
	StrategyRequired = "strategy_required"
	// CursorInvalid is a cursor or ticket a call cannot take: a [Cursor]
	// [ValidateCursor] refuses or the call it is handed to does not take, a
	// malformed [RotationCursor], or a malformed or inapplicable
	// [MergeTicket].
	CursorInvalid = "cursor_invalid"
	// ListChanged is a list that changed under a [ListAll] walk: one key met
	// twice, pages stating different totals, or a count other than the
	// stated total. Kind is [KindConflict] and Retryable true: walk it again.
	ListChanged = "list_changed"
	// ListIncomplete is a [ListAll] walk that cannot answer the whole list:
	// a page partial for a reason no continuation answers, named in the
	// message, or a continuation that did not advance; or a repository read
	// whose lookup of a path's entry reached the list budget, or met a
	// listing the forge cut, before the entry; or a GitHub release write
	// whose lookup of its tag's draft on the release list did. Kind is
	// [KindRateLimited] on a rate-limited page, [KindForbidden] on a page the
	// credential reaches only in part, else [KindUpstream].
	ListIncomplete = "list_incomplete"
	// RefInvalid is a commit ref the call cannot use: one unsafe to
	// interpolate into an API path, refused by [ValidateRef] before any
	// request, which checks traversal and form, not git's grammar; or, on
	// GitHub, one its 422 says names no commit, with [KindNotFound].
	RefInvalid = "ref_invalid"
	// HeaderReserved is an extra request header on a [Connection] whose
	// name this library or net/http writes itself, the set [ReservedHeaders]
	// returns. It is refused naming the header, never dropped silently.
	HeaderReserved = "header_reserved"
	// RequestInvalid is a request refused locally for its own shape before
	// anything is sent. Kind is [KindUnknown], Status zero and Retryable
	// false: the same request is refused again.
	RequestInvalid = "request_invalid"
	// PathKindRefused is a repository read whose path, or a component of
	// it, names an entry of a kind the read does not take: a directory,
	// symlink, submodule or unknown entry where [Client.ReadFile] reads a
	// regular file, a file where a path continues or [Client.ListDir]
	// lists, and never followed. It is refused after the tree read, before
	// any byte of the entry is read. Kind is [KindUnknown], Status zero and
	// Retryable false; the message names the component by its position and
	// its kind.
	PathKindRefused = "path_kind_refused"

	// CapabilityUnsupported is an operation refused, with no request sent,
	// because detection found the instance lacks a capability it requires. Only
	// this code sets [Error.Capability] and [Error.Evidence], the verdict's Source and
	// Detail; Op, [Error.Family] and [Error.DiagID] are set and [Error.Status] is
	// zero. It is written for a developer's log: a consumer that reads
	// [Client.Caps] and [Client.GrantCaps] first never reaches it. An answer
	// saying the feature is off, as GitHub's 410 to an issue write on a
	// repository whose issues are disabled, carries it with the answer's status.
	CapabilityUnsupported = "capability_unsupported"

	// AttemptRefused is an attempt whose [AttemptHook.Before] answered an
	// error: nothing was sent for it, and it is never retried. [Error.Refusal]
	// holds the hook's error for errors.Is alone. Kind is [KindUnknown] and
	// Retryable false, since what the refusal means is the hook's to say.
	AttemptRefused = "attempt_refused"

	// ReserveHeld is an attempt held back, with nothing sent, because it
	// would leave a rate-limit pool it draws on under its [WithMutationReserve]
	// reserve, the pool has less left than it needs, the pool admits one
	// attempt at a time after a request went unanswered, or a limit an earlier
	// answer stated holds it. Kind is [KindDeferred] and Status zero;
	// [Error.Pool], [Error.Remaining] and [Error.Reset] are the held pool's,
	// [Error.RetryAfter] is the wait to Reset, and [Error.Secondary] reports
	// that a GitHub secondary limit set the end Reset reads.
	ReserveHeld = "reserve_held"

	// PollIntervalHeld is a read held back, with nothing sent, because an
	// earlier answer to the same operation on the same repository asked, in
	// X-Poll-Interval, for a wait that has not passed. Kind is
	// [KindDeferred] and Status zero; [Error.RetryAfter] is what remains
	// of the interval.
	PollIntervalHeld = "poll_interval_held"

	// FamilyUndetected is a connection whose forge family detection could
	// not establish. It carries the status where one arrived, and
	// [FamilyUnknown] always. The remedy is a corrected instance URL.
	FamilyUndetected = "family_undetected"

	// FamilyMismatch is a connection whose pinned family or known instance
	// the instance's answer does not witness: the first answer lacked the
	// family's header, or the Gitea family's witness exchange named another
	// product or none. Kind is [KindUnsupported]; the client sends nothing
	// more. The remedy is a corrected family or instance URL.
	FamilyMismatch = "family_mismatch"

	// ReconnectRequired is a credential the client cannot use again until a
	// human reconnects it; [CredReconnectRequired] is the source state it
	// surfaces as.
	ReconnectRequired = "reconnect_required"
	// SourceFailed is a credential source failing with an error the library did
	// not build. Kind is [KindTransient] and Retryable true; the source's own
	// error is never rendered, and errors.Is still reaches it.
	SourceFailed = "source_failed"
	// StoreFailed is a credential store's read, write or key list that failed
	// under a stored source or the Git credential helper. Kind is
	// [KindTransient], Retryable true and Status zero; the message is this
	// library's fixed text and [Error.DiagID] a fresh id, which the library's
	// log line for the failure carries, so the store's own error is never
	// rendered.
	StoreFailed = "store_failed"
	// CredentialChanged is a source whose credential's identity would change,
	// such as a GitHub App installed again under another installation id. Kind
	// is [KindConflict] and Retryable false. Status is that of the answer that
	// named the other identity, on every later call of the source too, which
	// answers it again with nothing sent. The remedy is a new source, which
	// code builds with no person involved.
	CredentialChanged = "credential_changed" //nolint:gosec // G101: an error code's spelling, no credential

	// The codes below are the credential package's refusals of a device grant
	// and of a GitHub App's key or grant.

	// GrantUnsupported is a device grant this library cannot run for the
	// connection, or a record creds.RevokeRecord cannot end: a family that
	// offers none, refused before any request, a verification address the
	// issuer answered off the connection's own web origin or path, which ends
	// the grant, or a forge answering that it serves no route a token ends
	// itself by.
	GrantUnsupported = "grant_unsupported"
	// GrantConsumed is a device grant polled after the poll that won it
	// answered its record, so a granted record reaches one caller only. Kind
	// is [KindConflict] and Retryable false; nothing is sent.
	GrantConsumed = "grant_consumed"
	// GrantDenied is a device grant the user declined at the verification
	// address, or one its consumer closed (Status zero). Kind is
	// [KindForbidden] and it is terminal for that grant.
	GrantDenied = "grant_denied"
	// GrantExpired is a device grant whose codes expired before the user
	// approved it, said by the issuer or past the codes' own expiry, with
	// nothing sent then. Kind is [KindUnauthorized] and it is terminal for
	// that grant.
	GrantExpired = "grant_expired"
	// AppKeyInvalid is a GitHub App key refused at construction: a missing
	// key, an issuer that is empty or holds whitespace or a non-printable
	// character, PEM that is not one RSA private key, or a key under 2048
	// bits.
	AppKeyInvalid = "app_key_invalid"
	// AppKeyTooLarge is a GitHub App key over 4096 bits, refused at
	// construction: GitHub issues 2048-bit keys, and each signature of a
	// larger one costs the process more.
	AppKeyTooLarge = "app_key_too_large"
	// AppGrantInvalid is a GitHub App source's config refused at construction:
	// an installation selector that names none, a grant naming no permission, a
	// permission name outside lowercase letters, digits and underscores or a
	// level other than read, write or admin, a repository that is not one name
	// or an id below 1, more than 500 repositories by name and id together, or
	// an enterprise selector on an Enterprise Server or beside a narrowed grant.
	// A narrowed grant for an installation a lookup answered as an enterprise
	// one is refused at the mint, nothing sent.
	AppGrantInvalid = "app_grant_invalid"

	// The codes below are readings of a not-found the base otherwise maps by
	// kind alone.

	// Gone is the object itself gone, deleted or replaced under a new id: a
	// 404 on an object whose scope the credential is shown to see, or GitHub's
	// 410 on an issue read. Kind is [KindNotFound] and Retryable false.
	Gone = "gone"
	// ScopeNotVisible is a 404 the credential's reach explains rather than
	// the object's absence: the scope it was asked under answered 404 too.
	// Kind is [KindNotFound] and Retryable false; the remedy is a credential
	// that sees the scope.
	ScopeNotVisible = "scope_not_visible"
)

// Answered is each code an extension may refuse an answer it read with, at
// the one kind the code rides on an answer; a code whose kind on an answer
// depends on where it arose is not one.
var Answered = map[string]Kind{
	OwnerUnresolved:    KindNotFound,
	RepoOrPRNotVisible: KindNotFound,
	AnswerMismatch:     KindUpstream,
	ResponseTooLarge:   KindUpstream,
	ScopeInsufficient:  KindForbidden,
	AppKeyInvalid:      KindUnknown,
	AppKeyTooLarge:     KindUnknown,
	Gone:               KindNotFound,
	ScopeNotVisible:    KindNotFound,
	// An answer that lacks what the operation reads says the instance does
	// not serve it, where no status tells that.
	CapabilityUnsupported: KindUnsupported,
	// A merge's own read or the forge's answer to its write.
	NotMergeable:       KindNotMergeable,
	StaleHead:          KindConflict,
	MergeTargetChanged: KindConflict,
	MergePathChanged:   KindConflict,
	MergesWithChanged:  KindConflict,
	StackTooDeep:       KindUnsupported,
	StackUnreadable:    KindUnsupported,
	StrategyRequired:   KindNotMergeable,
	StrategyNotAllowed: KindNotMergeable,
	OutcomeUnknown:     KindTransient,
	// A write the forge answered as refused for its values.
	Validation: KindUpstream,
	// A findings read's refusal, after the role read that tells them apart.
	TierRequired:    KindUnsupported,
	FeatureOff:      KindUnsupported,
	RoleRequired:    KindForbidden,
	AnswerAmbiguous: KindNotFound,
}
