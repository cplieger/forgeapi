package forgeapi

import (
	"errors"
	"net/http"
	"slices"
	"testing"
)

// Gitea 28 answers an annotated tag's message as git stores it, ending in
// the newline git appends (measured on Gitea 28.0.0, 13 Dec).
func TestGiteaATagMessageIsTheMessageSentWithoutGitsNewline(t *testing.T) {
	h := giteaNewHarness(t, map[string]string{
		"GET /api/v1/repos/example/example/tags": `[{"name":"v1","message":"Example tag.\n","commit":{"sha":"a"}},{"name":"v2","message":"Two.\n","commit":{"sha":"b"}}]`,
	})
	h.instance.headers.Set("X-Total-Count", "2")
	page, err := h.client.ListTags(t.Context(), giteaTestRef())
	if err != nil || len(page.Items) != 2 || page.Items[0].Message != "Example tag." || page.Items[1].Message != "Two." {
		t.Fatalf("ListTags = (%+v, %v), want each message less one trailing newline", page.Items, err)
	}
}

// GitHub answers a ref naming no commit 422 "No commit found for SHA"
// wherever it reads one: not found, ref_invalid, for every operation; another
// 422 stays upstream's validation refusal.
func TestGitHubReadsA422NamingNoCommitAsNotFoundForEveryOperation(t *testing.T) {
	const (
		create  = "POST /api/v3/repos/example/example/releases"
		run     = "GET /api/v3/repos/example/example/actions/runs/5"
		missing = `{"message":"No commit found for SHA: gone","documentation_url":"https://docs.github.com/rest/commits/commits#get-a-commit","status":"422"}`
	)
	cut := func(h *githubHarness) error {
		_, err := h.client.CreateRelease(t.Context(), githubTestRef(), NewRelease{TagName: "v1", Target: "gone"})
		return err
	}
	read := func(h *githubHarness) error {
		_, err := h.client.ReadRun(t.Context(), githubTestRef(), RunRef{ID: 5})
		return err
	}
	for _, test := range []struct {
		call              func(h *githubHarness) error
		name, route, body string
		kind              ErrorKind
		code              string
		status            int
	}{
		{name: "CreateRelease", route: create, body: missing, status: http.StatusUnprocessableEntity, kind: KindNotFound, code: CodeRefInvalid, call: cut},
		{name: "ReadRun", route: run, body: missing, status: http.StatusUnprocessableEntity, kind: KindNotFound, code: CodeRefInvalid, call: read},
		{name: "CreateRelease, another 422", route: create, body: `{"message":"Validation Failed","status":"422"}`, status: http.StatusUnprocessableEntity, kind: KindUpstream, code: CodeValidation, call: cut},
		{name: "ReadRun, a 404 with the same message", route: run, body: missing, status: http.StatusNotFound, kind: KindNotFound, code: CodeRepoOrPRNotVisible, call: read},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := githubNewHarness(t, map[string]string{test.route: test.body})
			h.instance.statuses[test.route] = test.status
			err := test.call(h)
			if fe, ok := errors.AsType[*Error](err); !ok || fe.Kind != test.kind || fe.Code != test.code {
				t.Errorf("%s answered %d %s = %v, want %s %s", test.name, test.status, test.body, err, test.kind, test.code)
			}
			if sent := withoutPin(h.instance.arrived()); !slices.Equal(sent, []string{test.route}) {
				t.Errorf("%s sent %v, want only %s", test.name, sent, test.route)
			}
		})
	}
}
