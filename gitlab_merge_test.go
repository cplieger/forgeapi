package forgeapi

import (
	"encoding/json"
	"strings"
	"testing"
)

// The routes a GitLab merge sends, by the confirmed project id 42.
const (
	glMetadata = "GET /api/v4/metadata"
	glProject  = "GET /api/v4/projects/42"
	glMR       = "GET /api/v4/projects/42/merge_requests/9"
	glMerge    = "PUT /api/v4/projects/42/merge_requests/9/merge"
	glCar      = "GET /api/v4/projects/42/merge_trains/merge_requests/9"
	glCancel   = "POST /api/v4/projects/42/merge_requests/9/cancel_auto_merge"
	glCancelV1 = "POST /api/v4/projects/42/merge_requests/9/cancel_merge_when_pipeline_succeeds"
	glHead     = "6dcb09b5b57875f334f61aebed695e2e4193db5e"
)

// glMetadataAt is GET /metadata's answer (lib/api/entities/metadata.rb:5-16).
func glMetadataAt(version string, enterprise bool) string {
	return `{"version":"` + version + `","revision":"2fa7bc5d","enterprise":` + boolText(enterprise) + `}`
}

func boolText(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

// glProjectAt is the project record, merge_trains_enabled only where trains
// is "true" or "false" (ee/lib/ee/api/entities/project.rb:62).
func glProjectAt(path, trains, squash string) string {
	out := `{"id":42,"path_with_namespace":"` + path + `","name":"example","namespace":{"id":1,"path":"example","full_path":"example/group","kind":"group"},"squash_option":"` + squash + `","merge_method":"merge"`
	if trains != "" {
		out += `,"merge_trains_enabled":` + trains
	}
	return out + "}"
}

// glMRAt is the merge request record the merge reads
// (lib/api/entities/merge_request_basic.rb:14, 57, 125, 146, 186-193, 241, 270-276).
func glMRAt(state, status string, armed bool, extra string) string {
	return `{"iid":9,"project_id":42,"state":"` + state + `","sha":"` + glHead + `","target_branch":"main","web_url":"https://gitlab.example/example/group/example/-/merge_requests/9",` +
		`"detailed_merge_status":"` + status + `","merge_when_pipeline_succeeds":` + boolText(armed) + `,"squash":false,"squash_on_merge":false,"references":{"full":"example/group/example!9"}` + extra + `}`
}

func glConfirmed() MergeRequest {
	return MergeRequest{RepoForgeID: 42, HeadSHA: glHead, BaseRef: "main"}
}

func glRef() RepoRef { return gitlabRepoRef(gitlabTestSelector) }

func glSent(t *testing.T, h *gitlabHarness, key string) map[string]any {
	t.Helper()
	h.instance.mu.Lock()
	defer h.instance.mu.Unlock()
	var out map[string]any
	if err := json.Unmarshal([]byte(h.instance.bodies[key]), &out); err != nil {
		t.Fatalf("Setup: decoding the body sent to %s: %v", key, err)
	}
	return out
}

func glArrived(h *gitlabHarness) []string {
	h.instance.mu.Lock()
	defer h.instance.mu.Unlock()
	return append([]string(nil), h.instance.requests...)
}

// A merge now from 19.2 sends auto_merge with the pinned head, so GitLab
// routes it at execution (lib/api/merge_requests.rb:153-170); below 19.2
// the plain route merges at once, and the status gate is not read.
func TestGitLabMergesByTheVersionItsOwnReadAnswers(t *testing.T) {
	for _, test := range []struct {
		version string
		auto    bool
	}{
		{version: "19.6.3-ee", auto: true},
		{version: "19.2.0-ee", auto: true},
		{version: "19.1.4-ee"},
	} {
		t.Run(test.version, func(t *testing.T) {
			h := gitlabNewHarness(t, map[string]string{
				glMetadata: glMetadataAt(test.version, true), glProject: glProjectAt(gitlabTestSelector, "", "default_off"),
				glMR: glMRAt("opened", "mergeable", false, ""), glMerge: glMRAt("merged", "mergeable", false, ""),
			})
			req := glConfirmed()
			req.DeleteBranch, req.CommitMessage = true, "message"
			got, err := h.client.MergePR(t.Context(), glRef(), PRRef{Number: 9}, req)
			if err != nil || got.State != MergeMerged || !got.Attributed {
				t.Fatalf("MergePR = (%+v, %v), want merged by this request", got, err)
			}
			sent := glSent(t, h, glMerge)
			if sent["sha"] != glHead || sent["should_remove_source_branch"] != true || sent["merge_commit_message"] != "message" || (sent["auto_merge"] == true) != test.auto || sent["merge_when_pipeline_succeeds"] != nil || sent["squash"] != nil {
				t.Errorf("MergePR sent %v, want the pinned head, the branch deletion, the message, auto_merge %v and never squash", sent, test.auto)
			}
			if arrived := glArrived(h); strings.Join(arrived, ",") != strings.Join([]string{glMetadata, glProject, glMR, glMerge}, ",") {
				t.Errorf("MergePR sent %v, want the version, the project, the merge request, then the merge", arrived)
			}
		})
	}
}

// GitLab's merge route takes a merge and a squash commit message and no
// title (lib/api/merge_requests.rb:920-929 at v19.6.3-ee), so a title is
// the message's first line with a blank line before the rest, as git lays a
// commit message out (git-commit(1) "DISCUSSION").
func TestAGitLabMergeSendsTheTitleAsItsMessagesFirstLine(t *testing.T) {
	for _, test := range []struct {
		name, title, message string
		want                 any
	}{
		{name: "title_and_message", title: "Add the parser", message: "It reads the header.", want: "Add the parser\n\nIt reads the header."},
		{name: "title_only", title: "Add the parser", want: "Add the parser"},
		{name: "message_only", message: "It reads the header.", want: "It reads the header."},
		{name: "neither"},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := gitlabNewHarness(t, map[string]string{
				glMetadata: glMetadataAt("19.6.3-ee", true), glProject: glProjectAt(gitlabTestSelector, "", "default_off"),
				glMR: glMRAt("opened", "mergeable", false, ""), glMerge: glMRAt("merged", "mergeable", false, ""),
			})
			req := glConfirmed()
			req.CommitTitle, req.CommitMessage = test.title, test.message
			if got, err := h.client.MergePR(t.Context(), glRef(), PRRef{Number: 9}, req); err != nil || got.State != MergeMerged {
				t.Fatalf("MergePR = (%+v, %v), want merged", got, err)
			}
			sent := glSent(t, h, glMerge)
			if sent["merge_commit_message"] != test.want || sent["squash_commit_message"] != test.want {
				t.Errorf("MergePR sent merge_commit_message %v and squash_commit_message %v, want %v for both", sent["merge_commit_message"], sent["squash_commit_message"], test.want)
			}
		})
	}
}

