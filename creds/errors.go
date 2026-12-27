package creds

import "errors"

// ErrRecordInvalid is a record, a stored text or a key refused as it stands,
// before anything is written or sent.
var ErrRecordInvalid = errors.New("creds: record invalid")

// ErrClosed is a call made on a [Custody] once its Shutdown began.
var ErrClosed = errors.New("creds: custody closed")

// errUpdateRefused is a [Keeper] whose Update answered false for a row that
// still has the binding, so the save did not happen.
var errUpdateRefused = errors.New("creds: the keeper refused an update of a row it holds")
