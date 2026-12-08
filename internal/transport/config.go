package transport

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/cplieger/forgeapi/v4/internal/codes"
	"github.com/cplieger/forgeapi/v4/internal/limits"
	"github.com/cplieger/go/httpcache"
	"github.com/cplieger/go/masked"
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
type Header struct { //nolint:govet // fieldalignment: a header reads name then value
	Name  string
	Value masked.Secret
}

// Credential is where every request's token comes from. Ready false sends
// nothing: the source is refreshing or needs a reconnect.
type Credential interface {
	Token(ctx context.Context) (masked.Secret, error)
	Ready() bool
}

// Discarder is a [Credential] told of a token the instance answered 401 to; true
// asks for a resend with a fresh token.
type Discarder interface {
	Discard(token masked.Secret) (retry bool)
}

// Described is a [Credential] reporting what its token is: a type outside the
// module cannot declare Facts, since it cannot name [SourceFacts], though it can
// inherit it by embedding one of the module's sources.
type Described interface {
	Facts() SourceFacts
}

// SourceFacts is what a source reports of the token it answers. A zero
// Installation or App is unknown, never a guess; WholeGrant false refuses the
// reads that need the installation's whole grant.
type SourceFacts struct {
	Installation int64
	App          int64
	WholeGrant   bool
}

// SourceRefusal is a credential source's failure as the root's adapter answers
// it: Failure holds what may be rendered, Refusal what errors.Is may still reach.
// The attempt's failure built from it carries Source true and Status 0, whatever
// Failure says.
type SourceRefusal struct { //nolint:errname // the root and its adapter name the type by its role, a source's refusal
	Refusal error
	Failure Failure
}

func (e *SourceRefusal) Error() string { return e.Failure.Message.String() }

func (e *SourceRefusal) Unwrap() error { return e.Refusal }

// Cursor is a continuation as the transport mints it; the root's Cursor is the
// same string.
type Cursor string

// Product is the family a connection serves, its members in the root's order.
type Product int

// The Product members.
const (
	ProductUnknown Product = iota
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

// Partial is why a page is partial, numbered as the root PartialReason is; the
// transport names only the members it answers.
type Partial int

// The Partial members.
const (
	PartialUnknown Partial = iota
	PartialBudget
	PartialRateLimited
	PartialReserveHeld Partial = 10
)

// BudgetRemainingUnknown is a pool's remaining figure where the instance reports none.
const BudgetRemainingUnknown = limits.RemainingUnknown

// MaxRedirectHops caps one request's redirect chain.
const MaxRedirectHops = 5

// DefaultStatusTimePerInterval is the rolling interval a zero status-time allowance
// falls back to.
const DefaultStatusTimePerInterval = 60 * time.Second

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
	ReadDeferred           func(family Product, op Quoted)
}

// Bounds are the per-operation and per-interval knobs, resolved.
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

// Settings is every option a client was opened with, resolved. Each root
// option writes one field.
type Settings struct { //nolint:govet // fieldalignment: the field order is the options' reading order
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
	After         Cursor
	Owner         string
	PageBound     int
	Visibility    Visibility
	OwnerSet      bool
	VisibilitySet bool
}

// Visibility is a list's visibility filter, numbered as the root Visibility
// is, its zero no filter.
type Visibility int

// The Visibility members.
const (
	VisibilityAny Visibility = iota
	VisibilityPrivate
	VisibilityPublic
)

// RepoRef is a repository reference as the transport carries one, the root
// RepoRef's fields.
type RepoRef struct {
	ID          string
	Selector    string
	DisplayPath string
	Family      Product
}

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
type Failure struct { //nolint:govet,errname // fieldalignment: the field order is the root Error's; errname: a Failure reaches a caller only as the root's Error
	Op         string
	Code       string
	Family     Product
	Status     int
	Source     bool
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
	// BodyRefused marks an answer whose body [Decode] refused for a bound, a
	// repeated member or trailing data: permanent, since a resend reads the
	// same body.
	BodyRefused bool
	// Wrote marks a failure with no answer whose latest attempt was written,
	// in part or whole, before it failed: the instance may have received it.
	Wrote bool
	// Form is the credential form the refusal's body named, where the
	// family's mapper read one.
	Form Form
}

// Form is the credential form a scope refusal names.
type Form int

// The Form members: none named, a fine-grained token's permission, a legacy
// token's scope.
const (
	FormUnnamed Form = iota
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
// library or Go's HTTP stack writes them, or a forge reads them as a credential
// or an impersonation.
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
		"Cookie",
		"Private-Token",
		"Job-Token",
		"Sudo",
	}
}

// maxCursorBytes caps a continuation, as the root caps every path value.
const maxCursorBytes = 512

// ValidCursor reports whether c is empty or a well-formed continuation of this
// library's encoding: under the byte cap, of letters, digits and "-_.=:".
func ValidCursor(c Cursor) bool {
	if len(c) > maxCursorBytes {
		return false
	}
	for i := range len(c) {
		b := c[i]
		letter := 'a' <= b && b <= 'z' || 'A' <= b && b <= 'Z'
		digit := '0' <= b && b <= '9'
		if !letter && !digit && strings.IndexByte("-_.=:", b) < 0 {
			return false
		}
	}
	return true
}

// Own is text this module wrote as a [Quoted], never redacted; text must be a
// constant of the module.
func Own(text string) Quoted { return own(text) }