// Every write reads the version again whatever is held, since an upgrade or
// a rollback since changes its request; a refusal is held 10 minutes, in
// which the write sends nothing.
func TestAGitLabWriteReadsTheVersionFreshAndAnswersAHeldRefusalWithNoRequest(t *testing.T) {
	h := gitlabNewHarness(t, map[string]string{
		glMetadata: glMetadataAt("19.6.3-ee", true), glProject: glProjectAt(gitlabTestSelector, "", "default_off"),
		glMR: glMRAt("opened", "mergeable", false, ""), glMerge: glMRAt("merged", "mergeable", false, ""),
	})
	for range 2 {
		if _, err := h.client.MergePR(t.Context(), glRef(), PRRef{Number: 9}, glConfirmed()); err != nil {
			t.Fatalf("MergePR = %v", err)
		}
	}
	reads := 0
	for _, r := range glArrived(h) {
		if r == glMetadata {
			reads++
		}
	}
	if reads != 2 {
		t.Errorf("two merges read the version %d times, want once each", reads)
	}
	refused := gitlabNewHarness(t, map[string]string{
		glMetadata: `{"error":"insufficient_granular_scope","error_description":"Access denied: This operation requires a fine-grained personal access token with the following instance permissions: [Metadata: Read]."}`,
	})
	refused.instance.statuses[glMetadata] = 403
	for i := range 2 {
		_, err := refused.client.MergePR(t.Context(), glRef(), PRRef{Number: 9}, glConfirmed())
		fe, ok := err.(*Error)
		if !ok || fe.Kind != KindForbidden || fe.Code != CodeScopeInsufficient || len(fe.Needs) != 1 || fe.Needs[0] != "Metadata: Read" || fe.Evidence.Source != EvidenceMetadata {
			t.Errorf("MergePR %d = %v, want the version read's denial naming Metadata: Read", i, err)
		}
	}
	if arrived := glArrived(refused); len(arrived) != 1 || arrived[0] != glMetadata {
		t.Errorf("two merges after a refused version read sent %v, want the one read and no write", arrived)
	}
}

