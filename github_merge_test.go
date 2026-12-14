package forgeapi

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/cplieger/forgeapi/v3/internal/githubwire"
)

// The pull request every merge case here confirms: head, base and the
// repository's forge id the MergeTarget answer below names.
const (
	mergeHead = "6dcb09b5b57875f334f61aebed695e2e4193db5e"
	mergeBase = "main"
	mergeRepo = 7
)

// mergeTarget is a MergeTarget answer, its fields per GitHub's public
// schema (Repository databaseId, nameWithOwner, mergeCommitAllowed,
// squashMergeAllowed, rebaseMergeAllowed; PullRequest id, state, headRefOid,
// baseRefName, mergeStateStatus, isMergeQueueEnabled, stackEntry).
type mergeTarget struct {
	ID, Name, State, Head, Base, Status string
	Merge, Squash, Rebase, Queue, Armed bool
	Stack                               *int
}

func canonicalTarget() mergeTarget {
	return mergeTarget{ID: "7", Name: githubTestSelector, State: "OPEN", Head: mergeHead, Base: mergeBase, Status: "CLEAN", Merge: true}
}

func (m mergeTarget) answer() string {
	stack, armed := "null", "null"
	if m.Armed {
		armed = `{"enabledAt":"2026-01-01T00:00:00Z"}`
	}
	if m.Stack != nil {
		stack = `{"position":` + itoa(*m.Stack) + `}`
	}
	b, _ := json.Marshal(map[string]any{"data": map[string]any{
		"rateLimit": map[string]any{"cost": 1, "limit": 5000, "nodeCount": 1, "remaining": 4999, "resetAt": "2026-01-01T00:00:00Z", "used": 1},
		"repository": map[string]any{
			"databaseId": json.RawMessage(m.ID), "nameWithOwner": m.Name,
			"mergeCommitAllowed": m.Merge, "squashMergeAllowed": m.Squash, "rebaseMergeAllowed": m.Rebase,
			"pullRequest": map[string]any{
				"id": "PR_node9", "state": m.State, "headRefOid": m.Head, "baseRefName": m.Base,
				"mergeStateStatus": m.Status, "isMergeQueueEnabled": m.Queue, "stackEntry": json.RawMessage(stack),
				"autoMergeRequest": json.RawMessage(armed),
			},
		},
	}})
	return string(b)
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// mergeServer is one merge's GitHub: the target document, the arm and the
// two merge routes, each answering its status and body, every request and
// body recorded.
type mergeServer struct {
	answers  map[string]mergeAnswer
	requests []string
	bodies   map[string]string
	mu       sync.Mutex
}

type mergeAnswer struct {
	body   string
	status int
}

const (
	mergeAsyncPath = "/api/v3/repos/example/example/pulls/9/merge-async"
	mergeSyncPath  = "/api/v3/repos/example/example/pulls/9/merge"
)

func newMergeHarness(t *testing.T, dotcom bool, answers map[string]mergeAnswer) (*githubHarness, *mergeServer) {
	t.Helper()
	s := &mergeServer{answers: answers, bodies: map[string]string{}}
	h := githubServedHarness(t, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		key := r.URL.EscapedPath()
		if key == "/api/graphql" {
			var doc struct {
				Name string `json:"operationName"`
			}
			if err := json.Unmarshal(raw, &doc); err != nil {
				t.Errorf("Setup: decoding the document: %v", err)
			}
			key = doc.Name
		}
		s.mu.Lock()
		s.requests, s.bodies[key] = append(s.requests, key), string(raw)
		a, ok := s.answers[key]
		s.mu.Unlock()
		if !ok {
			w.WriteHeader(http.StatusInternalServerError)
			githubWrite(t, w, `{"message":"no route for `+key+`"}`)
			return
		}
		// GitHub echoes the pinned version on every answer, refusals included.
		w.Header().Set(githubwire.HeaderVersionSelected, githubwire.APIVersion)
		if a.status != 0 {
			w.WriteHeader(a.status)
		}
		githubWrite(t, w, a.body)
	})
	h.driver.dotcom = dotcom
	return h, s
}

func (s *mergeServer) sent() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.requests...)
}

func (s *mergeServer) body(t *testing.T, key string) map[string]any {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	var out map[string]any
	if err := json.Unmarshal([]byte(s.bodies[key]), &out); err != nil {
		t.Fatalf("Setup: decoding the body sent to %s: %v", key, err)
	}
	return out
}

