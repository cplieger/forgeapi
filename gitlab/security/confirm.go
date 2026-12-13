package security

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// gidPrefix is the global id form of a vulnerability.
const gidPrefix = "gid://gitlab/Vulnerability/"

// ConfirmFinding reads stored finding id, its global id
// gid://gitlab/Vulnerability/<n>, for a caller about to record it resolved
// because a [CoverageComplete] answer of its scope and class lacked it:
// detected or confirmed answers [PresenceOpen], resolved or dismissed
// [PresenceClosed], any other state [PresenceUnknown] with no error, and a
// 404 [PresenceGone], since GitLab looks the record up before it checks
// access (ee/lib/api/helpers/vulnerabilities_helpers.rb:6-14 at
// v19.6.3-ee). A 403, a 401 and every other refusal are the base's
// mapping, so lost access is an error, never a departure. An id of
// another form is refused [forgeapi.CodeRequestInvalid] before any
// request.
//
// Per forge:
//
//	GitHub   no route: this product carries no such verb, so the call is refused
//	GitLab   GET /vulnerabilities/{id} with the number the finding's global id ends in, reading only its id and state: detected or confirmed open, resolved or dismissed closed, a 404 gone, 1 request
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	security.ConfirmFinding  GitLab throttle_authenticated_api, estimate 1
func ConfirmFinding(ctx context.Context, c *forgeapi.Client, id string) (Presence, error) {
	n, ok := strings.CutPrefix(id, gidPrefix)
	if v, err := strconv.ParseInt(n, 10, 64); !ok || err != nil || v <= 0 || strconv.FormatInt(v, 10) != n {
		return PresenceUnknown, seam.Invalid(seam.Say("the id is no GitLab vulnerability global id"))
	}
	x := seam.Of(c)
	var w struct {
		State string `json:"state"`
		ID    int64  `json:"id"`
	}
	a, err := x.Read(ctx, opConfirmFinding, &seam.Call{Segments: []string{n}, Answers: []int{http.StatusNotFound}}, &w)
	switch {
	case err != nil:
		return PresenceUnknown, err
	case a.Status == http.StatusNotFound:
		return PresenceGone, nil
	case strconv.FormatInt(w.ID, 10) != n:
		return PresenceUnknown, a.Refuse(forgeapi.CodeAnswerMismatch, seam.Say("the answer names another vulnerability than the id asked for"))
	}
	// The REST entity spells the state in lower case
	// (ee/lib/api/entities/vulnerability.rb:10).
	switch w.State {
	case "detected", "confirmed":
		return PresenceOpen, nil
	case "resolved", "dismissed":
		return PresenceClosed, nil
	}
	x.Unmapped(seam.Say("vulnerability state"), w.State)
	return PresenceUnknown, nil
}
