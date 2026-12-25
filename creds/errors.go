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

// ErrWriterHeld is an [OpenFileStore] or [ResetFileStore] whose directory
// another open store holds, or whose floor another writer is moving, and an
// [OpenFileFloor] while another floor holds floor.lock, in this process or
// another on this host. Nothing is opened, and the credential file keeps its
// contents.
var ErrWriterHeld = errors.New("creds: credential directory held by another writer")

// ErrDirNotPrivate is a credential directory, its file or its lock file,
// that another user owns; every open, read and write checks the directory,
// and every read the file. A file this user cannot open at all is refused at
// the open, before its owner is checked, as a refused permission. Neither is
// latched: the next call checks again. Who else can reach a directory this
// user owns is never refused, only warned of.
var ErrDirNotPrivate = errors.New("creds: credential directory not private")

// ErrStorageFailed is an operating-system step of a store that failed and
// left its credential file as it was, such as a refused permission or a full
// volume. The next call tries again.
var ErrStorageFailed = errors.New("creds: storage failed")

// ErrNotAcknowledged is a write that may have published and was not
// acknowledged: the operating system could not say whether the file was
// replaced or, with a floor, the floor did not settle it or the medium did
// not prove it durable, each cause carried beneath it. Readers may already
// see the change. Create, Replace and Remove answer it with true and the
// record as published. The store finishes it before it serves that key or
// writes again; a call that cannot answers it with false, nothing of its own
// done. A caller that must know calls [FileStore.LoadSettled].
var ErrNotAcknowledged = errors.New("creds: write not acknowledged")

// ErrStoreFull is a write whose file would pass its size bound: 3 MiB for a
// Create or Replace, 4 MiB for a Remove. Nothing is written. Removing
// connections makes room; a store filled by removed keys needs a reset.
var ErrStoreFull = errors.New("creds: store full")

// ErrStoreExhausted is a write whose commit sequence, binding or revision
// would pass 2^53 - 1, the largest the file holds exactly. Nothing is
// written; the store needs a reset.
var ErrStoreExhausted = errors.New("creds: store exhausted")

// ErrRolledBack is an [OpenFileStore] with a floor whose file is neither the
// state the floor settled nor that state with its pending step applied: a
// restore brought back a state the person was told had changed. Nothing is
// opened; [ResetFileStore] starts the store again empty, and every
// connection is reconnected.
var ErrRolledBack = errors.New("creds: credential store rolled back")

// ErrNotDurable is, with a floor, a write the medium did not prove durable,
// or an open, a floor or a reset that could not prove its medium flushes. A
// write, and a reset's empty file, answer it inside [ErrNotAcknowledged] and
// the next call retries; at open, nothing is opened.
var ErrNotDurable = errors.New("creds: write not proved durable")

// ErrFloorFailed is a floor that failed to load, reserve, settle or abandon
// a step, or whose file does not decode. Before a publication the credential
// file is not written; after one, the write answers it inside
// [ErrNotAcknowledged] and the next call retries.
var ErrFloorFailed = errors.New("creds: floor failed")

// ErrFloorSuperseded is a floor refusing a transition it was not asked for:
// a step over a settled state it has left, or one that is not its pending
// step. Another writer moved the floor; the store answers it latched as
// [ErrWriterLost], at open as [ErrWriterHeld], and after a reset's empty file
// inside [ErrNotAcknowledged].
var ErrFloorSuperseded = errors.New("creds: floor superseded")

// ErrRefreshInFlight is a Replace keeping the secret of a record whose
// refresh is in flight, which would keep a pair the refresh is rotating.
// Nothing is written: [FileStore.AwaitRefresh], then Load the record again
// and write over what it answers.
var ErrRefreshInFlight = errors.New("creds: refresh in flight")

// ErrClosed is a call made on a store once its Close began.
var ErrClosed = errors.New("creds: store closed")

// storeError is a store's sentinel with the sentinel of the cause beneath
// it, so errors.Is tells causes apart. A cause's own text, which names
// paths, is never carried.
type storeError struct {
	sentinel, cause error
}

func (e *storeError) Error() string   { return e.sentinel.Error() }
func (e *storeError) Unwrap() []error { return []error{e.sentinel, e.cause} }

// wrap answers sentinel carrying cause, itself an error of this package.
func wrap(sentinel, cause error) error { return &storeError{sentinel: sentinel, cause: cause} }

// failure answers sentinel, carrying the documented sentinel err matches.
func failure(sentinel, err error) error {
	if c := credfile.Cause(err); c != nil {
		return &storeError{sentinel: sentinel, cause: c}
	}
	return sentinel
}
