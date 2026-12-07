package forgeapi

import (
	"encoding/hex"
	"fmt"
	"log/slog"
	"strings"

	"github.com/cplieger/forgeapi/v4/internal/transport"
	"github.com/cplieger/go/masked"
)

// Family is one implementation package. There are three, because Gitea and
// Forgejo share one; the four products an instance can be are [Product], and a
// family serves one or two of them.
type Family int

// The Family members.
const (
	// FamilyUnknown is the zero value: no family was detected.
	FamilyUnknown Family = iota
	// FamilyGitHub serves github.com and Enterprise Server.
	FamilyGitHub
	// FamilyGitLab serves gitlab.com and self-managed instances.
	FamilyGitLab
	// FamilyGitea serves Gitea and Forgejo, until the first response-shape
	// divergence splits it.
	FamilyGitea
)

// String returns the member's spelling, which is what a log line and a wire
// field carry: "unknown", "github", "gitlab" or "gitea".
func (f Family) String() string {
	return nameOf([]string{nameUnknown, "github", "gitlab", "gitea"}, f)
}

var _ fmt.Stringer = Family(0)

// RepoIDPrefix is the version prefix every derived repository identifier
// carries, so the derivation can change later without a consumer's stored
// identifier becoming ambiguous.
const RepoIDPrefix = "v1."

// RepoRef addresses one repository.
//
// ID is DERIVED from Selector and never allocated, which three consumers force:
// a poller that builds its addressing from a local git remote cannot mint an
// identifier without a round trip it does not make, a notification carries an
// identity across process restarts, and no mapping table has to survive a
// restart. The derivation is [RepoIDPrefix] followed by the hex encoding of the
// ASCII-lowercased canonical selector: an encoding, reversibly, never a digest,
// because resolution has to recover the selector and a digest would need the
// lookup table the scheme exists to avoid. Lowercasing first stops a
// one-character case difference amplifying into two different identifiers for
// one repository, and lower-hex rather than base64url because a consumer's row
// selector matches case-insensitively.
//
// A rename or a transfer changes the selector and therefore the ID: a stale one
// resolves to [CodeRepoRefStale] under [KindMoved], carrying in [Error.Moved]
// what the connection could discover of the move.
type RepoRef struct { //nolint:govet // fieldalignment: field order here is declared order, which api/forgeapi.txt records
	// ID is the wire-facing derived identifier. It is not authorization:
	// every resolution re-checks the connection's grant, and opacity is a
	// consumer convenience.
	ID string
	// Family is the family that owns Selector's spelling. It is not recoverable
	// from ID, which encodes the selector alone.
	Family Family
	// Selector is family-private: the exact string that family's API takes in a
	// path. Two families spell it "owner/repo"; one takes a full namespace path
	// whose separators are encoded once at request time rather than stored
	// pre-encoded.
	Selector string
	// DisplayPath is what a consumer shows a human.
	DisplayPath string
}

// Encode returns the derived wire identifier for this reference. It reads
// Selector alone, which is why [DecodeRepoRef] has to be told the family, and it
// ignores ID, so it is also how ID is produced.
//
// It validates nothing and cannot: one result and no error. A selector minted
// locally is refused by [ValidateSelector] before it is encoded, which is the
// call [DecodeRepoRef] makes on the way back in.
func (r RepoRef) Encode() string {
	return RepoIDPrefix + hex.EncodeToString([]byte(lowerASCII(r.Selector)))
}

