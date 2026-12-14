package forgeapi

import (
	"cmp"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Expected values: GitHub's REST "Update a pull request", "Create a review for
// a pull request", "Request reviewers for a pull request" and "Update a pull
// request branch" at 2026-03-10, and the fpt schema's draft and
// updatePullRequestBranch mutations; GitLab v19.6.3-ee lib/api/merge_requests.rb:367,1034-1065,
// lib/api/merge_request_approvals.rb:59-90 and app/graphql/mutations/merge_requests/
// update.rb:37-40, set_draft.rb, request_changes.rb, set_reviewers.rb:15-25; Gitea
// v1.27.3 modules/structs/pull.go:150-175, pull_review.go:16-25,79-84, routers/api/v1/repo/
// pull.go:1183-1294, models/issues/pull.go:648-669, modules/setting/repository.go:229.

// documentBody is the variables and operation name of the document body
// carried.
func documentBody(t *testing.T, body string) (string, map[string]any) {
	t.Helper()
	var doc struct {
		Name string         `json:"operationName"`
		Vars map[string]any `json:"variables"`
	}
	if err := json.Unmarshal([]byte(body), &doc); err != nil {
		t.Fatalf("Setup: decoding the document %q: %v", body, err)
	}
	return doc.Name, doc.Vars
}

func TestGitHubEditPRSendsTheFieldsItSetsAndRefusesTheOthers(t *testing.T) {
	const route = "PATCH /api/v3/repos/example/example/pulls/9"
	h := githubNewHarness(t, map[string]string{route: githubPullRecord})
	if _, err := h.client.EditPR(t.Context(), githubTestRef(), PRRef{Number: 9}, PREdit{Title: new("t2")}); err != nil {
		t.Fatalf("EditPR = %v, want the pull request", err)
	}
	h.instance.mu.Lock()
	sent := sentJSON(t, h.instance.bodies[route])
	h.instance.mu.Unlock()
	if len(sent) != 1 || sent["title"] != "t2" {
		t.Errorf("EditPR sent %v, want the title alone", sent)
	}
	due := time.Date(2026, 1, 20, 0, 0, 0, 0, time.UTC)
	for _, edit := range []PREdit{{}, {DueDate: &due}, {MergeAfter: &due}, {Title: new(" ")}} {
		if _, err := h.client.EditPR(t.Context(), githubTestRef(), PRRef{Number: 9}, edit); !isCode(err, CodeRequestInvalid) {
			t.Errorf("EditPR(%+v) = %v, want %s", edit, err, CodeRequestInvalid)
		}
	}
}

func TestGitHubSetDraftMutatesByTheNodeIDOnlyWhereTheStateMoves(t *testing.T) {
	const read = "GET /api/v3/repos/example/example/pulls/9"
	record := strings.Replace(githubPullRecord, `"number":9`, `"number":9,"node_id":"PR_node9"`, 1)
	for _, test := range []struct {
		name, record, want string
		draft              bool
	}{
		{name: "to_draft", record: record, draft: true, want: "ConvertToDraft"},
		{name: "to_ready", record: strings.Replace(record, `"draft":false`, `"draft":true`, 1), want: "MarkReady"},
		{name: "already_ready", record: record},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := githubNewHarness(t, map[string]string{read: test.record, githubDocumentRoute: `{"data":{"x":{"pullRequest":{"isDraft":true}}}}`})
			if err := h.client.SetDraft(t.Context(), githubTestRef(), PRRef{Number: 9}, test.draft); err != nil {
				t.Fatalf("SetDraft = %v, want nil", err)
			}
			h.instance.mu.Lock()
			body := h.instance.bodies[githubDocumentRoute]
			h.instance.mu.Unlock()
			if test.want == "" {
				if body != "" {
					t.Errorf("SetDraft of a pull request already ready sent %s, want no mutation", body)
				}
				return
			}
			name, vars := documentBody(t, body)
			if name != test.want || vars["id"] != "PR_node9" {
				t.Errorf("SetDraft sent %s with %v, want %s on PR_node9", name, vars, test.want)
			}
		})
	}
}

