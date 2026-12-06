package giteawire

import (
	"net/http"

	"github.com/cplieger/forgeapi/v4/internal/codes"
	"github.com/cplieger/forgeapi/v4/internal/limits"
	"github.com/cplieger/forgeapi/v4/internal/transport"
)

// Mapper is the family's error mapping, by status and the throttle header. No
// cell reads the body's members: these products name a missing scope in message
// text only. An archived repository (423) is a permanent refusal an operator
// lifts, never retried or reported as a conflict, because no rebase and no
// re-read reaches that state. An unmapped status stays upstream and is never
// guessed.
func Mapper(_ string, status int, header http.Header, _ transport.Member) transport.Verdict {
	kind, code := statusMapped(status, header)
	return transport.Verdict{Kind: kind, Code: code}
}

func statusMapped(status int, header http.Header) (kind codes.Kind, code string) {
	switch status {
	case http.StatusUnauthorized:
		return codes.KindUnauthorized, ""
	case http.StatusForbidden:
		if r, _ := limits.Read(limits.ProductGitea, status, header, nil); r.Limited {
			return codes.KindRateLimited, ""
		}
		return codes.KindForbidden, ""
	case http.StatusNotFound:
		// One REST status carries no evidence separating a pull request that
		// does not exist from a repository the credential cannot see, so this
		// cell reports the union rather than manufacturing the difference.
		return codes.KindNotFound, codes.RepoOrPRNotVisible
	case http.StatusMethodNotAllowed:
		return codes.KindNotMergeable, codes.NotMergeable
	case http.StatusConflict:
		return codes.KindConflict, ""
	case http.StatusUnprocessableEntity:
		return codes.KindNotMergeable, codes.Validation
	case http.StatusLocked:
		return codes.KindForbidden, codes.RepoArchived
	case http.StatusTooManyRequests:
		return codes.KindRateLimited, ""
	}
	return codes.KindUpstream, ""
}
