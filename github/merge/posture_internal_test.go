package merge

import (
	"errors"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// Expected values: Error.Anonymous's godoc: every error a client answers
// carries that client's posture, a refusal inside a result included.

// An Outcome's refusals are answered as the client answers an error: each its
// own copy carrying that client's posture, and an absent one stays absent.
func TestAnOutcomesRefusalsCarryTheClientsPosture(t *testing.T) {
	f := githubtest.New(t, forgeapi.ProductGitHubCom)
	anonymous, credentialed := f.Client(t, ""), f.Client(t, "outcome-token")
	refused := func(err error) *forgeapi.Error {
		t.Helper()
		fe, ok := errors.AsType[*forgeapi.Error](err)
		if !ok || !fe.Anonymous {
			t.Fatalf("Setup: an anonymous client's refusal = %v, want a *forgeapi.Error with Anonymous true", err)
		}
		return fe
	}
	_, err := anonymous.ReadRepo(t.Context(), forgeapi.ByForgeID(0))
	refusal := refused(err)
	_, err = anonymous.GrantCaps(t.Context())
	followup := refused(err)
	if refusal.Code == followup.Code {
		t.Fatalf("Setup: both refusals carry %q, want two codes", refusal.Code)
	}
	o := Outcome{Refusal: refusal, Followup: followup}
	for _, step := range []struct {
		x         *seam.Conn
		anonymous bool
	}{{seam.Of(credentialed), false}, {seam.Of(anonymous), true}} {
		o.answered(step.x)
		if o.Refusal.Code != refusal.Code || o.Followup.Code != followup.Code ||
			o.Refusal.Anonymous != step.anonymous || o.Followup.Anonymous != step.anonymous {
			t.Errorf("answered = refusal %q Anonymous %v, follow-up %q Anonymous %v; want %q and %q with Anonymous %v",
				o.Refusal.Code, o.Refusal.Anonymous, o.Followup.Code, o.Followup.Anonymous, refusal.Code, followup.Code, step.anonymous)
		}
		if o.Refusal == refusal || o.Followup == followup || !refusal.Anonymous || !followup.Anonymous {
			t.Error("answered kept or edited a refusal it was given, want a copy of its own for each")
		}
	}
	var none Outcome
	none.answered(seam.Of(anonymous))
	if none.Refusal != nil || none.Followup != nil {
		t.Errorf("answered an Outcome with no refusal = %v, %v; want none", none.Refusal, none.Followup)
	}
}
