package security_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/gitlab/gitlabtest"
	"github.com/cplieger/forgeapi/v3/gitlab/security"
)

// Expected values: the mutations, inputs, services and refusals cited on
// gitlabtest.Security.write and transition, read at v19.6.3-ee.

const findingID = "gid://gitlab/Vulnerability/41"

// writer is a fake holding finding 41 in state, with an account that
// writes it.
func writer(t *testing.T, state string) *gitlabtest.Fake {
	t.Helper()
	v := sast(project.Selector, "HIGH")
	v.ID, v.State = 41, state
	f := instance(t, v)
	f.SetUser(&gitlabtest.User{ID: 1, NamespaceID: 90, Username: "example-user", Name: "Example User"})
	return f
}

// mutation is the one state mutation f received after the first from.
func mutation(t *testing.T, f *gitlabtest.Fake, from int) (query string, vars map[string]any) {
	t.Helper()
	docs := documents(f, from)
	if len(docs) != 1 {
		t.Fatalf("sent %d documents, want one mutation", len(docs))
	}
	var body struct {
		Variables map[string]any `json:"variables"`
		Query     string         `json:"query"`
	}
	if err := json.Unmarshal([]byte(docs[0].Body), &body); err != nil {
		t.Fatalf("the mutation body %q: %v", docs[0].Body, err)
	}
	return body.Query, body.Variables
}

func TestSetStateSendsTheStatesMutation(t *testing.T) {
	for _, tc := range []struct {
		name, from, field string
		change            security.StateChange
		want              security.State
	}{
		{name: "confirm", from: "DETECTED", field: "vulnerabilityConfirm", change: security.StateChange{State: security.StateConfirmed}, want: security.StateConfirmed},
		{name: "resolve", from: "CONFIRMED", field: "vulnerabilityResolve", change: security.StateChange{State: security.StateResolved, Comment: "fixed in main"}, want: security.StateResolved},
		{name: "dismiss", from: "DETECTED", field: "vulnerabilityDismiss", change: security.StateChange{State: security.StateDismissed, Reason: security.ReasonUsedInTests}, want: security.StateDismissed},
		{name: "revert", from: "RESOLVED", field: "vulnerabilityRevertToDetected", change: security.StateChange{State: security.StateOpen}, want: security.StateOpen},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := writer(t, tc.from)
			n := len(f.Requests())
			got, err := security.SetState(t.Context(), f.Client(t, token), findingID, tc.change)
			if err != nil {
				t.Fatalf("SetState = %v", err)
			}
			q, vars := mutation(t, f, n)
			if !strings.HasPrefix(q, "mutation ") || !strings.Contains(q, tc.field+`(input: {id: "`+findingID+`"`) {
				t.Errorf("the document %q is not %s on the finding", q, tc.field)
			}
			if c, _ := vars["comment"].(string); c != tc.change.Comment {
				t.Errorf("comment = %q, want %q", c, tc.change.Comment)
			}
			if got.State != tc.want || got.ID != findingID {
				t.Errorf("SetState = %+v, want %v on %s", got, tc.want, findingID)
			}
			if got.UpdatedAt.IsZero() {
				t.Error("UpdatedAt is zero, want the change's time")
			}
		})
	}
}

func TestADismissalSendsItsReasonAndReadsWhoDismissed(t *testing.T) {
	f := writer(t, "DETECTED")
	got, err := security.SetState(t.Context(), f.Client(t, token), findingID,
		security.StateChange{State: security.StateDismissed, Reason: security.ReasonFalsePositive, Comment: "not reachable"})
	if err != nil {
		t.Fatalf("SetState = %v", err)
	}
	q, _ := mutation(t, f, 0)
	if !strings.Contains(q, "dismissalReason: FALSE_POSITIVE") {
		t.Errorf("the document %q sends no FALSE_POSITIVE reason", q)
	}
	if got.Reason != security.ReasonFalsePositive || got.StateComment != "not reachable" || got.DismissedBy == nil ||
		got.DismissedBy.Username != "example-user" || got.DismissedAt.IsZero() {
		t.Errorf("SetState = %+v, want dismissed as a false positive by example-user with the comment", got)
	}
}

// RevertToDetectedService clears every person and time the other states set
// (revert_to_detected_service.rb:7).
func TestARevertClearsWhoConfirmedResolvedAndDismissed(t *testing.T) {
	f := writer(t, "DETECTED")
	c := f.Client(t, token)
	if _, err := security.SetState(t.Context(), c, findingID, security.StateChange{State: security.StateConfirmed}); err != nil {
		t.Fatalf("SetState(confirmed) = %v", err)
	}
	got, err := security.SetState(t.Context(), c, findingID, security.StateChange{State: security.StateOpen})
	if err != nil {
		t.Fatalf("SetState(open) = %v", err)
	}
	if got.ConfirmedBy != nil || !got.ConfirmedAt.IsZero() || got.ResolvedBy != nil || got.DismissedBy != nil {
		t.Errorf("SetState(open) = %+v, want no person or time but UpdatedAt", got)
	}
}

