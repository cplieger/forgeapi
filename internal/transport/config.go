package transport

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/limits"
	"github.com/cplieger/go/core/masked"
	"github.com/cplieger/go/httpcache/v2"
)

// Config is the connection one [Conn] reaches, copied from the root's
// Connection after its own checks.
type Config struct {
	WebBaseURL    string
	APIBaseURL    string
	CABytes       []byte
	ClientCert    []byte
	ClientKey     masked.Secret
	Proxy         string
	ProxyUsername string
	ProxyPassword masked.Secret
	Headers       []Header
}

// Header is one connection header as the wire sends it.
type Header struct {
	Name  string
	Value masked.Secret
}

// Credential is where every request's token comes from. Ready false sends
// nothing: the source is refreshing or needs a reconnect.
type Credential interface {
	Token(ctx context.Context) (Acquired, error)
	Ready() bool
}

// Accounted is a [Credential] naming, before any token, the account every
// token it answers spends, a positive ID of a kind other than [QuotaPending],
// or QuotaPending for none: its client is admitted on that account from its
// first attempt, so no attempt runs Before or a mint under the account's hold.
type Accounted interface {
	Account() (kind QuotaKind, id int64)
}

// Acquired is one token with the facts its source reported of it in the same
// answer, so the facts describe the token sent.
type Acquired struct {
	Token masked.Secret
	Facts SourceFacts
}

// Discarder is a [Credential] told of a token the instance answered 401 to; true
// asks for a resend with a fresh token.
type Discarder interface {
	Discard(token masked.Secret) (retry bool)
}

// SourceFacts is what a source reports of the token it answers. A zero
// Installation or App is unknown, never a guess; WholeGrant false refuses the
// reads that need the installation's whole grant. The first token naming an
// installation, else an App, joins the client's pending quota to it.
type SourceFacts struct {
	Installation int64
	App          int64
	WholeGrant   bool
}

// SourceRefusal is a credential source's failure as the root's adapter answers
// it: Failure holds what may be rendered, Refusal what errors.Is may still reach.
// The attempt's failure built from it carries Source true and Failure's Status,
// the status of the forge's answer to the source's own request.
type SourceRefusal struct { //nolint:errname // the root and its adapter name the type by its role, a source's refusal
	Refusal error
	Failure Failure
}

func (e *SourceRefusal) Error() string { return e.Failure.Message.String() }

func (e *SourceRefusal) Unwrap() error { return e.Refusal }

// Cursor is a continuation as the transport mints it; the root's Cursor is the
// same string.
type Cursor string

// MaxCursorBytes bounds a continuation. A forge's position can carry a path
// (GitLab's tree page token holds the page's last row), so it is above the
// 3,886 bytes of that token's continuation under SHA-256 ids for a 512-byte
// directory JSON writes as it is and a 255-byte name, the usual filesystem
// limit, each byte of which JSON escapes to six; a position whose
// continuation would pass it is refused on its page ([PageCall.MintUpstream]).
// It is within what a URL carries.
const MaxCursorBytes = 4096

// ValidCursor reports whether c is empty or within [MaxCursorBytes] and
// made of the bytes this library's continuation encoding uses: ASCII letters,
// digits and "-_.=:". The check is over the class alone, since a cursor is
// opaque by contract.
func ValidCursor(c Cursor) bool {
	if len(c) > MaxCursorBytes {
		return false
	}
	for i := range len(c) {
		if !cursorBytes[c[i]] {
			return false
		}
	}
	return true
}

var cursorBytes = func() (class [256]bool) {
	for _, span := range [...][2]byte{{'a', 'z'}, {'A', 'Z'}, {'0', '9'}} {
		for b := span[0]; b <= span[1]; b++ {
			class[b] = true
		}
	}
	for _, b := range []byte("-_.=:") {
		class[b] = true
	}
	return class
}()

// Product is the family a connection serves, its members in the root's order.
type Product int

// The Product members; the zero value is no product.
const (
	_ Product = iota
	ProductGitHub
	ProductGitLab
	ProductGitea
)

// String is the spelling a continuation's digest and a log line carry, the
// root Product's.
func (f Product) String() string {
	switch f {
	case ProductGitHub:
		return "github"
	case ProductGitLab:
		return "gitlab"
	case ProductGitea:
		return "gitea"
	}
	return "unknown"
}

// Partial is the root PartialReason as [Counters.PartialResult] carries it.
type Partial int

// budgetRemainingUnknown is a pool's remaining figure where the instance reports none.
const budgetRemainingUnknown = limits.RemainingUnknown

// MaxRedirectHops caps one request's redirect chain.
const MaxRedirectHops = 5

