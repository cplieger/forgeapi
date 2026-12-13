package forgeapi

import (
	"net/http"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3/internal/gitlabwire"
)

// TestGitLabAPushTheRoleAllowsIsHeldToTheTokensScopes holds CapCanPush on
// GitLab to both grants: a role that allows a push answers yes only where the
// token route states a scope that pushes, read once per client whichever
// operation comes first, and a role or an archive that rules a push out reads
// no token.
func TestGitLabAPushTheRoleAllowsIsHeldToTheTokensScopes(t *testing.T) {
	reporter := strings.Replace(gitlabProjectBody, `"access_level": 40`, `"access_level": 20`, 1)
	archived := strings.Replace(gitlabProjectBody, `"visibility": "public"`, `"visibility": "public", "archived": true`, 1)
	cases := []struct {
		name, project, token string
		status               int
		want                 Support
		source               EvidenceSource
		reads                int
	}{
		{name: "read_api", project: gitlabProjectBody, token: `{"scopes":["read_api","read_repository"],"granular":false}`, want: SupportUnknown, source: EvidenceMetadata, reads: 1},
		{name: "write_repository", project: gitlabProjectBody, token: `{"scopes":["read_api","write_repository"],"granular":false}`, want: SupportYes, source: EvidenceMetadata, reads: 1},
		{name: "api", project: gitlabProjectBody, token: `{"scopes":["api"],"granular":false}`, want: SupportYes, source: EvidenceMetadata, reads: 1},
		{name: "granular", project: gitlabProjectBody, token: `{"scopes":[],"granular":true,"granular_scopes":[{"permissions":["read_code"]}]}`, want: SupportUnknown, source: EvidenceMetadata, reads: 1},
		{name: "not_a_personal_token", project: gitlabProjectBody, token: `{"message":"400 Bad request"}`, status: http.StatusBadRequest, want: SupportUnknown, source: EvidenceMetadata, reads: 1},
		{name: "reporter", project: reporter, want: SupportNo, source: EvidenceResponseBody},
		{name: "archived", project: archived, want: SupportNo, source: EvidenceResponseBody},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			routes := map[string]string{
				"GET /api/v4/projects/" + gitlabTestEncoded: tc.project,
				gitlabProjectsListRoute:                     "[" + tc.project + "]",
			}
			if tc.token != "" {
				routes[gitlabTokenRoute] = tc.token
			}
			h := gitlabNewHarness(t, routes)
			if tc.status != 0 {
				h.instance.status(gitlabTokenRoute, tc.status)
			}
			repo, err := h.client.ReadRepo(t.Context(), ByRef(gitlabRepoRef(gitlabTestSelector)))
			if err != nil {
				t.Fatalf("ReadRepo = %v", err)
			}
			page, err := h.client.ListRepos(t.Context())
			if err != nil || len(page.Items) != 1 {
				t.Fatalf("ListRepos = %d item(s), %v, want one", len(page.Items), err)
			}
			for name, a := range map[string]RepoAffordances{"ReadRepo": repo.Affordances, "ListRepos": page.Items[0].Affordances} {
				if s, ev := a.Support(CapCanPush); s != tc.want || ev.Source != tc.source {
					t.Errorf("%s = CapCanPush (%v, %v %q), want (%v, %v)", name, s, ev.Source, ev.Detail, tc.want, tc.source)
				}
			}
			reads := 0
			for _, r := range h.instance.arrived() {
				if r == gitlabTokenRoute {
					reads++
				}
			}
			if reads != tc.reads {
				t.Errorf("ReadRepo then ListRepos read the token route %d time(s), want %d", reads, tc.reads)
			}
		})
	}
}

func TestGitLabAFailedTokenRouteReadFailsTheRepositoryRead(t *testing.T) {
	h := gitlabNewHarness(t, map[string]string{
		"GET /api/v4/projects/" + gitlabTestEncoded: gitlabProjectBody,
		gitlabTokenRoute: `{"message":"500 Internal Server Error"}`,
	})
	h.instance.status(gitlabTokenRoute, http.StatusInternalServerError)
	if _, err := h.client.ReadRepo(t.Context(), ByRef(gitlabRepoRef(gitlabTestSelector))); err == nil {
		t.Error("ReadRepo after the token route answered 500 = nil, want the 500's error")
	}
}

// GitLab's access levels are the ASCII words disabled, private and enabled,
// so a level spelled outside ASCII is unknown however it lowercases.
func TestGitLabAnIssuesAccessLevelOutsideASCIIIsUnknown(t *testing.T) {
	for _, level := range []string{"d\u0130sabled", "pr\u0130vate", "DISABLED\u0130"} {
		if got := gitlabIssuesSupport(&gitlabwire.RestProject{IssuesAccessLevel: level}); got != SupportUnknown {
			t.Errorf("gitlabIssuesSupport(issues_access_level %q) = %v, want unknown", level, got)
		}
	}
}
