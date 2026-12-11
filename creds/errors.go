package creds

import "errors"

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
