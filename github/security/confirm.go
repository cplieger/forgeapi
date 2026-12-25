package security

import (
	"context"
	"net/http"
	"slices"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// closed is each class's closed states, as each alert schema lists them.
var closed = map[Class][]State{
	ClassCode:       {StateDismissed, StateFixed},
	ClassDependency: {StateDismissed, StateFixed, StateAutoDismissed},
	ClassSecret:     {StateResolved},
}

// ConfirmFinding reads stored alert id of class in repo before a caller
// records it resolved for a whole walk lacking it: open is [PresenceOpen], a
// closed state [PresenceClosed], another [PresenceUnknown]. A code or Dependabot
// 404 takes the 403's role read: the class's role held is [PresenceGone], one
// below it [forgeapi.CodeRoleRequired], no role named [PresenceUnknown]. Any
// other refusal, a secret 404 included, is the error the package doc names;
// ClassUnknown or an id that is no alert number is refused before any request.
//
// Per forge:
//
//	GitHub   GET /repos/{owner}/{repo}/code-scanning/alerts/{alert_number}, GET /repos/{owner}/{repo}/dependabot/alerts/{alert_number} or GET /repos/{owner}/{repo}/secret-scanning/alerts/{alert_number}?hide_secret=true, by the class; on a 403 that is not a limit, or a code or Dependabot 404, then GET /repos/{owner}/{repo}, whose permissions name the account's role; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 3 requests
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Attempt.Variant] names:
//
//	security.ConfirmFinding:code  GitHub core, estimate 1, 1 point (ClassCode)
//	security.ConfirmFinding:dependency  GitHub core, estimate 1, 1 point (ClassDependency)
//	security.ConfirmFinding:secret  GitHub core, estimate 1, 1 point (ClassSecret)
func ConfirmFinding(ctx context.Context, c *forgeapi.Client, repo forgeapi.RepoRef, class Class, id string) (_ Presence, err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	segments, err := target(repo, class, id)
	if err != nil {
		return PresenceUnknown, err
	}
	var problem wireProblem
	var w struct {
		State  string `json:"state"`
		Number int    `json:"number"`
	}
	call := &seam.Call{
		Variant: class.variant(), Segments: segments, Query: class.query(),
		Answers: []int{http.StatusForbidden, http.StatusNotFound}, Problem: &problem,
	}
	a, err := x.Read(ctx, opConfirmFinding, call, &w)
	switch {
	case err != nil:
		return PresenceUnknown, err
	case a.Status >= http.StatusBadRequest:
		return refusal(class, segments[:2], a, problem.Message, true, func(call *seam.Call, into any) error {
			_, err := x.Read(ctx, opConfirmFinding, call, into)
			return err
		})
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
