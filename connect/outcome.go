package connect

import (
	"crypto/rand"
	"encoding/base32"
	"errors"
	"fmt"
	"log/slog"
	"slices"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
)

const (
	textStoreFailed    = "the credential store failed; nothing was written"
	textOutcomeUnknown = "the write may or may not have landed; send the same request again"
	textUnusable       = "the saved token can no longer be used; connect the account again"
	// reasonUnrefreshed is the log reason of a token past its expiry that a
	// retarget refuses where the store would refresh it.
	reasonUnrefreshed = "expired_unrefreshed"
)

func (c *Connector) logger() *slog.Logger {
	if c.cfg.Logger != nil {
		return c.cfg.Logger
	}
	return slog.Default()
}

// lostStore are the store refusals the next request over the same store
// meets again; passingStore are those a later request may not.
var (
	lostStore = []error{
		creds.ErrWriterLost, creds.ErrClosed, creds.ErrRolledBack,
		creds.ErrRecordInvalid, creds.ErrStoreFull, creds.ErrStoreExhausted,
	}
	passingStore = []error{
		creds.ErrDirNotPrivate, creds.ErrFileInvalid, creds.ErrStorageFailed, creds.ErrFloorFailed,
		creds.ErrFloorSuperseded, creds.ErrNotDurable, creds.ErrNoSealer, creds.ErrWriterHeld,
	}
)

func isAny(err error, targets []error) bool {
	return slices.ContainsFunc(targets, func(t error) bool { return errors.Is(err, t) })
}

// storeError answers err, which a write inside a commit answered, as its
// outcome class: unknown where the write was published and not
// acknowledged, or where err wraps no creds sentinel, since only a
// consumer's own store wrapper answers one and connect cannot prove it
// wrote nothing; otherwise a store failure, not retryable where the next
// request over the same store meets it again.
func storeError(op string, family forgeapi.Family, err error) error {
	switch {
	case errors.Is(err, creds.ErrNotAcknowledged):
		return outcomeUnknown(op, family, err)
	case isAny(err, lostStore):
		return storeFailed(op, family, err, false)
	case isAny(err, passingStore):
		return storeFailed(op, family, err, true)
	}
	return outcomeUnknown(op, family, nil)
}

// readError answers err, which a LoadSettled ahead of any write of the
// request answered, as its class: a key the store refuses is the draft's,
// a lost store a store failure the next request meets again, and anything
// else a store failure a later request may not meet, since nothing was
// written.
func readError(op string, family forgeapi.Family, err error) error {
	switch {
	case errors.Is(err, creds.ErrRecordInvalid):
		return fmt.Errorf("%w: the key must be 1 to 256 bytes of UTF-8 with no control character", ErrDraftInvalid)
	case errors.Is(err, creds.ErrWriterLost), errors.Is(err, creds.ErrClosed), errors.Is(err, creds.ErrRolledBack):
		return storeFailed(op, family, err, false)
	case errors.Is(err, creds.ErrNotAcknowledged), isAny(err, passingStore):
		return storeFailed(op, family, err, true)
	}
	return storeFailed(op, family, nil, true)
}

// loadError answers err, which a LoadSettled inside a commit or deciding an
// earlier write answered, as [readError] does for a refused key
// or a lost store, and anything else as unknown, since LoadSettled fails
// only where it could not settle a write that is outstanding.
func loadError(op string, family forgeapi.Family, err error) error {
	switch {
	case errors.Is(err, creds.ErrRecordInvalid), errors.Is(err, creds.ErrWriterLost),
		errors.Is(err, creds.ErrClosed), errors.Is(err, creds.ErrRolledBack):
		return readError(op, family, err)
	case errors.Is(err, creds.ErrNotAcknowledged), isAny(err, passingStore):
		return outcomeUnknown(op, family, err)
	}
	return outcomeUnknown(op, family, nil)
}

// report logs err at Warn where it is connect's own store failure or
// unknown outcome, naming the operation, family, code and DiagID. Each
// operation calls it outside Config.Commit, so no line is written while
// Commit or a store holds a lock.
func (c *Connector) report(err error) {
	var fe *forgeapi.Error
	if !errors.As(err, &fe) || !slices.Contains(connectOps, fe.Op) {
		return
	}
	switch fe.Code {
	case forgeapi.CodeStoreFailed:
		c.logger().Warn("connect credential store failed", "op", fe.Op, "family", fe.Family.String(),
			"code", fe.Code, "retryable", fe.Retryable, "diag_id", fe.DiagID)
	case forgeapi.CodeOutcomeUnknown:
		c.logger().Warn("connect write outcome unknown", "op", fe.Op, "family", fe.Family.String(),
			"code", fe.Code, "diag_id", fe.DiagID)
	}
}

// storeFailed answers a store failure with nothing written as
// [forgeapi.CodeStoreFailed] with a fresh DiagID, holding err, which may
// be nil.
func storeFailed(op string, family forgeapi.Family, err error, retryable bool) error {
	id := diagID()
	kind := forgeapi.KindTransient
	if !retryable {
		kind = forgeapi.KindUnknown
	}
	return &forgeapi.Error{
		Op: op, Code: forgeapi.CodeStoreFailed, Family: family, Kind: kind, Retryable: retryable,
		Message: textStoreFailed, DiagID: id, Refusal: err,
	}
}

// outcomeUnknown answers a write of unknown outcome as [ErrOutcomeUnknown]
// inside [forgeapi.CodeOutcomeUnknown] with a fresh DiagID. cause is the
// creds sentinel it rests on, or nil for an error connect does not know,
// whose text goes nowhere.
func outcomeUnknown(op string, family forgeapi.Family, cause error) error {
	id := diagID()
	refusal := ErrOutcomeUnknown
	if cause != nil {
		refusal = errors.Join(ErrOutcomeUnknown, cause)
	}
	return &forgeapi.Error{
		Op: op, Code: forgeapi.CodeOutcomeUnknown, Family: family, Kind: forgeapi.KindTransient, Retryable: true,
		Message: textOutcomeUnknown, DiagID: id, Refusal: refusal,
	}
}

// diagID is 64 random bits in base32 with no padding,
// [forgeapi.DiagIDLength] characters, as the base spells its own.
func diagID() string {
	var raw [8]byte
	_, _ = rand.Read(raw[:]) // crypto/rand.Read never answers an error
	return base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw[:])
}