// The arm's parameter is the one its own version read takes: auto_merge
// from 17.11, merge_when_pipeline_succeeds below it, never both.
func TestGitLabArmsByTheVersionItsOwnReadAnswers(t *testing.T) {
	for _, test := range []struct {
		version, param string
	}{
		{version: "17.11.0-ee", param: "auto_merge"},
		{version: "17.10.3-ee", param: "merge_when_pipeline_succeeds"},
	} {
		t.Run(test.version, func(t *testing.T) {
			h := gitlabNewHarness(t, map[string]string{
				glMetadata: glMetadataAt(test.version, false), glProject: glProjectAt(gitlabTestSelector, "", "default_off"),
				glMR: glMRAt("opened", "ci_still_running", false, ""), glMerge: glMRAt("opened", "ci_still_running", true, ""),
			})
			req := glConfirmed()
			req.AutoMerge = true
			got, err := h.client.MergePR(t.Context(), glRef(), PRRef{Number: 9}, req)
			if err != nil || got.State != MergeArmed || !got.Attributed {
				t.Fatalf("MergePR = (%+v, %v), want armed by this request", got, err)
			}
			sent := glSent(t, h, glMerge)
			other := map[string]string{"auto_merge": "merge_when_pipeline_succeeds", "merge_when_pipeline_succeeds": "auto_merge"}[test.param]
			if sent[test.param] != true || sent[other] != nil {
				t.Errorf("MergePR armed with %v, want %s alone", sent, test.param)
			}
		})
	}
}

// Where the project read carried merge_trains_enabled on Enterprise
// Edition, an accepted arm is read for a car once: a car shows the train
// took it, which is an observation, never this request's own.
func TestAGitLabArmOnAProjectThatCanRunATrainReadsItsCarOnce(t *testing.T) {
	for _, test := range []struct {
		name, car string
		status    int
		want      MergeOutcomeState
		followup  bool
	}{
		{name: "car", car: `{"id":5,"status":"idle"}`, want: MergeRouted},
		{name: "no_car", car: `{"message":"404 Merge Train Merge Request Not Found"}`, status: 404, want: MergeArmed},
		{name: "car_read_failed", car: `{"message":"500 Internal Server Error"}`, status: 500, want: MergeArmed, followup: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := gitlabNewHarness(t, map[string]string{
				glMetadata: glMetadataAt("19.6.3-ee", true), glProject: glProjectAt(gitlabTestSelector, "false", "default_off"),
				glMR: glMRAt("opened", "ci_still_running", false, ""), glMerge: glMRAt("opened", "ci_still_running", true, ""), glCar: test.car,
			})
			h.instance.statuses[glCar] = test.status
			req := glConfirmed()
			req.AutoMerge = true
			got, err := h.client.MergePR(t.Context(), glRef(), PRRef{Number: 9}, req)
			if err != nil || got.State != test.want || (got.Followup != nil) != test.followup || got.Attributed != (test.want == MergeArmed) {
				t.Errorf("MergePR = (%+v, %v), want %s, followup %v", got, err, test.want, test.followup)
			}
		})
	}
}

