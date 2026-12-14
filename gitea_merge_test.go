package forgeapi

import (
	"cmp"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	gtPull   = "/api/v1/repos/" + giteaTestSelector + "/pulls/9"
	gtMerge  = gtPull + "/merge"
	gtRepo   = "/api/v1/repos/" + giteaTestSelector
	gtHead   = "6dcb09b5b57875f334f61aebed695e2e4193db5e"
	gtRepoID = 7
)

// gtPullAt is the pull record a merge reads (modules/structs/pull.go:42-107
// at v1.27.3, the same keys at Forgejo v17.0.3).
func gtPullAt(state string, merged bool, repoID int, extra string) string {
	return `{"number":9,"state":"` + state + `","merged":` + boolText(merged) + `,"html_url":"https://forge.example/` + giteaTestSelector + `/pulls/9",` +
		`"head":{"ref":"feature","sha":"` + gtHead + `","repo_id":` + itoa(repoID) + `},"base":{"ref":"main","sha":"0a1b","repo_id":` + itoa(repoID) + `}` + extra + `}`
}

// gtServer answers each path a queue of answers in turn, the last repeating,
// and records each request with its body.
type gtServer struct {
	answers  map[string][]mergeAnswer
	requests []string
	bodies   []string
	mu       sync.Mutex
}

func newGiteaMergeHarness(t *testing.T, product Product, answers map[string][]mergeAnswer) (*giteaHarness, *gtServer) {
	t.Helper()
	s := &gtServer{answers: answers}
	in := giteaNewInstance()
	in.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		key := r.Method + " " + r.URL.EscapedPath()
		s.mu.Lock()
		s.requests, s.bodies = append(s.requests, key), append(s.bodies, string(raw))
		queue := s.answers[key]
		var a mergeAnswer
		ok := len(queue) > 0
		if ok {
			a = queue[0]
			if len(queue) > 1 {
				s.answers[key] = queue[1:]
			}
		}
		s.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if !ok {
			w.WriteHeader(http.StatusInternalServerError)
			githubWrite(t, w, `{"message":"no route for `+key+`"}`)
			return
		}
		if a.status != 0 {
			w.WriteHeader(a.status)
		}
		githubWrite(t, w, a.body)
	}))
	t.Cleanup(in.server.Close)
	h := giteaNewHarnessOver(t, in, time.Now)
	h.driver.product = product
	return h, s
}

func (s *gtServer) sent() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.requests...)
}

func (s *gtServer) form(t *testing.T, i int) map[string]any {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	var out map[string]any
	if err := json.Unmarshal([]byte(s.bodies[i]), &out); err != nil {
		t.Fatalf("Setup: decoding request %d's body %q: %v", i, s.bodies[i], err)
	}
	return out
}

func gtConfirmed() MergeRequest {
	return MergeRequest{RepoForgeID: gtRepoID, HeadSHA: gtHead, BaseRef: "main", Intent: IntentNoSquash}
}

// gtBoundForm is the merge form's fields as the handler reads them.
type gtBoundForm struct {
	Do, Title, Message, Commit, Head string
	Force, Schedule, Delete          bool
}