func TestAnInputGitLabCannotTakeIsRefusedBeforeAnyRequest(t *testing.T) {
	for _, tc := range []struct {
		id     string
		name   string
		change security.StateChange
	}{
		{name: "unknown_state", id: findingID, change: security.StateChange{}},
		{name: "reason_off_a_dismissal", id: findingID, change: security.StateChange{State: security.StateResolved, Reason: security.ReasonAcceptableRisk}},
		{name: "reason_outside_the_five", id: findingID, change: security.StateChange{State: security.StateDismissed, Reason: security.Reason(99)}},
		{name: "comment_over_50000", id: findingID, change: security.StateChange{State: security.StateConfirmed, Comment: strings.Repeat("é", 50_001)}},
		{name: "project_id", id: "gid://gitlab/Project/41", change: security.StateChange{State: security.StateConfirmed}},
		{name: "bare_number", id: "41", change: security.StateChange{State: security.StateConfirmed}},
		{name: "zero", id: "gid://gitlab/Vulnerability/0", change: security.StateChange{State: security.StateConfirmed}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := writer(t, "DETECTED")
			c := f.Client(t, token)
			n := len(f.Requests())
			_, err := security.SetState(t.Context(), c, tc.id, tc.change)
			if e := asError(t, err); e.Code != forgeapi.CodeRequestInvalid {
				t.Errorf("SetState = %v, want request_invalid", e)
			}
			if got := f.Requests()[n:]; len(got) != 0 {
				t.Errorf("sent %v, want nothing", got)
			}
		})
	}
	t.Run("comment_at_50000", func(t *testing.T) {
		f := writer(t, "DETECTED")
		if _, err := security.SetState(t.Context(), f.Client(t, token), findingID,
			security.StateChange{State: security.StateConfirmed, Comment: strings.Repeat("é", 50_000)}); err != nil {
			t.Errorf("SetState = %v, want the comment at GitLab's maximum sent", err)
		}
	})
}

// GitLab raises one message, with null data at the field, for a finding that
// does not exist, one the role may not change and a token without the api
// scope, before the service runs, so the write changed nothing.
func TestTheResourceRefusalIsAmbiguousAndChangesNothing(t *testing.T) {
	for _, tc := range []struct {
		set  func(*gitlabtest.Fake)
		name string
		id   string
	}{
		{name: "missing", id: "gid://gitlab/Vulnerability/42"},
		{name: "role", id: findingID, set: func(f *gitlabtest.Fake) {
			v := sast(project.Selector, "LOW")
			v.ID, v.Hidden = 43, true
			f.Security.Add(&v)
		}},
		{name: "read_api_token", id: findingID, set: func(f *gitlabtest.Fake) {
			f.SetUser(&gitlabtest.User{ID: 1, NamespaceID: 90, Username: "example-user", Name: "Example User", Scopes: []string{"read_api"}})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := writer(t, "DETECTED")
			if tc.set != nil {
				tc.set(f)
			}
			id := tc.id
			if tc.name == "role" {
				id = "gid://gitlab/Vulnerability/43"
			}
			_, err := security.SetState(t.Context(), f.Client(t, token), id, security.StateChange{State: security.StateConfirmed})
			e := asError(t, err)
			if e.Code != forgeapi.CodeAnswerAmbiguous || e.Kind != forgeapi.KindNotFound {
				t.Errorf("SetState = %v (%v), want answer_ambiguous, not found", e, e.Kind)
			}
			if got, _ := security.ConfirmFinding(t.Context(), f.Client(t, token), findingID); got != security.PresenceOpen {
				t.Errorf("finding 41 reads %v after the refusal, want it still open", got)
			}
		})
	}
}

func TestAFineGrainedWriteDenialNamesThePermission(t *testing.T) {
	f := writer(t, "DETECTED")
	f.Security.SetFineGrained(true, true)
	_, err := security.SetState(t.Context(), f.Client(t, token), findingID, security.StateChange{State: security.StateResolved})
	e := asError(t, err)
	if e.Code != forgeapi.CodeScopeInsufficient || !slices.Equal(e.Needs, []string{"Vulnerability: Resolve"}) {
		t.Errorf("SetState = %v (needs %v), want scope_insufficient needing Vulnerability: Resolve", e, e.Needs)
	}
	f.Security.SetWriteGrant(true)
	if _, err := security.SetState(t.Context(), f.Client(t, token), findingID, security.StateChange{State: security.StateResolved}); err != nil {
		t.Errorf("SetState with the grant = %v", err)
	}
}

// A finding already in the state is answered as it stands, with no change
// recorded (base_state_transition_service.rb:15, confirm_service.rb:23-25).
func TestASetToTheCurrentStateAnswersItAsItStands(t *testing.T) {
	f := writer(t, "CONFIRMED")
	got, err := security.SetState(t.Context(), f.Client(t, token), findingID, security.StateChange{State: security.StateConfirmed})
	if err != nil || got.State != security.StateConfirmed {
		t.Errorf("SetState = (%+v, %v), want confirmed", got, err)
	}
	if !got.ConfirmedAt.IsZero() || got.ConfirmedBy != nil {
		t.Errorf("SetState = %+v, want no confirmation recorded", got)
	}
}

func TestTheStateWritesCarryTheWriteMark(t *testing.T) {
	f := writer(t, "DETECTED")
	var writes []bool
	c := f.Client(t, token, forgeapi.WithAttemptHook(forgeapi.AttemptHook{Before: func(_ context.Context, a forgeapi.Attempt) error {
		if a.Op == "security.SetState" {
			writes = append(writes, a.Write)
		}
		return nil
	}}))
	if _, err := security.SetState(t.Context(), c, findingID, security.StateChange{State: security.StateConfirmed}); err != nil {
		t.Fatalf("SetState = %v", err)
	}
	if !slices.Equal(writes, []bool{true}) {
		t.Errorf("attempts marked %v, want one write", writes)
	}
}
