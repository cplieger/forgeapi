package security

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// commentMax is the most characters a state change's comment holds
// (ee/app/models/vulnerabilities/state_transition.rb:9,14 at v19.6.3-ee).
const commentMax = 50_000

// StateChange is a state write: the state to set, with the comment GitLab
// records on the change and a dismissal's reason.
type StateChange struct {
	// Comment is recorded on the state change, none where empty.
	Comment string
	// State is StateConfirmed, StateResolved, StateDismissed, or StateOpen
	// to revert a finding to detected.
	State State
	// Reason is a dismissal's reason, none where ReasonUnknown; only a
	// dismissal takes one.
	Reason Reason
}

// Status is a finding's state after a write, as GitLab answers it.
type Status struct {
	// UpdatedAt, ConfirmedAt, ResolvedAt and DismissedAt are zero where
	// GitLab sent none; a revert clears all but the first.
	UpdatedAt   time.Time
	ConfirmedAt time.Time
	ResolvedAt  time.Time
	DismissedAt time.Time
	ConfirmedBy *Person
	ResolvedBy  *Person
	DismissedBy *Person
	// ID is the vulnerability's global ID.
	ID           string
	StateComment string
	State        State
	Reason       Reason
}

// writeVariants is each settable state's variant.
var writeVariants = map[State]string{StateConfirmed: "confirm", StateResolved: "resolve", StateDismissed: "dismiss", StateOpen: "revert"}

// reasonNames is each Reason's GraphQL spelling
// (ee/app/graphql/types/vulnerabilities/dismissal_reason_enum.rb at
// v19.6.3-ee).
var reasonNames = map[Reason]string{
	ReasonAcceptableRisk: "ACCEPTABLE_RISK", ReasonFalsePositive: "FALSE_POSITIVE", ReasonMitigatingControl: "MITIGATING_CONTROL",
	ReasonUsedInTests: "USED_IN_TESTS", ReasonNotApplicable: "NOT_APPLICABLE",
}

// SetState sets finding id, gid://gitlab/Vulnerability/<n>, to change's
// state and answers its state after the write, a finding already in the
// state as it stands. GitLab needs the api scope and the state's permission:
// a fine-grained denial is [forgeapi.CodeScopeInsufficient], GitLab's one
// answer for a missing finding, a role that may not change it and a token
// without the api scope [forgeapi.CodeAnswerAmbiguous], the mutation's own errors
// [forgeapi.CodeValidation], an input it cannot take [forgeapi.CodeRequestInvalid].
//
// Per forge:
//
//	GitHub   no route: this product carries no such verb, so the call is refused
//	GitLab   POST /api/graphql, the state's mutation on the finding's global id with the comment (vulnerabilityConfirm, vulnerabilityResolve, vulnerabilityDismiss with its reason, vulnerabilityRevertToDetected for open), answering the vulnerability's state after it, 1 request
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	security.SetState:confirm  GitLab throttle_authenticated_api, estimate 1 (StateConfirmed)
//	security.SetState:resolve  GitLab throttle_authenticated_api, estimate 1 (StateResolved)
//	security.SetState:dismiss  GitLab throttle_authenticated_api, estimate 1 (StateDismissed)
//	security.SetState:revert  GitLab throttle_authenticated_api, estimate 1 (StateOpen)
func SetState(ctx context.Context, c *forgeapi.Client, id string, change StateChange) (_ Status, err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	if _, ok := globalNumber(id); !ok {
		return Status{}, seam.Invalid(seam.Say("the id is no GitLab vulnerability global id"))
	}
	variant, ok := writeVariants[change.State]
	switch {
	case !ok:
		return Status{}, seam.Invalid(seam.Say("a state GitLab cannot set"))
	case utf8.RuneCountInString(change.Comment) > commentMax:
		return Status{}, seam.Invalid(seam.Say("the comment is longer than GitLab's 50,000 characters"))
	}
	slots := map[string][]string{"vulnerability": {id}}
	if change.Reason != ReasonUnknown {
		name, known := reasonNames[change.Reason]
		if !known {
			return Status{}, seam.Invalid(seam.Say("a dismissal reason outside GitLab's five"))
		}
		slots["reason"] = []string{name}
	}
	d := &seam.Doc{Variant: variant, Slots: slots, Vars: map[string]any{}}
	if change.Comment != "" {
		d.Vars["comment"] = change.Comment
	}
	var out map[string]*wireWrite
	a, err := x.Document(ctx, opSetState, d, &out)
	if err != nil {
		return Status{}, err
	}
	var w *wireWrite
	for _, v := range out {
		w = v
	}
	switch {
	case w == nil:
		return Status{}, a.Refuse(forgeapi.CodeValidation, seam.Say("GitLab answered the state change with no payload"))
	case len(w.Errors) > 0:
		return Status{}, a.RefuseQuoting(forgeapi.CodeValidation, seam.Say("GitLab refused the state change"), strings.Join(w.Errors, "; "))
	case w.Vulnerability == nil || w.Vulnerability.ID != id:
		return Status{}, a.Refuse(forgeapi.CodeAnswerMismatch, seam.Say("the answer names another vulnerability than the id asked for"))
	}
	v := w.Vulnerability
	return Status{
		UpdatedAt: zero(v.UpdatedAt), ConfirmedAt: zero(v.ConfirmedAt), ResolvedAt: zero(v.ResolvedAt), DismissedAt: zero(v.DismissedAt),
		ConfirmedBy: v.ConfirmedBy.person(), ResolvedBy: v.ResolvedBy.person(), DismissedBy: v.DismissedBy.person(),
		ID: v.ID, StateComment: v.StateComment,
		State:  member(x, states, seam.Say("vulnerability state"), v.State),
		Reason: member(x, reasons, seam.Say("vulnerability dismissal reason"), v.DismissalReason),
	}, nil
}