// A mutation's envelope of errors and data null is read in its evidence's
// rank: GitHub's rate limit answers 200 with a RATE_LIMITED error and the
// graphql pool's remaining figure 0, or the secondary-limit message
// (https://docs.github.com/en/graphql/overview/rate-limits-and-query-limits-for-the-graphql-api),
// a refused request keeps its status's verdict, and an execution error
// refuses the mutation as the document's own failure.
func TestGitHubSetDraftReadsALimitOrARefusalAheadOfTheDocumentsFailure(t *testing.T) {
	const read = "GET /api/v3/repos/example/example/pulls/9"
	record := strings.Replace(githubPullRecord, `"number":9`, `"number":9,"node_id":"PR_node9"`, 1)
	record = strings.Replace(record, `"draft":false`, `"draft":true`, 1)
	reset := strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10)
	for _, test := range []struct {
		name, body, remaining string
		status                int
		kind                  ErrorKind
		retryable             bool
	}{
		{name: "primary_limit", body: `{"data":null,"errors":[{"type":"RATE_LIMITED","message":"API rate limit exceeded for user ID 1."}]}`, remaining: "0", kind: KindRateLimited, retryable: true},
		{name: "secondary_limit", body: `{"data":null,"errors":[{"message":"You have exceeded a secondary rate limit. Please wait a few minutes before you try again."}]}`, remaining: "4000", kind: KindRateLimited, retryable: true},
		{name: "request_refused", body: `{"data":null,"errors":[{"type":"FORBIDDEN","message":"Resource not accessible by personal access token"}]}`, remaining: "4000", status: http.StatusForbidden, kind: KindForbidden},
		{name: "execution_error", body: `{"data":null,"errors":[{"message":"Something went wrong while executing your query. This may be the result of a timeout."}]}`, remaining: "4000", kind: KindUpstream},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := githubNewHarness(t, map[string]string{read: record, githubDocumentRoute: test.body})
			h.instance.answerHeaders(githubDocumentRoute, http.Header{
				"X-Ratelimit-Resource":  {"graphql"},
				"X-Ratelimit-Limit":     {"5000"},
				"X-Ratelimit-Remaining": {test.remaining},
				"X-Ratelimit-Reset":     {reset},
			})
			if test.status != 0 {
				h.instance.status(githubDocumentRoute, test.status)
			}
			err := h.client.SetDraft(t.Context(), githubTestRef(), PRRef{Number: 9}, false)
			fe, ok := errors.AsType[*Error](err)
			if !ok || fe.Kind != test.kind || fe.Retryable != test.retryable || fe.Status != cmp.Or(test.status, http.StatusOK) {
				t.Errorf("SetDraft = %v, want a %v failure, retryable %v", err, test.kind, test.retryable)
			}
		})
	}
}

func TestEachForgeSubmitsAReviewInItsOwnWords(t *testing.T) {
	const ghRoute, gtRoute = "POST /api/v3/repos/example/example/pulls/9/reviews", "POST /api/v1/repos/example/example/pulls/9/reviews"
	for _, test := range []struct {
		event   ReviewEvent
		gh, gt  string
		headSHA string
	}{
		{ReviewApprove, "APPROVE", "APPROVED", "abc"},
		{ReviewRequestChanges, "REQUEST_CHANGES", "REQUEST_CHANGES", ""},
		{ReviewComment, "COMMENT", "COMMENT", ""},
	} {
		t.Run(test.event.String(), func(t *testing.T) {
			req := NewReview{Event: test.event, Body: "b", HeadSHA: test.headSHA}
			gh := githubNewHarness(t, map[string]string{ghRoute: `{"id":1}`})
			gt := giteaNewHarness(t, map[string]string{gtRoute: `{"id":1}`})
			if err := gh.client.SubmitReview(t.Context(), githubTestRef(), PRRef{Number: 9}, req); err != nil {
				t.Fatalf("GitHub SubmitReview = %v", err)
			}
			if err := gt.client.SubmitReview(t.Context(), giteaTestRef(), PRRef{Number: 9}, req); err != nil {
				t.Fatalf("Gitea SubmitReview = %v", err)
			}
			gh.instance.mu.Lock()
			sentGH := sentJSON(t, gh.instance.bodies[ghRoute])
			gh.instance.mu.Unlock()
			gt.instance.mu.Lock()
			sentGT := sentJSON(t, gt.instance.bodies[gtRoute])
			gt.instance.mu.Unlock()
			if sentGH["event"] != test.gh || sentGH["body"] != "b" || test.headSHA != "" && sentGH["commit_id"] != test.headSHA {
				t.Errorf("GitHub SubmitReview sent %v, want event %s", sentGH, test.gh)
			}
			if sentGT["event"] != test.gt || sentGT["body"] != "b" || test.headSHA != "" && sentGT["commit_id"] != test.headSHA {
				t.Errorf("Gitea SubmitReview sent %v, want event %s", sentGT, test.gt)
			}
		})
	}
	h := githubNewHarness(t, nil)
	for _, req := range []NewReview{{}, {Event: ReviewComment}, {Event: ReviewEvent(9), Body: "b"}, {Event: ReviewApprove, HeadSHA: "../x"}} {
		if err := h.client.SubmitReview(t.Context(), githubTestRef(), PRRef{Number: 9}, req); err == nil || h.instance.count() != 0 {
			t.Errorf("SubmitReview(%+v) = %v after %d request(s), want a refusal with none", req, err, h.instance.count())
		}
	}
}

