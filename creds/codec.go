package creds

import (
	"crypto/x509"
	jsonv2 "encoding/json/v2"
	"slices"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/go/core/masked"
)

const (
	// recordFormat is the version of [Stored.Text]. A form an earlier release
	// cannot read takes the next number, and that release then answers
	// connect again.
	recordFormat = 1

	maxTokenBytes = 8192
	maxScopeBytes = 4 << 10
)

// storedRecord is the JSON of a [Stored.Text].
type storedRecord struct {
	Issued        time.Time `json:"issued,omitzero"`
	IssuerCreated time.Time `json:"issuer_created,omitzero"`
	Expiry        time.Time `json:"expiry,omitzero"`
	RefreshExpiry time.Time `json:"refresh_expiry,omitzero"`
	Family        string    `json:"family"`
	WebBaseURL    string    `json:"web_base_url"`
	Kind          string    `json:"kind"`
	Token         string    `json:"token,omitzero"`
	RefreshToken  string    `json:"refresh_token,omitzero"`
	ClientID      string    `json:"client_id,omitzero"`
	Account       string    `json:"account,omitzero"`
	Usability     string    `json:"usability,omitzero"`
	Scopes        []string  `json:"scopes,omitempty"`
	Format        int       `json:"format"`
	Destination   [32]byte  `json:"destination"`
	AppKey        []byte    `json:"app_key,omitempty"`
	AccountID     int64     `json:"account_id,omitzero"`
}

var (
	storedKinds    = []forgeapi.CredKind{forgeapi.CredKindStatic, forgeapi.CredKindRotatingOAuth, forgeapi.CredKindAppJWT}
	storedFamilies = []forgeapi.Family{forgeapi.FamilyGitHub, forgeapi.FamilyGitLab, forgeapi.FamilyGitea}
	storedMarks    = []Usability{UsabilityUnmarked, UsabilityReconnectRequired, UsabilitySpent}
)

// Stored answers r as an app keeps it, or [ErrRecordInvalid] where r is not a
// credential [Stored.Record] would answer.
func (r *Record) Stored() (Stored, error) {
	if !r.storable() {
		return Stored{}, ErrRecordInvalid
	}
	text, err := jsonv2.Marshal(storedRecord{
		Format: recordFormat, Family: r.Family.String(), WebBaseURL: r.WebBaseURL, Kind: r.Kind.String(),
		Token: r.Token.Reveal(), RefreshToken: r.RefreshToken.Reveal(), ClientID: r.ClientID,
		Issued: r.Issued.UTC(), IssuerCreated: r.IssuerCreated.UTC(), Expiry: r.Expiry.UTC(), RefreshExpiry: r.RefreshExpiry.UTC(),
		Scopes: r.Scopes, Account: r.Account, Usability: r.Usability.String(),
		Destination: r.Destination.sum, AppKey: []byte(r.AppKey.Reveal()), AccountID: r.AccountID,
	})
	if err != nil {
		return Stored{}, ErrRecordInvalid
	}
	return Stored{Text: masked.NewSecret(string(text)), Binding: r.Binding}, nil
}

// Record answers the credential s holds, or [ErrRecordInvalid] where it holds
// none, one of a later form or one no release writes. The error carries
// nothing of the text.
func (s *Stored) Record() (Record, error) {
	var f storedRecord
	err := jsonv2.Unmarshal([]byte(s.Text.Reveal()), &f, jsonv2.RejectUnknownMembers(true))
	if err != nil || f.Format != recordFormat {
		return Record{}, ErrRecordInvalid
	}
	family, okFamily := spelled(storedFamilies, f.Family)
	kind, okKind := spelled(storedKinds, f.Kind)
	mark, okMark := spelled(storedMarks, f.Usability)
	if !okFamily || !okKind || !okMark {
		return Record{}, ErrRecordInvalid
	}
	r := Record{
		Family: family, WebBaseURL: f.WebBaseURL, Kind: kind,
		Token: masked.NewSecret(f.Token), RefreshToken: masked.NewSecret(f.RefreshToken), ClientID: f.ClientID,
		Issued: f.Issued, IssuerCreated: f.IssuerCreated, Expiry: f.Expiry, RefreshExpiry: f.RefreshExpiry,
		Scopes: f.Scopes, Account: f.Account, Usability: mark, Binding: s.Binding,
		Destination: DestinationDigest{sum: f.Destination}, AppKey: masked.NewSecret(string(f.AppKey)), AccountID: f.AccountID,
	}
	if !r.storable() {
		return Record{}, ErrRecordInvalid
	}
	return r, nil
}

// storable reports whether r is a credential an app keeps: a family, a
// destination, and a kind with the members that kind has and no other.
func (r *Record) storable() bool {
	return r.Binding > 0 && r.AccountID >= 0 && r.WebBaseURL != "" && !r.Destination.IsZero() &&
		slices.Contains(storedFamilies, r.Family) && slices.Contains(storedMarks, r.Usability) &&
		storableScopes(r.Scopes) && r.storableKind()
}

// storableKind holds r to its kind. A GitHub App's record holds its key and no
// token: its tokens are minted, never stored.
func (r *Record) storableKind() bool {
	renewed := !r.RefreshToken.IsZero() || !r.RefreshExpiry.IsZero()
	if r.Kind == forgeapi.CredKindAppJWT {
		return r.storableApp() && !renewed
	}
	if !validToken(r.Token) || !r.AppKey.IsZero() {
		return false
	}
	switch r.Kind {
	case forgeapi.CredKindStatic:
		return !renewed
	case forgeapi.CredKindRotatingOAuth:
		return !r.Expiry.IsZero() && (r.RefreshToken.IsZero() || validToken(r.RefreshToken))
	case forgeapi.CredKindUnknown, forgeapi.CredKindAppInstallation, forgeapi.CredKindAppJWT:
	}
	return false
}

// storableApp reports whether r is a GitHub App: its key and what names it.
func (r *Record) storableApp() bool {
	if r.Family != forgeapi.FamilyGitHub || r.Usability != UsabilityUnmarked || r.AccountID <= 0 ||
		validIssuer(r.ClientID) != nil || !r.Token.IsZero() || !r.Expiry.IsZero() {
		return false
	}
	key, err := x509.ParsePKCS1PrivateKey([]byte(r.AppKey.Reveal()))
	return err == nil && validSigner(key) == nil
}

func spelled[T interface{ String() string }](members []T, s string) (T, bool) {
	for _, m := range members {
		if m.String() == s {
			return m, true
		}
	}
	var zero T
	return zero, false
}

// validToken reports whether t is 1 to 8192 bytes of VSCHAR (RFC 6749
// appendix A.12).
func validToken(t masked.Secret) bool {
	text := t.Reveal()
	if text == "" || len(text) > maxTokenBytes {
		return false
	}
	for i := range len(text) {
		if text[i] < 0x20 || text[i] > 0x7E {
			return false
		}
	}
	return true
}

// validScope reports whether s is a scope-token of NQCHAR (RFC 6749 appendix
// A.4).
func validScope(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		if c := s[i]; c < 0x21 || c > 0x7E || c == '"' || c == '\\' {
			return false
		}
	}
	return true
}
