package connect

import (
	"crypto"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/x509"
	"encoding/binary"
	"fmt"
	"hash"
	"net/http"
	"slices"
	"strconv"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/go/masked"
)

// Caller is who sends a request, as the consumer's authentication read it.
type Caller struct {
	// Principal is the authenticated principal; [Config].Authorize receives it.
	Principal string
	// Session is the session the request authenticated under.
	Session string
	// Retarget is true where the person, in this request, authorised sending
	// the draft's kept secrets to a destination the saved connection does not
	// name: an action of the person alone, under recent authentication.
	Retarget bool
}

// Draft is a connection a person detects, checks or saves under one key.
type Draft struct {
	// Probe asks whether the credential reaches an owner and holds
	// permissions there; nil asks nothing.
	Probe *Probe
	// Key is the connection's key in [Config].Store.
	Key string
	// Connection is where the credential goes, every secret Keep names filled
	// in from the saved connection's settings. Its Credential and Anonymous
	// stay unset: connect sets the credential it checks.
	Connection forgeapi.Connection
	Credential Credential
	// Keep names the saved connection's secrets the draft keeps rather than
	// supplies anew. A draft keeping any is held to the saved record's
	// destination and grant before anything is sent.
	Keep Keep
}

// Credential is a draft's candidate: a pasted Token, a GitHub App key, a
// device sign-in's handle, or none where Keep.Credential keeps the saved
// token.
type Credential struct {
	// Token is a token the person supplies.
	Token masked.Secret
	// App is a GitHub App's private key and the one installation it acts
	// through. Its key lives in the consumer's settings, so a draft keeping a
	// saved App key sets Keep.Credential and carries the key here too.
	App *AppKey
	// Device is the handle [Connector.StartDevice] answered, standing for
	// the credential its grant gave.
	Device string
}

// AppKey is a GitHub App's private key, the installation a connection acts
// through and the grant it asks there.
type AppKey struct {
	Signer crypto.Signer
	// Issuer is the App's client id or app id, as [creds.NewAppKey] takes it.
	Issuer       string
	Grant        creds.AppGrant
	Installation creds.Installation
}

// Keep is the set of a saved connection's secrets a draft keeps.
type Keep struct {
	// Headers are the names of the connection headers whose saved value the
	// draft keeps, compared without regard to case.
	Headers []string
	// Credential keeps the saved token, or with Credential.App the saved App
	// key.
	Credential    bool
	ClientKey     bool
	ProxyPassword bool
}

// Probe names an owner and the permissions the check asks the credential to
// hold there, as [forgeapi.WithProbe] takes them.
type Probe struct {
	Owner string
	Needs []string
}

// any reports whether k keeps a secret.
func (k *Keep) any() bool {
	return k.Credential || k.ClientKey || k.ProxyPassword || len(k.Headers) > 0
}

// digest is SHA-256 of k with its header names canonical, sorted and
// without duplicates, so two spellings of one set are one value.
func (k *Keep) digest() [32]byte {
	h := sha256.New()
	writeField(h, strconv.FormatBool(k.Credential))
	writeField(h, strconv.FormatBool(k.ClientKey))
	writeField(h, strconv.FormatBool(k.ProxyPassword))
	names := make([]string, len(k.Headers))
	for i, n := range k.Headers {
		names[i] = http.CanonicalHeaderKey(n)
	}
	slices.Sort(names)
	names = slices.Compact(names)
	writeCount(h, len(names))
	for _, n := range names {
		writeField(h, n)
	}
	return [32]byte(h.Sum(nil))
}

// digest is SHA-256 of the probe's owner and its permissions in request
// order; a nil probe digests as no owner and no permission.
func (p *Probe) digest() [32]byte {
	h := sha256.New()
	if p == nil {
		writeField(h, "")
		writeCount(h, 0)
		return [32]byte(h.Sum(nil))
	}
	writeField(h, p.Owner)
	writeCount(h, len(p.Needs))
	for _, n := range p.Needs {
		writeField(h, n)
	}
	return [32]byte(h.Sum(nil))
}

// options answers the probe as GrantCaps takes it.
func (p *Probe) options() []forgeapi.GrantOption {
	if p == nil {
		return nil
	}
	return []forgeapi.GrantOption{forgeapi.WithProbe(p.Owner, p.Needs...)}
}

// provenance answers where d's credential comes from, or [ErrDraftInvalid]
// naming the field that is wrong.
func (d *Draft) provenance() (provenance, error) {
	switch {
	case d.Key == "":
		return 0, fmt.Errorf("%w: no key", ErrDraftInvalid)
	case d.Connection.Credential != nil || d.Connection.Anonymous:
		return 0, fmt.Errorf("%w: the connection names its own credential", ErrDraftInvalid)
	case d.Probe != nil && d.Probe.Owner == "":
		return 0, fmt.Errorf("%w: a probe with no owner", ErrDraftInvalid)
	}
	return d.Credential.provenance(d.Keep.Credential)
}

