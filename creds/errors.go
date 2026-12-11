package creds

import (
	"errors"

	"github.com/cplieger/forgeapi/v3/internal/credfile"
)

// ErrRecordInvalid is a record or settings refused from the arguments alone,
// before anything is read or written: a caller's bug, never retried.
var ErrRecordInvalid = errors.New("creds: record invalid")

// ErrFileInvalid is a credential file that does not decode. The store never
// rewrites it: every open, read and write over it answers this until the file
// is restored or the store is reset.
var ErrFileInvalid = errors.New("creds: credential file invalid")

// ErrNoSealer is a store given no sealing key, or one whose key is gone, such
// as the Sealer of a closed key file. Nothing is written in clear instead.
var ErrNoSealer = errors.New("creds: no sealing key")

// ErrWriterLost is a writer whose directory or file is no longer the one it
// last committed: something else replaced, restored or moved it. It is
// latched: every later read, Keys and write of that store answers it with no
// credential, until the store is closed and opened again.
var ErrWriterLost = errors.New("creds: writer lost")

// ErrDirNotPrivate is a credential directory another user owns, or one that
// grants group or other access. Every open, read and write checks it.
var ErrDirNotPrivate = errors.New("creds: credential directory not private")

// ErrStorageFailed is an operating-system step of a store that failed and
// published nothing, such as a refused permission or a full volume. The next
// call tries again.
var ErrStorageFailed = errors.New("creds: storage failed")

// ErrClosed is a call made on a store after its Close.
var ErrClosed = errors.New("creds: store closed")

// storeError is a store's sentinel with the sentinel of the cause beneath
// it, so errors.Is tells causes apart. A cause's own text, which names
// paths, is never carried.
type storeError struct {
	sentinel, cause error
}

func (e *storeError) Error() string   { return e.sentinel.Error() }
func (e *storeError) Unwrap() []error { return []error{e.sentinel, e.cause} }

// failure answers sentinel, carrying the documented sentinel err matches.
func failure(sentinel, err error) error {
	if c := credfile.Cause(err); c != nil {
		return &storeError{sentinel: sentinel, cause: c}
	}
	return sentinel
}
