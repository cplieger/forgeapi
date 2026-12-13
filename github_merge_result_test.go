package forgeapi

import (
	"strings"
	"testing"
	"time"
)

// The handle GitHub's REST description gives in its merge-async examples.
const resultUUID = "630b9d5e-3f2a-4f7e-8b0c-2d5f9a8c1e42"

const resultPath = mergeAsyncPath + "/" + resultUUID

// mergeStateAnswer is a MergeState answer of repository id, name and the
// pull request's state, its fields per GitHub's public schema
// (PullRequest.state, url, mergeCommit, mergedBy, autoMergeRequest).
func mergeStateAnswer(id, name, state, extra string) string {
	return `{"data":{"rateLimit":{"cost":1,"limit":5000,"nodeCount":1,"remaining":4999,"resetAt":"2026-01-01T00:00:00Z","used":1},` +
		`"repository":{"databaseId":` + id + `,"nameWithOwner":"` + name + `","pullRequest":{"state":"` + state + `","url":"https://github.com/example/example/pull/9"` + extra + `}}}}`
}

// ticketAt is a ticket of provenance minted at at on h's connection for
// pull request 9 of repository 7.
func ticketAt(t *testing.T, h *githubHarness, provenance string, at time.Time) MergeTicket {
	t.Helper()
	h.driver.now = func() time.Time { return at }
	ticket, ok := h.driver.mintTicket(githubBinding{forgeID: mergeRepo, pr: PRRef{Number: 9}}, provenance, resultUUID)
	if !ok {
		t.Fatal("Setup: mintTicket refused the example handle")
	}
	return ticket
}

// Each status GitHub's REST description documents for "Get the result of
// an asynchronous merge" at API version 2026-03-10, its examples' bodies.
func TestGitHubComReadsEachMergeResult(t *testing.T) {
	for _, test := range []struct {
		name, provenance, result, state string
		want                            MergeOutcomeState
		code                            string
		attributed, ticket              bool
	}{
		{name: "pending_own", provenance: githubTicketOwn, result: `{"status":"pending","details":{"message":"Merge request is in progress.","uuid":"` + resultUUID + `","merge_method":"merge","merge_action":"default","expected_head_sha":"` + mergeHead + `","bypass_rules":false}}`, want: MergeAccepted, attributed: true, ticket: true},
		{name: "pending_adopted", provenance: githubTicketAdopted, result: `{"status":"pending","details":{"message":"Merge request is in progress.","uuid":"` + resultUUID + `"}}`, want: MergeAccepted, ticket: true},
		{name: "merged_own", provenance: githubTicketOwn, result: `{"status":"merged","details":{"message":"Pull request was merged.","sha":"` + mergeHead + `"}}`, want: MergeMerged, attributed: true},
		{name: "merged_adopted", provenance: githubTicketAdopted, result: `{"status":"merged","details":{"message":"Pull request was merged.","sha":"` + mergeHead + `"}}`, want: MergeMerged},
		{name: "failed", provenance: githubTicketOwn, result: `{"status":"failed","details":{"message":"Merge conflict: the pull request could not be merged."}}`, want: MergeRefused, code: CodeMergeRefused},
		{name: "enqueued_open", provenance: githubTicketOwn, result: `{"status":"enqueued","details":{"message":"Pull request is in the merge queue."}}`, state: "OPEN", want: MergeRouted, attributed: true},
		{name: "enqueued_merged_since", provenance: githubTicketOwn, result: `{"status":"enqueued","details":{"message":"Pull request is in the merge queue."}}`, state: "MERGED", want: MergeMerged},
	} {
		t.Run(test.name, func(t *testing.T) {
			answers := map[string]mergeAnswer{resultPath: {body: test.result}}
			if test.state != "" {
				answers["MergeState"] = mergeAnswer{body: mergeStateAnswer("7", githubTestSelector, test.state, "")}
			}
			h, s := newMergeHarness(t, true, answers)
			accepted := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
			ticket := ticketAt(t, h, test.provenance, accepted)
			h.driver.now = func() time.Time { return accepted.Add(time.Hour) }
			got, err := h.client.MergeResult(t.Context(), githubTestRef(), PRRef{Number: 9}, ticket)
			if err != nil || got.State != test.want || refusalCode(got) != test.code || got.Attributed != test.attributed || (got.Ticket != "") != test.ticket {
				t.Fatalf("MergeResult = (%+v, %v), want %s %q attributed %v ticket %v", got, err, test.want, test.code, test.attributed, test.ticket)
			}
			if test.ticket && (got.Ticket == ticket || !strings.Contains(string(got.Ticket), "."+test.provenance+".")) {
				t.Errorf("MergeResult ticket = %q, want it re-minted at this read's time, provenance %s kept", got.Ticket, test.provenance)
			}
			if want := 1 + len(answers) - 1; len(s.sent()) != want {
				t.Errorf("MergeResult sent %v, want %d requests", s.sent(), want)
			}
		})
	}
}

