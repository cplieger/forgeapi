package forgeapi

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/transport"
	"github.com/cplieger/go/core/masked"
)

// Expected values: Error.Anonymous's godoc: an answered error carries its
// client's posture and is the caller's own, sharing nothing with the error it
// was answered from.

// One stored refusal answered twice answers two errors sharing nothing: an
// edit to one answer's slices, its move, the move's destination or the
// failure it was built from reaches neither another answer nor the stored
// refusal.
func TestAnErrorAnsweredTwiceSharesNothing(t *testing.T) {
	f := transport.Local(CodeRepoRefStale, "the repository moved")
	f.Kind, f.Needs = codes.KindMoved, []transport.Quoted{transport.Own("repo")}
	f.Evidence.Needs = []transport.Quoted{transport.Own("read:org")}
	held := movedError(f, 7, &Repository{
		Topics: []string{"go"}, Affordances: RepoAffordances{MergeStrategies: []string{"squash"}},
	})
	first, second := held.of(true), held.of(true)
	first.Needs[0], first.Evidence.Needs[0] = "edited", "edited"
	first.Moved.ForgeID, first.Moved.To.Description = 8, "edited"
	first.Moved.To.Topics[0], first.Moved.To.Affordances.MergeStrategies[0] = "edited", "edited"
	for name, e := range map[string]*Error{"the second answer": second, "the stored refusal": held} {
		to := e.Moved.To
		if e.Needs[0] != "repo" || e.Evidence.Needs[0] != "read:org" || e.Moved.ForgeID != 7 ||
			to.Description != "" || to.Topics[0] != "go" || to.Affordances.MergeStrategies[0] != "squash" {
			t.Errorf("%s = %+v, moved %+v to %+v, want it untouched by an edit to the first answer", name, e, e.Moved, to)
		}
	}
	first.origin.Moved.ForgeID = 9
	if third := held.of(false); third.Moved.ForgeID != 7 {
		t.Errorf("a third answer after an edit to the first answer's own failure = moved id %d, want 7", third.Moved.ForgeID)
	}
	if !first.Anonymous || !second.Anonymous || held.Anonymous {
		t.Errorf("Anonymous = %v and %v answered, %v stored; want true, true and false", first.Anonymous, second.Anonymous, held.Anonymous)
	}
}

// A merge outcome's refusal and follow-up carry the posture of the client
// answering them, each as its own copy.
func TestAMergeOutcomesErrorsCarryTheClientsPosture(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(srv.Close)
	opts := []Option{WithPlaintextHTTP(true), WithPrivateAddresses(true)}
	for name, anonymous := range map[string]bool{"anonymous": true, "credentialed": false} {
		t.Run(name, func(t *testing.T) {
			conn := Connection{WebBaseURL: srv.URL, Family: FamilyGitHub, Anonymous: anonymous}
			if !anonymous {
				src, err := NewStaticSource(conn, masked.NewSecret("merge-token"), opts...)
				if err != nil {
					t.Fatalf("Setup: NewStaticSource: %v", err)
				}
				conn.Credential = src
			}
			client, err := Open(t.Context(), conn, opts...)
			if err != nil {
				t.Fatalf("Setup: Open: %v", err)
			}
			t.Cleanup(client.Close)
			refusal, followup := localError(CodeMergePending, "a merge is pending"), localError(CodeOutcomeUnknown, "the outcome is unknown")
			got := client.outcome(MergeOutcome{Refusal: refusal, Followup: followup})
			if got.Refusal.Anonymous != anonymous || got.Followup.Anonymous != anonymous {
				t.Errorf("outcome = refusal Anonymous %v, follow-up %v; want %v", got.Refusal.Anonymous, got.Followup.Anonymous, anonymous)
			}
			if got.Refusal == refusal || got.Followup == followup {
				t.Error("outcome answered the errors it was given, want copies of its own")
			}
		})
	}
}