func confirmed() MergeRequest {
	return MergeRequest{RepoForgeID: mergeRepo, HeadSHA: mergeHead, BaseRef: mergeBase}
}

func refusalCode(o MergeOutcome) string {
	if o.Refusal == nil {
		return ""
	}
	return o.Refusal.Code
}

func TestAMergeMissingWhatThePersonConfirmedIsRefusedBeforeAnyRequest(t *testing.T) {
	for name, edit := range map[string]func(*MergeRequest){
		"no_repository_id":       func(r *MergeRequest) { r.RepoForgeID = 0 },
		"no_head":                func(r *MergeRequest) { r.HeadSHA = "" },
		"no_base":                func(r *MergeRequest) { r.BaseRef = "" },
		"strict_arm":             func(r *MergeRequest) { r.AutoMerge = true },
		"branch_deletion":        func(r *MergeRequest) { r.DeleteBranch = true },
		"author_email_merge_now": func(r *MergeRequest) { r.CommitAuthorEmail = "a@example.com" },
		"manual_commit":          func(r *MergeRequest) { r.ManualCommit = mergeHead },
		"intent_outside_the_set": func(r *MergeRequest) { r.Intent = 9 },
	} {
		t.Run(name, func(t *testing.T) {
			h, s := newMergeHarness(t, true, nil)
			req := confirmed()
			edit(&req)
			if _, err := h.client.MergePR(t.Context(), githubTestRef(), PRRef{Number: 9}, req); !isCode(err, CodeRequestInvalid) {
				t.Errorf("MergePR = %v, want %s", err, CodeRequestInvalid)
			}
			if got := s.sent(); len(got) != 0 {
				t.Errorf("MergePR sent %v, want nothing", got)
			}
		})
	}
	h, s := newMergeHarness(t, true, nil)
	req := confirmed()
	req.Strategy = "fast-forward"
	if _, err := h.client.MergePR(t.Context(), githubTestRef(), PRRef{Number: 9}, req); !isCode(err, CodeStrategyNotAllowed) || len(s.sent()) != 0 {
		t.Errorf("MergePR(fast-forward) = %v after %v, want %s with nothing sent", err, s.sent(), CodeStrategyNotAllowed)
	}
}

func TestAMergeRefusesWhatItsReadFoundBeforeAnyWrite(t *testing.T) {
	stacked := 2
	for _, test := range []struct {
		edit  func(*mergeTarget)
		name  string
		code  string
		state MergeOutcomeState
		words string
	}{
		{name: "merged_since", edit: func(m *mergeTarget) { m.State = "MERGED" }, state: MergeMerged},
		{name: "closed", edit: func(m *mergeTarget) { m.State = "CLOSED" }, state: MergeRefused, code: CodeNotMergeable},
		{name: "stacked", edit: func(m *mergeTarget) { m.Stack, m.Queue = &stacked, true }, state: MergeRefused, code: CodeStackRequired, words: "github/merge.Merge"},
		{name: "queued", edit: func(m *mergeTarget) { m.Queue = true }, state: MergeRefused, code: CodeQueueRequired, words: "github/merge.Merge"},
		{name: "queued_and_pushed", edit: func(m *mergeTarget) { m.Queue, m.Head = true, "0000000000000000000000000000000000000001" }, state: MergeRefused, code: CodeQueueRequired},
		{name: "pushed", edit: func(m *mergeTarget) { m.Head = "0000000000000000000000000000000000000001" }, state: MergeRefused, code: CodeStaleHead},
		{name: "retargeted", edit: func(m *mergeTarget) { m.Base = "release" }, state: MergeRefused, code: CodeMergeTargetChanged, words: "release"},
		{name: "several_methods", edit: func(m *mergeTarget) { m.Squash = true }, state: MergeRefused, code: CodeStrategyRequired, words: "merge, squash"},
		{name: "no_method", edit: func(m *mergeTarget) { m.Merge = false }, state: MergeRefused, code: CodeStrategyRequired},
	} {
		t.Run(test.name, func(t *testing.T) {
			target := canonicalTarget()
			test.edit(&target)
			h, s := newMergeHarness(t, true, map[string]mergeAnswer{"MergeTarget": {body: target.answer()}})
			got, err := h.client.MergePR(t.Context(), githubTestRef(), PRRef{Number: 9}, confirmed())
			if err != nil || got.State != test.state || refusalCode(got) != test.code || got.Attributed {
				t.Fatalf("MergePR = (%+v, %v), want %s %q unattributed", got, err, test.state, test.code)
			}
			if test.words != "" && !strings.Contains(got.Refusal.Message, test.words) {
				t.Errorf("MergePR refusal says %q, want it to name %q", got.Refusal.Message, test.words)
			}
			if sent := s.sent(); len(sent) != 1 || sent[0] != "MergeTarget" {
				t.Errorf("MergePR sent %v, want the target read alone", sent)
			}
		})
	}
}

