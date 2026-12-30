package forgewire

import (
	"context"
	"errors"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
)

// revoke ends r's token at its forge and answers whether it ended. One that a person
// made ends only where r asks for it. That, and a kind the forge gives no way to end
// with what the record holds, answer false with no line; any other failure answers
// false with one Warn line naming the family, the code and a DiagID. Nothing is kept to
// retry it.
func (c *Connector) revoke(ctx context.Context, r *Removing) bool {
	// A sign-in whose token does not rotate is static too, and names its application.
	if r.Record.Kind == forgeapi.CredKindStatic && r.Record.ClientID == "" && !r.EndToken {
		return false
	}
	err := creds.RevokeRecord(ctx, revokeAt(r), r.Record, c.options(r.Reach)...)
	var fe *forgeapi.Error
	isErr := errors.As(err, &fe)
	switch {
	case err == nil:
		return true
	case isErr && fe.Code == forgeapi.CodeGrantUnsupported:
		return false
	}
	code, kind, id := "", forgeapi.KindUnknown, diagID()
	if isErr {
		code, kind = fe.Code, fe.Kind
		if fe.DiagID != "" {
			id = fe.DiagID
		}
	}
	c.logger().Warn("forgewire.revoke.failed", "op", opRemove, "family", r.Record.Family.String(),
		"code", code, "kind", kind.String(), "diag_id", id)
	return false
}
