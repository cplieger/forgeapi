package forgeapi

import (
	"slices"
	"testing"
	"time"
)

// heldNeeds is evidence carrying a slice, which every answer must hand out
// fresh.
func heldNeeds() Evidence {
	return Evidence{Source: EvidenceMetadata, Detail: "held", Needs: []string{"read_api", "Metadata: Read"}}
}

// TestASupportAnswerIsACopy edits the first caller's Evidence.Needs on every
// support answer of the three scopes and reads the second caller's.
func TestASupportAnswerIsACopy(t *testing.T) {
	v := verdict{s: SupportUnknown, ev: heldNeeds()}
	conn := ConnectionCaps{
		fields:  map[Field]verdict{"field": v},
		caps:    map[ConnectionCap]verdict{CapRerunChecks: v},
		rerunEv: heldNeeds(),
	}
	grant := GrantCaps{caps: map[GrantCap]verdict{CapReadMergeState: v}, reaches: &v, holds: map[string]verdict{"push": v}}
	repo := RepoAffordances{caps: map[RepoCap]verdict{CapCanPush: v}}
	for name, answer := range map[string]func() Evidence{
		"ConnectionCaps.Field":      func() Evidence { return evidenceOf(conn.Field("field")) },
		"ConnectionCaps.Support":    func() Evidence { return evidenceOf(conn.Support(CapRerunChecks)) },
		"ConnectionCaps.RerunScope": func() Evidence { return evidenceOf(conn.RerunScope()) },
		"GrantCaps.Support":         func() Evidence { return evidenceOf(grant.Support(CapReadMergeState)) },
		"GrantCaps.Reaches":         func() Evidence { return evidenceOf(grant.Reaches()) },
		"GrantCaps.Holds":           func() Evidence { return evidenceOf(grant.Holds("push")) },
		"RepoAffordances.Support":   func() Evidence { return evidenceOf(repo.Support(CapCanPush)) },
	} {
		t.Run(name, func(t *testing.T) {
			answer().Needs[0] = "edited"
			if got, want := answer().Needs, heldNeeds().Needs; !slices.Equal(got, want) {
				t.Errorf("%s Needs after an edit of the first answer = %v, want %v", name, got, want)
			}
		})
	}
}

// TestCapsAnswersACopy edits the first Caps answer's pacing windows on a walked
// github.com client, whose scope detection holds, and reads the second answer.
func TestCapsAnswersACopy(t *testing.T) {
	driver, err := githubOpen(&Connection{WebBaseURL: "https://github.com", Credential: githubTestCredential{}}, time.Now)
	if err != nil {
		t.Fatalf("Setup: githubOpen(github.com) = %v", err)
	}
	t.Cleanup(driver.core.Close)
	held := driver.capsOf(EvidenceMetadata, "read")
	driver.holdCaps(&held)
	client := &Client{d: driver}
	first := client.Caps()
	if len(first.Pacing.Writes) == 0 {
		t.Fatal("Setup: github.com's Caps carries no pacing windows")
	}
	want := first.Pacing.Writes[0]
	first.Pacing.Writes[0] = Window{Limit: 1}
	if got := client.Caps().Pacing.Writes[0]; got != want {
		t.Errorf("Caps().Pacing.Writes[0] after an edit of the first answer = %+v, want %+v", got, want)
	}
}

// TestAKeyWithNoVerdictIsUnknown asks each scope for a key it holds nothing
// for: SupportUnknown with zero evidence, never a wrong green.
func TestAKeyWithNoVerdictIsUnknown(t *testing.T) {
	var conn ConnectionCaps
	var grant GrantCaps
	var repo RepoAffordances
	for name, got := range map[string]Support{
		"Field":           verdictOf(conn.Field("unheld")),
		"Support":         verdictOf(conn.Support(CapPacing)),
		"GrantCaps":       verdictOf(grant.Support(CapReadMergeState)),
		"RepoAffordances": verdictOf(repo.Support(CapHasIssues)),
	} {
		if got != SupportUnknown {
			t.Errorf("%s on a zero scope = %v, want %v", name, got, SupportUnknown)
		}
	}
	if scope, ev := conn.RerunScope(); scope != RerunScopeUnknown || ev.Source != EvidenceUnknown {
		t.Errorf("RerunScope() on a zero scope = %v, %+v, want unknown with zero evidence", scope, ev)
	}
}

// TestAProbeAnswerNotAskedForIsUnknown holds Reaches and Holds to
// SupportUnknown, with evidence saying no probe named them, where GrantCaps
// was not called WithProbe naming them.
func TestAProbeAnswerNotAskedForIsUnknown(t *testing.T) {
	yes := verdict{s: SupportYes, ev: Evidence{Source: EvidenceProbe, Detail: "probed"}}
	for name, tc := range map[string]struct {
		grant  GrantCaps
		answer func(GrantCaps) (Support, Evidence)
		want   Support
		source EvidenceSource
	}{
		"reaches_unprobed": {GrantCaps{}, GrantCaps.Reaches, SupportUnknown, EvidenceDefault},
		"holds_unprobed":   {GrantCaps{holds: map[string]verdict{"push": yes}}, func(g GrantCaps) (Support, Evidence) { return g.Holds("admin") }, SupportUnknown, EvidenceDefault},
		"reaches_probed":   {GrantCaps{reaches: &yes}, GrantCaps.Reaches, SupportYes, EvidenceProbe},
		"holds_probed":     {GrantCaps{holds: map[string]verdict{"push": yes}}, func(g GrantCaps) (Support, Evidence) { return g.Holds("push") }, SupportYes, EvidenceProbe},
	} {
		t.Run(name, func(t *testing.T) {
			s, ev := tc.answer(tc.grant)
			if s != tc.want || ev.Source != tc.source || ev.Detail == "" {
				t.Errorf("answer = %v, %+v, want %v from %q with a detail", s, ev, tc.want, tc.source)
			}
		})
	}
}