// A repository at the address whose id is not the one the person confirmed
// is another repository that took the old one's name: nothing is written,
// and the refusal names the confirmed id.
func TestAMergeOnAReplacedRepositoryWritesNothing(t *testing.T) {
	target := canonicalTarget()
	target.ID = "8"
	h, s := newMergeHarness(t, true, map[string]mergeAnswer{"MergeTarget": {body: target.answer()}})
	_, err := h.client.MergePR(t.Context(), githubTestRef(), PRRef{Number: 9}, confirmed())
	fe, ok := err.(*Error)
	if !ok || fe.Kind != KindMoved || fe.Code != CodeRepoRefStale || fe.Moved == nil || fe.Moved.ForgeID != mergeRepo || fe.Moved.To != nil {
		t.Fatalf("MergePR = %v, want moved, repo_ref_stale, naming id 7 and no new home", err)
	}
	if sent := s.sent(); len(sent) != 1 {
		t.Errorf("MergePR sent %v, want the target read alone", sent)
	}
}

// Each pair of status and body GitHub's REST description documents for
// "Merge a pull request asynchronously" at API version 2026-03-10, its
// examples' bodies, maps to one outcome.
func TestGitHubComMapsEveryMergeAsyncAnswer(t *testing.T) {
	const uuid = "630b9d5e-3f2a-4f7e-8b0c-2d5f9a8c1e42"
	pending := func(head, action, method string) string {
		return `{"status":"pending","details":{"message":"A merge request already exists for this pull request.","uuid":"` + uuid +
			`","merge_method":"` + method + `","merge_action":"` + action + `","expected_head_sha":"` + head + `"}}`
	}
	for _, test := range []struct {
		name       string
		answer     mergeAnswer
		state      MergeOutcomeState
		code       string
		ticket     bool
		attributed bool
		followup   bool
		errKind    ErrorKind
	}{
		{name: "accepted", answer: mergeAnswer{status: 202, body: `{"status":"pending","details":{"message":"Merge request enqueued.","uuid":"` + uuid + `","merge_method":"merge","merge_action":"default","expected_head_sha":"` + mergeHead + `"}}`}, state: MergeAccepted, ticket: true, attributed: true},
		{name: "accepted_no_uuid", answer: mergeAnswer{status: 202, body: `{"status":"pending","details":{"message":"Merge request enqueued."}}`}, state: MergeAccepted, attributed: true, followup: true},
		{name: "accepted_unreadable", answer: mergeAnswer{status: 202, body: `{"status":`}, state: MergeAccepted, attributed: true, followup: true},
		{name: "already_merged", answer: mergeAnswer{status: 200, body: `{"status":"merged","details":{"message":"Pull request is already merged.","sha":"` + mergeHead + `"}}`}, state: MergeMerged},
		{name: "already_enqueued", answer: mergeAnswer{status: 200, body: `{"status":"enqueued","details":{"message":"Pull request is already in the merge queue."}}`}, state: MergeRouted},
		{name: "pending_matching", answer: mergeAnswer{status: 409, body: pending(mergeHead, "default", "merge")}, state: MergeAccepted, ticket: true},
		{name: "pending_other_head", answer: mergeAnswer{status: 409, body: pending("0000000000000000000000000000000000000001", "default", "merge")}, state: MergeRefused, code: CodeMergePending},
		{name: "pending_other_options", answer: mergeAnswer{status: 409, body: pending(mergeHead, "default", "squash")}, state: MergeRefused, code: CodeMergePending},
		{name: "pending_other_action", answer: mergeAnswer{status: 409, body: pending(mergeHead, "direct_merge", "merge")}, state: MergeRefused, code: CodeMergePending},
		{name: "conflict_no_uuid", answer: mergeAnswer{status: 409, body: `{"status":"pending","details":{"message":"A merge request already exists for this pull request."}}`}, errKind: KindUpstream},
		{name: "not_ready", answer: mergeAnswer{status: 400, body: `{"status":"failed","details":{"message":"Pull request is closed."}}`}, state: MergeRefused, code: CodeNotMergeable},
		{name: "forbidden", answer: mergeAnswer{status: 403, body: `{"message":"Resource not accessible by integration"}`}, errKind: KindForbidden},
		{name: "not_found", answer: mergeAnswer{status: 404, body: `{"message":"Not Found"}`}, errKind: KindNotFound},
		{name: "unprocessable", answer: mergeAnswer{status: 422, body: `{"message":"Validation Failed"}`}, state: MergeRefused, code: CodeValidation},
		{name: "server_error", answer: mergeAnswer{status: 502, body: `{"message":"Server Error"}`}, state: MergeOutcomeUnknown, code: CodeOutcomeUnknown},
		{name: "status_outside", answer: mergeAnswer{status: 200, body: `{"status":"failed","details":{"message":"x"}}`}, state: MergeOutcomeUnknown, code: CodeOutcomeUnknown},
	} {
		t.Run(test.name, func(t *testing.T) {
			h, s := newMergeHarness(t, true, map[string]mergeAnswer{"MergeTarget": {body: canonicalTarget().answer()}, mergeAsyncPath: test.answer})
			got, err := h.client.MergePR(t.Context(), githubTestRef(), PRRef{Number: 9}, confirmed())
			if test.errKind != 0 {
				if fe, ok := err.(*Error); !ok || fe.Kind != test.errKind {
					t.Errorf("MergePR = (%+v, %v), want the error %s", got, err, test.errKind)
				}
			} else if err != nil || got.State != test.state || refusalCode(got) != test.code || (got.Ticket != "") != test.ticket ||
				got.Attributed != test.attributed || (got.Followup != nil) != test.followup {
				t.Errorf("MergePR = (%+v, %v), want %s %q ticket %v attributed %v followup %v", got, err, test.state, test.code, test.ticket, test.attributed, test.followup)
			}
			if test.followup && got.Followup.Code != CodeOutcomeUnknown {
				t.Errorf("MergePR followup = %v, want %s", got.Followup, CodeOutcomeUnknown)
			}
			if sent := s.sent(); len(sent) != 2 || sent[1] != mergeAsyncPath {
				t.Errorf("MergePR sent %v, want the target read and one merge", sent)
			}
		})
	}
}