// provenance answers where c comes from, kept reporting whether the draft
// keeps the saved credential, or [ErrDraftInvalid].
func (c *Credential) provenance(kept bool) (provenance, error) {
	app, token := c.App, !c.Token.IsZero()
	if c.Device != "" {
		if app != nil || token || kept {
			return 0, fmt.Errorf("%w: a device sign-in beside another credential", ErrDraftInvalid)
		}
		return fromDevice, nil
	}
	switch {
	case app != nil && token:
		return 0, fmt.Errorf("%w: both a token and an App key", ErrDraftInvalid)
	case app != nil && (app.Signer == nil || app.Issuer == ""):
		return 0, fmt.Errorf("%w: an App key with no signer or issuer", ErrDraftInvalid)
	case token && kept:
		return 0, fmt.Errorf("%w: a new token and a kept credential", ErrDraftInvalid)
	case kept:
		return fromStore, nil
	case app != nil || token:
		return fromPerson, nil
	}
	return 0, fmt.Errorf("%w: no credential", ErrDraftInvalid)
}

// grant answers the creds.DigestGrant of d's App installation and grant, and
// zero for every other credential.
func (d *Draft) grant() [32]byte {
	if a := d.Credential.App; a != nil {
		return creds.DigestGrant(a.Installation, a.Grant)
	}
	return [32]byte{}
}

// candidate is what a check binds of one request: who asks, where the
// credential goes and which credential it is, in the forms a ticket holds.
type candidate struct {
	// granted is a device sign-in's granted record; nil for every other
	// credential.
	granted *creds.Record
	target  target
	who     [32]byte
	// cred fingerprints a supplied credential; zero for a kept one, which
	// its record's Binding names instead.
	cred  [32]byte
	probe [32]byte
	kept  [32]byte
	from  provenance
	// kind is the credential's kind, and CredKindUnknown for a kept token
	// or a device sign-in until its record is read.
	kind forgeapi.CredKind
}

// candidateOf answers what caller's request for d binds, sending nothing: a
// draft refusal as [Draft.provenance] gives it, a target refusal as
// [targetOf] gives it.
func (c *Connector) candidateOf(caller *Caller, d *Draft) (candidate, error) {
	from, err := d.provenance()
	if err != nil {
		return candidate{}, err
	}
	t, err := targetOf(d.Connection, c.cfg.ClientOptions, d.grant())
	if err != nil {
		return candidate{}, err
	}
	cand := candidate{target: t, from: from, probe: d.Probe.digest(), kept: d.Keep.digest()}
	cand.who = whoDigest(caller, c.cfg.Owner, d.Key)
	switch {
	case d.Credential.App != nil:
		cand.kind = forgeapi.CredKindAppInstallation
		if from == fromPerson {
			cand.cred, err = c.appPrint(d.Credential.App)
		}
	case from == fromDevice:
		cand.cred = c.devicePrint(d.Credential.Device)
	case from == fromPerson:
		cand.kind = forgeapi.CredKindStatic
		cand.cred = c.tokenPrint(forgeapi.CredKindStatic, d.Credential.Token, masked.Secret{}, "")
	}
	return cand, err
}

// whoDigest is SHA-256 of the principal, the session, the consumer's owner
// and the key, each length-prefixed.
func whoDigest(caller *Caller, owner, key string) [32]byte {
	h := sha256.New()
	for _, s := range []string{caller.Principal, caller.Session, owner, key} {
		writeField(h, s)
	}
	return [32]byte(h.Sum(nil))
}

// tokenPrint is the HMAC under the Connector's key of a token credential's
// kind, access token, refresh token and OAuth client id, so a credential
// differing in any of them is another credential.
func (c *Connector) tokenPrint(kind forgeapi.CredKind, token, refresh masked.Secret, clientID string) [32]byte {
	h := hmac.New(sha256.New, c.k[:])
	writeField(h, "token")
	writeField(h, strconv.Itoa(int(kind)))
	writeField(h, token.Reveal())
	writeField(h, refresh.Reveal())
	writeField(h, clientID)
	return [32]byte(h.Sum(nil))
}

// appPrint is the HMAC under the Connector's key of an App key's issuer and
// its public key, so the same key bytes under another App are another
// credential. A public key x509 cannot encode is [ErrDraftInvalid].
func (c *Connector) appPrint(a *AppKey) ([32]byte, error) {
	pub, err := x509.MarshalPKIXPublicKey(a.Signer.Public())
	if err != nil {
		return [32]byte{}, fmt.Errorf("%w: the App key's public key does not encode", ErrDraftInvalid)
	}
	h := hmac.New(sha256.New, c.k[:])
	writeField(h, "app")
	writeField(h, a.Issuer)
	writeField(h, string(pub))
	return [32]byte(h.Sum(nil)), nil
}

func writeCount(h hash.Hash, n int) {
	_, _ = h.Write(binary.AppendUvarint(nil, uint64(n))) //nolint:gosec // G115: a slice length is never negative
}

func writeField(h hash.Hash, s string) {
	writeCount(h, len(s))
	_, _ = h.Write([]byte(s))
}