func TestGitLabRefusesWhatItsReadsFoundBeforeAnyWrite(t *testing.T) {
	for _, test := range []struct {
		name, project, mr, code string
		auto, retryable         bool
		intent                  MergeIntent
	}{
		{name: "train", project: glProjectAt(gitlabTestSelector, "true", "default_off"), mr: glMRAt("opened", "mergeable", false, ""), code: CodeQueueRequired},
		{name: "closed", project: glProjectAt(gitlabTestSelector, "", "default_off"), mr: glMRAt("closed", "not_open", false, ""), code: CodeNotMergeable},
		{name: "pushed", project: glProjectAt(gitlabTestSelector, "", "default_off"), mr: strings.Replace(glMRAt("opened", "mergeable", false, ""), glHead, "0000000000000000000000000000000000000001", 1), code: CodeStaleHead},
		{name: "retargeted", project: glProjectAt(gitlabTestSelector, "", "default_off"), mr: strings.Replace(glMRAt("opened", "mergeable", false, ""), `"main"`, `"release"`, 1), code: CodeMergeTargetChanged},
		{name: "keep_commits_on_a_squash", project: glProjectAt(gitlabTestSelector, "", "default_on"), mr: strings.Replace(glMRAt("opened", "mergeable", false, ""), `"squash_on_merge":false`, `"squash_on_merge":true`, 1), intent: IntentNoSquash, code: CodeStrategyNotAllowed},
		{name: "squash_off", project: glProjectAt(gitlabTestSelector, "", "default_off"), mr: glMRAt("opened", "mergeable", false, ""), intent: IntentSquash, code: CodeStrategyNotAllowed},
		{name: "squash_required", project: glProjectAt(gitlabTestSelector, "", "always"), mr: glMRAt("opened", "mergeable", false, ""), code: CodeStrategyNotAllowed},
		{name: "checks_pending", project: glProjectAt(gitlabTestSelector, "", "default_off"), mr: glMRAt("opened", "ci_still_running", false, ""), code: CodeChecksPending},
		{name: "already_armed", project: glProjectAt(gitlabTestSelector, "", "default_off"), mr: glMRAt("opened", "ci_must_pass", true, ""), code: CodeAlreadyArmed},
		{name: "draft", project: glProjectAt(gitlabTestSelector, "", "default_off"), mr: glMRAt("opened", "draft_status", false, ""), code: CodeNotMergeable},
		{name: "not_approved", project: glProjectAt(gitlabTestSelector, "", "default_off"), mr: glMRAt("opened", "not_approved", false, ""), code: CodeNotMergeable},
		{name: "checking", project: glProjectAt(gitlabTestSelector, "", "default_off"), mr: glMRAt("opened", "checking", false, ""), code: CodeNotMergeable, retryable: true},
		{name: "preparing", project: glProjectAt(gitlabTestSelector, "", "default_off"), mr: glMRAt("opened", "preparing", false, ""), code: CodeNotMergeable, retryable: true},
		{name: "discussions", project: glProjectAt(gitlabTestSelector, "", "default_off"), mr: glMRAt("opened", "discussions_not_resolved", false, ""), code: CodeNotMergeable},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := gitlabNewHarness(t, map[string]string{glMetadata: glMetadataAt("19.6.3-ee", true), glProject: test.project, glMR: test.mr})
			req := glConfirmed()
			req.Intent = test.intent
			got, err := h.client.MergePR(t.Context(), glRef(), PRRef{Number: 9}, req)
			if err != nil || got.State != MergeRefused || got.Refusal.Code != test.code || got.Refusal.Retryable != test.retryable {
				t.Fatalf("MergePR = (%+v, %v), want refused %s retryable %v", got, err, test.code, test.retryable)
			}
			if test.code == CodeQueueRequired && !strings.Contains(got.Refusal.Message, "gitlab/merge.Merge") {
				t.Errorf("MergePR refusal = %q, want it to name gitlab/merge.Merge", got.Refusal.Message)
			}
			for _, r := range glArrived(h) {
				if r == glMerge {
					t.Errorf("MergePR sent the merge, want no write")
				}
			}
		})
	}
	h := gitlabNewHarness(t, map[string]string{glMetadata: glMetadataAt("19.6.3-ee", true), glProject: glProjectAt("other/renamed", "", "default_off")})
	_, err := h.client.MergePR(t.Context(), glRef(), PRRef{Number: 9}, glConfirmed())
	if fe, ok := err.(*Error); !ok || fe.Kind != KindMoved || fe.Moved == nil || fe.Moved.ForgeID != 42 || fe.Moved.To == nil {
		t.Errorf("MergePR of a project moved since = %v, want moved naming its new home", err)
	}
	if _, err := h.client.MergePR(t.Context(), glRef(), PRRef{Number: 9}, MergeRequest{RepoForgeID: 42, HeadSHA: glHead, BaseRef: "main", Strategy: "squash"}); !isCode(err, CodeStrategyNotAllowed) {
		t.Errorf("MergePR with a strategy = %v, want %s: GitLab's merge takes none", err, CodeStrategyNotAllowed)
	}
}

