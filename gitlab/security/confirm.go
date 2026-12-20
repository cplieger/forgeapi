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

// ConfirmFinding reads finding id, gid://gitlab/Vulnerability/<n>, for a
// caller about to record it resolved because a [CoverageComplete] answer
// lacked it: detected or confirmed is [PresenceOpen], resolved or dismissed
// [PresenceClosed], another state [PresenceUnknown], and a 404 [PresenceGone],
// since GitLab finds the record before it checks access
// (ee/lib/api/helpers/vulnerabilities_helpers.rb:6-14 at v19.6.3-ee). Any
// other refusal is an error; an id of another form is [forgeapi.CodeRequestInvalid].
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
func ConfirmFinding(ctx context.Context, c *forgeapi.Client, id string) (_ Presence, err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	n, ok := globalNumber(id)
	if !ok {
		return PresenceUnknown, seam.Invalid(seam.Say("the id is no GitLab vulnerability global id"))
	}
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

// globalNumber is the number vulnerability global id id ends in, false for
// an id of another form.
func globalNumber(id string) (string, bool) {
	n, ok := strings.CutPrefix(id, gidPrefix)
	v, err := strconv.ParseInt(n, 10, 64)
	return n, ok && err == nil && v > 0 && strconv.FormatInt(v, 10) == n
}
