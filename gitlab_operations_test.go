package forgeapi

import (
	"testing"
)

// The REST answers this file drives.
const (
	gitlabProjectBody = `{"id": 3, "path_with_namespace": "example/group/example",
  "namespace": {"id": 7, "kind": "group", "full_path": "example/group"}, "description": "Example repository.",
  "web_url": "https://forge.example/example/group/example",
  "http_url_to_repo": "https://forge.example/example/group/example.git",
  "last_activity_at": "2026-01-02T00:00:00Z", "visibility": "public", "default_branch": "main",
  "issues_enabled": true, "issues_access_level": "enabled",
  "permissions": {"project_access": {"access_level": 40}, "group_access": null},
  "merge_method": "merge", "squash_option": "default_off", "merge_trains_enabled": true}`

	gitlabMetadataBody = `{"version": "18.4.0", "enterprise": false, "revision": "abcdef1"}`
)

// The routes this file's harnesses answer, spelled with the ENCODED selector: a family
// that sent the decoded namespace path would arrive at three path segments and match
// none of these.
const (
	// gitlabRerunDocRoute is the key the RerunHead document is answered and recorded under.
	gitlabRerunDocRoute     = gitlabDocumentRoute + " RerunHead"
	gitlabMetadataRoute     = "GET /api/v4/metadata"
	gitlabMyMergeRoute      = "GET /api/v4/merge_requests"
	gitlabMyIssuesRoute     = "GET /api/v4/issues"
	gitlabGroupMergeRoute   = "GET /api/v4/groups/example%2Fgroup/merge_requests"
	gitlabGroupIssuesRoute  = "GET /api/v4/groups/example%2Fgroup/issues"
	gitlabProjectsListRoute = "GET /api/v4/projects"
)

// TestGitLabTheVisibilityStringDecidesThePrivateFlag holds the one repository field this
// product spells as a word where the contract states a boolean: there is no private key,
// and an internal project is not public.
func TestGitLabTheVisibilityStringDecidesThePrivateFlag(t *testing.T) {
	for visibility, want := range map[string]bool{"public": false, "internal": true, "private": true} {
		h := gitlabNewHarness(t, map[string]string{
			gitlabProjectsListRoute: `[{"id": 3, "path_with_namespace": "example/group/example", "namespace": {"id": 7, "kind": "group", "full_path": "example/group"}, "visibility": "` + visibility + `"}]`,
		})
		page, err := h.client.ListRepos(t.Context())
		if err != nil {
			t.Fatalf("ListRepos = %v", err)
		}
		if got := page.Items[0].Private; got != want {
			t.Errorf("ListRepos over visibility %q = private %v, want %v", visibility, got, want)
		}
	}
}