func TestGitHubComMergeAsksGitHubToRouteAndNeverToBypass(t *testing.T) {
	target := canonicalTarget()
	target.Merge, target.Squash = false, true
	h, s := newMergeHarness(t, true, map[string]mergeAnswer{
		"MergeTarget":  {body: target.answer()},
		mergeAsyncPath: {status: 200, body: `{"status":"merged","details":{"message":"Pull request is already merged.","sha":"x"}}`},
	})
	req := confirmed()
	req.CommitTitle, req.CommitMessage = "title", "message"
	if _, err := h.client.MergePR(t.Context(), githubTestRef(), PRRef{Number: 9}, req); err != nil {
		t.Fatalf("MergePR = %v, want an outcome", err)
	}
	sent := s.body(t, mergeAsyncPath)
	want := map[string]any{"sha": mergeHead, "merge_method": "squash", "merge_action": "default", "bypass_rules": false, "commit_title": "title", "commit_message": "message"}
	for k, v := range want {
		if sent[k] != v {
			t.Errorf("MergePR sent %s=%v, want %v (the one method the repository allows)", k, sent[k], v)
		}
	}
	if len(sent) != len(want) {
		t.Errorf("MergePR sent %v, want exactly %v", sent, want)
	}
}

func TestAMergeAtAnIntentSendsTheMethodTheRepositoryAllowsForIt(t *testing.T) {
	for _, test := range []struct {
		name   string
		intent MergeIntent
		edit   func(*mergeTarget)
		want   string
		code   string
	}{
		{name: "squash", intent: IntentSquash, edit: func(m *mergeTarget) { m.Squash = true }, want: "squash"},
		{name: "no_squash_merge", intent: IntentNoSquash, edit: func(m *mergeTarget) { m.Squash = true }, want: "merge"},
		{name: "no_squash_rebase", intent: IntentNoSquash, edit: func(m *mergeTarget) { m.Merge, m.Rebase = false, true }, want: "rebase"},
		{name: "squash_not_allowed", intent: IntentSquash, edit: func(*mergeTarget) {}, code: CodeStrategyNotAllowed},
	} {
		t.Run(test.name, func(t *testing.T) {
			target := canonicalTarget()
			test.edit(&target)
			h, s := newMergeHarness(t, true, map[string]mergeAnswer{
				"MergeTarget":  {body: target.answer()},
				mergeAsyncPath: {status: 200, body: `{"status":"merged","details":{"message":"m","sha":"x"}}`},
			})
			req := confirmed()
			req.Intent = test.intent
			got, err := h.client.MergePR(t.Context(), githubTestRef(), PRRef{Number: 9}, req)
			if test.code != "" {
				if err != nil || refusalCode(got) != test.code || len(s.sent()) != 1 {
					t.Errorf("MergePR = (%+v, %v) after %v, want %s before any write", got, err, s.sent(), test.code)
				}
				return
			}
			if err != nil || s.body(t, mergeAsyncPath)["merge_method"] != test.want {
				t.Errorf("MergePR = %v, sent %v, want merge_method %s", err, s.body(t, mergeAsyncPath), test.want)
			}
		})
	}
}

