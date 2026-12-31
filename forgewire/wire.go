package forgewire

import (
	"fmt"
	"io"
	"log/slog"
	"slices"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/go/core/jsonx"
)

const (
	// unknown is every wire enum's member for a value the forge left untold.
	unknown = "unknown"
	// tokenApp is a GitHub App's [TokenKind].
	tokenApp = "app"
)

// enumOf answers s as a member of E's closed list, unknown where the list
// lacks it, so a value a later forgeapi adds never escapes the list.
func enumOf[E interface {
	~string
	Values() []string
}](s string) E {
	var e E
	if slices.Contains(e.Values(), s) {
		return E(s)
	}
	return E(unknown)
}

// Support is a verdict on the wire: "yes", "no" or "unknown".
type Support string

// Values answers the verdicts, in the document's order.
func (Support) Values() []string { return []string{unknown, "yes", "no"} }

// TokenKind is what the forge calls the checked token, on the wire, and "app"
// for a GitHub App, which signs in with its key.
type TokenKind string

// Values answers the token kinds, in the document's order.
func (TokenKind) Values() []string {
	return []string{unknown, "classic", "fine_grained", "oauth", "app_user", "app_installation", tokenApp}
}

// Open says that the list grows, since a forge can issue a new kind of token.
func (TokenKind) Open() bool { return true }

// Bytes bounds a TokenKind a page does not know yet.
func (TokenKind) Bytes() (lo, hi int) { return 1, 32 }

// EvidenceSource is where a verdict's evidence came from, on the wire.
type EvidenceSource string

// Values answers the evidence sources, in the document's order.
func (EvidenceSource) Values() []string {
	return []string{unknown, "default", "metadata", "probe", "response-body", "response-header", "swagger", "version"}
}

// Open says that the list grows, since a later forgeapi can read a verdict elsewhere.
func (EvidenceSource) Open() bool { return true }

// Bytes bounds a EvidenceSource a page does not know yet.
func (EvidenceSource) Bytes() (lo, hi int) { return 1, 32 }

// OwnerKind is what an owner is on its forge, on the wire.
type OwnerKind string

// Values answers the owner kinds, in the document's order.
func (OwnerKind) Values() []string { return []string{unknown, "user", "org"} }

// Family is a forge's family on the wire.
type Family string

// Values answers the families, in the document's order.
func (Family) Values() []string { return []string{unknown, "github", "gitlab", "gitea"} }

// Product is a forge's product on the wire.
type Product string

// Values answers the products, in the document's order.
func (Product) Values() []string {
	return []string{unknown, "github.com", "ghes", "gitlab", "gitea", "forgejo"}
}

// Open says that the list grows, since a later forgeapi can know another product.
func (Product) Open() bool { return true }

// Bytes bounds a Product a page does not know yet.
func (Product) Bytes() (lo, hi int) { return 1, 32 }

// DeviceStatus is how far a device sign-in got, on the wire.
type DeviceStatus string

// Values answers the device sign-in states, in the document's order.
func (DeviceStatus) Values() []string { return []string{"polling", "granted", "saved", "ended"} }

// ForgeID is an owner's numeric id on its forge.
type ForgeID int64

// Range bounds a ForgeID.
func (ForgeID) Range() (lo, hi int64) { return 0, jsonx.MaxSafeInteger }

// Millis is a duration in milliseconds.
type Millis int64

// Range bounds a Millis.
func (Millis) Range() (lo, hi int64) { return 0, jsonx.MaxSafeInteger }

// Evidence is what a verdict rests on: its source, the library's own words
// for it, the version floor it names and the permissions it says are
// needed.
type Evidence struct {
	Source EvidenceSource `json:"source"`
	Detail string         `json:"detail"`
	Floor  string         `json:"floor"`
	Needs  []string       `json:"needs"`
}

// Owner is an account or organization the checked account reaches.
type Owner struct {
	Login   string    `json:"login"`
	WebURL  string    `json:"web_url"`
	Kind    OwnerKind `json:"kind"`
	ForgeID ForgeID   `json:"forge_id"`
}

// Key is a connection's key, 1 to 256 bytes.
type Key string