// boundForm is request i's body bound as product p's merge form binds it:
// Forgejo's form tags neither the title, the message nor the commit id, so
// encoding/json binds only their Go names (services/forms/repo_form.go:459-470
// at v17.0.3), and Gitea's UnmarshalJSON takes the snake-case name and, where
// it is empty, the Go name (services/forms/repo_form.go:537-568 at v1.27.3).
func (s *gtServer) boundForm(t *testing.T, p Product, i int) gtBoundForm {
	t.Helper()
	s.mu.Lock()
	body := []byte(s.bodies[i])
	s.mu.Unlock()
	var out gtBoundForm
	var err error
	if p == ProductForgejo {
		var f struct {
			Do                     string
			MergeTitleField        string
			MergeMessageField      string
			MergeCommitID          string
			HeadCommitID           string `json:"head_commit_id,omitempty"`
			ForceMerge             bool   `json:"force_merge,omitempty"`
			MergeWhenChecksSucceed bool   `json:"merge_when_checks_succeed,omitempty"`
			DeleteBranchAfterMerge bool   `json:"delete_branch_after_merge,omitempty"`
		}
		err = json.Unmarshal(body, &f)
		out = gtBoundForm{f.Do, f.MergeTitleField, f.MergeMessageField, f.MergeCommitID, f.HeadCommitID, f.ForceMerge, f.MergeWhenChecksSucceed, f.DeleteBranchAfterMerge}
	} else {
		var a struct {
			Do1                    string `json:"do"`
			Do2                    string `json:"Do"`
			MergeTitleField1       string `json:"merge_title_field"`
			MergeTitleField2       string `json:"MergeTitleField"`
			MergeMessageField1     string `json:"merge_message_field"`
			MergeMessageField2     string `json:"MergeMessageField"`
			MergeCommitID1         string `json:"merge_commit_id"`
			MergeCommitID2         string `json:"MergeCommitID"`
			HeadCommitID           string `json:"head_commit_id"`
			ForceMerge             bool   `json:"force_merge"`
			MergeWhenChecksSucceed bool   `json:"merge_when_checks_succeed"`
			DeleteBranchAfterMerge *bool  `json:"delete_branch_after_merge"`
		}
		err = json.Unmarshal(body, &a)
		out = gtBoundForm{
			cmp.Or(a.Do1, a.Do2), cmp.Or(a.MergeTitleField1, a.MergeTitleField2), cmp.Or(a.MergeMessageField1, a.MergeMessageField2),
			cmp.Or(a.MergeCommitID1, a.MergeCommitID2), a.HeadCommitID, a.ForceMerge, a.MergeWhenChecksSucceed, a.DeleteBranchAfterMerge != nil && *a.DeleteBranchAfterMerge,
		}
	}
	if err != nil {
		t.Fatalf("Setup: binding request %d's body %q: %v", i, body, err)
	}
	return out
}

// The merge form pins the head and never forces (services/forms/repo_form.go:524-535),
// and the handler answers 200 on a merge (routers/api/v1/repo/pull.go:1081).
func TestGiteaFamilyMergesPinnedAndNeverForced(t *testing.T) {
	for _, p := range []Product{ProductGitea, ProductForgejo} {
		t.Run(p.String(), func(t *testing.T) {
			h, s := newGiteaMergeHarness(t, p, map[string][]mergeAnswer{
				"GET " + gtPull: {{body: gtPullAt("open", false, gtRepoID, "")}}, "POST " + gtMerge: {{body: ""}},
			})
			req := gtConfirmed()
			req.DeleteBranch, req.CommitTitle, req.CommitMessage = true, "title", "message"
			got, err := h.client.MergePR(t.Context(), giteaTestRef(), PRRef{Number: 9}, req)
			if err != nil || got.State != MergeMerged || !got.Attributed {
				t.Fatalf("MergePR = (%+v, %v), want merged by this request", got, err)
			}
			bound := s.boundForm(t, p, 1)
			want := gtBoundForm{Do: "merge", Title: "title", Message: "message", Head: gtHead, Delete: true}
			if bound != want {
				t.Errorf("MergePR's form bound as %+v, want %+v", bound, want)
			}
		})
	}
}

// gtAlreadyScheduled is the 409 both products answer a schedule asked of a
// pull request a schedule already stands on, its id that of the pull
// request's row: Gitea v1.27.3 models/pull/automerge.go:42-44 (and v28.4.0
// :44) and Forgejo v17.0.3 models/pull/automerge.go:43-45, carried in
// message by routers/api/v1/repo/pull.go:1028-1034 (Gitea) and :1005-1011
// with services/context/api.go:362-382 (Forgejo).
const gtAlreadyScheduled = "pull request is already scheduled to auto merge when checks succeed [pull_id: 4]"