// GHES publishes only the synchronous merge route (enterprise-server@3.19
// REST description: 200 merged, 405 cannot merge, 409 head mismatch, 422),
// sent only where mergeStateStatus is CLEAN, HAS_HOOKS or UNSTABLE, the
// members the schema describes as mergeable.
func TestGHESMergesOnlyWhatGitHubReportsMergeableNow(t *testing.T) {
	for _, test := range []struct {
		name, status string
		answer       *mergeAnswer
		state        MergeOutcomeState
		code         string
		retryable    bool
		errKind      ErrorKind
	}{
		{name: "clean", status: "CLEAN", answer: &mergeAnswer{body: `{"sha":"x","merged":true,"message":"Pull Request successfully merged"}`}, state: MergeMerged},
		{name: "has_hooks", status: "HAS_HOOKS", answer: &mergeAnswer{body: `{"sha":"x","merged":true,"message":"Pull Request successfully merged"}`}, state: MergeMerged},
		{name: "unstable_refused", status: "UNSTABLE", answer: &mergeAnswer{status: 405, body: `{"message":"Required status check \"ci\" is failing."}`}, state: MergeRefused, code: CodeNotMergeable},
		{name: "head_moved", status: "CLEAN", answer: &mergeAnswer{status: 409, body: `{"message":"Head branch was modified. Review and try the merge again."}`}, state: MergeRefused, code: CodeStaleHead},
		{name: "unprocessable", status: "CLEAN", answer: &mergeAnswer{status: 422, body: `{"message":"Validation Failed"}`}, state: MergeRefused, code: CodeValidation},
		{name: "unknown", status: "UNKNOWN", state: MergeRefused, code: CodeNotMergeable, retryable: true},
		{name: "blocked", status: "BLOCKED", state: MergeRefused, code: CodeNotMergeable},
		{name: "behind", status: "BEHIND", state: MergeRefused, code: CodeNotMergeable},
		{name: "dirty", status: "DIRTY", state: MergeRefused, code: CodeNotMergeable},
		{name: "draft", status: "DRAFT", state: MergeRefused, code: CodeNotMergeable},
		{name: "outside_the_enum", status: "SIDEWAYS", errKind: KindUpstream},
	} {
		t.Run(test.name, func(t *testing.T) {
			target := canonicalTarget()
			target.Status = test.status
			answers := map[string]mergeAnswer{"MergeTargetEnterprise": {body: target.answer()}}
			if test.answer != nil {
				answers[mergeSyncPath] = *test.answer
			}
			h, s := newMergeHarness(t, false, answers)
			got, err := h.client.MergePR(t.Context(), githubTestRef(), PRRef{Number: 9}, confirmed())
			if test.errKind != 0 {
				if fe, ok := err.(*Error); !ok || fe.Kind != test.errKind || len(s.sent()) != 1 {
					t.Errorf("MergePR = (%+v, %v) after %v, want the error %s and no write", got, err, s.sent(), test.errKind)
				}
				return
			}
			if err != nil || got.State != test.state || refusalCode(got) != test.code {
				t.Fatalf("MergePR = (%+v, %v), want %s %q", got, err, test.state, test.code)
			}
			if got.Refusal != nil && got.Refusal.Retryable != test.retryable {
				t.Errorf("MergePR refusal retryable %v, want %v", got.Refusal.Retryable, test.retryable)
			}
			writes := 0
			if test.answer != nil {
				writes = 1
				if sent := s.body(t, mergeSyncPath); sent["sha"] != mergeHead || sent["merge_method"] != "merge" || len(sent) != 2 {
					t.Errorf("MergePR sent %v, want sha and merge_method alone", sent)
				}
			}
			if sent := s.sent(); len(sent) != 1+writes || sent[0] != "MergeTargetEnterprise" {
				t.Errorf("MergePR sent %v, want the enterprise target read and %d writes", sent, writes)
			}
		})
	}
}

