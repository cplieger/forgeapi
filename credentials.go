package forgeapi

import (
	"context"
	"fmt"
)

// CredKind is what kind of credential a source holds. Whatever the kind, a
// client sends only the first token its source answers, so a source whose token
// changes needs a new client ([CodeReconnectRequired]).
type CredKind int

// The CredKind members.
const (
	// CredKindUnknown is the zero value: the kind was not recorded, so a
	// zero-valued record never reads as a valid static token.
	CredKindUnknown CredKind = iota
	// CredKindStatic is a token that does not rotate (a personal access
	// token, a group or project token, or an OAuth token whose owner rebuilds
	// the source to rotate it); it fails terminally when revoked or expired.
	CredKindStatic
	// CredKindRotatingOAuth is an OAuth grant with an expiry, which its source
	// refreshes. A client keeps its first token: once the source answers a
	// refreshed one, open a new client.
	CredKindRotatingOAuth
	// CredKindAppInstallation is a GitHub App installation token, which its
	// source mints from the App's key. [Open] holds it to GitHub's API root
	// over HTTPS, and a client keeps its first token as for any kind.
	CredKindAppInstallation
	// CredKindAppJWT is a GitHub App's own JWT, signed afresh by its source
	// from the App's key. [Open] holds it to GitHub's API root over HTTPS, as
	// it holds [CredKindAppInstallation].
	CredKindAppJWT
)

// String returns the member's spelling, which is what a log line carries:
// "unknown", "static", "rotating_oauth", "app_installation" or "app_jwt".
func (k CredKind) String() string {
	return nameOf([]string{nameUnknown, "static", "rotating_oauth", "app_installation", "app_jwt"}, k)
}

var _ fmt.Stringer = CredKind(0)

// CredState is where one credential sits, as its source reports it.
type CredState int

// The CredState members: four states plus the unknown zero.
const (
	// CredUnknown is the zero value: the state was not read. The client asks
	// such a source for a token as it asks a valid one.
	CredUnknown CredState = iota
	// CredValid means the credential works and is not near expiry.
	CredValid
	// CredRefreshDue means expiry is inside the source's refresh lead time.
	CredRefreshDue
	// CredRefreshing means the source is refreshing the credential. While a
	// source reports it, a write that read its target first is not sent and
	// answers [CodeSourceFailed]; every other request still asks for a token.
	CredRefreshing
	// CredReconnectRequired means the grant is gone and a human must
	// reconnect it. The client holds a write as under [CredRefreshing].
	CredReconnectRequired
)

// String returns the member's spelling, which is what a log line and a counter
// dimension carry: "unknown", "valid", "refresh_due", "refreshing" or
// "reconnect_required".
func (s CredState) String() string {
	return nameOf([]string{nameUnknown, "valid", "refresh_due", "refreshing", "reconnect_required"}, s)
}

var _ fmt.Stringer = CredState(0)

// CredentialSource is where a connection's token comes from. It is called from
// every operation, so an implementation must be safe for concurrent use.
//
// A method added here breaks every implementer, so an optional one, such as
// [Discarder], is found by type assertion.
type CredentialSource interface {
	// Token returns the token to authenticate with. It is called per request;
	// a client sends only the first token it answers, and another one ends
	// the client's use of the source with [CodeReconnectRequired].
	Token(ctx context.Context) (string, error)

	// Kind reports what kind of credential this source holds.
	Kind() CredKind

	// State reports where the credential sits, so a consumer can render a connection that needs reconnecting before a
	// request fails.
	State() CredState
}

// Discarder is a [CredentialSource]'s optional method, found by type assertion.
// Discard is told each time the instance answers 401 to a request that carried
// token, and while it answers true the request is sent again within the
// operation's deadline: a read after 1 s and then 2 s, three sends at most; a
// write whose operation permits the resend once, after 1 s, two sends at most.
// Every other write is sent once and answers the 401. A 401 whose body the
// decode refuses (not Unicode, a repeated member, past a bound) is not told and
// answers [CodeValidation], sent once.
type Discarder interface {
	Discard(token string) (retry bool)
}
