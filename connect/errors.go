package connect

import "errors"

// The refusals connect answers in Go.
var (
	// ErrConnectionChanged is a save or remove of a connection that is no
	// longer the one the person checked or loaded; checking again recovers.
	ErrConnectionChanged = errors.New("connect: the connection changed")
	// ErrDraftInvalid is a draft refused before any forge request; its text
	// names the field, never a value.
	ErrDraftInvalid = errors.New("connect: invalid draft")
	// ErrSecretRetarget is a draft keeping a saved secret whose destination or
	// grant differs from the saved record's, refused before anything is sent
	// until the person authorises it ([Caller].Retarget).
	ErrSecretRetarget = errors.New("connect: a kept secret would go to a new destination")
	// ErrReconnectRequired is a draft keeping a secret of a saved record that
	// opens under no key the store holds; connecting it again recovers.
	ErrReconnectRequired = errors.New("connect: the saved connection must be connected again")
)