func TestGitLabSubmitsEachReviewOnItsOwnRoute(t *testing.T) {
	approve := "POST /api/v4/projects/" + gitlabTestEncoded + "/merge_requests/9/approve"
	notes := "POST /api/v4/projects/" + gitlabTestEncoded + "/merge_requests/9/notes"
	changes := gitlabDocumentRoute + " RequestChanges"
	h := gitlabNewHarness(t, map[string]string{approve: `{}`, notes: `{"id":1}`, changes: `{"data":{"mergeRequestRequestChanges":{"errors":[]}}}`})
	repo := gitlabRepoRef(gitlabTestSelector)
	for _, req := range []NewReview{{Event: ReviewApprove, HeadSHA: "abc"}, {Event: ReviewRequestChanges}, {Event: ReviewComment, Body: "b"}} {
		if err := h.client.SubmitReview(t.Context(), repo, PRRef{Number: 9}, req); err != nil {
			t.Fatalf("SubmitReview(%s) = %v, want nil", req.Event, err)
		}
	}
	if got := h.instance.arrived(); !slices.Equal(got, []string{approve, changes, notes}) {
		t.Errorf("SubmitReview sent %v, want the approval, the RequestChanges document and the note", got)
	}
	h.instance.mu.Lock()
	sha, note := sentJSON(t, h.instance.bodies[approve]), sentJSON(t, h.instance.bodies[notes])
	_, vars := documentBody(t, h.instance.bodies[changes])
	h.instance.mu.Unlock()
	if sha["sha"] != "abc" || note["body"] != "b" || vars["projectPath"] != gitlabTestSelector || vars["iid"] != "9" {
		t.Errorf("SubmitReview sent approval %v, note %v and document variables %v", sha, note, vars)
	}
	for _, req := range []NewReview{{Event: ReviewApprove, Body: "b"}, {Event: ReviewRequestChanges, HeadSHA: "abc"}} {
		before := len(h.instance.arrived())
		if err := h.client.SubmitReview(t.Context(), repo, PRRef{Number: 9}, req); !isCode(err, CodeRequestInvalid) || len(h.instance.arrived()) != before {
			t.Errorf("SubmitReview(%+v) = %v, want %s with nothing sent", req, err, CodeRequestInvalid)
		}
	}
}

func TestGitLabMutationsReadTheirPayloadsErrors(t *testing.T) {
	const doc = gitlabDocumentRoute + " AddReviewers"
	repo := gitlabRepoRef(gitlabTestSelector)
	ok := gitlabNewHarness(t, map[string]string{doc: `{"data":{"mergeRequestSetReviewers":{"errors":[]}}}`})
	if err := ok.client.RequestReview(t.Context(), repo, PRRef{Number: 9}, []string{"a", "b"}); err != nil {
		t.Fatalf("RequestReview = %v, want nil", err)
	}
	ok.instance.mu.Lock()
	name, vars := documentBody(t, ok.instance.bodies[doc])
	text := ok.instance.bodies[doc]
	ok.instance.mu.Unlock()
	if logins, _ := vars["reviewers"].([]any); name != "AddReviewers" || len(logins) != 2 || !strings.Contains(text, "operationMode: APPEND") {
		t.Errorf("RequestReview sent %s with %v, want both logins appended", name, vars)
	}
	for _, answer := range []string{`{"data":{"mergeRequestSetReviewers":{"errors":["Reviewers not able to be set: b"]}}}`, `{"data":{"mergeRequestSetReviewers":null}}`} {
		h := gitlabNewHarness(t, map[string]string{doc: answer})
		if err := h.client.RequestReview(t.Context(), repo, PRRef{Number: 9}, []string{"b"}); !isCode(err, CodeValidation) {
			t.Errorf("RequestReview answered %s = %v, want %s", answer, err, CodeValidation)
		}
	}
	draft := gitlabNewHarness(t, map[string]string{gitlabDocumentRoute + " SetDraft": `{"data":{"mergeRequestSetDraft":{"errors":[]}}}`})
	if err := draft.client.SetDraft(t.Context(), repo, PRRef{Number: 9}, true); err != nil {
		t.Fatalf("SetDraft = %v, want nil", err)
	}
	draft.instance.mu.Lock()
	_, vars = documentBody(t, draft.instance.bodies[gitlabDocumentRoute+" SetDraft"])
	draft.instance.mu.Unlock()
	if vars["draft"] != true || vars["iid"] != "9" {
		t.Errorf("SetDraft sent %v, want draft true on iid 9", vars)
	}
}