// A 404 alone proves no expiry: the pull request's read decides, and the
// ticket's age past its last pending answer, 24 hours GitHub's retention.
func TestAMergeResultNotFoundIsReadByThePullRequestAndTheTicketsAge(t *testing.T) {
	for _, test := range []struct {
		name, state, id string
		age             time.Duration
		want            MergeOutcomeState
		code, followup  string
		observed        PRState
		moved           bool
	}{
		{name: "merged", state: "MERGED", id: "7", age: 30 * time.Hour, want: MergeMerged, observed: PRStateMerged},
		{name: "open_inside", state: "OPEN", id: "7", age: 23 * time.Hour, want: MergeAccepted, followup: CodeTicketNotVisible, observed: PRStateOpen},
		{name: "open_at_24_hours", state: "OPEN", id: "7", age: 24 * time.Hour, want: MergeAccepted, followup: CodeTicketNotVisible, observed: PRStateOpen},
		{name: "open_past", state: "OPEN", id: "7", age: 24*time.Hour + time.Second, want: MergeOutcomeUnknown, code: CodeTicketExpired, observed: PRStateOpen},
		{name: "closed_past", state: "CLOSED", id: "7", age: 48 * time.Hour, want: MergeOutcomeUnknown, code: CodeTicketExpired, observed: PRStateClosed},
		{name: "replaced", state: "MERGED", id: "8", age: time.Hour, moved: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			h, _ := newMergeHarness(t, true, map[string]mergeAnswer{
				resultPath:   {status: 404, body: `{"message":"Not Found"}`},
				"MergeState": {body: mergeStateAnswer(test.id, githubTestSelector, test.state, "")},
			})
			accepted := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
			ticket := ticketAt(t, h, githubTicketOwn, accepted)
			h.driver.now = func() time.Time { return accepted.Add(test.age) }
			got, err := h.client.MergeResult(t.Context(), githubTestRef(), PRRef{Number: 9}, ticket)
			if test.moved {
				if fe, ok := err.(*Error); !ok || fe.Kind != KindMoved || fe.Moved == nil || fe.Moved.ForgeID != mergeRepo {
					t.Errorf("MergeResult = (%+v, %v), want moved naming the ticket's repository 7", got, err)
				}
				return
			}
			if err != nil || got.State != test.want || refusalCode(got) != test.code || got.Observed != test.observed {
				t.Fatalf("MergeResult = (%+v, %v), want %s %q observed %s", got, err, test.want, test.code, test.observed)
			}
			if test.followup != "" && (got.Followup == nil || got.Followup.Code != test.followup || !got.Followup.Retryable || got.Ticket != ticket) {
				t.Errorf("MergeResult = %+v, want the same ticket kept with a retryable %s follow-up", got, test.followup)
			}
			if test.state == "MERGED" && got.Attributed {
				t.Errorf("MergeResult of a merge found by its state = attributed, want not: the state proves the merge, not who sent it")
			}
		})
	}
}

func TestAMergeTicketNotMintedForThisCallIsRefusedBeforeAnyRequest(t *testing.T) {
	h, s := newMergeHarness(t, true, nil)
	ticket := ticketAt(t, h, githubTicketOwn, time.Now())
	parts := strings.Split(string(ticket), ".")
	parts[4] = "8"
	for name, test := range map[string]struct {
		ticket MergeTicket
		pr     int
		ghes   bool
		code   string
	}{
		"empty":           {pr: 9, code: CodeRequestInvalid},
		"another_pull":    {ticket: ticket, pr: 10, code: CodeCursorInvalid},
		"another_repo":    {ticket: MergeTicket(strings.Join(parts, ".")), pr: 9, code: CodeCursorInvalid},
		"not_a_ticket":    {ticket: "mt1.own", pr: 9, code: CodeCursorInvalid},
		"ghes_mints_none": {ticket: ticket, pr: 9, ghes: true, code: CodeCursorInvalid},
	} {
		t.Run(name, func(t *testing.T) {
			h.driver.dotcom = !test.ghes
			if _, err := h.client.MergeResult(t.Context(), githubTestRef(), PRRef{Number: test.pr}, test.ticket); !isCode(err, test.code) {
				t.Errorf("MergeResult = %v, want %s", err, test.code)
			}
			if sent := s.sent(); len(sent) != 0 {
				t.Errorf("MergeResult sent %v, want nothing", sent)
			}
		})
	}
}