// Counters are the library's event counts, each label quoted or library text.
// A nil function counts nothing.
type Counters struct {
	UnknownEnumValue       func(family Product, field Quoted)
	RateLimited            func(family Product)
	Retried                func(family Product, op Quoted)
	PartialResult          func(family Product, reason Partial)
	EnvelopeError          func(family Product, errType Quoted)
	SunsetSeen             func(family Product)
	AddressRefusal         func(family Product, kind Quoted)
	RedirectHopCapExceeded func(family Product)
	RedirectPortRefused    func(family Product)
	Deferred               func(family Product, op Quoted)
	// RefreshOutcome is fired by a credential source at the end of a
	// renewal, never by the transport; state is the root's CredState.
	RefreshOutcome func(family Product, state int)
	// HelperDecline and HelperErase are fired by the git credential helper,
	// never by the transport.
	HelperDecline func(reason Quoted)
	HelperErase   func(family Product)
}

// Bounds are the per-operation knobs, resolved.
type Bounds struct {
	ListPages              int
	StatusPages            int
	StatusReadsPerInterval int
	Retries                int
	ReadConcurrency        int
	MutationConcurrency    int
	OperationTimeout       time.Duration
	StatusTimePerInterval  time.Duration
	MutationInterval       time.Duration
}

// DefaultStatusTimePerInterval is the rolling fold interval's length where
// the clock allowance is zero, which admits no fold yet must still roll the
// count cap.
const DefaultStatusTimePerInterval = 60 * time.Second

// Settings is every option a client was opened with, resolved. Each root
// option writes one field.
type Settings struct {
	Logger           *slog.Logger
	Credential       Credential
	Anonymous        bool
	WireTransport    http.RoundTripper
	AttemptHook      AttemptHook
	Counters         Counters
	Bounds           Bounds
	MutationReserve  int
	RotationCursor   string
	Mutations        bool
	PrivateAddresses bool
	PlaintextHTTP    bool
	ReadCacheBytes   int64
	// Proxy is the machine's way out, for a connection that names no proxy itself.
	Proxy func(*http.Request) (*url.URL, error)
	// WireTap, where set, is told of every invocation of the wire the
	// transport built, beneath the price counter, the cache guard and the
	// attempt hook, so containment and the redirect policy still apply to
	// what it sees. Only internal/livetap sets it.
	WireTap func(WireRecord)
	// InstanceMount is a path the connection's instance identity carries
	// after the one its web base names, so that a test fake is an instance of
	// its own whatever base it names. The web base URL is unchanged. Only a
	// test fake sets it, through link.FakeInstance.
	InstanceMount string
}

// Budget is the governor's state for one connection.
type Budget struct {
	Reset          time.Time
	RotationCursor string
	Pools          []PoolState
	Remaining      int
	LastCost       int
	ReadCache      httpcache.State
}

// PoolState is one rate-limit pool as its last answer reported it.
type PoolState struct {
	Reset     time.Time
	Name      string
	Remaining int
	Limit     int
}

// ListSettings is one list call's paging settings.
type ListSettings struct {
	Since         time.Time
	UpdatedSince  time.Time
	After         Cursor
	Owner         string
	TagPrefix     string
	Path          string
	Labels        []string
	PageBound     int
	Visibility    Visibility
	RunState      RunState
	State         ListState
	OwnerSet      bool
	VisibilitySet bool
	RunStateSet   bool
	StateSet      bool
	LabelsSet     bool
	SinceSet      bool
	// UpdatedSinceSet narrows an item list to the items updated at or after
	// UpdatedSince.
	UpdatedSinceSet bool
	TagPrefixSet    bool
	PathSet         bool
	// SkipMergeState and SkipReviews leave a pull request list's merge
	// state and review counts unread; neither filters a row, so neither is
	// in a continuation's digest.
	SkipMergeState bool
	MergeStateSet  bool
	SkipReviews    bool
	ReviewsSet     bool
	// ReviewRequested narrows a cross-repository pull request list to the
	// ones asking for the account's review.
	ReviewRequested    bool
	ReviewRequestedSet bool
	// Assigned narrows a cross-repository list to the items the account is
	// assigned to.
	Assigned    bool
	AssignedSet bool
	// LastWords has an item list read who commented last; it filters no row.
	LastWords    bool
	LastWordsSet bool
	// Branch and Workflow narrow a run list to one branch's runs and one
	// workflow file's.
	Branch      string
	Workflow    string
	BranchSet   bool
	WorkflowSet bool
	// WaitReasons has a run list read what each run held on an environment
	// waits for; it filters no row.
	WaitReasons    bool
	WaitReasonsSet bool
}

// Visibility is a list's visibility filter, numbered as the root Visibility
// is, its zero no filter.
type Visibility int

// The Visibility members.
const (
	visibilityAny Visibility = iota
	VisibilityPrivate
	VisibilityPublic
	VisibilityInternal
)

// RunState is a run list's state filter, numbered as the root RunState is.
type RunState int

// The RunState members a filter takes.
const (
	RunQueued RunState = iota + 1
	RunInProgress
	RunWaiting
	RunCompleted
)

// ListState is an item list's state filter, numbered as the root ListState
// is.
type ListState int

