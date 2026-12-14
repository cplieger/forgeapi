package forgeapi

import (
	"errors"
	"net/http"
	"slices"
	"testing"
	"time"
)

// Expected values: GitHub's "Update an issue", "Lock an issue" (off-topic,
// too heated, resolved, spam), "Unlock an issue" and "Create an issue
// comment" at API version 2026-03-10; GitLab v19.6.3-ee lib/api/issues.rb:118-136
// (due_date YYYY-MM-DD, discussion_locked) and lib/api/notes.rb:157-169;
// Gitea v1.27.3 routers/api/v1/api.go:1612 (EditDeadlineOption.due_date),
// LockIssueOption.lock_reason and modules/setting/repository.go:252; Forgejo
// v17.0.3 IssueLockOption.reason, required, its lock handler answering 409
// for an issue already in the state asked.

func TestGitHubEditIssueSendsTheFieldsItSetsAndRefusesADueDate(t *testing.T) {
	const route = "PATCH /api/v3/repos/example/example/issues/1"
	h := githubNewHarness(t, map[string]string{route: githubIssueRecord})
	if _, err := h.client.EditIssue(t.Context(), githubTestRef(), IssueRef{Number: 1}, IssueEdit{Body: new("")}); err != nil {
		t.Fatalf("EditIssue = %v, want the issue", err)
	}
	h.instance.mu.Lock()
	sent := sentJSON(t, h.instance.bodies[route])
	h.instance.mu.Unlock()
	if body, ok := sent["body"]; !ok || body != "" || len(sent) != 1 {
		t.Errorf("EditIssue clearing the body sent %v, want body \"\" alone", sent)
	}
	before := h.instance.count()
	_, err := h.client.EditIssue(t.Context(), githubTestRef(), IssueRef{Number: 1}, IssueEdit{DueDate: new(time.Time{})})
	var fe *Error
	if !githubAsError(err, &fe) || fe.Code != CodeRequestInvalid || h.instance.count() != before {
		t.Errorf("EditIssue setting a due date on GitHub = %v after %d request(s), want request_invalid with none", err, h.instance.count()-before)
	}
	if _, err := h.client.EditIssue(t.Context(), githubTestRef(), IssueRef{Number: 1}, IssueEdit{}); !githubAsError(err, &fe) || fe.Code != CodeRequestInvalid {
		t.Errorf("EditIssue changing nothing = %v, want request_invalid", err)
	}
}

func TestGitLabEditIssueSendsTheDueDateAsItsDayInUTCAndNullToClearIt(t *testing.T) {
	const route = "PUT /api/v4/projects/group%2Fproject/issues/23"
	east := time.FixedZone("UTC+10", 10*3600)
	for _, test := range []struct {
		name string
		due  time.Time
		want any
	}{
		{name: "a_day", due: time.Date(2026, 3, 11, 2, 0, 0, 0, east), want: "2026-03-10"},
		{name: "cleared", want: nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := gitlabNewHarness(t, map[string]string{route: `{"id":41,"iid":23,"state":"opened","due_date":"2026-03-10"}`})
			if _, err := h.client.EditIssue(t.Context(), gitlabRepoRef("group/project"), IssueRef{Number: 23}, IssueEdit{Title: new("t"), DueDate: &test.due}); err != nil {
				t.Fatalf("EditIssue = %v, want the issue", err)
			}
			h.instance.mu.Lock()
			sent := sentJSON(t, h.instance.bodies[route])
			h.instance.mu.Unlock()
			if due, ok := sent["due_date"]; !ok || due != test.want || sent["title"] != "t" || len(sent) != 2 {
				t.Errorf("EditIssue sent %v, want title t and due_date %v", sent, test.want)
			}
		})
	}
}

