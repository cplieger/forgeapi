package forgeapi

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"hash"
	"net/http"
	"net/url"
	"strconv"

	"github.com/cplieger/forgeapi/v3/internal/giteawire"
	"github.com/cplieger/forgeapi/v3/internal/githubwire"
	"github.com/cplieger/forgeapi/v3/internal/gitlabwire"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// BoundSource is a [CredentialSource]'s optional method, found by type
// assertion. [Open] compares a bound source's destination with the
// connection's under its options before any request and refuses a difference
// [CodeConnectionInvalid]. A source that declares none is bound to the
// connection it is opened on. A consumer's source that wraps a bound source
// forwards Destination, or Open finds no BoundSource and skips the comparison
// with no error.
type BoundSource interface {
	// Destination is the connection the source's tokens are for, fixed when
	// the source was built, as [DestinationOf] answers it.
	Destination() Destination
}

// Destination is the connection a source's tokens are for: the canonical web
// base, the API base, and a digest of the containment that reaches them (the
// CA bundle, the client certificate and key, the proxy and its login, each
// connection header, and the private-address and plaintext options). The API
// base is explicit when the connection names APIBaseURL, pins a Family or
// names a known [Instance], and derived otherwise; a derived destination never
// equals an explicit one. It is comparable, and its fields are unexported, so
// a source builds it only from a [Connection].
type Destination struct {
	web, api string
	policy   [sha256.Size]byte
}

// Web is the canonical web base: scheme, host, a port other than the scheme's
// default, and the mount path.
func (d Destination) Web() string { return d.web }

// API is the canonical API base, empty on a derived destination, which allows
// only the family roots under the web base's mount.
func (d Destination) API() string { return d.api }

// Digest is a SHA-256 of every field the destination compares, so two
// destinations' digests are equal exactly where the destinations are. The
// containment part is keyed per process: a digest compares only with another
// this process answered, and is never stored.
func (d Destination) Digest() [sha256.Size]byte {
	return destinationDigest(d.web, d.api, d.policy)
}

// destinationDigest hashes web, api, whether api is derived, and policy, each
// length-prefixed. It is part of the credential file's format through
// destinationAtRest: a change to what it covers or how is a change of that
// format.
func destinationDigest(web, api string, policy [sha256.Size]byte) [sha256.Size]byte {
	h := sha256.New()
	derived := []byte{0}
	if api == "" {
		derived[0] = 1
	}
	for _, b := range [][]byte{[]byte(web), []byte(api), derived, policy[:]} {
		writeField(h, b)
	}
	var sum [sha256.Size]byte
	copy(sum[:], h.Sum(nil))
	return sum
}

// destinationAtRest is the destination DestinationOf answers for conn under
// opts, digested with the containment hashed unkeyed so it is the same in
// every process: the binding a stored credential keeps. A proxy password or
// gateway header could be guessed offline from it, so it is kept only sealed.
func destinationAtRest(conn *Connection, opts []Option) ([sha256.Size]byte, error) {
	d, err := destinationOf(conn, opts, sha256.New)
	if err != nil {
		return [sha256.Size]byte{}, err
	}
	return destinationDigest(d.web, d.api, d.policy), nil
}

// DestinationOf answers conn's destination under opts, read after the options
// are resolved, or the refusal [Open] would give the bases, the headers or the
// proxy. Credential and Family are not part of it, though a pinned Family
// fixes the API base.
//
//nolint:gocritic // hugeParam: the connection record is the published signature's own parameter
func DestinationOf(conn Connection, opts ...Option) (Destination, error) {
	return destinationOf(&conn, opts, func() hash.Hash { return hmac.New(sha256.New, destinationKey) })
}

// destinationOf is DestinationOf with the containment digested by a hash from
// newHash.
func destinationOf(conn *Connection, opts []Option, newHash func() hash.Hash) (Destination, error) {
	if _, err := knownInstance(conn, opts); err != nil {
		return Destination{}, err
	}
	set := resolveOptions(&Connection{}, opts...)
	web, err := transport.CanonicalBase(conn.WebBaseURL, &set)
	if err != nil {
		return Destination{}, errOf(err)
	}
	cfg := configOf(conn)
	if err = transport.CheckHeaders(cfg.Headers); err != nil {
		return Destination{}, errOf(err)
	}
	if err = transport.CheckProxy(cfg); err != nil {
		return Destination{}, errOf(err)
	}
	d := Destination{web: web, policy: containmentOf(conn, &set, newHash())}
	api := conn.APIBaseURL
	if api == "" {
		api, err = familyRoot(conn.WebBaseURL, conn.Family)
		if err != nil {
			return Destination{}, err
		}
	}
	if api == "" {
		return d, nil
	}
	if d.api, err = transport.CanonicalBase(api, &set); err != nil {
		return Destination{}, errOf(err)
	}
	if conn.Family == FamilyGitLab {
		u, err := url.Parse(d.api)
		if err != nil {
			return Destination{}, localError(CodeConnectionInvalid, "API base URL does not parse")
		}
		if _, ok := gitlabwire.DocumentURL(u); !ok {
			return Destination{}, errGitLabRoot()
		}
	}
	return d, nil
}

