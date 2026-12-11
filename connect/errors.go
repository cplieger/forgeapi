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
)
