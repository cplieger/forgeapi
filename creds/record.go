package creds

import (
	"errors"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/go/core/masked"
)

// ErrRecordInvalid is a record that lacks what a call needs of it: a caller's
// bug, never retried.
var ErrRecordInvalid = errors.New("creds: record invalid")

// Record is the credential of one connection as the app keeps it. The app
// builds it from what a [DeviceGrant] answered, or for a pasted token, and
// stores every field: Token and RefreshToken sealed, the rest as it likes. A
// zero Record has the unknown kind and never reads as usable.
type Record struct { //nolint:govet // fieldalignment: the fields are in a record's reading order, where it is addressed first
	// Family, WebBaseURL and Destination name the connection the credential
	// was saved for: WebBaseURL as [forgeapi.Destination.Web] spells it,
	// Destination from [DigestDestination]. A source refuses a record whose
	// three are not its own, so a changed address never gets the old token.
	Family      forgeapi.Family
	WebBaseURL  string
	Destination DestinationDigest

	Kind          forgeapi.CredKind
	Token         masked.Secret
	Issued        time.Time // the local instant the sign-in or the last refresh answered
	IssuerCreated time.Time // the issuer's own minting instant, zero where its answer stated none
	Expiry        time.Time // zero where the answer stated none
	RefreshToken  masked.Secret
	RefreshExpiry time.Time // zero where the answer stated none
	ClientID      string    // the application that signed in
	Scopes        []string  // as the answer stated them, where it did
	Account       string
	// Refused is set once the issuer refused to refresh the token: the person
	// has to sign in again.
	Refused bool
}

// Same reports whether r and o are one credential at one moment: the same
// tokens for the same application. A [Keep] saves by it.
func (r *Record) Same(o *Record) bool {
	return r.Token.Equal(o.Token) && r.RefreshToken.Equal(o.RefreshToken) && r.ClientID == o.ClientID
}

// The bounds of what an issuer's answer may hold.
const (
	maxTokenBytes = 8192
	maxScopeBytes = 4 << 10
)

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

// validToken reports whether b is 1 to 8192 bytes of VSCHAR (RFC 6749
// appendix A.12), the bound every token an issuer answers is held to.
func validToken(b []byte) bool {
	if len(b) == 0 || len(b) > maxTokenBytes {
		return false
	}
	for _, c := range b {
		if c < 0x20 || c > 0x7E {
			return false
		}
	}
	return true
}