// familyRoot is the API root a pinned family derives under web, as its
// constructor derives it; empty for an unpinned connection.
func familyRoot(web string, family Family) (string, error) {
	if family == FamilyUnknown {
		return "", nil
	}
	derive := map[Family]func(*url.URL) string{
		FamilyGitHub: githubwire.APIRoot,
		FamilyGitLab: gitlabwire.APIRoot,
		FamilyGitea:  giteawire.APIRoot,
	}[family]
	if derive == nil {
		return "", localError(CodeConnectionInvalid, "the connection names a family this library does not serve")
	}
	u, ok := transport.ParseOriginAndPath(web)
	if !ok {
		return "", localError(CodeConnectionInvalid, "web base URL does not parse")
	}
	return derive(u), nil
}

// destinationKey keys the containment digest. A plain hash of a proxy password
// or gateway secret could be guessed offline from a printed Destination; a
// process-wide key keeps digests comparable within the process only.
var destinationKey = func() []byte {
	k := make([]byte, sha256.Size)
	_, _ = rand.Read(k)
	return k
}()

// containmentOf digests with h every connection setting and option that
// decides how a request reaches the bases, each field length-prefixed so no
// two settings share an encoding.
func containmentOf(conn *Connection, set *transport.Settings, h hash.Hash) [sha256.Size]byte {
	containmentFields(conn, set, func(b []byte) { writeField(h, b) })
	var sum [sha256.Size]byte
	copy(sum[:], h.Sum(nil))
	return sum
}

// writeField writes b to h behind its length.
func writeField(h hash.Hash, b []byte) {
	_, _ = h.Write(binary.AppendUvarint(nil, uint64(len(b))))
	_, _ = h.Write(b)
}

// containmentFields hands field every containment setting in one fixed order;
// every digest of a destination walks it, so a setting added here reaches all
// of them.
func containmentFields(conn *Connection, set *transport.Settings, field func([]byte)) {
	field(conn.CABytes)
	field(conn.ClientCert)
	field([]byte(conn.ClientKey.Reveal()))
	field([]byte(conn.Proxy))
	field([]byte(conn.ProxyUsername))
	field([]byte(conn.ProxyPassword.Reveal()))
	field([]byte(strconv.Itoa(len(conn.Headers))))
	for _, h := range conn.Headers {
		field([]byte(http.CanonicalHeaderKey(h.Name)))
		field([]byte(h.Value.Reveal()))
	}
	field([]byte(strconv.FormatBool(set.PrivateAddresses) + strconv.FormatBool(set.PlaintextHTTP)))
}

// checkBound refuses a bound source built for another destination than conn's.
func checkBound(conn *Connection, opts []Option) error {
	bound, ok := conn.Credential.(BoundSource)
	if !ok {
		return nil
	}
	want, err := DestinationOf(*conn, opts...)
	if err != nil {
		return err
	}
	if bound.Destination() != want {
		return localError(CodeConnectionInvalid, "the credential source is bound to another destination than this connection")
	}
	return nil
}

// checkAppSource holds a source of kind [CredKindAppInstallation] or
// [CredKindAppJWT] to GitHub's API root over HTTPS whatever [WithPlaintextHTTP]
// says, since the token acts for the installation across its repositories, or
// for the App across its installations: a plaintext base is
// [CodePlaintextRefused], and a connection not pinned to [FamilyGitHub] (or
// [GitHubDotCom]) or naming another API base [CodeConnectionInvalid].
func checkAppSource(conn *Connection, opts []Option) error {
	if conn.Credential == nil {
		return nil
	}
	if k := conn.Credential.Kind(); k != CredKindAppInstallation && k != CredKindAppJWT {
		return nil
	}
	return checkAppConnection(conn, opts)
}

// checkAppConnection is checkAppSource's rule for conn whatever its
// credential.
func checkAppConnection(conn *Connection, opts []Option) error {
	set := resolveOptions(conn, opts...)
	set.PlaintextHTTP = false
	if _, err := transport.CanonicalBase(conn.WebBaseURL, &set); err != nil {
		return errOf(err)
	}
	if conn.APIBaseURL != "" {
		if _, err := transport.CanonicalBase(conn.APIBaseURL, &set); err != nil {
			return errOf(err)
		}
	}
	if conn.Family != FamilyGitHub {
		return localError(CodeConnectionInvalid, "a GitHub App credential's connection pins FamilyGitHub")
	}
	if conn.APIBaseURL == "" {
		return nil
	}
	root, err := familyRoot(conn.WebBaseURL, FamilyGitHub)
	if err != nil {
		return err
	}
	want, err := transport.CanonicalBase(root, &set)
	if err != nil {
		return errOf(err)
	}
	if got, _ := transport.CanonicalBase(conn.APIBaseURL, &set); got != want {
		return localError(CodeConnectionInvalid, "a GitHub App credential goes only to GitHub's API root for the web base")
	}
	return nil
}