func TestEachForgeUpdatesABranchByItsOwnRoute(t *testing.T) {
	t.Run("github_merge", func(t *testing.T) {
		const route = "PUT /api/v3/repos/example/example/pulls/9/update-branch"
		h := githubNewHarness(t, map[string]string{route: `{"message":"Updating pull request branch."}`})
		if err := h.client.UpdateBranch(t.Context(), githubTestRef(), PRRef{Number: 9}, BranchUpdate{HeadSHA: "abc"}); err != nil {
			t.Fatalf("UpdateBranch = %v", err)
		}
		h.instance.mu.Lock()
		sent := sentJSON(t, h.instance.bodies[route])
		h.instance.mu.Unlock()
		if sent["expected_head_sha"] != "abc" {
			t.Errorf("UpdateBranch sent %v, want expected_head_sha abc", sent)
		}
	})
	t.Run("github_rebase", func(t *testing.T) {
		record := strings.Replace(githubPullRecord, `"number":9`, `"number":9,"node_id":"PR_node9"`, 1)
		h := githubNewHarness(t, map[string]string{"GET /api/v3/repos/example/example/pulls/9": record, githubDocumentRoute: `{"data":{"updatePullRequestBranch":{"pullRequest":{"headRefOid":"def"}}}}`})
		if err := h.client.UpdateBranch(t.Context(), githubTestRef(), PRRef{Number: 9}, BranchUpdate{HeadSHA: "abc", Rebase: true}); err != nil {
			t.Fatalf("UpdateBranch = %v", err)
		}
		h.instance.mu.Lock()
		name, vars := documentBody(t, h.instance.bodies[githubDocumentRoute])
		h.instance.mu.Unlock()
		if name != "UpdateBranch" || vars["id"] != "PR_node9" || vars["method"] != "REBASE" || vars["head"] != "abc" {
			t.Errorf("UpdateBranch sent %s with %v, want a REBASE of PR_node9 expecting abc", name, vars)
		}
	})
	t.Run("gitlab", func(t *testing.T) {
		rebase := "PUT /api/v4/projects/" + gitlabTestEncoded + "/merge_requests/9/rebase"
		read := "GET /api/v4/projects/" + gitlabTestEncoded + "/merge_requests/9"
		h := gitlabNewHarness(t, map[string]string{rebase: `{"rebase_in_progress":true}`, read: `{"iid":9,"sha":"abc"}`})
		repo := gitlabRepoRef(gitlabTestSelector)
		if err := h.client.UpdateBranch(t.Context(), repo, PRRef{Number: 9}, BranchUpdate{Rebase: true, HeadSHA: "abc"}); err != nil {
			t.Fatalf("UpdateBranch = %v", err)
		}
		if err := h.client.UpdateBranch(t.Context(), repo, PRRef{Number: 9}, BranchUpdate{Rebase: true, HeadSHA: "old"}); !isCode(err, CodeStaleHead) {
			t.Errorf("UpdateBranch pinned past = %v, want %s", err, CodeStaleHead)
		}
		if err := h.client.UpdateBranch(t.Context(), repo, PRRef{Number: 9}, BranchUpdate{}); !isCode(err, CodeRequestInvalid) {
			t.Errorf("UpdateBranch merging = %v, want %s", err, CodeRequestInvalid)
		}
		if got := h.instance.arrived(); !slices.Equal(got, []string{read, rebase, read}) {
			t.Errorf("UpdateBranch sent %v, want the read, the rebase, then the read refusing the stale pin", got)
		}
	})
	t.Run("gitea", func(t *testing.T) {
		const update = "POST /api/v1/repos/example/example/pulls/9/update"
		h := giteaNewHarness(t, map[string]string{update: ""})
		for _, rebase := range []bool{false, true} {
			if err := h.client.UpdateBranch(t.Context(), giteaTestRef(), PRRef{Number: 9}, BranchUpdate{Rebase: rebase}); err != nil {
				t.Fatalf("UpdateBranch = %v", err)
			}
			h.instance.mu.Lock()
			style := h.instance.queries[update].Get("style")
			h.instance.mu.Unlock()
			if want := map[bool]string{false: "merge", true: "rebase"}[rebase]; style != want {
				t.Errorf("UpdateBranch(rebase %v) sent style=%s, want %s", rebase, style, want)
			}
		}
	})
}

