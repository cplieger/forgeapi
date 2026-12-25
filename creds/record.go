package creds

import (
	"fmt"
	"slices"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/go/masked"
)

// Usability is what a refresh learned about a record's stored pair that the
// record's other fields cannot say. Every reader of the record honours it, in
// any process: a marked record is never handed over and never refreshed.
type Usability int

// The Usability members.
const (
	// UsabilityUnmarked is the zero value: nothing is recorded, so the kind and
	// the expiry decide. A save writes a record unmarked, which is what clears
	// a mark.
	UsabilityUnmarked Usability = iota
	// UsabilityReconnectRequired is a pair whose refresh the issuer answered
	// terminally.
	UsabilityReconnectRequired
	// UsabilitySpent is a pair the issuer rotated whose successor was lost, so
	// the stored token is dead upstream while the record still holds it.
	UsabilitySpent
	// UsabilityRefreshing is a pair whose refresh is in flight: its access
	// token is about to be invalidated or may already be. Only the store's own
	// refresh writes it.
	UsabilityRefreshing
)

// String returns the member's spelling: "unmarked", "reconnect_required",
// "spent" or "refreshing", as the store's file spells it. A value outside the
// members is spelled reconnect_required, because an unknown mark must not
// read as usable.
func (u Usability) String() string {
	switch u {
	case UsabilityUnmarked:
		return "unmarked"
	case UsabilitySpent:
		return "spent"
	case UsabilityRefreshing:
		return "refreshing"
	case UsabilityReconnectRequired:
	}
	return "reconnect_required"
}

var _ fmt.Stringer = Usability(0)

// Record is one connection's stored credential and the consumer's
// configuration of it. The consumer builds it from what a grant answered, or
// for a personal access token; the store sets Binding, Revision and
// SettingsRevision. A zero Record has the unknown kind and reads as
// reconnect-required, never as a static token that needs no refresh.
type Record struct { //nolint:govet // fieldalignment: the fields are in a record's reading order, where it is addressed first
	// Family and WebBaseURL name the connection the credential was saved
	// for, WebBaseURL as [forgeapi.Destination.Web] spells it: a stored
	// source refuses a record whose two are not its own, and the git
	// credential helper matches an origin against WebBaseURL.
	Family        forgeapi.Family
	WebBaseURL    string
	Kind          forgeapi.CredKind
	Token         masked.Secret
	Issued        time.Time // the local instant the grant or the last rotation answered
	IssuerCreated time.Time // the issuer's own minting instant, zero where its answer stated none
	Expiry        time.Time // zero where the answer stated none
	RefreshToken  masked.Secret
	RefreshExpiry time.Time // zero where the answer stated none
	ClientID      string    // the OAuth application that minted the grant
	Scopes        []string  // as the answer stated them, where it did
	Account       string
	Usability     Usability
	// Binding names one credential lineage in its store: drawn by the store
	// at Create and at a Replace passing 0, never drawn twice in one store
	// history, and 0 only in a record not yet stored.
	Binding uint64
	// Revision is set by the store: 1 at Create, one more at every write.
	Revision uint64
	// Destination binds the credential to the destination it was saved for.
	Destination DestinationDigest
	// GrantDigest is DigestGrant of an App key connection's installation
	// selector and grant, and 32 zero bytes for every other kind.
	GrantDigest [32]byte
	// Settings is the consumer's configuration of the connection, opaque to
	// this package.
	Settings Settings
	// SettingsRevision is set by the store: 1 at Create, one more at every
	// public Replace, unchanged by a refresh's own writes.
	SettingsRevision uint64
}

// Equal reports whether r and o are the same record: every field equal, the
// times as instants with [time.Time.Equal], the secrets with their own Equal
// and the scopes in order. A conditional write commits by it.
func (r *Record) Equal(o *Record) bool {
	return r.Family == o.Family && r.WebBaseURL == o.WebBaseURL && r.Kind == o.Kind &&
		r.Token.Equal(o.Token) && r.RefreshToken.Equal(o.RefreshToken) &&
		r.ClientID == o.ClientID && slices.Equal(r.Scopes, o.Scopes) && r.Account == o.Account &&
		r.Usability == o.Usability && r.sameTimes(o) && r.sameStoredState(o)
}

func (r *Record) sameTimes(o *Record) bool {
	return r.Issued.Equal(o.Issued) && r.IssuerCreated.Equal(o.IssuerCreated) &&
		r.Expiry.Equal(o.Expiry) && r.RefreshExpiry.Equal(o.RefreshExpiry)
}

func (r *Record) sameStoredState(o *Record) bool {
	return r.Binding == o.Binding && r.Revision == o.Revision &&
		r.Destination == o.Destination && r.GrantDigest == o.GrantDigest &&
		r.Settings.Equal(o.Settings) && r.SettingsRevision == o.SettingsRevision
}