// DecodeRepoRef recovers a reference from a wire identifier, validating the
// decoded selector before it can reach a URL.
//
// family is a parameter because the derivation encodes the selector alone, so a
// decoded identifier carries no family of its own; a consumer's route knows it
// from the connection the identifier arrived on. A validation failure is
// [CodeRepoRefInvalid] and never a request: a derived identifier is
// consumer-controlled input that gets interpolated into a path. An id that is not
// the canonical encoding of the selector it decodes to, upper-case hex or the hex
// of a selector carrying ASCII upper case, is refused the same way, so an accepted
// id is [RepoRef.Encode] of the answer and one repository has one identifier.
func DecodeRepoRef(id string, family Family) (RepoRef, error) {
	rest, ok := strings.CutPrefix(id, RepoIDPrefix)
	if !ok {
		return RepoRef{}, localError(CodeRepoRefInvalid, "repository id carries no known version prefix")
	}
	if len(rest) > 2*transport.MaxPathValueBytes {
		return RepoRef{}, localError(CodeRepoRefInvalid, "repository id is over the selector's byte cap")
	}
	raw, err := hex.DecodeString(rest)
	if err != nil {
		return RepoRef{}, localError(CodeRepoRefInvalid, "repository id is not hex encoded")
	}
	selector := string(raw)
	if err := ValidateSelector(family, selector); err != nil {
		return RepoRef{}, err
	}
	ref := RepoRef{ID: id, Family: family, Selector: selector, DisplayPath: selector}
	if ref.Encode() != id {
		return RepoRef{}, localError(CodeRepoRefInvalid, "repository id is not the canonical encoding of its selector")
	}
	return ref, nil
}

// ValidateSelector refuses a decoded selector that is not safe to interpolate
// into that family's API path: a byte cap, an allowed character class, no
// empty, "." or ".." segment, no leading or trailing separator, and no
// separator beyond the family's own. A GitHub or Gitea selector is an owner and
// a name, so it carries exactly one separator.
//
// A failure is [CodeRepoRefInvalid], the same code [DecodeRepoRef] answers,
// because it is the same refusal reached without the decode.
//
// The segment rules are spelled over slash-delimited path fragments here rather
// than borrowed from a filesystem-path library: a cleaned-path identity check
// rewrites "owner/repo" on any platform whose separator is not "/", so every
// valid selector would be refused there.
func ValidateSelector(family Family, selector string) error {
	if err := validatePathValue(selector, CodeRepoRefInvalid); err != nil {
		return err
	}
	want := 1
	if family == FamilyGitLab {
		want = maxSelectorSeparators
	}
	if strings.Count(selector, "/") > want {
		return localError(CodeRepoRefInvalid, "repository selector carries a separator this family's paths do not take")
	}
	if family != FamilyGitLab && !strings.Contains(selector, "/") {
		return localError(CodeRepoRefInvalid, "repository selector names no owner")
	}
	return nil
}

// maxSelectorSeparators bounds the namespace depth one family's selector may
// carry. It is a depth bound rather than an absence of one, because that family
// takes a nested group path and an unbounded one is a path built from input.
const maxSelectorSeparators = 20

// validatePathValue holds a value that gets interpolated into a request path to
// [transport.CheckPathValue]'s rule, refused with code.
func validatePathValue(value, code string) error {
	if fe := transport.CheckPathValue(value, code); fe != nil {
		return errorOf(fe, nil)
	}
	return nil
}

func byteClass(extra string) [256]bool {
	var class [256]bool
	for _, span := range [...][2]byte{{'a', 'z'}, {'A', 'Z'}, {'0', '9'}} {
		for b := span[0]; b <= span[1]; b++ {
			class[b] = true
		}
	}
	for i := range len(extra) {
		class[extra[i]] = true
	}
	return class
}

// lowerASCII lowercases ASCII and leaves every other byte alone, which is the
// whole of the case folding a derived identifier may perform: folding over
// Unicode would map two distinct selectors onto one identifier.
func lowerASCII(s string) string {
	out := []byte(s)
	for i, b := range out {
		if b >= 'A' && b <= 'Z' {
			out[i] = b + ('a' - 'A')
		}
	}
	return string(out)
}

