package merge

import "testing"

func TestTheStatesHaveNames(t *testing.T) {
	for state, want := range map[EntryState]string{EntryUnknown: "unknown", EntryNone: "none", EntryWaiting: "waiting", EntryChecking: "checking", EntryMergeable: "mergeable", EntryUnmergeable: "unmergeable", EntryLocked: "locked", 99: "unknown"} {
		if got := state.String(); got != want {
			t.Errorf("EntryState %d = %q, want %q", int(state), got, want)
		}
	}
	for state, want := range map[OutcomeState]string{OutcomeUnknown: "unknown", OutcomeMerged: "merged", OutcomeEnqueued: "enqueued", OutcomeAccepted: "accepted", OutcomeArmed: "armed", OutcomeNotQueued: "not_queued", OutcomeRefused: "refused", -1: "unknown"} {
		if got := state.String(); got != want {
			t.Errorf("OutcomeState %d = %q, want %q", int(state), got, want)
		}
	}
}