func TestMergeStatusReadsWhoMergedAndTheArmsFacts(t *testing.T) {
	merged := `,"mergeCommit":{"oid":"` + mergeHead + `"},"mergedBy":{"__typename":"Bot","login":"merge-bot"},"autoMergeRequest":null`
	h, _ := newMergeHarness(t, true, map[string]mergeAnswer{"MergeState": {body: mergeStateAnswer("7", githubTestSelector, "MERGED", merged)}})
	got, err := h.client.MergeStatus(t.Context(), githubTestRef(), PRRef{Number: 9}, mergeRepo)
	if err != nil || got.State != PRStateMerged || got.MergeCommit != mergeHead || got.MergedBy != "merge-bot" || got.MergedByKind != AccountKindBot ||
		got.AutoMergeArmed != SupportNo || got.AutoMerge != nil || got.Moved != nil || got.WebURL == "" {
		t.Errorf("MergeStatus = (%+v, %v), want merged by the bot at the head commit, nothing armed", got, err)
	}
	armed := `,"mergeCommit":null,"mergedBy":null,"autoMergeRequest":{"enabledAt":"2026-01-01T00:00:00Z","enabledBy":{"login":"someone"},"mergeMethod":"SQUASH","commitHeadline":"title","commitBody":"body","authorEmail":"a@example.com"}`
	h, _ = newMergeHarness(t, true, map[string]mergeAnswer{"MergeState": {body: mergeStateAnswer("7", githubTestSelector, "OPEN", armed)}})
	got, err = h.client.MergeStatus(t.Context(), githubTestRef(), PRRef{Number: 9}, mergeRepo)
	want := AutoMergeRequest{EnabledAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), EnabledBy: "someone", Method: "squash", CommitTitle: "title", CommitMessage: "body", CommitAuthorEmail: "a@example.com"}
	if err != nil || got.State != PRStateOpen || got.AutoMergeArmed != SupportYes || got.AutoMerge == nil || *got.AutoMerge != want {
		t.Errorf("MergeStatus = (%+v, %v), want open and armed with %+v", got, err, want)
	}
}

func TestMergeStatusComparesTheRecordedRepository(t *testing.T) {
	h, _ := newMergeHarness(t, true, map[string]mergeAnswer{"MergeState": {body: mergeStateAnswer("8", githubTestSelector, "MERGED", "")}})
	if _, err := h.client.MergeStatus(t.Context(), githubTestRef(), PRRef{Number: 9}, mergeRepo); err == nil || err.(*Error).Kind != KindMoved || err.(*Error).Moved.ForgeID != mergeRepo {
		t.Errorf("MergeStatus of a replaced repository = %v, want moved naming id 7", err)
	}
	h, _ = newMergeHarness(t, true, map[string]mergeAnswer{
		"MergeState":             {body: mergeStateAnswer("7", "other/renamed", "OPEN", "")},
		"/api/v3/repositories/7": {body: `{"id":7,"full_name":"other/renamed","owner":{"login":"other","id":8,"type":"Organization"}}`},
	})
	got, err := h.client.MergeStatus(t.Context(), githubTestRef(), PRRef{Number: 9}, mergeRepo)
	if err != nil || got.Moved == nil || got.Moved.ForgeID != mergeRepo || got.Moved.To == nil || got.Moved.To.Ref.Selector != "other/renamed" {
		t.Errorf("MergeStatus of a renamed repository = (%+v, %v), want the state and its new home", got, err)
	}
	if _, err := h.client.MergeStatus(t.Context(), githubTestRef(), PRRef{Number: 9}, 0); !isCode(err, CodeRequestInvalid) {
		t.Errorf("MergeStatus with no recorded id = %v, want %s", err, CodeRequestInvalid)
	}
}

func cancelRequest() CancelRequest {
	return CancelRequest{RepoForgeID: mergeRepo, HeadSHA: mergeHead, BaseRef: mergeBase}
}