// The arm merges first, pinned; only after a 405 whose message is the
// pinned release's waiting reason, and a read that still finds the
// confirmed pull request, does it schedule. Any other 405 schedules
// nothing.
func TestGiteaFamilyArmsOnlyAfterTheWaitingReason(t *testing.T) {
	for _, test := range []struct {
		name    string
		product Product
		reason  string
		reread  string
		second  mergeAnswer
		want    MergeOutcomeState
		code    string
		posts   int
		// unattributed is an outcome the forge was already in, which this
		// call's write did not put it in.
		unattributed bool
	}{
		{name: "gitea_waits", product: ProductGitea, reason: "Not all required status checks successful", reread: gtPullAt("open", false, gtRepoID, ""), second: mergeAnswer{status: 201}, want: MergeArmed, posts: 2},
		{name: "forgejo_waits", product: ProductForgejo, reason: "not allowed to merge [reason: Not all required status checks successful]", reread: gtPullAt("open", false, gtRepoID, ""), second: mergeAnswer{status: 201}, want: MergeArmed, posts: 2},
		{name: "gitea_forgejos_words", product: ProductGitea, reason: "not allowed to merge [reason: Not all required status checks successful]", want: MergeRefused, code: CodeNotMergeable, posts: 1},
		{name: "approvals", product: ProductGitea, reason: "Does not have enough approvals", want: MergeRefused, code: CodeNotMergeable, posts: 1},
		{name: "pushed_meanwhile", product: ProductForgejo, reason: "not allowed to merge [reason: Not all required status checks successful]", reread: strings.Replace(gtPullAt("open", false, gtRepoID, ""), gtHead, "0000000000000000000000000000000000000001", 1), want: MergeRefused, code: CodeStaleHead, posts: 1},
		{name: "replaced_meanwhile", product: ProductGitea, reason: "Not all required status checks successful", reread: gtPullAt("open", false, 8, ""), posts: 1},
		{name: "gitea_already_scheduled", product: ProductGitea, reason: "Not all required status checks successful", reread: gtPullAt("open", false, gtRepoID, ""), second: mergeAnswer{status: 409, body: `{"message":"` + gtAlreadyScheduled + `","url":"https://forge.example/api/swagger"}`}, want: MergeArmed, posts: 2, unattributed: true},
		{name: "forgejo_already_scheduled", product: ProductForgejo, reason: "not allowed to merge [reason: Not all required status checks successful]", reread: gtPullAt("open", false, gtRepoID, ""), second: mergeAnswer{status: 409, body: `{"message":"` + gtAlreadyScheduled + `","url":"https://forge.example/api/swagger"}`}, want: MergeArmed, posts: 2, unattributed: true},
		{name: "schedule_409_other_words", product: ProductGitea, reason: "Not all required status checks successful", reread: gtPullAt("open", false, gtRepoID, ""), second: mergeAnswer{status: 409, body: `{"message":"pull request is already scheduled to auto merge"}`}, want: MergeRefused, code: CodeNotMergeable, posts: 2},
		{name: "schedule_409_no_id", product: ProductForgejo, reason: "not allowed to merge [reason: Not all required status checks successful]", reread: gtPullAt("open", false, gtRepoID, ""), second: mergeAnswer{status: 409, body: `{"message":"pull request is already scheduled to auto merge when checks succeed [pull_id: ]"}`}, want: MergeRefused, code: CodeNotMergeable, posts: 2},
		{name: "schedule_409_trailing_words", product: ProductGitea, reason: "Not all required status checks successful", reread: gtPullAt("open", false, gtRepoID, ""), second: mergeAnswer{status: 409, body: `{"message":"` + gtAlreadyScheduled + ` and more"}`}, want: MergeRefused, code: CodeNotMergeable, posts: 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			reads := []mergeAnswer{{body: gtPullAt("open", false, gtRepoID, "")}}
			if test.reread != "" {
				reads = append(reads, mergeAnswer{body: test.reread})
			}
			h, s := newGiteaMergeHarness(t, test.product, map[string][]mergeAnswer{
				"GET " + gtPull:   reads,
				"POST " + gtMerge: {{status: 405, body: `{"message":"` + test.reason + `","url":"https://forge.example/api/swagger"}`}, test.second},
			})
			req := gtConfirmed()
			req.AutoMerge, req.ArmLatestHead = true, true
			got, err := h.client.MergePR(t.Context(), giteaTestRef(), PRRef{Number: 9}, req)
			if test.name == "replaced_meanwhile" {
				if fe, ok := err.(*Error); !ok || fe.Kind != KindMoved {
					t.Errorf("MergePR = (%+v, %v), want moved with no schedule", got, err)
				}
			} else if err != nil || got.State != test.want || refusalCode(got) != test.code {
				t.Fatalf("MergePR = (%+v, %v), want %s %q", got, err, test.want, test.code)
			}
			if test.want == MergeArmed && got.Attributed == test.unattributed {
				t.Errorf("MergePR Attributed = %v, want %v", got.Attributed, !test.unattributed)
			}
			posts := 0
			for i, r := range s.sent() {
				if r != "POST "+gtMerge {
					continue
				}
				posts++
				if form := s.form(t, i); (form["merge_when_checks_succeed"] == true) != (posts == 2) || form["head_commit_id"] != gtHead {
					t.Errorf("merge %d sent %v, want the schedule only on the second, each pinned", posts, form)
				}
			}
			if posts != test.posts {
				t.Errorf("MergePR sent %d merges, want %d", posts, test.posts)
			}
		})
	}
}

