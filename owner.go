package forgeapi

import (
	"context"
	"strings"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// ownerVariant is the ResolveOwner variant login selects: GitLab's namespace
// route reads a login of digits alone as a numeric id, so that one is
// resolved by name instead.
func ownerVariant(login string) string {
	if strings.Trim(login, "0123456789") == "" {
		return "ResolveOwner:digits"
	}
	return "ResolveOwner:login"
}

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