// GitHub refuses to arm a pull request that can merge now, so the arm
// merges one that can and arms one that cannot, pinned to the head read
// (fpt schema EnablePullRequestAutoMergeInput.expectedHeadOid). Errors with
// no data entry are a refusal; beside a data entry, null included, the arm
// may have run (https://spec.graphql.org/October2021/#sec-Data).
func TestAnArmMergesWhatCanMergeNowAndArmsTheRest(t *testing.T) {
	armed := `{"data":{"enablePullRequestAutoMerge":{"pullRequest":{"autoMergeRequest":{"enabledAt":"2026-01-01T00:00:00Z"}}}}}`
	for _, test := range []struct {
		name, status, arm string
		state             MergeOutcomeState
		code              string
		email             string
		writes            []string
	}{
		{name: "blocked_arms", status: "BLOCKED", arm: armed, state: MergeArmed, writes: []string{"EnableAutoMerge"}},
		{name: "blocked_arms_with_an_author_email", status: "BLOCKED", arm: armed, email: "a@example.com", state: MergeArmed, writes: []string{"EnableAutoMerge"}},
		{name: "clean_merges", status: "CLEAN", state: MergeMerged, writes: []string{mergeAsyncPath}},
		{name: "refused", status: "BEHIND", arm: `{"errors":[{"type":"UNPROCESSABLE","message":"Pull request is in clean status"}]}`, state: MergeRefused, code: CodeNotMergeable, writes: []string{"EnableAutoMerge"}},
		{name: "null_data", status: "BEHIND", arm: `{"data":null,"errors":[{"type":"UNPROCESSABLE","message":"Pull request is in clean status"}]}`, state: MergeOutcomeUnknown, code: CodeOutcomeUnknown, writes: []string{"EnableAutoMerge"}},
		{name: "unread", status: "BEHIND", arm: `{"data":{"enablePullRequestAutoMerge":null}}`, state: MergeOutcomeUnknown, code: CodeOutcomeUnknown, writes: []string{"EnableAutoMerge"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			target := canonicalTarget()
			target.Status = test.status
			h, s := newMergeHarness(t, true, map[string]mergeAnswer{
				"MergeTarget":     {body: target.answer()},
				"EnableAutoMerge": {body: test.arm},
				mergeAsyncPath:    {status: 200, body: `{"status":"merged","details":{"message":"m","sha":"x"}}`},
			})
			req := confirmed()
			req.AutoMerge, req.ArmLatestHead, req.CommitTitle, req.CommitAuthorEmail = true, true, "title", test.email
			got, err := h.client.MergePR(t.Context(), githubTestRef(), PRRef{Number: 9}, req)
			if err != nil || got.State != test.state || refusalCode(got) != test.code {
				t.Fatalf("MergePR = (%+v, %v), want %s %q", got, err, test.state, test.code)
			}
			if sent := s.sent(); len(sent) != 1+len(test.writes) || sent[len(sent)-1] != test.writes[0] {
				t.Errorf("MergePR sent %v, want the target read then %v", sent, test.writes)
			}
			if test.writes[0] != "EnableAutoMerge" {
				return
			}
			vars, _ := s.body(t, "EnableAutoMerge")["variables"].(map[string]any)
			if vars["id"] != "PR_node9" || vars["head"] != mergeHead || vars["method"] != "MERGE" || vars["headline"] != "title" {
				t.Errorf("MergePR armed with %v, want PR_node9 pinned to the head read, MERGE and the title", vars)
			}
			// An empty email sends none, so GitHub authors the commit with
			// the arming account's own.
			var want any
			if test.email != "" {
				want = test.email
			}
			if vars["email"] != want {
				t.Errorf("MergePR armed with email %#v, want %#v", vars["email"], want)
			}
		})
	}
	target := canonicalTarget()
	h, s := newMergeHarness(t, true, map[string]mergeAnswer{"MergeTarget": {body: target.answer()}})
	req := confirmed()
	req.AutoMerge, req.ArmLatestHead, req.CommitAuthorEmail = true, true, "a@example.com"
	if got, err := h.client.MergePR(t.Context(), githubTestRef(), PRRef{Number: 9}, req); err != nil || refusalCode(got) != CodeRequestInvalid || len(s.sent()) != 1 {
		t.Errorf("MergePR of a pull request that can merge now with an author email = (%+v, %v) after %v, want %s before any write", got, err, s.sent(), CodeRequestInvalid)
	}
}

