package forgewire

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"errors"
	"fmt"
	"log/slog"
	"slices"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/go/httpwire"
)

const (
	textStoreFailed    = "the store failed; this request wrote nothing"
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

// consumerError answers err, which the consumer's own save or removal
// answered, as its class; see [Saving].
func consumerError(op string, family forgeapi.Family, err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrConnectionChanged):
		return ErrConnectionChanged
	case errors.Is(err, ErrNothingSaved):
		return storeFailed(op, family, err, true)
	}
	if refused, ok := errors.AsType[*RefusedError](err); ok {
		return refused
	}
	if own, ok := errors.AsType[*httpwire.Error](err); ok {
		return own
	}
	return outcomeUnknown(op, family, err)
}

// readError answers err, which the custody answered under ctx ahead of any
// write of the request, as its class: the caller's own end, a key it refuses
// as the draft's, and anything else a store failure, which the next request
// meets again only where the custody was shut down.
func readError(ctx context.Context, op string, family forgeapi.Family, err error) error {
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.Is(err, creds.ErrRecordInvalid):
		return fmt.Errorf("%w: the key must be 1 to 256 bytes of UTF-8 with no control character", ErrDraftInvalid)
	}
	return storeFailed(op, family, err, !errors.Is(err, creds.ErrClosed))
}

// report logs err at Warn where it is forgewire's own store failure or
// unknown outcome, naming the operation, family, code and DiagID.
func (c *Connector) report(err error) {
	var fe *forgeapi.Error
	if !errors.As(err, &fe) || !slices.Contains(ownOps, fe.Op) {
		return
	}
	switch fe.Code {
	case forgeapi.CodeStoreFailed:
		c.logger().Warn("forgewire credential store failed", "op", fe.Op, "family", fe.Family.String(),
			"code", fe.Code, "retryable", fe.Retryable, "diag_id", fe.DiagID)
	case forgeapi.CodeOutcomeUnknown:
		c.logger().Warn("forgewire write outcome unknown", "op", fe.Op, "family", fe.Family.String(),
			"code", fe.Code, "diag_id", fe.DiagID)
	}
}

// storeFailed answers a store failure with nothing written as
// [forgeapi.CodeStoreFailed] with a fresh DiagID, holding err.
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
// inside [forgeapi.CodeOutcomeUnknown] with a fresh DiagID, holding cause for
// errors.Is alone.
func outcomeUnknown(op string, family forgeapi.Family, cause error) error {
	id := diagID()
	return &forgeapi.Error{
		Op: op, Code: forgeapi.CodeOutcomeUnknown, Family: family, Kind: forgeapi.KindTransient, Retryable: true,
		Message: textOutcomeUnknown, DiagID: id, Refusal: errors.Join(ErrOutcomeUnknown, cause),
	}
}

// diagID is 64 random bits in base32 with no padding,
// [forgeapi.DiagIDLength] characters, as the base spells its own.
func diagID() string {
	var raw [8]byte
	_, _ = rand.Read(raw[:]) // crypto/rand.Read never answers an error
	return base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw[:])
}