// Bytes bounds a Key.
func (Key) Bytes() (lo, hi int) { return 1, 256 }

// Token is a token the person pastes, 1 to 8 KiB.
type Token string

// Bytes bounds a Token.
func (Token) Bytes() (lo, hi int) { return 1, 8192 }

// secretText is what fmt and slog print of a secret a request carries.
const secretText = "[redacted]"

// LogValue renders t as a placeholder.
func (Token) LogValue() slog.Value { return slog.StringValue(secretText) }

// MarshalText renders t as a placeholder too, for a request that is logged whole as JSON.
func (Token) MarshalText() ([]byte, error) { return []byte(secretText), nil }

// UnmarshalText takes t as a request carries it.
func (t *Token) UnmarshalText(text []byte) error { *t = Token(text); return nil }

// Format renders t as a placeholder, for every verb.
func (Token) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, secretText) }

// Issuer is a GitHub App's client id, or its app id in digits.
type Issuer string

// Bytes bounds an Issuer.
func (Issuer) Bytes() (lo, hi int) { return 1, 128 }

// PrivateKey is the key file GitHub issued an App, in PEM.
type PrivateKey string

// Bytes bounds a PrivateKey.
func (PrivateKey) Bytes() (lo, hi int) { return 1, 16384 }

// LogValue renders k as a placeholder.
func (PrivateKey) LogValue() slog.Value { return slog.StringValue(secretText) }

// MarshalText renders k as a placeholder too, for a request that is logged whole as JSON.
func (PrivateKey) MarshalText() ([]byte, error) { return []byte(secretText), nil }

// UnmarshalText takes k as a request carries it.
func (k *PrivateKey) UnmarshalText(text []byte) error { *k = PrivateKey(text); return nil }

// Format renders k as a placeholder, for every verb.
func (PrivateKey) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, secretText) }

// AppRequest is a GitHub App a person connects.
type AppRequest struct {
	Issuer     Issuer     `json:"issuer"`
	PrivateKey PrivateKey `json:"private_key"`
}

// Handle names a device sign-in, as forge.device.begin answered it.
type Handle string

// Bytes bounds a Handle.
func (Handle) Bytes() (lo, hi int) { return 1, 64 }

// Ticket is forge.test's sealed ticket, which forge.connect takes back.
type Ticket string

// Bytes bounds a Ticket.
func (Ticket) Bytes() (lo, hi int) { return 1, 2048 }

// Login is an owner's login a probe names.
type Login string

// Bytes bounds a Login.
func (Login) Bytes() (lo, hi int) { return 1, 255 }

// Need is one permission or scope a probe asks for, as the forge spells it.
type Need string

// Bytes bounds a Need.
func (Need) Bytes() (lo, hi int) { return 1, 128 }

// Needs are a probe's permissions, in request order.
type Needs []Need

// Count bounds a Needs.
func (Needs) Count() (lo, hi int) { return 0, 32 }

// ProbeRequest asks whether the credential reaches Owner and holds each of
// Needs there.
type ProbeRequest struct {
	Owner Login `json:"owner"`
	Needs Needs `json:"needs,omitempty"`
}

// DetectRequest is forge.detect's body: the connection to read the forge of.
type DetectRequest[D any] struct {
	Connection D `json:"connection"`
}

// DraftRequest is forge.test's body: the connection, the credential it
// carries and the probe. A draft with no token, no App and no device sign-in
// keeps the saved credential.
type DraftRequest[D any] struct {
	Connection D             `json:"connection"`
	Probe      *ProbeRequest `json:"probe,omitempty"`
	Token      *Token        `json:"token,omitempty"`
	App        *AppRequest   `json:"app,omitempty"`
	Device     *Handle       `json:"device,omitempty"`
	Key        Key           `json:"key"`
}

// SaveRequest is forge.connect's body: the draft forge.test was answered for,
// with the ticket it answered.
type SaveRequest[D any] struct {
	Connection D             `json:"connection"`
	Probe      *ProbeRequest `json:"probe,omitempty"`
	Token      *Token        `json:"token,omitempty"`
	App        *AppRequest   `json:"app,omitempty"`
	Device     *Handle       `json:"device,omitempty"`
	Key        Key           `json:"key"`
	Ticket     Ticket        `json:"test_ticket"`
}

