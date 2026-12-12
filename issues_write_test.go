package forgeapi

import (
	"encoding/json"
	"net/http"
	"strconv"
	"testing"
)

// The expected values in this file are each forge's issue write at its pin:
// GitHub's "Create an issue" and "Update an issue" at API version 2026-03-10
// (title, body, labels; state, state_reason completed, not_planned or
// duplicate, duplicate_issue_id); GitLab's issues API at v19.6.3-ee
// (lib/api/issues.rb:351-389 POST :id/issues with title, description and
// labels; :396-421 PUT :id/issues/:issue_iid with state_event close or
// reopen; lib/api/helpers.rb:200-201, a write to a moved project answering 405
// "Non GET methods are not allowed for moved projects"); Gitea v1.27.3's
// routers/api/v1/repo/issue.go (CreateIssue taking label ids, EditIssue
// taking state) and its CreateIssueOption, EditIssueOption.

const githubIssueRecord = `{"id":11,"number":1,"state":"open","title":"t","labels":[{"name":"bug","color":"d73a4a"}],"user":{"login":"u","type":"User"}}`

// sentJSON decodes the body a request to route carried.
func sentJSON(t *testing.T, body string) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatalf("Setup: decoding the body sent %q: %v", body, err)
	}
	return out
}

func TestGitHubCreateIssueSendsTitleBodyAndLabelsAndMarksALabelDropped(t *testing.T) {
	const route = "POST /api/v3/repos/example/example/issues"
	h := githubNewHarness(t, map[string]string{route: githubIssueRecord})
	got, err := h.client.CreateIssue(t.Context(), githubTestRef(), NewIssue{Title: "t", Body: "b", Labels: []string{"Bug", "triage"}})
	if err != nil {
		t.Fatalf("CreateIssue = %v, want the created issue", err)
	}
	h.instance.mu.Lock()
	sent := sentJSON(t, h.instance.bodies[route])
	h.instance.mu.Unlock()
	if sent["title"] != "t" || sent["body"] != "b" || len(sent["labels"].([]any)) != 2 {
		t.Errorf("CreateIssue sent %v, want title, body and both label names", sent)
	}
	if p := got.Partial; p == nil || p.Reason != PartialLabelsNotApplied || p.Fetched != 1 || p.OmittedAtLeast != 1 {
		t.Errorf("CreateIssue answered labels %v for Bug and triage = partial %+v, want labels_not_applied counting bug applied and triage missing", got.Labels, p)
	}
	h = githubNewHarness(t, map[string]string{route: githubIssueRecord})
	if _, err := h.client.CreateIssue(t.Context(), githubTestRef(), NewIssue{Title: "t"}); err != nil {
		t.Fatalf("CreateIssue with no labels = %v, want the created issue", err)
	}
	h.instance.mu.Lock()
	sent = sentJSON(t, h.instance.bodies[route])
	h.instance.mu.Unlock()
	if _, ok := sent["labels"]; ok || len(sent) != 1 {
		t.Errorf("CreateIssue with no labels sent %v, want the title alone: the route reads a labels key, null included, as the labels to set", sent)
	}
}

func TestGitHubIssueStateWritesSendTheirStateAndReason(t *testing.T) {
	const route = "PATCH /api/v3/repos/example/example/issues/1"
	for _, test := range []struct {
		name  string
		close IssueClose
		want  map[string]any
	}{
		{name: "no_reason", want: map[string]any{"state": "closed"}},
		{name: "not_planned", close: IssueClose{Reason: CloseNotPlanned}, want: map[string]any{"state": "closed", "state_reason": "not_planned"}},
		{name: "completed", close: IssueClose{Reason: CloseCompleted}, want: map[string]any{"state": "closed", "state_reason": "completed"}},
		{name: "duplicate", close: IssueClose{Reason: CloseDuplicate, DuplicateOf: 77}, want: map[string]any{"state": "closed", "state_reason": "duplicate", "duplicate_issue_id": float64(77)}},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := githubNewHarness(t, map[string]string{route: githubIssueRecord})
			if _, err := h.client.CloseIssue(t.Context(), githubTestRef(), IssueRef{Number: 1}, test.close); err != nil {
				t.Fatalf("CloseIssue = %v, want the issue", err)
			}
			h.instance.mu.Lock()
			sent := sentJSON(t, h.instance.bodies[route])
			h.instance.mu.Unlock()
			if len(sent) != len(test.want) {
				t.Errorf("CloseIssue sent %v, want %v", sent, test.want)
			}
			for k, v := range test.want {
				if sent[k] != v {
					t.Errorf("CloseIssue sent %s=%v, want %v", k, sent[k], v)
				}
			}
		})
	}
	h := githubNewHarness(t, map[string]string{route: githubIssueRecord})
	if _, err := h.client.ReopenIssue(t.Context(), githubTestRef(), IssueRef{Number: 1}); err != nil {
		t.Fatalf("ReopenIssue = %v, want the issue", err)
	}
	h.instance.mu.Lock()
	sent := sentJSON(t, h.instance.bodies[route])
	h.instance.mu.Unlock()
	if len(sent) != 1 || sent["state"] != "open" {
		t.Errorf("ReopenIssue sent %v, want state=open alone", sent)
	}
}

