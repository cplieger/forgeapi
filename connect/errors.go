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
	// ErrReconnectRequired is a draft keeping a secret of a saved row whose
	// text is missing or does not open; connecting it again recovers.
	ErrReconnectRequired = errors.New("connect: the saved connection must be connected again")
	// ErrOutcomeUnknown is a save or remove whose write may or may not have
	// landed; sending the same request again decides it. It arrives inside a
	// [forgeapi.Error] carrying [forgeapi.CodeOutcomeUnknown] and a DiagID.
	ErrOutcomeUnknown = errors.New("connect: the outcome of the write is unknown")
	// ErrNothingSaved is what a consumer's own save or removal wraps where it
	// knows that nothing was written; the request may be sent again.
	ErrNothingSaved = errors.New("connect: nothing was saved")
	// ErrCapsInsufficient is a save whose credential the forge reads as
	// lacking a grant [Config].Require names; nothing is stored.
	ErrCapsInsufficient = errors.New("connect: the credential lacks a required grant")
	// ErrNotAuthorized is what a [Config].Authorize refusal of the
	// principal's save authority wraps; nothing is sent or written.
	ErrNotAuthorized = errors.New("connect: the principal may not change connections")
	// ErrClosed is a call on a [Connector] after its Close.
	ErrClosed = errors.New("connect: the Connector is closed")
)
