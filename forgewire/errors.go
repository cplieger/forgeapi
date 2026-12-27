package forgewire

import (
	"errors"
	"fmt"
)

// The refusals forgewire answers in Go.
var (
	// ErrConnectionChanged is a check, save or remove of a connection that is
	// no longer the one the person checked or loaded; checking again recovers.
	ErrConnectionChanged = errors.New("forgewire: the connection changed")
	// ErrDraftInvalid is a draft refused before any forge request; its text
	// names the field, never a value.
	ErrDraftInvalid = errors.New("forgewire: invalid draft")
	// ErrSecretRetarget is a draft keeping a saved secret whose destination
	// differs from the saved record's, refused before anything is sent
	// until the person authorises it ([Caller].Retarget).
	ErrSecretRetarget = errors.New("forgewire: a kept secret would go to a new destination")
	// ErrReconnectRequired is a draft keeping a secret of a saved row whose
	// text is missing or does not open; connecting it again recovers.
	ErrReconnectRequired = errors.New("forgewire: the saved connection must be connected again")
	// ErrOutcomeUnknown is a save or remove whose write may or may not have
	// landed; sending the same request again decides it. It arrives inside a
	// [forgeapi.Error] carrying [forgeapi.CodeOutcomeUnknown] and a DiagID.
	ErrOutcomeUnknown = errors.New("forgewire: the outcome of the write is unknown")
	// ErrNothingSaved is what a consumer's own save or removal wraps where it
	// knows that nothing was written; the request may be sent again.
	ErrNothingSaved = errors.New("forgewire: nothing was saved")
	// ErrCapsInsufficient is a save whose credential the forge reads as
	// lacking a grant [Config].Require names; nothing is stored.
	ErrCapsInsufficient = errors.New("forgewire: the credential lacks a required grant")
	// ErrAccountChanged is a credential of another account than the one the
	// saved connection acts as; it arrives as an [AccountChangedError].
	ErrAccountChanged = errors.New("forgewire: the credential is another account's")
	// ErrNotAuthorized is what a [Config].Authorize refusal of the
	// principal's save authority wraps; nothing is sent or written.
	ErrNotAuthorized = errors.New("forgewire: the principal may not change connections")
	// ErrClosed is a call on a [Connector] after its Close.
	ErrClosed = errors.New("forgewire: the Connector is closed")
)

// AccountChangedError is a credential of another account than the one the
// saved connection acts as: two accounts are two connections. Nothing is
// saved. errors.Is reports it as [ErrAccountChanged].
type AccountChangedError struct {
	// Saved and Found are the two accounts' logins, a GitHub App's short name
	// for an App.
	Saved, Found string
}

func (e *AccountChangedError) Error() string {
	return fmt.Sprintf("forgewire: the connection acts as %q and the credential as %q", e.Saved, e.Found)
}

// Is reports target as [ErrAccountChanged].
func (*AccountChangedError) Is(target error) bool { return target == ErrAccountChanged }

// ReasonAppUnsupported is the [RefusedError] reason of a GitHub App where
// [Config].Apps does not admit one.
const ReasonAppUnsupported = "app_unsupported"

// RefusedError is a consumer's own refusal of a connection, which its
// Rows.Draft, a [Check], or its save or removal with nothing written answers.
// A row answers it connection_refused.
type RefusedError struct {
	// Reason is the consumer's code for why, in snake_case.
	Reason string
}

func (e *RefusedError) Error() string {
	return "forgewire: the app refuses the connection: " + e.Reason
}