func TestAnIssueWriteItsForgeCannotSendIsRefusedBeforeAnyRequest(t *testing.T) {
	github := githubNewHarness(t, nil)
	gitlab := gitlabNewHarness(t, nil)
	gitea := giteaNewHarness(t, nil)
	for _, test := range []struct {
		name  string
		call  func() error
		count func() int
	}{
		{"github_reopened_is_no_close", func() error {
			_, err := github.client.CloseIssue(t.Context(), githubTestRef(), IssueRef{Number: 1}, IssueClose{Reason: CloseReopened})
			return err
		}, github.instance.count},
		{"github_reason_outside_the_members", func() error {
			_, err := github.client.CloseIssue(t.Context(), githubTestRef(), IssueRef{Number: 1}, IssueClose{Reason: CloseReason(9)})
			return err
		}, github.instance.count},
		{"github_duplicate_without_its_reason", func() error {
			_, err := github.client.CloseIssue(t.Context(), githubTestRef(), IssueRef{Number: 1}, IssueClose{Reason: CloseCompleted, DuplicateOf: 77})
			return err
		}, github.instance.count},
		{"github_empty_title", func() error {
			_, err := github.client.CreateIssue(t.Context(), githubTestRef(), NewIssue{Title: " "})
			return err
		}, github.instance.count},
		{"gitlab_label_with_a_comma", func() error {
			_, err := gitlab.client.CreateIssue(t.Context(), gitlabRepoRef("group/project"), NewIssue{Title: "t", Labels: []string{"a,b"}})
			return err
		}, func() int { return len(gitlab.instance.arrived()) }},
		{"gitlab_any_reason", func() error {
			_, err := gitlab.client.CloseIssue(t.Context(), gitlabRepoRef("group/project"), IssueRef{Number: 1}, IssueClose{Reason: CloseCompleted})
			return err
		}, func() int { return len(gitlab.instance.arrived()) }},
		{"gitea_any_duplicate", func() error {
			_, err := gitea.client.CloseIssue(t.Context(), giteaTestRef(), IssueRef{Number: 1}, IssueClose{DuplicateOf: 77})
			return err
		}, func() int { return len(gitea.instance.arrived()) }},
		{"gitea_issue_number_zero", func() error {
			_, err := gitea.client.ReopenIssue(t.Context(), giteaTestRef(), IssueRef{})
			return err
		}, func() int { return len(gitea.instance.arrived()) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			before := test.count()
			err := test.call()
			var fe *Error
			if !githubAsError(err, &fe) || (fe.Code != CodeRequestInvalid && fe.Code != CodeRepoRefInvalid) {
				t.Errorf("the write = %v, want it refused request_invalid or repo_ref_invalid", err)
			}
			if sent := test.count() - before; sent != 0 {
				t.Errorf("the write sent %d request(s), want none", sent)
			}
		})
	}
}