func TestGiteaFamilyRefusesWhatItsReadFoundBeforeAnyWrite(t *testing.T) {
	for _, test := range []struct {
		name, pull, code string
		req              func(*MergeRequest)
		moved            bool
	}{
		{name: "merged", pull: gtPullAt("closed", true, gtRepoID, "")},
		{name: "closed", pull: gtPullAt("closed", false, gtRepoID, ""), code: CodeNotMergeable},
		{name: "pushed", pull: strings.Replace(gtPullAt("open", false, gtRepoID, ""), gtHead, "0000000000000000000000000000000000000001", 1), code: CodeStaleHead},
		{name: "retargeted", pull: strings.Replace(gtPullAt("open", false, gtRepoID, ""), `"ref":"main"`, `"ref":"release"`, 1), code: CodeMergeTargetChanged},
		{name: "replaced", pull: gtPullAt("open", false, 8, ""), moved: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			h, s := newGiteaMergeHarness(t, ProductGitea, map[string][]mergeAnswer{"GET " + gtPull: {{body: test.pull}}})
			got, err := h.client.MergePR(t.Context(), giteaTestRef(), PRRef{Number: 9}, gtConfirmed())
			switch {
			case test.moved:
				if fe, ok := err.(*Error); !ok || fe.Kind != KindMoved || fe.Moved == nil || fe.Moved.ForgeID != gtRepoID {
					t.Errorf("MergePR = (%+v, %v), want moved naming id 7", got, err)
				}
			case test.code == "" && (err != nil || got.State != MergeMerged || got.Attributed):
				t.Errorf("MergePR = (%+v, %v), want merged, unattributed", got, err)
			case test.code != "" && (err != nil || refusalCode(got) != test.code):
				t.Errorf("MergePR = (%+v, %v), want %s", got, err, test.code)
			}
			if sent := s.sent(); len(sent) != 1 {
				t.Errorf("MergePR sent %v, want the read alone", sent)
			}
		})
	}
	for name, edit := range map[string]func(*MergeRequest){
		"strict_arm":        func(r *MergeRequest) { r.AutoMerge = true },
		"unknown_style":     func(r *MergeRequest) { r.Strategy = "octopus" },
		"manual_no_commit":  func(r *MergeRequest) { r.Strategy = giteaManualStyle },
		"commit_not_manual": func(r *MergeRequest) { r.ManualCommit = gtHead },
		"author_email":      func(r *MergeRequest) { r.CommitAuthorEmail = "a@example.com" },
	} {
		t.Run(name, func(t *testing.T) {
			h, s := newGiteaMergeHarness(t, ProductGitea, nil)
			req := gtConfirmed()
			edit(&req)
			if _, err := h.client.MergePR(t.Context(), giteaTestRef(), PRRef{Number: 9}, req); err == nil || len(s.sent()) != 0 {
				t.Errorf("MergePR = %v after %v, want a local refusal with nothing sent", err, s.sent())
			}
		})
	}
}