// StartRequest is forge.device.begin's body: the connection a device
// sign-in is for.
type StartRequest[D any] struct {
	Connection D   `json:"connection"`
	Key        Key `json:"key"`
}

// KeyParams names a connection in a path.
type KeyParams struct {
	Key Key `json:"key"`
}

// HandleParams names a device sign-in in a path.
type HandleParams struct {
	Handle Handle `json:"handle"`
}

// RemoveQuery is forge.delete's query: the version the person confirmed.
type RemoveQuery struct {
	Version Version `json:"version"`
	// EndToken ends a token that a person made at the forge too.
	EndToken bool `json:"end_token,omitempty"`
}

// DetectResult is forge.detect's answer.
type DetectResult struct {
	WebBaseURL string  `json:"web_base_url"`
	APIBaseURL string  `json:"api_base_url"`
	Version    string  `json:"version"`
	Family     Family  `json:"family"`
	Product    Product `json:"product"`
}

// SaveResult is forge.connect's answer: the saved connection's version.
type SaveResult struct {
	Version Version `json:"version"`
}

// RemoveResult is forge.delete's answer: whether the forge ended the
// removed token.
type RemoveResult struct {
	Revoked bool `json:"revoked"`
}

// DeviceResult is a device sign-in as forge.device.begin and
// forge.device.read answer it.
type DeviceResult struct {
	// Version is the saved connection's, once State is "saved".
	Version *Version `json:"version,omitempty"`
	// Ended is the code of the error that ended the sign-in, once State is
	// "ended".
	Ended                   string       `json:"ended,omitempty"`
	ExpiresAt               time.Time    `json:"expires_at"`
	Handle                  string       `json:"handle"`
	UserCode                string       `json:"user_code"`
	VerificationURI         string       `json:"verification_uri"`
	VerificationURIComplete string       `json:"verification_uri_complete,omitempty"`
	State                   DeviceStatus `json:"state"`
	Interval                Millis       `json:"interval_ms"`
}

// evidenceOf answers e on the wire.
func evidenceOf(e forgeapi.Evidence) Evidence {
	src := enumOf[EvidenceSource](e.Source.String())
	needs := e.Needs
	if needs == nil {
		needs = []string{}
	}
	return Evidence{Source: src, Detail: e.Detail, Floor: e.Floor, Needs: append([]string(nil), needs...)}
}

// ownersOf answers owners on the wire, never nil.
func ownersOf(owners []forgeapi.Owner) []Owner {
	out := make([]Owner, 0, len(owners))
	for _, o := range owners {
		out = append(out, Owner{Login: o.Login, WebURL: o.WebURL, ForgeID: ForgeID(o.ForgeID), Kind: ownerKindOf(o.Kind)})
	}
	return out
}

func ownerKindOf(k forgeapi.OwnerKind) OwnerKind {
	switch k {
	case forgeapi.OwnerUser:
		return "user"
	case forgeapi.OwnerOrg:
		return "org"
	case forgeapi.OwnerUnknown:
	}
	return unknown
}

// deviceResult answers dev on the wire.
func deviceResult(dev *Device) DeviceResult {
	r := DeviceResult{
		Handle: dev.Handle, UserCode: dev.UserCode, VerificationURI: dev.VerificationURI,
		VerificationURIComplete: dev.VerificationURIComplete, ExpiresAt: dev.Expires,
		Interval: Millis(dev.Interval.Milliseconds()), State: deviceStatusOf(dev.State),
	}
	switch dev.State {
	case DeviceSaved:
		v := dev.Version
		r.Version = &v
	case DeviceEnded:
		r.Ended = endedCode(dev.Err)
	case DevicePolling, DeviceGranted:
	}
	return r
}

func deviceStatusOf(s DeviceState) DeviceStatus {
	switch s {
	case DeviceGranted:
		return "granted"
	case DeviceSaved:
		return "saved"
	case DeviceEnded:
		return "ended"
	case DevicePolling:
	}
	return "polling"
}
