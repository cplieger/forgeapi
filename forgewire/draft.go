package forgewire

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"hash"
	"net/http"
	"slices"
	"strconv"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/go/core/masked"
)

// Caller is who sends a request, as the consumer's authentication read it.
type Caller struct {
	// Principal is the authenticated principal; [Config].Authorize receives it.
	Principal string
	// Session is the session the request authenticated under.
	Session string
	// Retarget is true where the person, in this request, authorised sending
	// the draft's kept secrets to a destination the saved connection does not
	// name: an action of a person who owns the app, under recent
	// authentication, since whoever can do it can read the secrets there.
	Retarget bool
}

// Draft is a connection a person detects, checks or saves under one key.
type Draft struct {
	// Probe asks whether the credential reaches an owner and holds
	// permissions there; nil asks nothing.
	Probe *Probe
	// Key is the connection's key in the consumer's store.
	Key string
	// Connection is where the credential goes, every secret Keep names filled
	// in from the saved connection. Its Credential and Anonymous
	// stay unset: forgewire sets the credential it checks.
	Connection forgeapi.Connection
	Credential Credential
	// Reach is what Connection may do beyond [Config].ClientOptions.
	Reach Reach
	// Keep names the saved connection's secrets the draft keeps rather than
	// supplies anew. A draft keeping any is held to the saved record's
	// destination before anything is sent.
	Keep Keep
	// OtherAccount says that the person wants the account of Credential in place of
	// the saved one, as in an app where a sign-in replaces whoever was signed in. Left
	// false, [Connector.Check] and [Connector.Save] refuse another account with an
	// [AccountChangedError]. It needs a credential of its own, never Keep.Credential.
	// What the app keeps of the account before is its own to clear; the check's Account
	// and the save's Record name the new one.
	OtherAccount bool
}

// Credential is a draft's candidate: a pasted Token, a GitHub App key, a
// device sign-in's handle, or none where Keep.Credential keeps the saved
// token.
type Credential struct {
	// Token is a token the person supplies.
	Token masked.Secret
	// App is a GitHub App, which the saved connection then acts as: one key
	// for all its installations. The check reads the App itself.
	App *AppKey
	// Device is the handle [Connector.StartDevice] answered, standing for
	// the credential its grant gave.
	Device string
}

// AppKey is a GitHub App's private key as GitHub issued it, and the client id
// or app id it signs as.
type AppKey struct {
	Issuer string
	// PEM is the key file, which [creds.ParseAppKeyPEM] reads.
	PEM masked.Secret
}

// Keep is the set of a saved connection's secrets a draft keeps.
type Keep struct {
	// Headers are the names of the connection headers whose saved value the
	// draft keeps, compared without regard to case.
	Headers []string
	// Credential keeps the saved token or App key.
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

// errAppProbed is a probe beside a GitHub App: who it reaches and what it may
// do there are its installations'.
var errAppProbed = fmt.Errorf("%w: a probe of a GitHub App", ErrDraftInvalid)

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
	case d.OtherAccount && d.Keep.Credential:
		return 0, fmt.Errorf("%w: another account with the saved credential", ErrDraftInvalid)
	case d.Probe != nil && d.Credential.App != nil:
		return 0, errAppProbed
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
	case app != nil && token, (token || app != nil) && kept:
		return 0, fmt.Errorf("%w: more than one credential", ErrDraftInvalid)
	case kept:
		return fromStore, nil
	case app == nil && !token:
		return 0, fmt.Errorf("%w: no credential", ErrDraftInvalid)
	case app != nil && (app.PEM.IsZero() || app.Issuer == ""):
		return 0, fmt.Errorf("%w: an App with no key or issuer", ErrDraftInvalid)
	}
	return fromPerson, nil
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
}

// candidateOf answers what caller's request for d binds, sending nothing: a
// draft refusal as [Draft.provenance] gives it, a target refusal as
// [targetOf] gives it.
func (c *Connector) candidateOf(caller *Caller, d *Draft) (candidate, error) {
	from, err := d.provenance()
	if err != nil {
		return candidate{}, err
	}
	if d.Credential.App != nil && !c.cfg.Apps {
		return candidate{}, &RefusedError{Reason: ReasonAppUnsupported}
	}
	t, err := targetOf(d.Connection, c.options(d.Reach))
	if err != nil {
		return candidate{}, err
	}
	cand := candidate{target: t, from: from, probe: d.Probe.digest(), kept: d.Keep.digest()}
	cand.who = whoDigest(caller, d.Key)
	switch {
	case d.Credential.App != nil:
		cand.cred = c.appPrint(d.Credential.App)
	case from == fromDevice:
		cand.cred = c.devicePrint(d.Credential.Device)
	case from == fromPerson:
		cand.cred = c.tokenPrint(forgeapi.CredKindStatic, d.Credential.Token, masked.Secret{}, "")
	}
	return cand, nil
}

// whoDigest is SHA-256 of the principal, the session and the key, each
// length-prefixed.
func whoDigest(caller *Caller, key string) [32]byte {
	h := sha256.New()
	for _, s := range []string{caller.Principal, caller.Session, key} {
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

// appPrint is the HMAC under the Connector's key of an App's issuer and key
// file, so the same key under another issuer is another credential.
func (c *Connector) appPrint(a *AppKey) [32]byte {
	h := hmac.New(sha256.New, c.k[:])
	writeField(h, "app")
	writeField(h, a.Issuer)
	writeField(h, a.PEM.Reveal())
	return [32]byte(h.Sum(nil))
}

func writeCount(h hash.Hash, n int) {
	_, _ = h.Write(binary.AppendUvarint(nil, uint64(n))) //nolint:gosec // G115: a slice length is never negative
}

func writeField(h hash.Hash, s string) {
	writeCount(h, len(s))
	_, _ = h.Write([]byte(s))
}
