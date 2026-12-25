package connect

import (
	"context"
	"errors"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
)

// revoke ends rec's token at its forge and answers whether it ended. A kind
// the forge gives no way to end with what the record holds answers false
// with no line; any other failure answers false with one Warn line naming
// the family, the code and a DiagID. Nothing is kept to retry it.
func (c *Connector) revoke(ctx context.Context, rec *creds.Record) bool {
	conn := forgeapi.Connection{WebBaseURL: rec.WebBaseURL, Family: rec.Family}
	var err error
	if c.cfg.Connection != nil {
		conn, err = c.cfg.Connection(ctx, rec)
	}
	if err == nil {
		err = creds.RevokeRecord(ctx, conn, *rec, c.cfg.ClientOptions...)
	}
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
	c.logger().Warn("connect revoke failed", "op", opRemove, "family", rec.Family.String(),
		"code", code, "kind", kind.String(), "diag_id", id)
	return false
}
