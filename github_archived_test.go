package forgeapi

import (
	"errors"
	"net/http"
	"testing"
)

// githubArchivedRefusal is GitHub's recorded answer to a write on an archived
// repository, which is read-only to every caller
// (https://github.com/orgs/community/discussions/24784).
const githubArchivedRefusal = `{"message":"Repository was archived so is read-only.","documentation_url":"https://docs.github.com/rest","status":"403"}`

// A write GitHub refuses with its archived message is the archived refusal,
// whatever permission header rides it; any other 403 keeps the plain
// forbidden.
func TestGitHubAWriteToAnArchivedRepositoryIsRefusedRepoArchived(t *testing.T) {
	const route = "POST /api/v3/repos/example/example/issues"
	for name, test := range map[string]struct {
		header http.Header
		body   string
		code   string
	}{
		"archived":              {body: githubArchivedRefusal, code: CodeRepoArchived},
		"archived_fine_grained": {body: githubArchivedRefusal, header: http.Header{"X-Accepted-Github-Permissions": {"issues=write"}}, code: CodeRepoArchived},
		"a_role_refusal":        {body: `{"message":"Must have admin rights to Repository."}`},
	} {
		t.Run(name, func(t *testing.T) {
			h := githubNewHarness(t, map[string]string{route: test.body})
			h.instance.status(route, http.StatusForbidden)
			h.instance.answerHeaders(route, test.header)
			_, err := h.client.CreateIssue(t.Context(), githubTestRef(), NewIssue{Title: "t"})
			fe, ok := errors.AsType[*Error](err)
			if !ok || fe.Kind != KindForbidden || fe.Code != test.code || fe.Retryable {
				t.Errorf("CreateIssue answered 403 %s = %v, want a permanent forbidden coded %q", test.body, err, test.code)
			}
		})
	}
}