// The default intent sends the repository's default merge style where the
// record allows it (modules/structs/repo.go:118-121); manually-merged sends
// its commit (services/forms/repo_form.go:530).
func TestGiteaFamilyMergesAtTheDefaultStyleAndByHand(t *testing.T) {
	h, s := newGiteaMergeHarness(t, ProductGitea, map[string][]mergeAnswer{
		"GET " + gtPull: {{body: gtPullAt("open", false, gtRepoID, "")}}, "POST " + gtMerge: {{body: ""}},
		"GET " + gtRepo: {{body: `{"id":7,"full_name":"` + giteaTestSelector + `","allow_squash_merge":true,"allow_merge_commits":true,"default_merge_style":"squash"}`}},
	})
	req := gtConfirmed()
	req.Intent = IntentDefault
	if got, err := h.client.MergePR(t.Context(), giteaTestRef(), PRRef{Number: 9}, req); err != nil || got.State != MergeMerged || s.form(t, 2)["Do"] != "squash" {
		t.Errorf("MergePR at the default = (%+v, %v), sent %v, want the default style squash", got, err, s.form(t, 2))
	}
	h, _ = newGiteaMergeHarness(t, ProductGitea, map[string][]mergeAnswer{
		"GET " + gtPull: {{body: gtPullAt("open", false, gtRepoID, "")}},
		"GET " + gtRepo: {{body: `{"id":7,"full_name":"` + giteaTestSelector + `","allow_merge_commits":true,"default_merge_style":"squash"}`}},
	})
	if got, err := h.client.MergePR(t.Context(), giteaTestRef(), PRRef{Number: 9}, req); err != nil || refusalCode(got) != CodeStrategyRequired {
		t.Errorf("MergePR at a default the repository disallows = (%+v, %v), want %s", got, err, CodeStrategyRequired)
	}
	h, s = newGiteaMergeHarness(t, ProductForgejo, map[string][]mergeAnswer{
		"GET " + gtPull: {{body: gtPullAt("open", false, gtRepoID, "")}}, "POST " + gtMerge: {{body: ""}},
	})
	manual := gtConfirmed()
	manual.Strategy, manual.ManualCommit = giteaManualStyle, gtHead
	if got, err := h.client.MergePR(t.Context(), giteaTestRef(), PRRef{Number: 9}, manual); err != nil || got.State != MergeMerged || s.boundForm(t, ProductForgejo, 1).Commit != gtHead || s.boundForm(t, ProductForgejo, 1).Do != giteaManualStyle {
		t.Errorf("MergePR by hand = (%+v, %v), bound %+v, want the commit marked", got, err, s.boundForm(t, ProductForgejo, 1))
	}
}

// The merge handler's answers (routers/api/v1/repo/pull.go:957-1081 at
// v1.27.3): 409 "head out of date" a moved head, other 405 and 409 refusals,
// and after a merge sent with the branch's deletion a 403 or 404 that may
// follow the merge.
func TestGiteaFamilyMapsTheMergeAnswers(t *testing.T) {
	for _, test := range []struct {
		name   string
		answer mergeAnswer
		del    bool
		state  MergeOutcomeState
		code   string
	}{
		{name: "head_out_of_date", answer: mergeAnswer{status: 409, body: `{"message":"head out of date"}`}, state: MergeRefused, code: CodeStaleHead},
		{name: "conflict", answer: mergeAnswer{status: 409, body: `{"message":"merge push out of date"}`}, state: MergeRefused, code: CodeNotMergeable},
		{name: "merge_form_already_scheduled", answer: mergeAnswer{status: 409, body: `{"message":"` + gtAlreadyScheduled + `"}`}, state: MergeRefused, code: CodeNotMergeable},
		{name: "work_in_progress", answer: mergeAnswer{status: 405, body: `{"message":"Work in progress PRs cannot be merged"}`}, state: MergeRefused, code: CodeNotMergeable},
		{name: "deleted_branch_403", answer: mergeAnswer{status: 403, body: `{"message":"Forbidden"}`}, del: true, state: MergeOutcomeUnknown, code: CodeOutcomeUnknown},
		{name: "deleted_branch_404", answer: mergeAnswer{status: 404, body: `{"message":"Not Found"}`}, del: true, state: MergeOutcomeUnknown, code: CodeOutcomeUnknown},
		{name: "server_error", answer: mergeAnswer{status: 500, body: `{"message":""}`}, state: MergeOutcomeUnknown, code: CodeOutcomeUnknown},
	} {
		t.Run(test.name, func(t *testing.T) {
			h, _ := newGiteaMergeHarness(t, ProductForgejo, map[string][]mergeAnswer{
				"GET " + gtPull: {{body: gtPullAt("open", false, gtRepoID, "")}}, "POST " + gtMerge: {test.answer},
			})
			req := gtConfirmed()
			req.DeleteBranch = test.del
			got, err := h.client.MergePR(t.Context(), giteaTestRef(), PRRef{Number: 9}, req)
			if err != nil || got.State != test.state || refusalCode(got) != test.code {
				t.Errorf("MergePR = (%+v, %v), want %s %s", got, err, test.state, test.code)
			}
		})
	}
	h, _ := newGiteaMergeHarness(t, ProductGitea, map[string][]mergeAnswer{
		"GET " + gtPull: {{body: gtPullAt("open", false, gtRepoID, "")}}, "POST " + gtMerge: {{status: 403, body: `{"message":"Forbidden"}`}},
	})
	if _, err := h.client.MergePR(t.Context(), giteaTestRef(), PRRef{Number: 9}, gtConfirmed()); err == nil || err.(*Error).Kind != KindForbidden {
		t.Errorf("MergePR answered 403 with no deletion = %v, want the forbidden error", err)
	}
}