func TestGiteaEditIssueSetsTheDueDateOnItsOwnRouteFirst(t *testing.T) {
	const (
		deadline = "POST /api/v1/repos/example/example/issues/7/deadline"
		edit     = "PATCH /api/v1/repos/example/example/issues/7"
	)
	due := time.Date(2026, 1, 20, 0, 0, 0, 0, time.UTC)
	for _, test := range []struct {
		name string
		edit IssueEdit
		sent []string
		want any
	}{
		{name: "a_due_date", edit: IssueEdit{DueDate: &due}, sent: []string{deadline, edit}, want: "2026-01-20T00:00:00Z"},
		{name: "cleared", edit: IssueEdit{DueDate: new(time.Time{})}, sent: []string{deadline, edit}, want: nil},
		{name: "a_title_alone", edit: IssueEdit{Title: new("t")}, sent: []string{edit}},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := giteaNewHarness(t, map[string]string{deadline: `{"due_date":null}`, edit: giteaIssueRecord})
			if _, err := h.client.EditIssue(t.Context(), giteaTestRef(), IssueRef{Number: 7}, test.edit); err != nil {
				t.Fatalf("EditIssue = %v, want the issue", err)
			}
			if got := h.instance.arrived(); len(got) != len(test.sent) || got[0] != test.sent[0] {
				t.Fatalf("EditIssue sent %v, want %v", got, test.sent)
			}
			if test.edit.DueDate == nil {
				return
			}
			h.instance.mu.Lock()
			sent := sentJSON(t, h.instance.bodies[deadline])
			h.instance.mu.Unlock()
			if got, ok := sent["due_date"]; !ok || got != test.want {
				t.Errorf("the deadline route was sent %v, want due_date %v", sent, test.want)
			}
		})
	}
}

func TestLockIssueSendsEachForgesReason(t *testing.T) {
	t.Run("github", func(t *testing.T) {
		const route = "PUT /api/v3/repos/example/example/issues/1/lock"
		for reason, want := range map[LockReason]any{LockTooHeated: "too heated", LockOffTopic: "off-topic", LockReasonUnknown: nil} {
			h := githubNewHarness(t, map[string]string{route: ""})
			if err := h.client.LockIssue(t.Context(), githubTestRef(), IssueRef{Number: 1}, IssueLock{Reason: reason}); err != nil {
				t.Fatalf("LockIssue(%v) = %v, want nil", reason, err)
			}
			h.instance.mu.Lock()
			body := h.instance.bodies[route]
			h.instance.mu.Unlock()
			if got := sentJSON(t, body)["lock_reason"]; got != want {
				t.Errorf("LockIssue(%v) sent lock_reason %v, want %v", reason, got, want)
			}
		}
	})
	t.Run("gitlab", func(t *testing.T) {
		const route = "PUT /api/v4/projects/group%2Fproject/issues/23"
		for name, lock := range map[string]bool{"lock": true, "unlock": false} {
			h := gitlabNewHarness(t, map[string]string{route: `{"id":41,"iid":23,"state":"opened"}`})
			var err error
			if lock {
				err = h.client.LockIssue(t.Context(), gitlabRepoRef("group/project"), IssueRef{Number: 23}, IssueLock{})
			} else {
				err = h.client.UnlockIssue(t.Context(), gitlabRepoRef("group/project"), IssueRef{Number: 23})
			}
			h.instance.mu.Lock()
			sent := sentJSON(t, h.instance.bodies[route])
			h.instance.mu.Unlock()
			if err != nil || len(sent) != 1 || sent["discussion_locked"] != lock {
				t.Errorf("%s = %v, sent %v, want discussion_locked=%t alone", name, err, sent, lock)
			}
		}
		h := gitlabNewHarness(t, nil)
		err := h.client.LockIssue(t.Context(), gitlabRepoRef("group/project"), IssueRef{Number: 23}, IssueLock{Reason: LockSpam})
		var fe *Error
		if !githubAsError(err, &fe) || fe.Code != CodeRequestInvalid || len(h.instance.arrived()) != 0 {
			t.Errorf("LockIssue with a reason on GitLab = %v, want request_invalid with nothing sent", err)
		}
	})
	t.Run("gitea_family", func(t *testing.T) {
		const route = "PUT /api/v1/repos/example/example/issues/7/lock"
		h := giteaNewHarness(t, map[string]string{route: "", giteaSwaggerRoute: `{"info":{"title":"Gitea API"},"paths":{` + giteaLockDocPath + `}}`})
		if err := h.client.LockIssue(t.Context(), giteaTestRef(), IssueRef{Number: 7}, IssueLock{Reason: LockResolved}); err != nil {
			t.Fatalf("LockIssue = %v, want nil", err)
		}
		h.instance.mu.Lock()
		sent := sentJSON(t, h.instance.bodies[route])
		h.instance.mu.Unlock()
		if sent["lock_reason"] != "Resolved" || sent["reason"] != "Resolved" {
			t.Errorf("LockIssue sent %v, want Resolved under Gitea's lock_reason and Forgejo's reason", sent)
		}
		h.driver.forgejo = true
		before := len(h.instance.arrived())
		err := h.client.LockIssue(t.Context(), giteaTestRef(), IssueRef{Number: 7}, IssueLock{})
		var fe *Error
		if !githubAsError(err, &fe) || fe.Code != CodeRequestInvalid || len(h.instance.arrived()) != before {
			t.Errorf("LockIssue with no reason on Forgejo = %v, want request_invalid with nothing sent", err)
		}
	})
}

