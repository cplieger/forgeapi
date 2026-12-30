package forgeapi

import (
	"context"
	"fmt"

	"github.com/cplieger/go/core/masked"
)

// CredKind is what kind of credential a source holds. Whatever the kind, a
// client holds its source to one credential as [CredentialSource] states.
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
	// refreshes. A refreshed token reaches the same client only from a source
	// of package creds; under a consumer's own source, open a new client.
	CredKindRotatingOAuth
	// CredKindAppInstallation is a GitHub App installation token, which its
	// source mints from the App's key. [Open] holds it to GitHub's API root
	// over HTTPS.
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

// CredentialSource is where a connection's token comes from, safe for
// concurrent use. A client sends the first token its source answers; a later
// different token is sent only in an [Acquisition] a creds source built that
// vouches the first one's identity, and any other ends the client with
// [CodeReconnectRequired], so a consumer's own rotating source opens a new
// client per token. Optional methods, such as [Discarder] and [Acquirer], are
// found by type assertion, since a method added here breaks every implementer.
type CredentialSource interface {
	// Token returns the token to authenticate with. It is called per request,
	// except on an [Acquirer], whose Acquire is called instead.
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

// Acquirer is a [CredentialSource]'s optional method, found by type assertion:
// the client asks an Acquirer through Acquire alone, never through Token. A
// type embedding a creds source and declaring its own Token keeps the
// embedded Acquire, so its Token is never called.
type Acquirer interface {
	Acquire(ctx context.Context) (Acquisition, error)
}

// Acquisition is one token with the facts of the identity it authenticates.
// The client reads an Acquisition's token and facts only where its dynamic
// type is package creds' unexported acquisition, which no other package can
// name, build or embed; any other Acquisition, nil included, is no token and
// answers [CodeReconnectRequired] with nothing sent. Code outside creds can
// pass a creds source's Acquisition through whole, never pair its own token
// with that source's facts; code using unsafe or //go:linkname is outside
// this guarantee.
type Acquisition interface {
	Token() masked.Secret
	// Facts answers a copy.
	Facts() SourceFacts
}

// SourceFacts are what a creds source reports of one acquisition. A zero
// Installation or App is unknown, never a guess; the first acquisition naming
// one joins the client's quota to it. Identity and Destination are SHA-256
// digests held as strings, empty for none: a client keeps its first
// acquisition's Identity and refuses another, and refuses every acquisition
// whose Destination is not its connection's [Destination.Digest].
type SourceFacts struct {
	Identity     string
	Destination  string
	Installation int64
	App          int64
	WholeGrant   bool
}