func TestAReadOnlyClientSendsNoIssueWrite(t *testing.T) {
	github := githubNewHarness(t, nil, WithMutations(false))
	gitlab := gitlabNewHarness(t, nil, WithMutations(false))
	gitea := giteaNewHarness(t, nil, WithMutations(false))
	for name, call := range map[string]func() error{
		"github": func() error {
			_, err := github.client.ReopenIssue(t.Context(), githubTestRef(), IssueRef{Number: 1})
			return err
		},
		"gitlab": func() error {
			_, err := gitlab.client.CreateIssue(t.Context(), gitlabRepoRef("group/project"), NewIssue{Title: "t"})
			return err
		},
		"gitea": func() error {
			_, err := gitea.client.CloseIssue(t.Context(), giteaTestRef(), IssueRef{Number: 1}, IssueClose{})
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			err := call()
			var fe *Error
			if !githubAsError(err, &fe) || fe.Code != CodeMutationsDisabled {
				t.Errorf("a write on a read-only client = %v, want %s", err, CodeMutationsDisabled)
			}
		})
	}
	for _, sent := range append(append(github.instance.arrived(), gitlab.instance.arrived()...), gitea.instance.arrived()...) {
		if sent != "GET /api/v3/versions" {
			t.Errorf("a read-only client sent %s, want no write", sent)
		}
	}
}

func TestGitLabIssueWritesSendTheirStateEvent(t *testing.T) {
	const route = "PUT /api/v4/projects/group%2Fproject/issues/23"
	record := `{"id":41,"iid":23,"state":"closed","labels":["bug"]}`
	for _, test := range []struct {
		name, event string
		write       func(h *gitlabHarness) (Issue, error)
	}{
		{"close", "close", func(h *gitlabHarness) (Issue, error) {
			return h.client.CloseIssue(t.Context(), gitlabRepoRef("group/project"), IssueRef{Number: 23}, IssueClose{})
		}},
		{"reopen", "reopen", func(h *gitlabHarness) (Issue, error) {
			return h.client.ReopenIssue(t.Context(), gitlabRepoRef("group/project"), IssueRef{Number: 23})
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := gitlabNewHarness(t, map[string]string{route: record})
			if _, err := test.write(h); err != nil {
				t.Fatalf("the write = %v, want the issue", err)
			}
			h.instance.mu.Lock()
			sent := sentJSON(t, h.instance.bodies[route])
			h.instance.mu.Unlock()
			if len(sent) != 1 || sent["state_event"] != test.event {
				t.Errorf("the write sent %v, want state_event=%s alone", sent, test.event)
			}
		})
	}
	const create = "POST /api/v4/projects/group%2Fproject/issues"
	h := gitlabNewHarness(t, map[string]string{create: `{"id":41,"iid":24,"state":"opened","labels":["bug"]}`})
	got, err := h.client.CreateIssue(t.Context(), gitlabRepoRef("group/project"), NewIssue{Title: "t", Body: "b", Labels: []string{"bug"}})
	if err != nil || got.Ref.Number != 24 || got.Partial != nil {
		t.Fatalf("CreateIssue = (%+v, %v), want issue 24 with its label applied", got, err)
	}
	h.instance.mu.Lock()
	sent := sentJSON(t, h.instance.bodies[create])
	h.instance.mu.Unlock()
	if sent["title"] != "t" || sent["description"] != "b" || len(sent["labels"].([]any)) != 1 {
		t.Errorf("CreateIssue sent %v, want title, description and the label", sent)
	}
}

func TestGitLabAWriteToAMovedProjectIsTheMove(t *testing.T) {
	const route = "PUT /api/v4/projects/group%2Fproject/issues/23"
	h := gitlabNewHarness(t, map[string]string{route: `{"message":"Non GET methods are not allowed for moved projects"}`})
	h.instance.status(route, http.StatusMethodNotAllowed)
	_, err := h.client.CloseIssue(t.Context(), gitlabRepoRef("group/project"), IssueRef{Number: 23}, IssueClose{})
	var fe *Error
	if !githubAsError(err, &fe) || fe.Code != CodeRepoRefStale || fe.Kind != KindMoved || fe.Moved == nil || fe.Moved.To != nil {
		t.Errorf("a write to a moved project = %v, want repo_ref_stale under KindMoved carrying a move with no new home", err)
	}
	h = gitlabNewHarness(t, map[string]string{route: `{"message":"405 Method Not Allowed"}`})
	h.instance.status(route, http.StatusMethodNotAllowed)
	_, err = h.client.CloseIssue(t.Context(), gitlabRepoRef("group/project"), IssueRef{Number: 23}, IssueClose{})
	if !githubAsError(err, &fe) || fe.Code == CodeRepoRefStale {
		t.Errorf("a 405 of other words = %v, want no move", err)
	}
}