// ValidateRef refuses a commit ref, a branch name or a SHA, that is not safe to
// interpolate into an API path: the selector rule minus the separator ban. A
// byte cap, an allowed character class, no empty, "." or ".." segment, no
// leading or trailing separator; and no bound on separators, because a ref
// legitimately contains "/".
//
// A failure is [CodeRefInvalid], answered before any request with an empty
// [Error.Op] and [FamilyUnknown], as every local refusal reads. The gap it
// closes is measured rather than supposed: the HTTP stack forwards ".."
// segments in a request URI verbatim, so a ref of "../../../user" would reach
// the instance as a different endpoint.
//
// It is traversal and form only, never git's grammar. The forms git
// additionally rejects, a ".lock" suffix, a leading "-", "@{", are rare, each
// would be a published refusal a 1.0 cannot loosen, and the forge is the
// authority on which names a repository holds: such a name reaches the instance
// and comes back as upstream's own refusal, mapped to [KindNotFound] with the ref
// in the message so the caller sees the name it sent.
func ValidateRef(ref string) error {
	return validatePathValue(ref, CodeRefInvalid)
}

// Connection is one instance a client talks to: where it is, and what it is
// trusted with. A client is built per connection, because the port allowlist,
// the address policy, the proxy and the TLS material below are all per instance.
type Connection struct { //nolint:govet // fieldalignment: field order here is declared order, which api/forgeapi.txt records
	// WebBaseURL is required: the clone origin, matching the HTML URLs the
	// instance serves. A credential helper registers against this, because it
	// is the origin a git remote carries. It is an origin and a path: a URL
	// carrying userinfo, a query or a fragment is refused with
	// [CodeConnectionInvalid], because userinfo names a host other than the
	// one a request reaches.
	WebBaseURL string
	// APIBaseURL is optional and derived per family when empty. It takes the
	// same form as WebBaseURL. On GitLab its path must end in /api/v4, beside
	// which documents go to /api/graphql on the same origin; another path is
	// refused [CodeConnectionInvalid], before any request when Family is
	// pinned, else when the walk's GitLab read names the product.
	APIBaseURL string
	// CABytes is an optional PEM bundle. It is COPIED rather than referenced,
	// so a path cannot change under a live connection, and it becomes the SOLE
	// trust anchor rather than an addition to the system pool: a self-hosted
	// instance presenting a private CA is the case this serves, and accepting
	// either is how a mis-issued public certificate stays accepted.
	CABytes []byte
	// ClientCert is an optional client certificate for mutual TLS. A
	// half-present pair is refused at entry rather than ignored. It is
	// presented to the forge alone: an https Proxy is verified against the same
	// anchors and shown no client certificate.
	ClientCert []byte
	// ClientKey is the matching PEM private key, revealed only to parse the
	// pair at connect time.
	ClientKey masked.Secret
	// Proxy is the http, https, socks5 or socks5h proxy URL this connection
	// dials, empty for a direct dial; it is never read from the environment, and
	// one that does not parse, carries userinfo or another scheme is refused
	// [CodeConnectionInvalid]. Through it the address policy checks the proxy's
	// address and the destination's host form (a private literal or a
	// single-label host refused without [WithPrivateAddresses]); every mode,
	// socks5 included, hands the destination's name to the proxy to resolve, so
	// a client that must refuse a private address behind a name sets none.
	Proxy string
	// ProxyUsername is the user-id the proxy authenticates, empty for none. A
	// Proxy URL carrying userinfo is refused with [CodeConnectionInvalid], so the
	// proxy's credentials live here and in ProxyPassword, which is masked. It is
	// refused the same way without a Proxy, and where the proxy's protocol cannot
	// carry the pair: for an http or https proxy, a colon in it or a control
	// character in it or ProxyPassword (RFC 7617 section 2); for a SOCKS5 one,
	// either over 255 octets (RFC 1929).
	ProxyUsername string
	// ProxyPassword is the password sent beside ProxyUsername, as Basic
	// Proxy-Authorization to an http or https proxy and as RFC 1929
	// username/password to a SOCKS5 one. It is refused without a ProxyUsername.
	ProxyPassword masked.Secret
	// Headers are extra request headers sent on every request to this
	// connection, for the gateway in front of a self-hosted instance whose
	// canonical case is an identity-aware proxy taking a client id and a client
	// secret on every request. It is a list of [Header] entries, a name and a
	// value each, rather than a string map, so the order a consumer configured
	// is the order it reads back and a duplicated name is visible rather than
	// silently collapsed.
	//
	// What it accepts is partitioned by WHO WRITES the header. A name this
	// library or the HTTP stack beneath it writes itself, the set
	// [ReservedHeaders] returns, is refused at connect time with
	// [CodeHeaderReserved] naming the header, never dropped and never sent,
	// because an operator whose setting was ignored believes something false
	// about their traffic. Every other name passes through. Containment is the
	// redirect policy's job and not this list's: every entry is dropped on a
	// redirect hop whose scheme, host or port differs from the connection's, so
	// a header only ever reaches the instance the user typed.
	//
	// TWO LIMITS, stated so this is not read as enterprise coverage. Authorization
	// is RESERVED for the forge credential, so a front door that authenticates
	// with a bearer token in that header is not served by this field at all; a
	// gateway with header names of its own, which is the canonical case above,
	// is. And the commoner enterprise blocker is not a front door but an egress
	// PROXY, which no header this field carries reaches: the explicitly
	// configured one is Proxy above, and the transparent network-level one is
	// undetectable from inside the process and unsupported.
	Headers []Header
	// Credential is the source every request asks for a token. A Connection
	// prints it only as the [CredKind] it answers, with a [BoundSource]'s web
	// base, and encodes it as nothing, since the value may hold a token in a
	// field of its own.
	Credential CredentialSource `json:"-"`
	// Anonymous opens a connection with no credential, which [Open] requires
	// so a forgotten Credential never reads as anonymous: neither or both is
	// [CodeConnectionInvalid], as is an anonymous connection setting Headers,
	// ClientCert or ProxyUsername. Its clients share one quota per instance,
	// and an operation the forge does not serve anonymously (no "served
	// anonymously" in its godoc) answers [CodeAnonymousRefused] unsent.
	Anonymous bool
	// Family pins the forge family: [Open] builds that family's client and
	// skips detection, and on GitHub and GitLab the first answer must carry
	// the family's witness header or the call answers [CodeFamilyMismatch].
	// [FamilyUnknown] asks [Open] to detect it, unless WebBaseURL names a
	// known [Instance].
	Family Family
}