// The issue lock path as gitea.com's 29.0.0+dev and codeberg.org's 17.0.0
// documents spell it; Gitea v1.27.3 and Forgejo v17.0.0 declare it, Forgejo
// v15.0.9 and v16.0.5 do not, as the API document each tag ships says.
const (
	giteaLockDocPath   = `"/repos/{owner}/{repo}/issues/{index}/lock":{"put":{"operationId":"issueLockIssue"},"delete":{"operationId":"issueUnlockIssue"}}`
	forgejoLockDocPath = `"/repos/{owner}/{repo}/issues/{index}/lock":{"put":{"operationId":"lockIssue"},"delete":{"operationId":"unlockIssue"}}`
)

func TestGiteaFamilyLockIsSentOnlyWhereTheDocumentDeclaresIt(t *testing.T) {
	const lock = "/api/v1/repos/example/example/issues/7/lock"
	for _, test := range []struct {
		name, title, paths string
		forgejo, declared  bool
	}{
		{name: "gitea_1.27", title: "Gitea API", paths: giteaLockDocPath, declared: true},
		{name: "forgejo_17", title: "Forgejo API", paths: forgejoLockDocPath, forgejo: true, declared: true},
		{name: "forgejo_16", title: "Forgejo API", paths: `"/repos/{owner}/{repo}/actions/runs/{run_id}/logs":{"get":{}}`, forgejo: true},
	} {
		for verb, write := range map[string]func(*Client) error{
			http.MethodPut: func(c *Client) error {
				return c.LockIssue(t.Context(), giteaTestRef(), IssueRef{Number: 7}, IssueLock{Reason: LockResolved})
			},
			http.MethodDelete: func(c *Client) error { return c.UnlockIssue(t.Context(), giteaTestRef(), IssueRef{Number: 7}) },
		} {
			t.Run(test.name+"_"+verb, func(t *testing.T) {
				h := giteaNewHarness(t, map[string]string{
					giteaSwaggerRoute: `{"info":{"title":"` + test.title + `"},"paths":{` + test.paths + `}}`,
					verb + " " + lock: "",
				})
				h.driver.forgejo = test.forgejo
				err := write(h.client)
				sent := h.instance.arrived()
				if test.declared {
					if err != nil || !slices.Equal(sent, []string{giteaSwaggerRoute, verb + " " + lock}) {
						t.Errorf("the lock write = %v after %v, want nil after the document and %s %s", err, sent, verb, lock)
					}
					return
				}
				fe, ok := errors.AsType[*Error](err)
				if !ok || fe.Code != CodeCapabilityUnsupported || fe.Capability != CapLockIssues || fe.Status != 0 {
					t.Errorf("the lock write = %v, want %s on %s with no status", err, CodeCapabilityUnsupported, CapLockIssues)
				}
				if !slices.Equal(sent, []string{giteaSwaggerRoute}) {
					t.Errorf("the lock write sent %v, want the document read alone", sent)
				}
			})
		}
	}
}

