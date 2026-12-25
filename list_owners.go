package forgeapi

import (
	"errors"

	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// ownersHeld is the reason a read that failed with err marks the rows a call
// already has: the governor's hold, with the held pool, or the instance's
// throttle. Any other failure is the call's answer.
func ownersHeld(err error) (PartialReason, string, bool) {
	fe, ok := errors.AsType[*transport.Failure](err)
	switch {
	case !ok:
		return PartialUnknown, "", false
	case transport.IsDeferred(err) && fe.Code == CodeReserveHeld:
		return PartialReserveHeld, fe.Pool.String(), true
	case transport.IsThrottled(err):
		return PartialRateLimited, "", true
	}
	return PartialUnknown, "", false
}

// ownerRowOK reports whether a listed owner can be addressed.
func ownerRowOK(o *Owner) bool { return o.ForgeID > 0 && o.Login != "" }