func TestAMergeTicketIsBoundToItsRepositoryAndPullRequest(t *testing.T) {
	const uuid = "630b9d5e-3f2a-4f7e-8b0c-2d5f9a8c1e42"
	h, _ := newMergeHarness(t, true, nil)
	own, ok := h.driver.mintTicket(githubBinding{forgeID: mergeRepo, pr: PRRef{Number: 9}}, githubTicketOwn, uuid)
	other, _ := h.driver.mintTicket(githubBinding{forgeID: 8, pr: PRRef{Number: 9}}, githubTicketOwn, uuid)
	if !ok || own == other || !strings.Contains(string(own), uuid) || !strings.HasPrefix(string(own), githubTicketPrefix+githubTicketOwn+".") {
		t.Errorf("mintTicket = %q and %q for two repositories, want two tickets naming their provenance and the handle", own, other)
	}
	for _, bad := range []string{"", "a.b", strings.Repeat("a", 65)} {
		if _, ok := h.driver.mintTicket(githubBinding{forgeID: mergeRepo, pr: PRRef{Number: 9}}, githubTicketOwn, bad); ok {
			t.Errorf("mintTicket(%q) minted a ticket, want none", bad)
		}
	}
}

// A row's DirectMerge is read from the stack and queue selections the
// documents carry; the stack is checked first.
func TestGitHubRowsSayWhetherTheBaseMergesThemDirectly(t *testing.T) {
	for _, test := range []struct {
		queue, stacked bool
		want           Support
		code           string
	}{
		{want: SupportYes},
		{queue: true, want: SupportNo, code: CodeQueueRequired},
		{stacked: true, want: SupportNo, code: CodeStackRequired},
		{queue: true, stacked: true, want: SupportNo, code: CodeStackRequired},
	} {
		if got, code := githubDirect(test.queue, test.stacked); got != test.want || code != test.code {
			t.Errorf("githubDirect(queue %v, stacked %v) = (%s, %q), want (%s, %q)", test.queue, test.stacked, got, code, test.want, test.code)
		}
	}
}

// A merge write never follows a redirect: the repository moved inside the
// window after the read, and its new home needs the person's confirmation.
func TestAMergeWriteAnsweredARedirectIsNotResent(t *testing.T) {
	h, s := newMergeHarness(t, true, map[string]mergeAnswer{"MergeTarget": {body: canonicalTarget().answer()}})
	h.instance.server.Config.Handler = redirectingWrites(t, s, h.instance.server.Config.Handler)
	_, err := h.client.MergePR(t.Context(), githubTestRef(), PRRef{Number: 9}, confirmed())
	if fe, ok := err.(*Error); !ok || fe.Kind != KindMoved {
		t.Errorf("MergePR answered a redirect = %v, want moved", err)
	}
	if sent := s.sent(); len(sent) != 2 || sent[1] != mergeAsyncPath {
		t.Errorf("MergePR sent %v, want the target read and the one write, never resent", sent)
	}
}

func redirectingWrites(t *testing.T, s *mergeServer, next http.Handler) http.Handler {
	t.Helper()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.EscapedPath() != mergeAsyncPath {
			next.ServeHTTP(w, r)
			return
		}
		s.mu.Lock()
		s.requests = append(s.requests, mergeAsyncPath)
		s.mu.Unlock()
		w.Header().Set(githubwire.HeaderVersionSelected, githubwire.APIVersion)
		http.Redirect(w, r, "/api/v3/repos/example/elsewhere/pulls/9/merge-async", http.StatusTemporaryRedirect)
	})
}
