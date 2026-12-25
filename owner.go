package forgeapi

import (
	"context"
	"errors"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// ownerKindOf is the kind a GitHub or Gitea user record's type names.
func ownerKindOf(recordType string) OwnerKind {
	switch recordType {
	case "User", "Bot":
		return OwnerUser
	case "Organization":
		return OwnerOrg
	}
	return OwnerUnknown
}

// checkedOwner is o, answered on resp for login, once it is the owner login
// named: a positive id and the login itself, ignoring ASCII case as every
// forge's lookup does; every forge's login is ASCII, so no other fold applies. Any other answer is [CodeAnswerMismatch].
func checkedOwner(ctx context.Context, conn *transport.Conn, op string, ex transport.Exchange, resp *transport.Response, login string, o Owner) (Owner, error) {
	if o.ForgeID <= 0 || !transport.EqualASCIIFold(o.Login, login) {
		return Owner{}, conn.Fail(ctx, op, ex, resp, CodeAnswerMismatch, codes.KindUpstream,
			"the owner record names another owner than the login asked for")
	}
	return o, nil
}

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
