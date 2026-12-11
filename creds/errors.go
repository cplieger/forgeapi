package creds

import "errors"

// ErrRecordInvalid is a record or settings refused from the arguments alone,
// before anything is read or written: a caller's bug, never retried.
var ErrRecordInvalid = errors.New("creds: record invalid")