// Format prints c as fmt prints a struct, each verb and flag kept, with
// Credential rendered as its kind.
//
//nolint:gocritic // hugeParam: fmt.Formatter is implemented on the value, which a *Connection shares
func (c Connection) Format(f fmt.State, verb rune) {
	_, _ = fmt.Fprintf(f, fmt.FormatString(f, verb), c.view())
}

// LogValue renders c as slog renders a struct, Credential as its kind.
//
//nolint:gocritic // hugeParam: slog.LogValuer is implemented on the value, which a *Connection shares
func (c Connection) LogValue() slog.Value { return slog.AnyValue(c.view()) }

// connectionView is a Connection with its source replaced by the kind it
// answers. Its fields mirror Connection's in order; a field added there and
// not here is never printed.
type connectionView struct { //nolint:govet // fieldalignment: the fields print in Connection's declared order
	WebBaseURL    string
	APIBaseURL    string
	CABytes       []byte
	ClientCert    []byte
	ClientKey     masked.Secret
	Proxy         string
	ProxyUsername string
	ProxyPassword masked.Secret
	Headers       []Header
	Credential    string
	Anonymous     bool
	Family        Family
}

//nolint:gocritic // hugeParam: the printers are on the value
func (c Connection) view() connectionView {
	return connectionView{
		WebBaseURL: c.WebBaseURL, APIBaseURL: c.APIBaseURL, CABytes: c.CABytes,
		ClientCert: c.ClientCert, ClientKey: c.ClientKey, Proxy: c.Proxy,
		ProxyUsername: c.ProxyUsername, ProxyPassword: c.ProxyPassword,
		Headers: c.Headers, Credential: kindOf(c.Credential), Anonymous: c.Anonymous, Family: c.Family,
	}
}

// kindOf is src as a Connection prints it: its kind and, for a [BoundSource],
// the web base it is bound to; empty for none.
func kindOf(src CredentialSource) string {
	if src == nil {
		return ""
	}
	if b, ok := src.(BoundSource); ok {
		return src.Kind().String() + " for " + b.Destination().Web()
	}
	return src.Kind().String()
}