// The merge route's documented refusals: 405 cannot merge now, 409 the
// sha no longer the head, 422 the merge failed (lib/api/merge_requests.rb:
// 163-182, lib/api/helpers.rb:643-647); a status of 500 or more may follow
// an executed write.
func TestGitLabMapsTheMergeRoutesAnswers(t *testing.T) {
	for _, test := range []struct {
		status int
		body   string
		state  MergeOutcomeState
		code   string
	}{
		{status: 405, body: `{"message":"405 Method Not Allowed"}`, state: MergeRefused, code: CodeNotMergeable},
		{status: 409, body: `{"message":"SHA does not match HEAD of source branch: ` + glHead + `"}`, state: MergeRefused, code: CodeStaleHead},
		{status: 422, body: `{"message":"Branch cannot be merged"}`, state: MergeRefused, code: CodeNotMergeable},
		{status: 502, body: `{"message":"502 Bad Gateway"}`, state: MergeOutcomeUnknown, code: CodeOutcomeUnknown},
		{status: 200, body: glMRAt("opened", "mergeable", false, ""), state: MergeOutcomeUnknown, code: CodeOutcomeUnknown},
	} {
		t.Run(itoa(test.status), func(t *testing.T) {
			h := gitlabNewHarness(t, map[string]string{
				glMetadata: glMetadataAt("19.6.3-ee", true), glProject: glProjectAt(gitlabTestSelector, "", "default_off"),
				glMR: glMRAt("opened", "mergeable", false, ""), glMerge: test.body,
			})
			h.instance.statuses[glMerge] = test.status
			got, err := h.client.MergePR(t.Context(), glRef(), PRRef{Number: 9}, glConfirmed())
			if err != nil || got.State != test.state || got.Refusal == nil || got.Refusal.Code != test.code {
				t.Errorf("MergePR answered %d = (%+v, %v), want %s %s", test.status, got, err, test.state, test.code)
			}
		})
	}
}

func TestGitLabMergeStatusReadsByTheRecordedProject(t *testing.T) {
	user := `,"merge_commit_sha":"` + glHead + `","merge_user":{"id":7,"username":"merger","name":"Merger"}`
	h := gitlabNewHarness(t, map[string]string{glMR: glMRAt("merged", "not_open", false, user)})
	got, err := h.client.MergeStatus(t.Context(), glRef(), PRRef{Number: 9}, 42)
	if err != nil || got.State != PRStateMerged || got.MergeCommit != glHead || got.MergedBy != "merger" || got.MergedByKind != AccountKindUnknown || got.AutoMergeArmed != SupportNo || got.Moved != nil {
		t.Errorf("MergeStatus = (%+v, %v), want merged by merger at the head", got, err)
	}
	armed := gitlabNewHarness(t, map[string]string{glMR: glMRAt("opened", "ci_still_running", true, `,"merge_user":{"id":7,"username":"armer","name":"Armer"}`)})
	got, err = armed.client.MergeStatus(t.Context(), glRef(), PRRef{Number: 9}, 42)
	if err != nil || got.AutoMergeArmed != SupportYes || got.AutoMerge == nil || got.AutoMerge.EnabledBy != "armer" || !got.AutoMerge.EnabledAt.IsZero() || got.AutoMerge.Method != "" || got.MergedBy != "" {
		t.Errorf("MergeStatus = (%+v, %v), want armed by armer, no time or method, nobody merged", got, err)
	}
	moved := gitlabNewHarness(t, map[string]string{
		glMR:      strings.Replace(glMRAt("opened", "mergeable", false, ""), "example/group/example!9", "other/renamed!9", 1),
		glProject: glProjectAt("other/renamed", "", "default_off"),
	})
	got, err = moved.client.MergeStatus(t.Context(), glRef(), PRRef{Number: 9}, 42)
	if err != nil || got.Moved == nil || got.Moved.ForgeID != 42 || got.Moved.To == nil || got.Moved.To.Ref.Selector != "other/renamed" {
		t.Errorf("MergeStatus of a moved project = (%+v, %v), want its state and new home", got, err)
	}
}

