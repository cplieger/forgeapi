package forgeapi

import (
	"context"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// fullCommitID reports a full commit id as every forge records one: lower
// hex, 40 digits under SHA-1 and 64 under SHA-256.
func fullCommitID(id string) bool {
	if len(id) != 40 && len(id) != 64 {
		return false
	}
	for _, r := range id {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

// keySHA is the query and body key every family names a commit id by.
const keySHA = "sha"

// commitMismatch is the refusal of an answer, on exchange ex, that names no
// full commit id where one is wanted, or another commit than the one asked
// for.
func commitMismatch(ctx context.Context, core *transport.Conn, op string, ex transport.Exchange, answer *transport.Response) error {
	return core.Fail(ctx, op, ex, answer, CodeAnswerMismatch, codes.KindUpstream,
		"the forge answered no full commit id, or another commit than the one asked for")
}
