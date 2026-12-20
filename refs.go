package forgeapi

import (
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"log/slog"
	"net/url"
	"strings"

	"github.com/cplieger/forgeapi/v3/internal/transport"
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

// RepoRef addresses one repository. ID is derived from Selector, never
// allocated, so it survives a restart with no mapping table: [RepoIDPrefix]
// then the lower-hex encoding of the ASCII-lowercased selector, reversible so
// [DecodeRepoRef] recovers the selector, and lowercased so one repository has
// one identifier. A rename or a transfer changes the selector and so the ID:
// a stale one answers [CodeRepoRefStale] under [KindMoved] with [Error.Moved].
type RepoRef struct { //nolint:govet // fieldalignment: field order here is declared order, which api/forgeapi.txt records
	// ID is the wire-facing derived identifier. It is not authorization:
	// every resolution re-checks the connection's grant, and opacity is a
	// consumer convenience.
	ID string
	// Family is the family that owns Selector's spelling. It is not recoverable
	// from ID, which encodes the selector alone. A client of another family
	// refuses the reference with [CodeRepoRefInvalid] before any request; the
	// zero value names no family and is read as the client's own.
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
// It validates nothing and cannot: one result and no error. [RepoAt] is the
// checked way to mint a reference from a selector held locally, and
// [DecodeRepoRef] the way back in from a stored identifier.
func (r RepoRef) Encode() string {
	return RepoIDPrefix + hex.EncodeToString([]byte(transport.FoldASCII(r.Selector)))
}

// RepoAt mints the reference to selector on family with no request, for a
// repository known by its path, such as one a configuration names, rather
// than one the forge answered. It refuses exactly what [ValidateSelector]
// refuses, with the same error. The answer keeps selector as spelled, as a
// reference the forge answered does, and its ID is its [RepoRef.Encode].
func RepoAt(family Family, selector string) (RepoRef, error) {
	if err := ValidateSelector(family, selector); err != nil {
		return RepoRef{}, err
	}
	ref := RepoRef{Family: family, Selector: selector, DisplayPath: selector}
	ref.ID = ref.Encode()
	return ref, nil
}

// DecodeRepoRef recovers a reference from a wire identifier for family, which
// the identifier does not carry, validating the selector before it can reach
// a URL. A refusal is [CodeRepoRefInvalid] with nothing sent; an id other than
// the canonical encoding (upper-case hex, or a selector with ASCII upper case)
// is refused too, so an accepted id is [RepoRef.Encode] of its answer, which is
// [RepoAt] of the selector it decodes to.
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
	ref, err := RepoAt(family, string(raw))
	if err != nil {
		return RepoRef{}, err
	}
	if ref.ID != id {
		return RepoRef{}, localError(CodeRepoRefInvalid, "repository id is not the canonical encoding of its selector")
	}
	return ref, nil
}

// ValidateSelector refuses, with [CodeRepoRefInvalid] as [DecodeRepoRef]
// does, a selector not safe to put in family's API path: over the byte cap,
// outside the character class, with an empty, "." or ".." segment, a leading
// or trailing separator, no separator (every family's repository lives under
// an owner or namespace, and GitLab reads a bare number there as a project
// id), or more separators than the family's own (exactly one on GitHub and
// Gitea). The segments are split on "/" here, never by a
// filesystem-path library, which splits on the platform's separator.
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
	if !strings.Contains(selector, "/") {
		return localError(CodeRepoRefInvalid, "repository selector names no owner")
	}
	return nil
}

