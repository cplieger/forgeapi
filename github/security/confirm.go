package security

import (
	"context"
	"net/http"
	"slices"
	"strconv"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// closed is each class's closed states, as each alert schema lists them.
var closed = map[Class][]State{
	ClassCode:       {StateDismissed, StateFixed},
	ClassDependency: {StateDismissed, StateFixed, StateAutoDismissed},
	ClassSecret:     {StateResolved},
}

// ConfirmFinding reads stored alert id of class in repo, for a caller about
// to record it resolved because a whole walk lacked it: open answers
// [PresenceOpen], a closed state [PresenceClosed], any other state
// [PresenceUnknown] with no error. A code or Dependabot 404 is followed by
// the role read [ListFindings] makes on a 403: an account holding the
// class's role answers [PresenceGone], one below it
// [forgeapi.CodeRoleRequired], and a repository GitHub no longer serves its
// own refusal; an answer naming no role is [PresenceUnknown]. A secret 404
// is [forgeapi.CodeAnswerAmbiguous] and a 403 [ListFindings]' refusal, so a
// role, plan or scope the credential lost is an error, never a departure.
// ClassUnknown, and an id that is not an alert number, are refused
// [forgeapi.CodeRequestInvalid] before any request.
//
// Per forge:
//
//	GitHub   GET /repos/{owner}/{repo}/code-scanning/alerts/{alert_number}, GET /repos/{owner}/{repo}/dependabot/alerts/{alert_number} or GET /repos/{owner}/{repo}/secret-scanning/alerts/{alert_number}?hide_secret=true, by the class; on a 403 that is not a limit, or a code or Dependabot 404, then GET /repos/{owner}/{repo}, whose permissions name the account's role; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 3 requests
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	security.ConfirmFinding:code  GitHub core, estimate 1, 1 point (ClassCode)
//	security.ConfirmFinding:dependency  GitHub core, estimate 1, 1 point (ClassDependency)
//	security.ConfirmFinding:secret  GitHub core, estimate 1, 1 point (ClassSecret)
func ConfirmFinding(ctx context.Context, c *forgeapi.Client, repo forgeapi.RepoRef, class Class, id string) (Presence, error) {
	if class.variant() == "" {
		return PresenceUnknown, seam.Invalid(seam.Say("no alert class named"))
	}
	if n, err := strconv.Atoi(id); err != nil || n < 1 || strconv.Itoa(n) != id {
		return PresenceUnknown, seam.Invalid(seam.Say("the id is not an alert number"))
	}
	segments, err := seam.RepoSegments(repo)
	if err != nil {
		return PresenceUnknown, err
	}
	x := seam.Of(c)
	var problem wireProblem
	var w struct {
		State  string `json:"state"`
		Number int    `json:"number"`
	}
	call := &seam.Call{
		Variant: class.variant(), Segments: append(segments, id), Query: class.query(),
		Answers: []int{http.StatusForbidden, http.StatusNotFound}, Problem: &problem,
	}
	a, err := x.Read(ctx, opConfirmFinding, call, &w)
	switch {
	case err != nil:
		return PresenceUnknown, err
	case a.Status >= http.StatusBadRequest:
		return refusal(ctx, x, class, segments, a, problem.Message, true)
	case alertID(w.Number) != id:
		return PresenceUnknown, a.Refuse(forgeapi.CodeAnswerMismatch, seam.Say("the answer names another alert than the number asked for"))
	}
	switch state := states[w.State]; {
	case state == StateOpen:
		return PresenceOpen, nil
	case slices.Contains(closed[class], state):
		return PresenceClosed, nil
	}
	return PresenceUnknown, nil
}
