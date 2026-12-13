package forgeapi

import (
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Expected values: GitHub's "Create a pull request" (head, base, title,
// body, draft; no labels parameter), "Update a pull request" (state) and
// "Add labels to an issue" at API version 2026-03-10, and "List workflow
// runs for a repository" (head_sha, at most 100 a page); GitLab v19.6.3-ee
// lib/api/merge_requests.rb:432-434 and :345-367 (create's parameters,
// merge_after a DateTime), :866-868 (state_event close or reopen),
// app/models/merge_request.rb:998-1023 with lib/gitlab/regex/merge_requests.rb:10-11
// (a draft read by its "Draft:" title), app/graphql/types/merge_request_type.rb:35,210
// (diffHeadSha, headPipeline) and lib/api/ci/pipelines.rb:446 (retry);
// Gitea v1.27.3 modules/structs/pull.go:121-147 (CreatePullRequestOption,
// due_date, labels by id), modules/setting/repository.go:229 ("WIP:" the
// first default work-in-progress prefix), routers/api/v1/shared/action.go:194
// (head_sha).

// githubPullRecord is a pull-request record of the canonical repository,
// id 7, cut to the keys the normalizer reads.
const githubPullRecord = `{"number":9,"state":"open","title":"t","body":"b","user":{"login":"u","type":"User"},` +
	`"html_url":"https://github.example/example/example/pull/9","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-02T00:00:00Z",` +
	`"draft":false,"labels":[],"comments":2,"review_comments":1,"mergeable":true,"mergeable_state":"clean",` +
	`"head":{"ref":"feature","sha":"abc","repo":{"id":7,"full_name":"example/example"}},` +
	`"base":{"ref":"main","sha":"def","repo":{"id":7,"full_name":"example/example"}}}`

func TestGitHubCreatePRSendsItsBranchesThenPutsItsLabelsOnTheNumber(t *testing.T) {
	const create, labels = "POST /api/v3/repos/example/example/pulls", "POST /api/v3/repos/example/example/issues/9/labels"
	h := githubNewHarness(t, map[string]string{create: githubPullRecord, labels: `[{"name":"bug","color":"d73a4a"}]`})
	got, err := h.client.CreatePR(t.Context(), githubTestRef(), NewPullRequest{
		SourceBranch: "feature", TargetBranch: "main", Title: "t", Body: "b", Labels: []string{"bug"}, Draft: true,
	})
	if err != nil {
		t.Fatalf("CreatePR = %v, want the created pull request", err)
	}
	h.instance.mu.Lock()
	sent, put := sentJSON(t, h.instance.bodies[create]), sentJSON(t, h.instance.bodies[labels])
	h.instance.mu.Unlock()
	want := map[string]any{"title": "t", "body": "b", "head": "feature", "base": "main", "draft": true}
	if len(sent) != len(want) {
		t.Errorf("CreatePR sent %v, want %v: the create route takes no labels", sent, want)
	}
	for k, v := range want {
		if sent[k] != v {
			t.Errorf("CreatePR sent %s=%v, want %v", k, sent[k], v)
		}
	}
	if names, _ := put["labels"].([]any); len(names) != 1 || names[0] != "bug" {
		t.Errorf("CreatePR put labels %v on the number, want [bug]", put)
	}
	if len(got.Labels) != 1 || got.Labels[0].Name != "bug" || got.Partial != nil {
		t.Errorf("CreatePR answered labels %v, partial %+v, want bug applied and no marker", got.Labels, got.Partial)
	}
	if got.Ref.Number != 9 || got.RepoForgeID != 7 || got.Comments != 3 || got.Action.Mergeable != SupportUnknown || got.Action.MergeBlocked != MergeBlockUnknown {
		t.Errorf("CreatePR answered %+v, want number 9 of repository 7, 3 comments, and its mergeability unknown", got)
	}
}

func TestGitHubCreatePRAnswersThePullRequestBesideALabelFailure(t *testing.T) {
	h := githubNewHarness(t, map[string]string{"POST /api/v3/repos/example/example/pulls": githubPullRecord})
	got, err := h.client.CreatePR(t.Context(), githubTestRef(), NewPullRequest{SourceBranch: "feature", TargetBranch: "main", Title: "t", Labels: []string{"bug", "triage"}})
	if err == nil {
		t.Fatal("CreatePR with a failed label write = nil, want the label write's error")
	}
	if got.Ref.Number != 9 || got.Partial == nil || got.Partial.Reason != PartialLabelsNotApplied || got.Partial.OmittedAtLeast != 2 {
		t.Errorf("CreatePR answered %+v beside its error, want pull request 9 marked labels_not_applied for both labels", got)
	}
}

func TestEachForgeOpensADraftAsItReadsOne(t *testing.T) {
	t.Run("gitlab", func(t *testing.T) {
		route := "POST /api/v4/projects/" + gitlabTestEncoded + "/merge_requests"
		h := gitlabNewHarness(t, map[string]string{route: `{"iid":4,"project_id":3,"title":"Draft: t","draft":true,"state":"opened"}`})
		after := time.Date(2026, 3, 1, 12, 0, 0, 0, time.FixedZone("", 3600))
		got, err := h.client.CreatePR(t.Context(), gitlabRepoRef(gitlabTestSelector), NewPullRequest{
			SourceBranch: "feature", TargetBranch: "main", Title: "t", Draft: true, MergeAfter: after,
		})
		if err != nil {
			t.Fatalf("CreatePR = %v, want the merge request", err)
		}
		h.instance.mu.Lock()
		sent := sentJSON(t, h.instance.bodies[route])
		h.instance.mu.Unlock()
		if sent["title"] != "Draft: t" || sent["source_branch"] != "feature" || sent["target_branch"] != "main" || sent["merge_after"] != "2026-03-01T11:00:00Z" {
			t.Errorf("CreatePR sent %v, want the Draft: title, both branches and merge_after in UTC", sent)
		}
		if _, ok := sent["draft"]; ok || !got.Draft {
			t.Errorf("CreatePR sent %v and answered draft %v, want no draft key and a draft answered", sent, got.Draft)
		}
	})
	t.Run("gitea", func(t *testing.T) {
		const route = "POST /api/v1/repos/example/example/pulls"
		h := giteaNewHarness(t, map[string]string{route: `{"number":4,"title":"WIP: t","state":"open","draft":true,"base":{"ref":"main","repo_id":3},"head":{"ref":"feature"}}`})
		due := time.Date(2026, 1, 20, 0, 0, 0, 0, time.UTC)
		if _, err := h.client.CreatePR(t.Context(), giteaTestRef(), NewPullRequest{SourceBranch: "feature", TargetBranch: "main", Title: "t", Draft: true, DueDate: due}); err != nil {
			t.Fatalf("CreatePR = %v, want the pull request", err)
		}
		h.instance.mu.Lock()
		sent := sentJSON(t, h.instance.bodies[route])
		h.instance.mu.Unlock()
		if sent["title"] != "WIP: t" || sent["head"] != "feature" || sent["base"] != "main" || sent["due_date"] != "2026-01-20T00:00:00Z" {
			t.Errorf("CreatePR sent %v, want the WIP: title, both branches and the due date", sent)
		}
	})
}

func TestAPullRequestInputItsForgeCannotTakeIsRefusedBeforeAnyRequest(t *testing.T) {
	at := time.Date(2026, 1, 20, 0, 0, 0, 0, time.UTC)
	base := NewPullRequest{SourceBranch: "feature", TargetBranch: "main", Title: "t"}
	with := func(edit func(*NewPullRequest)) NewPullRequest { r := base; edit(&r); return r }
	for _, test := range []struct {
		name string
		open func(t *testing.T) (*Client, func() int)
		code string
		req  NewPullRequest
	}{
		{"github_due_date", githubCounted, CodeRequestInvalid, with(func(r *NewPullRequest) { r.DueDate = at })},
		{"github_merge_after", githubCounted, CodeRequestInvalid, with(func(r *NewPullRequest) { r.MergeAfter = at })},
		{"gitlab_due_date", gitlabCounted, CodeRequestInvalid, with(func(r *NewPullRequest) { r.DueDate = at })},
		{"gitea_merge_after", giteaCounted, CodeRequestInvalid, with(func(r *NewPullRequest) { r.MergeAfter = at })},
		{"no_source_branch", githubCounted, CodeRequestInvalid, with(func(r *NewPullRequest) { r.SourceBranch = "" })},
		{"no_title", gitlabCounted, CodeRequestInvalid, with(func(r *NewPullRequest) { r.Title = " " })},
		{"a_traversing_branch", giteaCounted, CodeRefInvalid, with(func(r *NewPullRequest) { r.TargetBranch = "../main" })},
	} {
		t.Run(test.name, func(t *testing.T) {
			c, count := test.open(t)
			_, err := c.CreatePR(t.Context(), c.instanceRef(), test.req)
			if !isCode(err, test.code) {
				t.Errorf("CreatePR = %v, want %s", err, test.code)
			}
			if n := count(); n != 0 {
				t.Errorf("CreatePR sent %d request(s), want none", n)
			}
		})
	}
}

// githubCounted, gitlabCounted and giteaCounted are a client of each family
// and the count of the requests its instance saw.
func githubCounted(t *testing.T) (*Client, func() int) {
	h := githubNewHarness(t, nil)
	return h.client, h.instance.count
}

func gitlabCounted(t *testing.T) (*Client, func() int) {
	h := gitlabNewHarness(t, nil)
	return h.client, func() int { return len(h.instance.arrived()) }
}

func giteaCounted(t *testing.T) (*Client, func() int) {
	h := giteaNewHarness(t, nil)
	return h.client, func() int { return len(h.instance.arrived()) }
}

// instanceRef is the canonical repository of the client's family.
func (c *Client) instanceRef() RepoRef {
	switch c.d.(type) {
	case *gitlabClient:
		return gitlabRepoRef(gitlabTestSelector)
	case *giteaClient:
		return giteaTestRef()
	}
	return githubTestRef()
}

func TestAWrittenPullRequestNamingNoRepositoryIsRefused(t *testing.T) {
	const noBase = `{"number":9,"state":"closed","title":"t","base":{"ref":"main"}}`
	gh := githubNewHarness(t, map[string]string{"PATCH /api/v3/repos/example/example/pulls/9": noBase})
	if _, err := gh.client.ClosePR(t.Context(), githubTestRef(), PRRef{Number: 9}); !isCode(err, CodeAnswerMismatch) {
		t.Errorf("GitHub ClosePR of a record naming no base repository = %v, want %s", err, CodeAnswerMismatch)
	}
	gt := giteaNewHarness(t, map[string]string{"PATCH /api/v1/repos/example/example/pulls/9": noBase})
	if _, err := gt.client.ReopenPR(t.Context(), giteaTestRef(), PRRef{Number: 9}); !isCode(err, CodeAnswerMismatch) {
		t.Errorf("Gitea ReopenPR of a record naming no base repository = %v, want %s", err, CodeAnswerMismatch)
	}
}

func TestEachForgeClosesAndReopensByItsOwnSpelling(t *testing.T) {
	glRoute := "PUT /api/v4/projects/" + gitlabTestEncoded + "/merge_requests/9"
	for _, test := range []struct {
		name, route, key, want string
		write                  func(t *testing.T, routes map[string]string) (func() string, error)
	}{
		{"github_close", "PATCH /api/v3/repos/example/example/pulls/9", "state", "closed", githubStateWrite(true)},
		{"github_reopen", "PATCH /api/v3/repos/example/example/pulls/9", "state", "open", githubStateWrite(false)},
		{"gitlab_close", glRoute, "state_event", "close", gitlabStateWrite(true)},
		{"gitlab_reopen", glRoute, "state_event", "reopen", gitlabStateWrite(false)},
		{"gitea_close", "PATCH /api/v1/repos/example/example/pulls/9", "state", "closed", giteaStateWrite(true)},
		{"gitea_reopen", "PATCH /api/v1/repos/example/example/pulls/9", "state", "open", giteaStateWrite(false)},
	} {
		t.Run(test.name, func(t *testing.T) {
			record := `{"number":9,"iid":9,"project_id":3,"state":"opened","base":{"ref":"main","repo_id":3,"repo":{"id":3,"full_name":"example/example"}}}`
			body, err := test.write(t, map[string]string{test.route: record})
			if err != nil {
				t.Fatalf("the write = %v, want the pull request", err)
			}
			if sent := sentJSON(t, body()); len(sent) != 1 || sent[test.key] != test.want {
				t.Errorf("the write sent %v, want %s=%s alone", sent, test.key, test.want)
			}
		})
	}
}

// githubStateWrite, gitlabStateWrite and giteaStateWrite close, or else
// reopen, pull request 9 over routes, answering the write's error and the
// body it sent.
func githubStateWrite(closing bool) func(*testing.T, map[string]string) (func() string, error) {
	return func(t *testing.T, routes map[string]string) (func() string, error) {
		h := githubNewHarness(t, routes)
		write := h.client.ReopenPR
		if closing {
			write = h.client.ClosePR
		}
		_, err := write(t.Context(), githubTestRef(), PRRef{Number: 9})
		return func() string {
			h.instance.mu.Lock()
			defer h.instance.mu.Unlock()
			return h.instance.bodies["PATCH /api/v3/repos/example/example/pulls/9"]
		}, err
	}
}

func gitlabStateWrite(closing bool) func(*testing.T, map[string]string) (func() string, error) {
	return func(t *testing.T, routes map[string]string) (func() string, error) {
		h := gitlabNewHarness(t, routes)
		write := h.client.ReopenPR
		if closing {
			write = h.client.ClosePR
		}
		_, err := write(t.Context(), gitlabRepoRef(gitlabTestSelector), PRRef{Number: 9})
		return func() string {
			h.instance.mu.Lock()
			defer h.instance.mu.Unlock()
			return h.instance.bodies["PUT /api/v4/projects/"+gitlabTestEncoded+"/merge_requests/9"]
		}, err
	}
}

func giteaStateWrite(closing bool) func(*testing.T, map[string]string) (func() string, error) {
	return func(t *testing.T, routes map[string]string) (func() string, error) {
		h := giteaNewHarness(t, routes)
		write := h.client.ReopenPR
		if closing {
			write = h.client.ClosePR
		}
		_, err := write(t.Context(), giteaTestRef(), PRRef{Number: 9})
		return func() string {
			h.instance.mu.Lock()
			defer h.instance.mu.Unlock()
			return h.instance.bodies["PATCH /api/v1/repos/example/example/pulls/9"]
		}, err
	}
}

// githubRuns is a run list page of n runs on head, each concluded as
// conclusion, ids from first.
func githubRuns(head, conclusion string, first, n int) string {
	rows := make([]string, 0, n)
	for i := range n {
		rows = append(rows, `{"id":`+strconv.Itoa(first+i)+`,"head_sha":"`+head+`","status":"completed","conclusion":"`+conclusion+`"}`)
	}
	return `{"total_count":` + strconv.Itoa(n) + `,"workflow_runs":[` + strings.Join(rows, ",") + `]}`
}

func TestGitHubRerunFailedChecksRetriesTheFirstFailedRunOnTheHead(t *testing.T) {
	const runs, pull = "GET /api/v3/repos/example/example/actions/runs", "GET /api/v3/repos/example/example/pulls/9"
	page := `{"total_count":3,"workflow_runs":[{"id":1,"head_sha":"abc","status":"completed","conclusion":"success"},` +
		`{"id":2,"head_sha":"abc","status":"completed","conclusion":"failure"},{"id":3,"head_sha":"abc","status":"completed","conclusion":"failure"}]}`
	for _, test := range []struct {
		name, pin, page string
		routes          map[string]string
		code            string
		retried         string
	}{
		{name: "the_pull_requests_own_head", page: page, retried: "2", routes: map[string]string{pull: githubPullRecord}},
		{name: "a_pinned_head", pin: "abc", page: page, retried: "2"},
		{name: "a_cancelled_run", pin: "abc", page: githubRuns("abc", "cancelled", 5, 1), retried: "5"},
		{name: "nothing_failed", pin: "abc", page: githubRuns("abc", "success", 1, 2), code: CodeRunNotFailed},
		{name: "a_pin_no_run_carries", pin: "zzz", page: githubRuns("abc", "failure", 1, 1), code: CodeStaleHead},
		{name: "three_full_pages_of_passes", pin: "abc", page: githubRuns("abc", "success", 1, 100), code: CodeRunPageTruncated},
		{name: "a_pull_request_with_no_head", page: page, routes: map[string]string{pull: `{"number":9,"head":{"ref":"feature"}}`}, code: CodeMissingSHA},
	} {
		t.Run(test.name, func(t *testing.T) {
			routes := map[string]string{runs: test.page}
			maps.Copy(routes, test.routes)
			if test.retried != "" {
				routes["POST /api/v3/repos/example/example/actions/runs/"+test.retried+"/rerun-failed-jobs"] = `{}`
			}
			h := githubNewHarness(t, routes)
			err := h.client.RerunFailedChecks(t.Context(), githubTestRef(), PRRef{Number: 9}, test.pin)
			writes := slices.DeleteFunc(h.instance.arrived(), func(r string) bool { return strings.HasPrefix(r, "GET ") })
			if test.code != "" {
				if !isCode(err, test.code) || len(writes) != 0 {
					t.Errorf("RerunFailedChecks = %v after writes %v, want %s with none", err, writes, test.code)
				}
				return
			}
			if err != nil || !slices.Equal(writes, []string{"POST /api/v3/repos/example/example/actions/runs/" + test.retried + "/rerun-failed-jobs"}) {
				t.Errorf("RerunFailedChecks = %v after writes %v, want run %s retried alone", err, writes, test.retried)
			}
			h.instance.mu.Lock()
			q := h.instance.queries[runs]
			h.instance.mu.Unlock()
			if q.Get("head_sha") != "abc" || q.Get("per_page") != "100" {
				t.Errorf("RerunFailedChecks listed runs with %v, want head_sha=abc and per_page=100", q)
			}
		})
	}
}

func TestGitLabRerunFailedChecksRetriesTheHeadPipelineWhereItRan(t *testing.T) {
	const doc = gitlabDocumentRoute + " RerunHead"
	answer := func(head, status, project string) string {
		pipeline := `null`
		if status != "" {
			pipeline = `{"id":"gid://gitlab/Ci::Pipeline/5","status":"` + status + `","project":{"id":"gid://gitlab/Project/` + project + `"}}`
		}
		return `{"data":{"project":{"id":"gid://gitlab/Project/3","fullPath":"` + gitlabTestSelector + `","mergeRequest":{"diffHeadSha":"` + head + `","headPipeline":` + pipeline + `}},"queryComplexity":{"score":3,"limit":250}}}`
	}
	for _, test := range []struct {
		name, answer, pin, code, retried string
	}{
		{name: "a_failed_pipeline", answer: answer("abc", "FAILED", "3"), retried: "POST /api/v4/projects/3/pipelines/5/retry"},
		{name: "a_forks_canceled_pipeline", answer: answer("abc", "CANCELED", "9"), pin: "abc", retried: "POST /api/v4/projects/9/pipelines/5/retry"},
		{name: "a_passed_pipeline", answer: answer("abc", "SUCCESS", "3"), code: CodeRunNotFailed},
		{name: "no_pipeline_on_the_head", answer: answer("abc", "", "3"), code: CodeRunNotFailed},
		{name: "a_head_past_the_pin", answer: answer("abc", "FAILED", "3"), pin: "old", code: CodeStaleHead},
		{name: "no_head", answer: answer("", "FAILED", "3"), code: CodeMissingSHA},
	} {
		t.Run(test.name, func(t *testing.T) {
			routes := map[string]string{doc: test.answer}
			if test.retried != "" {
				routes[test.retried] = `{"id":5,"status":"pending"}`
			}
			h := gitlabNewHarness(t, routes)
			err := h.client.RerunFailedChecks(t.Context(), gitlabRepoRef(gitlabTestSelector), PRRef{Number: 1}, test.pin)
			sent := slices.DeleteFunc(h.instance.arrived(), func(r string) bool { return r == doc })
			if test.code != "" {
				if !isCode(err, test.code) || len(sent) != 0 {
					t.Errorf("RerunFailedChecks = %v after %v, want %s with nothing more sent", err, sent, test.code)
				}
				return
			}
			if err != nil || !slices.Equal(sent, []string{test.retried}) {
				t.Errorf("RerunFailedChecks = %v after %v, want %s alone", err, sent, test.retried)
			}
		})
	}
}

func TestGiteaRerunFailedChecksRetriesTheFailedRunOnThePin(t *testing.T) {
	const runs, post = "GET /api/v1/repos/example/example/actions/runs", "POST /api/v1/repos/example/example/actions/runs/6/rerun-failed-jobs"
	h := giteaNewHarness(t, map[string]string{
		giteaSwaggerRoute: `{"info":{"title":"Gitea API"},"paths":{` + giteaFailedJobsPath + `}}`,
		runs: `{"total_count":2,"workflow_runs":[{"id":5,"head_sha":"abc","status":"completed","conclusion":"success"},` +
			`{"id":6,"head_sha":"abc","status":"completed","conclusion":"failure"}]}`,
		post: "",
	})
	if err := h.client.RerunFailedChecks(t.Context(), giteaTestRef(), PRRef{Number: 1}, "abc"); err != nil {
		t.Fatalf("RerunFailedChecks = %v, want nil", err)
	}
	if sent := h.instance.arrived(); !slices.Equal(sent, []string{giteaSwaggerRoute, runs, post}) {
		t.Errorf("RerunFailedChecks sent %v, want the document, the head's runs and run 6's re-run", sent)
	}
	h.instance.mu.Lock()
	q := h.instance.queries[runs]
	h.instance.mu.Unlock()
	if q.Get("head_sha") != "abc" || q.Get("limit") != strconv.Itoa(giteaTestMaxItems) {
		t.Errorf("RerunFailedChecks listed runs with %v, want head_sha=abc at the instance's page maximum", q)
	}
}

// isCode reports whether err is an [*Error] of code.
func isCode(err error, code string) bool {
	fe, ok := errors.AsType[*Error](err)
	return ok && fe.Code == code
}