// checkRepo refuses repo on family's client before any request: a reference
// another family minted, whose selector can name a same-named repository
// here, and a selector [ValidateSelector] refuses.
func checkRepo(family Family, repo RepoRef) error {
	if repo.Family != FamilyUnknown && repo.Family != family {
		return localError(CodeRepoRefInvalid, "repository reference belongs to another family")
	}
	return ValidateSelector(family, repo.Selector)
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

// ValidateRef refuses, with [CodeRefInvalid] before any request, a ref, branch
// name or SHA not safe to put in an API path: over 512 bytes, a byte outside
// A-Z, a-z, 0-9 and "-_./+~", an empty, "." or ".." segment, or a leading or
// trailing "/". The HTTP stack forwards ".." segments verbatim, so
// "../../../user" would reach another endpoint. It checks traversal and form
// only, never git's grammar: a name git rejects reaches the forge, which
// answers it as its own refusal.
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
	// Proxy is the http, https or socks5 proxy URL to dial, empty for a direct
	// dial, never read from the environment, and refused [CodeConnectionInvalid]
	// where it does not parse, carries userinfo, a path, a query or a fragment,
	// names another scheme (socks5h included), or has a port outside 1 to 65535
	// or a host neither a zone-free IP literal nor an ASCII DNS name whose last
	// label is not a number, so 127.1 is refused. Every connection, plain http
	// too, tunnels to an address the policy checked, or by name to a known
	// [Instance]'s host. The proxy itself is outside [WithPrivateAddresses].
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
	// Headers are sent on every request to this connection, in order, for a
	// gateway in front of a self-hosted instance, such as one taking a client
	// id and secret. A name [ReservedHeaders] lists, Authorization among them,
	// is refused at Open with [CodeHeaderReserved], never dropped. A redirect
	// off the exchange's boundary is refused before it is sent, so a header
	// reaches only the instance the connection names. Each value is redacted
	// from text the forge answers, so a short value also drops a request id,
	// need label or enumeration value that contains it.
	Headers []Header
	// Credential is the source every request asks for a token. A Connection
	// prints and encodes it only as the [CredKind] it answers, with a
	// [BoundSource]'s web base, since the value may hold a token in a field of
	// its own.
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
// Credential rendered as its kind and the other secrets withheld as
// [Connection.MarshalJSON] withholds them.
//
//nolint:gocritic // hugeParam: fmt.Formatter is implemented on the value, which a *Connection shares
func (c Connection) Format(f fmt.State, verb rune) {
	_, _ = fmt.Fprintf(f, fmt.FormatString(f, verb), c.view())
}

// LogValue renders c as slog renders a struct, with the secrets withheld as
// [Connection.MarshalJSON] withholds them.
//
//nolint:gocritic // hugeParam: slog.LogValuer is implemented on the value, which a *Connection shares
func (c Connection) LogValue() slog.Value { return slog.AnyValue(c.view()) }

// MarshalJSON encodes c with Credential as its kind, each URL's userinfo
// and query replaced by "redacted" and its fragment dropped (a URL with no
// host, or whose userinfo the parser does not separate, as "redacted"
// whole), and only the CERTIFICATE blocks of CABytes and ClientCert: a
// combined PEM file holds the private key beside the certificate.
//
//nolint:gocritic // hugeParam: json.Marshaler is implemented on the value, which a *Connection shares
func (c Connection) MarshalJSON() ([]byte, error) { return json.Marshal(c.view()) }

// connectionView is a Connection as it prints. Its fields mirror
// Connection's in order; a field added there and not here is never printed.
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
		WebBaseURL: printableURL(c.WebBaseURL), APIBaseURL: printableURL(c.APIBaseURL),
		CABytes: certificatesOf(c.CABytes), ClientCert: certificatesOf(c.ClientCert),
		ClientKey: c.ClientKey, Proxy: printableURL(c.Proxy),
		ProxyUsername: c.ProxyUsername, ProxyPassword: c.ProxyPassword,
		Headers: c.Headers, Credential: kindOf(c.Credential), Anonymous: c.Anonymous, Family: c.Family,
	}
}

// redacted stands in for a printed URL's userinfo and query, and for a URL
// that does not parse, any of which may hold a secret.
const redacted = "redacted"

// printableURL is raw with its userinfo and query replaced by [redacted]
// and its fragment dropped. Open refuses all three, so a printed connection
// still shows which it carried. A value with no host, an opaque part, or an
// '@' the parser did not read as the end of userinfo prints as [redacted]
// whole: "user:pass@host" parses as scheme and opaque, and
// "http://user:12#x@host" or "http://user:12/x@host" as host "user:12", so
// each would print the password.
func printableURL(raw string) string {
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.Opaque != "" || (u.User == nil && strings.Contains(raw, "@")) {
		return redacted
	}
	if u.User != nil {
		u.User = url.User(redacted)
	}
	if u.RawQuery != "" || u.ForceQuery {
		u.RawQuery, u.ForceQuery = redacted, false
	}
	u.Fragment, u.RawFragment = "", ""
	return u.String()
}

// certificatesOf is the CERTIFICATE blocks of a PEM bundle, re-encoded, and
// nil where it holds none; every other block and byte is dropped.
func certificatesOf(bundle []byte) []byte {
	var out []byte
	for rest := bundle; ; {
		var block *pem.Block
		if block, rest = pem.Decode(rest); block == nil {
			return out
		}
		if block.Type == "CERTIFICATE" {
			out = append(out, pem.EncodeToMemory(&pem.Block{Type: block.Type, Bytes: block.Bytes})...)
		}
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
