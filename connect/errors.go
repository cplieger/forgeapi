package connect

import "errors"

// The refusals connect answers in Go.
var (
	// ErrConnectionChanged is a check, save or remove of a connection that is
	// no longer the one the person checked or loaded; checking again recovers.
	ErrConnectionChanged = errors.New("connect: the connection changed")
	// ErrDraftInvalid is a draft refused before any forge request; its text
	// names the field, never a value.
	ErrDraftInvalid = errors.New("connect: invalid draft")
	// ErrSecretRetarget is a draft keeping a saved secret whose destination or
	// grant differs from the saved record's, refused before anything is sent
	// until the person authorises it ([Caller].Retarget).
	ErrSecretRetarget = errors.New("connect: a kept secret would go to a new destination")
	// ErrReconnectRequired is a draft keeping a secret of a saved record that
	// does not open under the store's keys for that record; connecting it
	// again recovers.
	ErrReconnectRequired = errors.New("connect: the saved connection must be connected again")
	// ErrOutcomeUnknown is a save or remove whose write may or may not have
	// landed; sending the same request again decides it. It arrives inside a
	// [forgeapi.Error] carrying [forgeapi.CodeOutcomeUnknown] and a DiagID.
	ErrOutcomeUnknown = errors.New("connect: the outcome of the write is unknown")
	// ErrConnectionBusy is a save that met a token refresh of the connection
	// twice, or a retarget of a saved token a refresh still holds once connect
	// waited for it; it may be sent again in a second.
	ErrConnectionBusy = errors.New("connect: a token refresh is in flight")
	// ErrCommitMisuse is what a [Config].Commit that ran fn a second time, or
	// after it returned, receives from that run, with nothing read or
	// written.
	ErrCommitMisuse = errors.New("connect: Commit ran fn twice or after it returned")
	// ErrCapsInsufficient is a save whose credential the forge reads as
	// lacking a grant [Config].Require names; nothing is stored.
	ErrCapsInsufficient = errors.New("connect: the credential lacks a required grant")
	// ErrNotAuthorized is what a [Config].Authorize refusal of the
	// principal's save authority wraps; nothing is sent or written.
	ErrNotAuthorized = errors.New("connect: the principal may not change connections")
	// ErrClosed is a call on a [Connector] after its Close.
	ErrClosed = errors.New("connect: the Connector is closed")
)