func TestCancelAutoMergeSendsTheCancelOnlyOnAnArmedDirectTarget(t *testing.T) {
	disarmed := `{"data":{"disablePullRequestAutoMerge":{"pullRequest":{"autoMergeRequest":null}}}}`
	for _, test := range []struct {
		name   string
		edit   func(*mergeTarget)
		armed  bool
		code   string
		words  string
		writes int
	}{
		{name: "armed", armed: true, writes: 1},
		{name: "not_armed"},
		{name: "merged_since", armed: true, edit: func(m *mergeTarget) { m.State = "MERGED" }},
		{name: "closed", armed: true, edit: func(m *mergeTarget) { m.State = "CLOSED" }},
		{name: "queued", armed: true, edit: func(m *mergeTarget) { m.Queue = true }, code: CodeQueueRequired, words: "github/merge.CancelAutoMerge"},
		{name: "pushed", armed: true, edit: func(m *mergeTarget) { m.Head = "0000000000000000000000000000000000000001" }, code: CodeStaleHead, words: "set again on the new head"},
		{name: "retargeted", armed: true, edit: func(m *mergeTarget) { m.Base = "release" }, code: CodeMergeTargetChanged},
	} {
		t.Run(test.name, func(t *testing.T) {
			target := canonicalTarget()
			if test.edit != nil {
				test.edit(&target)
			}
			target.Armed = test.armed
			h, s := newMergeHarness(t, true, map[string]mergeAnswer{"MergeTarget": {body: target.answer()}, "DisableAutoMerge": {body: disarmed}})
			err := h.client.CancelAutoMerge(t.Context(), githubTestRef(), PRRef{Number: 9}, cancelRequest())
			switch {
			case test.code == "" && err != nil:
				t.Fatalf("CancelAutoMerge = %v, want nil", err)
			case test.code != "" && !isCode(err, test.code):
				t.Fatalf("CancelAutoMerge = %v, want %s", err, test.code)
			case test.words != "" && !strings.Contains(err.Error(), test.words):
				t.Errorf("CancelAutoMerge = %v, want it to say %q", err, test.words)
			}
			if sent := s.sent(); len(sent) != 1+test.writes || (test.writes == 1 && sent[1] != "DisableAutoMerge") {
				t.Errorf("CancelAutoMerge sent %v, want the target read and %d cancels", sent, test.writes)
			}
			if test.writes == 1 {
				if vars, _ := s.body(t, "DisableAutoMerge")["variables"].(map[string]any); vars["id"] != "PR_node9" {
					t.Errorf("CancelAutoMerge cancelled %v, want PR_node9", vars)
				}
			}
		})
	}
}

func TestACancelMissingWhatThePersonConfirmedIsRefusedBeforeAnyRequest(t *testing.T) {
	for name, edit := range map[string]func(*CancelRequest){
		"no_repository_id": func(r *CancelRequest) { r.RepoForgeID = 0 },
		"no_head":          func(r *CancelRequest) { r.HeadSHA = "" },
		"no_base":          func(r *CancelRequest) { r.BaseRef = "" },
	} {
		t.Run(name, func(t *testing.T) {
			h, s := newMergeHarness(t, true, nil)
			req := cancelRequest()
			edit(&req)
			if err := h.client.CancelAutoMerge(t.Context(), githubTestRef(), PRRef{Number: 9}, req); !isCode(err, CodeRequestInvalid) || len(s.sent()) != 0 {
				t.Errorf("CancelAutoMerge = %v after %v, want %s with nothing sent", err, s.sent(), CodeRequestInvalid)
			}
		})
	}
}

// A cancel whose answer shows it ran but carries errors beside its data may
// have taken effect: the caller reads before acting again.
func TestACancelAnsweredDataBesideErrorsIsAnUnknownOutcome(t *testing.T) {
	target := canonicalTarget()
	target.Armed = true
	h, _ := newMergeHarness(t, true, map[string]mergeAnswer{
		"MergeTarget":      {body: target.answer()},
		"DisableAutoMerge": {body: `{"data":{"disablePullRequestAutoMerge":{"pullRequest":null}},"errors":[{"type":"FORBIDDEN","path":["disablePullRequestAutoMerge","pullRequest"],"message":"Resource not accessible"}]}`},
	})
	if err := h.client.CancelAutoMerge(t.Context(), githubTestRef(), PRRef{Number: 9}, cancelRequest()); !isCode(err, CodeOutcomeUnknown) {
		t.Errorf("CancelAutoMerge = %v, want %s", err, CodeOutcomeUnknown)
	}
}
