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

func TestGitLabSetDraftReadsItsPayloadsErrors(t *testing.T) {
	const doc = gitlabDocumentRoute + " SetDraft"
	repo := gitlabRepoRef(gitlabTestSelector)
	ok := gitlabNewHarness(t, map[string]string{doc: `{"data":{"mergeRequestSetDraft":{"errors":[]}}}`})
	if err := ok.client.SetDraft(t.Context(), repo, PRRef{Number: 9}, true); err != nil {
		t.Fatalf("SetDraft = %v, want nil", err)
	}
	ok.instance.mu.Lock()
	name, vars := documentBody(t, ok.instance.bodies[doc])
	ok.instance.mu.Unlock()
	if name != "SetDraft" || vars["draft"] != true || vars["iid"] != "9" {
		t.Errorf("SetDraft sent %s with %v, want draft true on iid 9", name, vars)
	}
	for _, answer := range []string{`{"data":{"mergeRequestSetDraft":{"errors":["The merge request cannot be marked"]}}}`, `{"data":{"mergeRequestSetDraft":null}}`} {
		h := gitlabNewHarness(t, map[string]string{doc: answer})
		if err := h.client.SetDraft(t.Context(), repo, PRRef{Number: 9}, true); !isCode(err, CodeValidation) {
			t.Errorf("SetDraft answered %s = %v, want %s", answer, err, CodeValidation)
		}
	}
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