// The ListState members.
const (
	ListStateOpen ListState = iota + 1
	ListStateClosed
	ListStateMerged
	ListStateAll
)

// Move is a repository's move as the transport reads it from a Location: its
// forge id, 0 where the address named none. The root adds the new home.
type Move struct {
	ForgeID int64
}

// Support is a capability verdict, numbered as the root Support is.
type Support int

// The Support members.
const (
	SupportUnknown Support = iota
	SupportYes
	SupportNo
)

// Evidence is what a capability verdict rests on.
type Evidence struct {
	Source string
	Detail Quoted
	Floor  string
	Needs  []Quoted
}

// Failure is every failure the transport answers, one field for each of the
// root Error's in its order, plus the limit reading of the failing answer. Its
// text fields are Quoted, so no unquoted text can be stored in one.
type Failure struct { //nolint:errname // a Failure reaches a caller only as the root's Error
	Op         string
	Code       string
	Family     Product
	Status     int
	Source     bool
	Anonymous  bool
	Kind       codes.Kind
	Retryable  bool
	Message    Quoted
	RetryAfter time.Duration
	Pool       Quoted
	Remaining  int
	Reset      time.Time
	Secondary  bool
	DiagID     string
	Moved      *Move
	Capability string
	Evidence   Evidence
	Needs      []Quoted
	Refusal    error
	Reading    limits.Reading
	// BodyRefused marks an answer whose body [limits.DecodeRefused] refuses:
	// permanent, since a resend reads the same body.
	BodyRefused bool
	// Dispatch is whether the exchange's latest attempt left, the value the
	// attempt hook's [Answered] carried for it: [DispatchUnsent] where no
	// attempt was sent, a refusal before any included. [Conn.Do] sets it on
	// every failure it answers.
	Dispatch Dispatch
	// Unsent marks a failure before any of the request reached the
	// instance's HTTP layer (a lookup, dial, connect timeout, refused TLS
	// handshake or address refusal, or a proxy's lookup, dial, timeout or
	// unavailable answer), which every path would meet the same way.
	Unsent bool
	// Form is the credential form the refusal's body named, where the
	// family's mapper read one.
	Form Form
	// TimedOut marks a failure that reached no status because an attempt
	// ended at its own time bound (a dial, a handshake, a read), which a
	// caller pacing its resends reads apart from a refusal.
	TimedOut bool
	// Why is one sentence for a person on what the network did, and Word one word
	// for a log line, both empty for a failure the forge answered.
	Why, Word string
	// Unacted marks a 2xx answer whose body says the forge refused the
	// write before it changed anything, so the outcome is known.
	Unacted bool
}

// Form is the credential form a scope refusal names.
type Form int

// The Form members: a fine-grained token's permission and a legacy token's
// scope; the zero value names none.
const (
	_ Form = iota
	FormGranular
	FormLegacy
)

// Error renders the failure as the root Error renders it. A Failure reaches a
// caller only through the root's conversion; this exists for the transport's
// own wrapping and its tests.
func (f *Failure) Error() string {
	text := f.Op
	if f.Op != "" && f.Code != "" {
		text += ": "
	}
	text += f.Code
	if m := f.Message.String(); m != "" {
		text += ": " + m
	}
	return text
}

// Unwrap answers the hook's or the source's refusal.
func (f *Failure) Unwrap() error { return f.Refusal }

// BodyRefused reports err a [Failure] whose body the bounded decode refused.
func BodyRefused(err error) bool {
	fe, ok := errors.AsType[*Failure](err)
	return ok && fe.BodyRefused
}

// Quotes is each of qs read as text.
func Quotes(qs []Quoted) []string {
	if qs == nil {
		return nil
	}
	out := make([]string, len(qs))
	for i, q := range qs {
		out[i] = q.String()
	}
	return out
}

// ReservedHeaders are the header names a connection may not set, because the
// library or Go's HTTP stack writes them, Go's transport resends a request
// carrying them, or a forge reads them as a credential or an impersonation.
func ReservedHeaders() []string {
	return []string{
		"Accept",
		"Authorization",
		"Proxy-Authorization",
		"Content-Type",
		"If-Modified-Since",
		"If-None-Match",
		"User-Agent",
		"X-GitHub-Api-Version",
		"Accept-Encoding",
		"Connection",
		"Content-Length",
		"Host",
		"Transfer-Encoding",
		"Idempotency-Key",
		"X-Idempotency-Key",
		"Cookie",
		"Private-Token",
		"Job-Token",
		"Sudo",
	}
}

// Own is text this module wrote as a [Quoted], never redacted; text must be a
// constant of the module.
func Own(text string) Quoted { return own(text) }

// WireRecord is one invocation of a connection's wire as [Settings.WireTap]
// sees it: the request's method and escaped path as sent, and the answer's
// status, 0 where none arrived. It carries no query, header, body or
// credential.
type WireRecord struct {
	Method string
	Path   string
	Status int
}