// The cancel is sent only where no train can take it: Community Edition,
// its own version read answering enterprise false, on a project whose
// read carries no merge_trains_enabled (app/services/auto_merge_service.rb:56-62,
// ee/app/services/auto_merge/merge_train_service.rb:36-47).
func TestGitLabCancelsAnAutoMergeOnlyWhereNoTrainCanTakeIt(t *testing.T) {
	for _, test := range []struct {
		name, metadata, project, mr string
		dotcom                      bool
		code                        string
		sent                        []string
	}{
		{name: "community_19_5", metadata: glMetadataAt("19.5.0", false), project: glProjectAt(gitlabTestSelector, "", "default_off"), mr: glMRAt("opened", "ci_still_running", true, ""), sent: []string{glMetadata, glProject, glMR, glCancel}},
		{name: "community_19_4", metadata: glMetadataAt("19.4.2", false), project: glProjectAt(gitlabTestSelector, "", "default_off"), mr: glMRAt("opened", "ci_still_running", true, ""), sent: []string{glMetadata, glProject, glMR, glCancelV1}},
		{name: "not_armed", metadata: glMetadataAt("19.5.0", false), project: glProjectAt(gitlabTestSelector, "", "default_off"), mr: glMRAt("opened", "mergeable", false, ""), sent: []string{glMetadata, glProject, glMR}},
		{name: "pushed", metadata: glMetadataAt("19.5.0", false), project: glProjectAt(gitlabTestSelector, "", "default_off"), mr: strings.Replace(glMRAt("opened", "ci_still_running", true, ""), glHead, "0000000000000000000000000000000000000001", 1), code: CodeStaleHead, sent: []string{glMetadata, glProject, glMR}},
		{name: "enterprise", metadata: glMetadataAt("19.6.3-ee", true), code: CodeRequestInvalid, sent: []string{glMetadata}},
		{name: "no_edition", metadata: `{"version":"15.5.0"}`, code: CodeRequestInvalid, sent: []string{glMetadata}},
		{name: "train_field", metadata: glMetadataAt("19.5.0", false), project: glProjectAt(gitlabTestSelector, "false", "default_off"), mr: glMRAt("opened", "ci_still_running", true, ""), code: CodeRequestInvalid, sent: []string{glMetadata, glProject, glMR}},
		{name: "gitlab_com", dotcom: true, code: CodeRequestInvalid},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := gitlabNewHarness(t, map[string]string{
				glMetadata: test.metadata, glProject: test.project, glMR: test.mr,
				glCancel: glMRAt("opened", "ci_still_running", false, ""), glCancelV1: `{"status":"success"}`,
			})
			h.instance.statuses[glCancel], h.instance.statuses[glCancelV1] = 201, 201
			h.driver.dotcom = test.dotcom
			err := h.client.CancelAutoMerge(t.Context(), glRef(), PRRef{Number: 9}, CancelRequest{RepoForgeID: 42, HeadSHA: glHead, BaseRef: "main"})
			if (test.code == "" && err != nil) || (test.code != "" && !isCode(err, test.code)) {
				t.Errorf("CancelAutoMerge = %v, want %q", err, test.code)
			}
			if arrived := glArrived(h); strings.Join(arrived, ",") != strings.Join(test.sent, ",") {
				t.Errorf("CancelAutoMerge sent %v, want %v", arrived, test.sent)
			}
		})
	}
}

// A GitLab row says whether the base merges and cancels it directly, from
// one project read per call.
func TestGitLabRowsReadTheirMergePathFromTheProject(t *testing.T) {
	for _, test := range []struct {
		name, trains         string
		dotcom               bool
		merge, cancel        Support
		mergeCode, cancelRef string
	}{
		{name: "no_field", merge: SupportYes, cancel: SupportUnknown},
		{name: "trains_off", trains: "false", merge: SupportYes, cancel: SupportNo, cancelRef: CodeRequestInvalid},
		{name: "trains_on", trains: "true", merge: SupportNo, mergeCode: CodeQueueRequired, cancel: SupportNo, cancelRef: CodeRequestInvalid},
		{name: "gitlab_com", dotcom: true, merge: SupportYes, cancel: SupportNo, cancelRef: CodeRequestInvalid},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := gitlabNewHarness(t, map[string]string{glProject: glProjectAt(gitlabTestSelector, test.trains, "default_off")})
			h.driver.dotcom = test.dotcom
			items := []PullRequest{{}}
			h.driver.directOn(t.Context(), "ListPRs", 42, items)
			a := items[0].Action
			if a.DirectMerge != test.merge || a.DirectMergeRefusal != test.mergeCode || a.DirectCancel != test.cancel || a.DirectCancelRefusal != test.cancelRef {
				t.Errorf("row = %+v, want merge %s %q, cancel %s %q", a, test.merge, test.mergeCode, test.cancel, test.cancelRef)
			}
		})
	}
}
