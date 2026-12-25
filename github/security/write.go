package security

import (
	"context"
	"net/http"
	"strconv"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// StateChange is a state write: the state to set, with the reason and
// comment GitHub takes beside it.
type StateChange struct {
	// Comment is the dismissal or resolution comment, which GitHub keeps
	// for good on a secret alert; a code-scanning or Dependabot reopening
	// takes none.
	Comment string
	// State is StateOpen to reopen, StateDismissed to dismiss a
	// code-scanning or Dependabot alert, or StateResolved to resolve a
	// secret one.
	State State
	// Reason is why it closes, one the class takes; a reopening takes none.
	Reason Reason
	// DismissalRequest asks code scanning to file a dismissal request for
	// a reviewer rather than dismiss.
	DismissalRequest bool
}

// The members of a secret alert's write a GHES instance serves only from
// its floor (GitHub's REST descriptions for enterprise-server 3.19 to
// 3.23).
var (
	floorSecretAssignee = seam.Say("3.20")
	floorSecretValidity = seam.Say("3.22")
)

// body is change as class's request body, or the refusal of a change the
// class does not take.
func (change *StateChange) body(class Class) (map[string]any, error) {
	closing := map[Class]State{ClassCode: StateDismissed, ClassDependency: StateDismissed, ClassSecret: StateResolved}[class]
	reasons := map[Class]map[Reason]string{ClassCode: names(codeReasons), ClassDependency: names(dependabotReasons), ClassSecret: names(secretReasons)}[class]
	reasonKey, commentKey := "dismissed_reason", "dismissed_comment"
	if class == ClassSecret {
		reasonKey, commentKey = "resolution", "resolution_comment"
	}
	if err := change.check(class, closing, reasons); err != nil {
		return nil, err
	}
	body := map[string]any{"state": stateNames[change.State]}
	if change.State == closing {
		body[reasonKey] = reasons[change.Reason]
	}
	if change.Comment != "" {
		body[commentKey] = change.Comment
	}
	if change.DismissalRequest {
		body["create_request"] = true
	}
	return body, nil
}

// check refuses a change class does not take: closing is its closing
// state and reasons its reasons' spellings.
func (change *StateChange) check(class Class, closing State, reasons map[Reason]string) error {
	switch {
	case change.State == StateOpen && change.Reason != ReasonUnknown:
		return seam.Invalid(seam.Say("a reopening takes no reason"))
	case change.State == StateOpen && change.Comment != "" && class != ClassSecret:
		return seam.Invalid(seam.Say("this class's reopening takes no comment"))
	case change.State != StateOpen && change.State != closing:
		return seam.Invalid(seam.Say("a state this class's alert cannot be set to"))
	case change.State == closing && reasons[change.Reason] == "":
		return seam.Invalid(seam.Say("closing needs a reason this class takes"))
	case change.DismissalRequest && (class != ClassCode || change.State != StateDismissed):
		return seam.Invalid(seam.Say("only a code-scanning dismissal files a dismissal request"))
	}
	return nil
}

// alertInto is a destination for class's alert record and the decode of
// what it holds.
func alertInto(x *seam.Conn, repo forgeapi.RepoRef, class Class) (into any, decode func() Finding) {
	repo.Family = forgeapi.FamilyGitHub
	switch class {
	case ClassCode:
		var w wireCodeAlert
		return &w, func() Finding { return codeFinding(x, repo, &w) }
	case ClassDependency:
		var w wireDependabotAlert
		return &w, func() Finding { return dependabotFinding(x, repo, &w) }
	default:
		var w wireSecretAlert
		return &w, func() Finding { return secretFinding(x, repo, &w) }
	}
}

// target is the route segments of alert id in repo, or the refusal of a
// class or id that names no alert, before any request.
func target(repo forgeapi.RepoRef, class Class, id string) ([]string, error) {
	if class.variant() == "" {
		return nil, seam.Invalid(seam.Say("no alert class named"))
	}
	if n, err := strconv.Atoi(id); err != nil || n < 1 || strconv.Itoa(n) != id {
		return nil, seam.Invalid(seam.Say("the id is not an alert number"))
	}
	segments, err := seam.RepoSegments(repo)
	if err != nil {
		return nil, err
	}
	return append(segments, id), nil
}

// exchange is one function's own operation bound to the seam: its write
// and its role read.
type exchange struct {
	write func(*seam.Call, any) (seam.Answer, error)
	read  func(*seam.Call, any) error
}

// send writes body to alert id of class at segments and answers the alert
// as it now stands, a 403 read by [refusal] and a 5xx after the send the
// unknown outcome.
func send(x *seam.Conn, ex exchange, repo forgeapi.RepoRef, class Class, variant string, segments []string, body any) (Finding, error) {
	into, decode := alertInto(x, repo, class)
	var problem wireProblem
	call := &seam.Call{
		Variant: variant, Segments: segments, Body: body, Answers: []int{http.StatusForbidden}, Problem: &problem, Unsettled: true,
	}
	a, err := ex.write(call, into)
	if err != nil {
		return Finding{}, err
	}
	if a.Status == http.StatusForbidden {
		_, err := refusal(class, segments[:2], a, problem.Message, true, ex.read)
		return Finding{}, err
	}
	f := decode()
	if f.ID != segments[2] {
		return Finding{}, a.Refuse(forgeapi.CodeAnswerMismatch, seam.Say("the answer names another alert than the number asked for"))
	}
	return f, nil
}

// SetState sets alert id of class in repo to change's state and answers the
// alert as it now stands. A change the class does not take, a closing with
// no reason of the class's, is refused [forgeapi.CodeRequestInvalid] before
// any request. A 403 answers as [ListFindings]' does; the token needs
// GitHub's security_events scope, or repo for a secret alert, and GitHub's
// refusal of one without it is [forgeapi.CodeScopeInsufficient] with what it
// names. The write is sent once, never retried.
//
// Per forge:
//
//	GitHub   PATCH /repos/{owner}/{repo}/code-scanning/alerts/{alert_number}, PATCH /repos/{owner}/{repo}/dependabot/alerts/{alert_number} or PATCH /repos/{owner}/{repo}/secret-scanning/alerts/{alert_number}, by the class, with the state and its reason and comment, sent once; on a 403 that is not a limit, then GET /repos/{owner}/{repo}, whose permissions name the account's role; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 3 requests
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	security.SetState:code  GitHub core, estimate 1, 5 points (ClassCode)
//	security.SetState:dependency  GitHub core, estimate 1, 5 points (ClassDependency)
//	security.SetState:secret  GitHub core, estimate 1, 5 points (ClassSecret)
func SetState(ctx context.Context, c *forgeapi.Client, repo forgeapi.RepoRef, class Class, id string, change StateChange) (_ Finding, err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	segments, err := target(repo, class, id)
	if err != nil {
		return Finding{}, err
	}
	body, err := change.body(class)
	if err != nil {
		return Finding{}, err
	}
	ex := exchange{
		write: func(call *seam.Call, into any) (seam.Answer, error) { return x.Write(ctx, opSetState, call, into) },
		read:  func(call *seam.Call, into any) error { _, err := x.Read(ctx, opSetState, call, into); return err },
	}
	return send(x, ex, repo, class, class.variant(), segments, body)
}

// Assign replaces the accounts assigned to alert id of class in repo with
// logins, none clearing them, and answers the alert as it now stands. A
// secret alert takes at most one, and from GHES 3.20; more is refused
// [forgeapi.CodeRequestInvalid] before any request. GitHub assigns only an
// account with write access to the repository. Refusals as [SetState]'s.
//
// Per forge:
//
//	GitHub   PATCH /repos/{owner}/{repo}/code-scanning/alerts/{alert_number}, PATCH /repos/{owner}/{repo}/dependabot/alerts/{alert_number} or PATCH /repos/{owner}/{repo}/secret-scanning/alerts/{alert_number}, by the class, with the assignees, or a secret alert's one assignee, sent once; on a 403 that is not a limit, then GET /repos/{owner}/{repo}, whose permissions name the account's role; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 3 requests
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	security.Assign:code  GitHub core, estimate 1, 5 points (ClassCode)
//	security.Assign:dependency  GitHub core, estimate 1, 5 points (ClassDependency)
//	security.Assign:secret  GitHub core, estimate 1, 5 points (ClassSecret)
func Assign(ctx context.Context, c *forgeapi.Client, repo forgeapi.RepoRef, class Class, id string, logins []string) (_ Finding, err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	segments, err := target(repo, class, id)
	if err != nil {
		return Finding{}, err
	}
	body := map[string]any{"assignees": append([]string{}, logins...)}
	if class == ClassSecret {
		if len(logins) > 1 {
			return Finding{}, seam.Invalid(seam.Say("a secret alert takes one assignee"))
		}
		body = map[string]any{keyAssignee: nil}
		if len(logins) == 1 {
			body[keyAssignee] = logins[0]
		}
		if err := x.RequireMember(ctx, opAssign, floorSecretAssignee); err != nil {
			return Finding{}, err
		}
	}
	ex := exchange{
		write: func(call *seam.Call, into any) (seam.Answer, error) { return x.Write(ctx, opAssign, call, into) },
		read:  func(call *seam.Call, into any) error { _, err := x.Read(ctx, opAssign, call, into); return err },
	}
	return send(x, ex, repo, class, class.variant(), segments, body)
}

// SetValidity overrides whether secret alert id in repo still works with v,
// [ValidityActive] or [ValidityInactive], from GHES 3.22, and answers the
// alert as it now stands; [ValidityUnknown] is refused
// [forgeapi.CodeRequestInvalid] before any request, and [ClearValidity]
// clears the override. Refusals as [SetState]'s.
//
// Per forge:
//
//	GitHub   PATCH /repos/{owner}/{repo}/secret-scanning/alerts/{alert_number} with the validity, sent once; on a 403 that is not a limit, then GET /repos/{owner}/{repo}, whose permissions name the account's role; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 3 requests
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	security.SetValidity  GitHub core, estimate 1, 5 points
func SetValidity(ctx context.Context, c *forgeapi.Client, repo forgeapi.RepoRef, id string, v Validity) (_ Finding, err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	if v != ValidityActive && v != ValidityInactive {
		return Finding{}, seam.Invalid(seam.Say("a validity override is active or inactive"))
	}
	segments, err := target(repo, ClassSecret, id)
	if err != nil {
		return Finding{}, err
	}
	if err := x.RequireMember(ctx, opSetValidity, floorSecretValidity); err != nil {
		return Finding{}, err
	}
	ex := exchange{
		write: func(call *seam.Call, into any) (seam.Answer, error) { return x.Write(ctx, opSetValidity, call, into) },
		read:  func(call *seam.Call, into any) error { _, err := x.Read(ctx, opSetValidity, call, into); return err },
	}
	return send(x, ex, repo, ClassSecret, "", segments, map[string]any{"validity": validityNames[v]})
}

// ClearValidity removes secret alert id's validity override in repo, so
// GitHub's own check answers it, and answers the alert as it now stands.
// Refusals as [SetValidity]'s.
//
// Per forge:
//
//	GitHub   PATCH /repos/{owner}/{repo}/secret-scanning/alerts/{alert_number} with a null validity, sent once; on a 403 that is not a limit, then GET /repos/{owner}/{repo}, whose permissions name the account's role; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 3 requests
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	security.ClearValidity  GitHub core, estimate 1, 5 points
func ClearValidity(ctx context.Context, c *forgeapi.Client, repo forgeapi.RepoRef, id string) (_ Finding, err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	segments, err := target(repo, ClassSecret, id)
	if err != nil {
		return Finding{}, err
	}
	if err := x.RequireMember(ctx, opClearValidity, floorSecretValidity); err != nil {
		return Finding{}, err
	}
	ex := exchange{
		write: func(call *seam.Call, into any) (seam.Answer, error) { return x.Write(ctx, opClearValidity, call, into) },
		read:  func(call *seam.Call, into any) error { _, err := x.Read(ctx, opClearValidity, call, into); return err },
	}
	return send(x, ex, repo, ClassSecret, "", segments, map[string]any{"validity": nil})
}