func TestGiteaFamilyMergeStatusComparesTheRecordedRepository(t *testing.T) {
	merged := `,"merge_commit_sha":"` + gtHead + `","merged_by":{"login":"merger","type":"User"}`
	h, _ := newGiteaMergeHarness(t, ProductGitea, map[string][]mergeAnswer{"GET " + gtPull: {{body: gtPullAt("closed", true, gtRepoID, merged)}}})
	got, err := h.client.MergeStatus(t.Context(), giteaTestRef(), PRRef{Number: 9}, gtRepoID)
	if err != nil || got.State != PRStateMerged || got.MergeCommit != gtHead || got.MergedBy != "merger" || got.MergedByKind != AccountKindUser || got.AutoMergeArmed != SupportUnknown {
		t.Errorf("MergeStatus = (%+v, %v), want merged by merger, the schedule unknown", got, err)
	}
	h, _ = newGiteaMergeHarness(t, ProductGitea, map[string][]mergeAnswer{"GET " + gtPull: {{body: gtPullAt("open", false, 8, "")}}})
	if _, err := h.client.MergeStatus(t.Context(), giteaTestRef(), PRRef{Number: 9}, gtRepoID); err == nil || err.(*Error).Kind != KindMoved {
		t.Errorf("MergeStatus of a replaced repository = %v, want moved", err)
	}
}

// The cancel reads first; an empty 204 is success, and a 404, which the
// handler answers for nothing scheduled and no such pull request alike
// (routers/api/v1/repo/pull.go:1332-1350), is followed by one more read.
func TestGiteaFamilyCancelsAfterItsReadAndReadsAgainAfterA404(t *testing.T) {
	for _, test := range []struct {
		name     string
		cancel   mergeAnswer
		reread   *mergeAnswer
		want     string
		moved    bool
		requests int
	}{
		{name: "cancelled", cancel: mergeAnswer{status: 204}, requests: 2},
		{name: "nothing_scheduled", cancel: mergeAnswer{status: 404, body: `{"message":"Not Found"}`}, reread: &mergeAnswer{body: gtPullAt("open", false, gtRepoID, "")}, requests: 3},
		{name: "replaced_since", cancel: mergeAnswer{status: 404, body: `{"message":"Not Found"}`}, reread: &mergeAnswer{body: gtPullAt("open", false, 8, "")}, moved: true, requests: 3},
		{name: "gone_since", cancel: mergeAnswer{status: 404, body: `{"message":"Not Found"}`}, reread: &mergeAnswer{status: 404, body: `{"message":"Not Found"}`}, moved: true, requests: 3},
		{name: "answered_a_body", cancel: mergeAnswer{status: 200, body: `{}`}, want: CodeOutcomeUnknown, requests: 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			reads := []mergeAnswer{{body: gtPullAt("open", false, gtRepoID, "")}}
			if test.reread != nil {
				reads = append(reads, *test.reread)
			}
			h, s := newGiteaMergeHarness(t, ProductGitea, map[string][]mergeAnswer{"GET " + gtPull: reads, "DELETE " + gtMerge: {test.cancel}})
			err := h.client.CancelAutoMerge(t.Context(), giteaTestRef(), PRRef{Number: 9}, CancelRequest{RepoForgeID: gtRepoID, HeadSHA: gtHead, BaseRef: "main"})
			switch {
			case test.moved:
				if fe, ok := err.(*Error); !ok || fe.Kind != KindMoved || fe.Moved == nil || fe.Moved.ForgeID != gtRepoID {
					t.Errorf("CancelAutoMerge = %v, want moved naming id 7: its arm was not reached", err)
				}
			case test.want == "" && err != nil:
				t.Errorf("CancelAutoMerge = %v, want nil", err)
			case test.want != "" && !isCode(err, test.want):
				t.Errorf("CancelAutoMerge = %v, want %s", err, test.want)
			}
			if sent := s.sent(); len(sent) != test.requests {
				t.Errorf("CancelAutoMerge sent %v, want %d requests", sent, test.requests)
			}
		})
	}
}