const (
	giteaLabelsRoute    = "GET /api/v1/repos/example/example/labels"
	giteaOrgLabelsRoute = "GET /api/v1/orgs/example/labels"
	giteaCreateRoute    = "POST /api/v1/repos/example/example/issues"
	giteaIssueRecord    = `{"id":70,"number":7,"state":"open","title":"t","labels":[{"id":5,"name":"bug"}]}`
)

func TestGiteaCreateIssueSendsTheLabelIDsItsNamesResolveTo(t *testing.T) {
	h := giteaNewHarness(t, map[string]string{
		giteaLabelsRoute:    `[{"id":5,"name":"bug"}]`,
		giteaOrgLabelsRoute: `[{"id":9,"name":"org-wide"}]`,
		giteaCreateRoute:    giteaIssueRecord,
	})
	if _, err := h.client.CreateIssue(t.Context(), giteaTestRef(), NewIssue{Title: "t", Labels: []string{"bug", "org-wide"}}); err != nil {
		t.Fatalf("CreateIssue = %v, want the issue", err)
	}
	h.instance.mu.Lock()
	sent := sentJSON(t, h.instance.bodies[giteaCreateRoute])
	q := h.instance.queries[giteaLabelsRoute]
	h.instance.mu.Unlock()
	ids, _ := sent["labels"].([]any)
	if len(ids) != 2 || ids[0] != float64(5) || ids[1] != float64(9) || sent["title"] != "t" {
		t.Errorf("CreateIssue sent %v, want title and the label ids 5 and 9", sent)
	}
	if q.Get("limit") != "50" || q.Get("page") != "1" {
		t.Errorf("the label read sent %v, want page 1 at the instance's maximum of 50", q)
	}
}

func TestGiteaALabelNameNoPageHoldsIsRefusedWithNothingWritten(t *testing.T) {
	full := "["
	for i := range giteaTestMaxItems {
		if i > 0 {
			full += ","
		}
		full += `{"id":` + strconv.Itoa(i+1) + `,"name":"l"}`
	}
	full += "]"
	for _, test := range []struct {
		name, repo, code string
		orgRead          bool
	}{
		{name: "whole_lists", repo: `[{"id":5,"name":"bug"}]`, code: CodeValidation, orgRead: true},
		{name: "full_page", repo: full, code: CodeLabelPageTruncated},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := giteaNewHarness(t, map[string]string{giteaLabelsRoute: test.repo, giteaOrgLabelsRoute: `[]`, giteaCreateRoute: giteaIssueRecord})
			_, err := h.client.CreateIssue(t.Context(), giteaTestRef(), NewIssue{Title: "t", Labels: []string{"missing"}})
			var fe *Error
			if !githubAsError(err, &fe) || fe.Code != test.code {
				t.Errorf("CreateIssue naming a label no page holds = %v, want %s", err, test.code)
			}
			orgRead := false
			for _, sent := range h.instance.arrived() {
				orgRead = orgRead || sent == giteaOrgLabelsRoute
				if sent == giteaCreateRoute {
					t.Errorf("CreateIssue sent %s, want nothing written", sent)
				}
			}
			if orgRead != test.orgRead {
				t.Errorf("CreateIssue read the organization's labels %t, want %t", orgRead, test.orgRead)
			}
		})
	}
}

func TestGiteaIssueStateWritesSendTheirState(t *testing.T) {
	const route = "PATCH /api/v1/repos/example/example/issues/7"
	for name, want := range map[string]string{"close": "closed", "reopen": "open"} {
		t.Run(name, func(t *testing.T) {
			h := giteaNewHarness(t, map[string]string{route: giteaIssueRecord})
			var err error
			if name == "close" {
				_, err = h.client.CloseIssue(t.Context(), giteaTestRef(), IssueRef{Number: 7}, IssueClose{})
			} else {
				_, err = h.client.ReopenIssue(t.Context(), giteaTestRef(), IssueRef{Number: 7})
			}
			if err != nil {
				t.Fatalf("the write = %v, want the issue", err)
			}
			h.instance.mu.Lock()
			sent := sentJSON(t, h.instance.bodies[route])
			h.instance.mu.Unlock()
			if len(sent) != 1 || sent["state"] != want {
				t.Errorf("the write sent %v, want state=%s alone", sent, want)
			}
		})
	}
}