func TestForgejoReadsALockInTheStateAskedAsDone(t *testing.T) {
	h := giteaNewAnsweringHarness(t, http.StatusConflict, nil, "")
	h.driver.forgejo = true
	h.driver.mu.Lock()
	h.driver.swagger = &giteaSwaggerDoc{Paths: map[string]map[string]struct{}{giteaLockPath: {}}}
	h.driver.mu.Unlock()
	if err := h.client.LockIssue(t.Context(), giteaTestRef(), IssueRef{Number: 7}, IssueLock{Reason: LockSpam}); err != nil {
		t.Errorf("LockIssue of a locked issue on Forgejo = %v, want nil", err)
	}
	if err := h.client.UnlockIssue(t.Context(), giteaTestRef(), IssueRef{Number: 7}); err != nil {
		t.Errorf("UnlockIssue of an unlocked issue on Forgejo = %v, want nil", err)
	}
}

func TestAddCommentWritesTheBodyAndAnswersTheComment(t *testing.T) {
	const at = `"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-02T00:00:00Z"`
	t.Run("github", func(t *testing.T) {
		const route = "POST /api/v3/repos/example/example/issues/1/comments"
		h := githubNewHarness(t, map[string]string{route: `{"id":21,"body":"hi","user":{"login":"u","type":"Bot"},"html_url":"w",` + at + `}`})
		got, err := h.client.AddComment(t.Context(), githubTestRef(), IssueRef{Number: 1}, NewComment{Body: "hi"})
		h.instance.mu.Lock()
		sent := sentJSON(t, h.instance.bodies[route])
		h.instance.mu.Unlock()
		if err != nil || got.ForgeID != 21 || got.AuthorKind != AccountKindBot || got.WebURL != "w" || got.UpdatedAt.IsZero() || sent["body"] != "hi" {
			t.Errorf("AddComment = (%+v, %v), sent %v, want comment 21 by a bot, its address and times, the body sent", got, err, sent)
		}
	})
	t.Run("gitlab", func(t *testing.T) {
		const route = "POST /api/v4/projects/group%2Fproject/issues/23/notes"
		h := gitlabNewHarness(t, map[string]string{route: `{"id":21,"body":"hi","author":{"username":"u"},` + at + `}`})
		got, err := h.client.AddComment(t.Context(), gitlabRepoRef("group/project"), IssueRef{Number: 23}, NewComment{Body: "hi"})
		h.instance.mu.Lock()
		sent := sentJSON(t, h.instance.bodies[route])
		h.instance.mu.Unlock()
		if err != nil || got.ForgeID != 21 || got.Author != "u" || got.CreatedAt.IsZero() || sent["body"] != "hi" || len(sent) != 1 {
			t.Errorf("AddComment = (%+v, %v), sent %v, want note 21 by u with its times, the body alone sent", got, err, sent)
		}
	})
	t.Run("gitea", func(t *testing.T) {
		const route = "POST /api/v1/repos/example/example/issues/7/comments"
		h := giteaNewHarness(t, map[string]string{route: `{"id":21,"body":"hi","user":{"login":"u"},"html_url":"w",` + at + `}`})
		got, err := h.client.AddComment(t.Context(), giteaTestRef(), IssueRef{Number: 7}, NewComment{Body: "hi"})
		if err != nil || got.ForgeID != 21 || got.Author != "u" || got.WebURL != "w" {
			t.Errorf("AddComment = (%+v, %v), want comment 21 by u at its address", got, err)
		}
		_, err = h.client.AddComment(t.Context(), giteaTestRef(), IssueRef{Number: 7}, NewComment{Body: " "})
		var fe *Error
		if !githubAsError(err, &fe) || fe.Code != CodeRequestInvalid || len(h.instance.arrived()) != 1 {
			t.Errorf("AddComment with an empty body = %v, want request_invalid with nothing sent", err)
		}
	})
}
