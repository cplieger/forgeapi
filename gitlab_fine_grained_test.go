package forgeapi

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3/internal/gitlabwire"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// gitlabDenial is GitLab's fine-grained refusal text naming permissions
// (app/services/authz/tokens/authorize_granular_scopes_service.rb).
func gitlabDenial(permissions string) string {
	return "Access denied: This operation requires a fine-grained personal access token with the following project permissions: [" + permissions + "]."
}

func gitlabDeniedBody(description string) string {
	return `{"error":"insufficient_granular_scope","error_description":"` + description + `"}`
}

// checkDenied holds err to the fine-grained denial naming needs.
func checkDenied(t *testing.T, err error, status int, needs []string) *Error {
	t.Helper()
	var e *Error
	if !gitlabAsError(err, &e) {
		t.Fatalf("error = %v, want a *Error", err)
	}
	if e.Kind != KindForbidden || e.Code != CodeScopeInsufficient || e.Status != status || e.Retryable {
		t.Errorf("denial = (%v, %q, status %d, retryable %v), want (%v, %q, status %d, false)",
			e.Kind, e.Code, e.Status, e.Retryable, KindForbidden, CodeScopeInsufficient, status)
	}
	if !slices.Equal(e.Needs, needs) {
		t.Errorf("denial Needs = %q, want %q", e.Needs, needs)
	}
	return e
}

func TestGitLabFineGrainedDenialOnEveryArm(t *testing.T) {
	repo := gitlabRepoRef("group/repo")
	t.Run("read_repo", func(t *testing.T) {
		h := gitlabNewAnsweringHarness(t, http.StatusForbidden, nil, gitlabDeniedBody(gitlabDenial("Project: Read, Repository: Read")))
		_, err := h.client.ReadRepo(t.Context(), ByRef(repo))
		e := checkDenied(t, err, http.StatusForbidden, []string{"Project: Read", "Repository: Read"})
		if !strings.HasSuffix(e.Message, "Project: Read, Repository: Read") || strings.Contains(e.Message, "Access denied") {
			t.Errorf("denial Message = %q, want the library's words ending in the labels it needs", e.Message)
		}
	})
	t.Run("a_request_reading_403_as_an_answer", func(t *testing.T) {
		h := gitlabNewAnsweringHarness(t, http.StatusForbidden, nil, gitlabDeniedBody(gitlabDenial("Project: Read")))
		_, err := h.driver.core.Do(t.Context(), answering403(t))
		checkDenied(t, errOf(err), http.StatusForbidden, []string{"Project: Read"})
	})
	t.Run("another_403_stays_the_requests_answer", func(t *testing.T) {
		h := gitlabNewAnsweringHarness(t, http.StatusForbidden, nil, `{"message":"403 Forbidden"}`)
		resp, err := h.driver.core.Do(t.Context(), answering403(t))
		if err != nil || resp == nil || resp.Status != http.StatusForbidden {
			t.Errorf("Do = (%v, %v), want the 403 as the answer", resp, err)
		}
	})
	t.Run("brackets_that_do_not_parse", func(t *testing.T) {
		for _, text := range []string{
			"Access denied: This operation doesn't support fine-grained personal access tokens.",
			"Access denied: [Project: Read, ].",
			"Access denied: [Project: [Read]].",
		} {
			h := gitlabNewAnsweringHarness(t, http.StatusForbidden, nil, gitlabDeniedBody(text))
			_, err := h.client.ReadRepo(t.Context(), ByRef(repo))
			checkDenied(t, err, http.StatusForbidden, nil)
		}
	})
	t.Run("the_description_is_quoted", func(t *testing.T) {
		h := gitlabNewAnsweringHarness(t, http.StatusForbidden, nil, gitlabDeniedBody(gitlabTestToken+" "+gitlabDenial("Project: Read")))
		_, err := h.client.ReadRepo(t.Context(), ByRef(repo))
		e := checkDenied(t, err, http.StatusForbidden, []string{"Project: Read"})
		if strings.Contains(e.Message, gitlabTestToken) || strings.Contains(e.Error(), gitlabTestToken) {
			t.Errorf("denial Message = %q, want the token redacted", e.Message)
		}
	})
	for _, test := range []struct{ name, body string }{
		{"a_document_entry_without_data", `{"data":null,"errors":[{"message":"` + gitlabDenial("Group: Read") + `"}]}`},
		{"a_document_entry_beside_data", `{"data":{"group":null,"user":{"id":"gid://gitlab/User/9","username":"123"}},"errors":[{"message":"` + gitlabDenial("Group: Read") + `","path":["group"]}]}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := gitlabNewHarness(t, map[string]string{gitlabLookupRoute: test.body})
			_, err := h.client.ListRepos(t.Context(), WithOwner("123"))
			checkDenied(t, err, http.StatusOK, []string{"Group: Read"})
			if ev, ok := h.driver.heldRefusal(); !ok || !strings.HasSuffix(ev.Detail, ": Group: Read") {
				t.Errorf("held refusal = (%+v, %v), want the denial as the grant's evidence", ev, ok)
			}
		})
	}
}

// answering403 is a GitLab read whose row reads a 403 as its answer, as a
// seam row listing 403 in its answers does.
func answering403(t *testing.T) *transport.Request {
	t.Helper()
	path, err := transport.BuildPath(transport.Literal("/projects/1/merge_requests/1/approvals"))
	if err != nil {
		t.Fatalf("Setup: BuildPath: %v", err)
	}
	return &transport.Request{
		Op: "AnsweringRow", Method: http.MethodGet, Built: path, Page: 1, Answers: []int{http.StatusForbidden},
		Exchange: transport.ExchangeRead, Replay: transport.ReplayRead,
	}
}

func TestBracketedReadsOnlyAClosingPermissionList(t *testing.T) {
	for _, test := range []struct {
		text string
		want []string
	}{
		{gitlabDenial("Metadata: Read"), []string{"Metadata: Read"}},
		{"Access denied: [Metadata: Read]", []string{"Metadata: Read"}},
		{"Access denied: [A: Read] then more text.", nil},
		{"Access denied: []", nil},
		{"no brackets", nil},
	} {
		if got := gitlabwire.Bracketed(test.text); !slices.Equal(got, test.want) {
			t.Errorf("Bracketed(%q) = %q, want %q", test.text, got, test.want)
		}
	}
	if _, ok := gitlabwire.Denied("access denied: [A: Read]."); ok {
		t.Error(`Denied("access denied: ...") = true, want false: GitLab's prefix is "Access denied: "`)
	}
}