func TestGiteaSetDraftEditsTheWorkInProgressPrefix(t *testing.T) {
	const read, edit = "GET /api/v1/repos/example/example/pulls/9", "PATCH /api/v1/repos/example/example/pulls/9"
	for _, test := range []struct {
		name, title, answered, want string
		was, draft                  bool
		code                        string
	}{
		{name: "to_draft", title: "t", answered: "WIP: t", draft: true, want: "WIP: t"},
		{name: "to_ready", title: "[wip] t", answered: "t", was: true, want: "t"},
		{name: "a_prefix_beyond_the_defaults", title: "Draft: t", was: true, code: CodeAnswerMismatch},
	} {
		t.Run(test.name, func(t *testing.T) {
			record := func(title string, draft bool) string {
				b, _ := json.Marshal(map[string]any{"number": 9, "title": title, "draft": draft, "state": "open", "base": map[string]any{"ref": "main", "repo_id": 3}})
				return string(b)
			}
			h := giteaNewHarness(t, map[string]string{read: record(test.title, test.was), edit: record(test.answered, test.draft)})
			err := h.client.SetDraft(t.Context(), giteaTestRef(), PRRef{Number: 9}, test.draft)
			if test.code != "" {
				if !isCode(err, test.code) || slices.Contains(h.instance.arrived(), edit) {
					t.Errorf("SetDraft = %v, want %s with no edit", err, test.code)
				}
				return
			}
			h.instance.mu.Lock()
			sent := sentJSON(t, h.instance.bodies[edit])
			h.instance.mu.Unlock()
			if err != nil || sent["title"] != test.want {
				t.Errorf("SetDraft = %v after sending %v, want the title %q", err, sent, test.want)
			}
		})
	}
}

func TestEditPRSendsEachForgesDueAndMergeAfterTimes(t *testing.T) {
	at := time.Date(2026, 1, 20, 10, 0, 0, 0, time.UTC)
	zero := time.Time{}
	glRoute := "PUT /api/v4/projects/" + gitlabTestEncoded + "/merge_requests/9"
	const gtRoute = "PATCH /api/v1/repos/example/example/pulls/9"
	for _, test := range []struct {
		name string
		when *time.Time
		gl   any
		gt   map[string]any
	}{
		{name: "set", when: &at, gl: "2026-01-20T10:00:00Z", gt: map[string]any{"due_date": "2026-01-20T10:00:00Z"}},
		{name: "cleared", when: &zero, gl: nil, gt: map[string]any{"unset_due_date": true}},
	} {
		t.Run(test.name, func(t *testing.T) {
			gl := gitlabNewHarness(t, map[string]string{glRoute: `{"iid":9,"project_id":3,"state":"opened"}`})
			if _, err := gl.client.EditPR(t.Context(), gitlabRepoRef(gitlabTestSelector), PRRef{Number: 9}, PREdit{MergeAfter: test.when}); err != nil {
				t.Fatalf("GitLab EditPR = %v", err)
			}
			gt := giteaNewHarness(t, map[string]string{gtRoute: `{"number":9,"state":"open","base":{"ref":"main","repo_id":3}}`})
			if _, err := gt.client.EditPR(t.Context(), giteaTestRef(), PRRef{Number: 9}, PREdit{DueDate: test.when}); err != nil {
				t.Fatalf("Gitea EditPR = %v", err)
			}
			gl.instance.mu.Lock()
			sentGL := sentJSON(t, gl.instance.bodies[glRoute])
			gl.instance.mu.Unlock()
			gt.instance.mu.Lock()
			sentGT := sentJSON(t, gt.instance.bodies[gtRoute])
			gt.instance.mu.Unlock()
			if v, ok := sentGL["merge_after"]; !ok || v != test.gl {
				t.Errorf("GitLab EditPR sent %v, want merge_after %v", sentGL, test.gl)
			}
			for k, v := range test.gt {
				if sentGT[k] != v || len(sentGT) != 1 {
					t.Errorf("Gitea EditPR sent %v, want %s=%v alone", sentGT, k, v)
				}
			}
		})
	}
}
