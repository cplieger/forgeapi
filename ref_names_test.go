package forgeapi

import (
	"testing"
)

// Expected values: git takes "@" in a ref's name except as "@{" and alone
// (https://git-scm.com/docs/git-check-ref-format), and publishers of several
// packages tag each release as "@scope/name@version", such as
// @biomejs/biome@2.6.10. Each route takes a tag as one encoded argument.

func TestAReleaseIsReadByATagThatHoldsAnAt(t *testing.T) {
	const (
		tag    = "@biomejs/biome@2.6.10"
		sent   = "@biomejs%2Fbiome@2.6.10"
		record = `{"id":1,"tag_name":"` + tag + `","assets":[]}`
	)
	github := githubNewHarness(t, map[string]string{"GET /api/v3/repos/example/example/releases/tags/" + sent: record})
	gitlab := gitlabNewHarness(t, map[string]string{"GET /api/v4/projects/example%2Fexample/releases/" + sent: `{"tag_name":"` + tag + `","assets":{"links":[],"sources":[]}}`})
	gitea := giteaNewHarness(t, map[string]string{"GET /api/v1/repos/example/example/releases/tags/" + sent: record})
	for name, read := range map[string]func() (Release, error){
		"github": func() (Release, error) { return github.client.ReleaseByTag(t.Context(), githubTestRef(), tag) },
		"gitlab": func() (Release, error) {
			return gitlab.client.ReleaseByTag(t.Context(), gitlabRepoRef("example/example"), tag)
		},
		"gitea": func() (Release, error) { return gitea.client.ReleaseByTag(t.Context(), giteaTestRef(), tag) },
	} {
		if got, err := read(); err != nil || got.TagName != tag {
			t.Errorf("%s: ReleaseByTag(%q) = (%q, %v), want the release", name, tag, got.TagName, err)
		}
	}
}

// TestATagThatHoldsAnAtIsListedAndDeletedAsPathSegments: these routes take a
// tag's "/" as it is and every other character of it encoded.
func TestATagThatHoldsAnAtIsListedAndDeletedAsPathSegments(t *testing.T) {
	const tag, sent = "@biomejs/bi#me@2.6.10", "@biomejs/bi%23me@2.6.10"
	github := githubNewHarness(t, map[string]string{
		"GET /api/v3/repos/example/example/git/matching-refs/tags/@biomejs": `[{"ref":"refs/tags/` + tag + `","object":{"type":"commit","sha":"` + githubTestSHA + `"}}]`,
		"DELETE /api/v3/repos/example/example/git/refs/tags/" + sent:        ``,
	}, WithMutations(true))
	gitea := giteaNewHarness(t, map[string]string{"DELETE /api/v1/repos/example/example/tags/" + sent: ``}, WithMutations(true))
	page, err := github.client.ListTags(t.Context(), githubTestRef(), WithTagPrefix("@biomejs/"))
	if err != nil || len(page.Items) != 1 || page.Items[0].Name != tag {
		t.Errorf("ListTags = (%+v, %v), want the one tag", page.Items, err)
	}
	if err := github.client.DeleteTag(t.Context(), githubTestRef(), tag); err != nil {
		t.Errorf("GitHub DeleteTag = %v, want it sent to %s", err, sent)
	}
	if err := gitea.client.DeleteTag(t.Context(), giteaTestRef(), tag); err != nil {
		t.Errorf("Gitea DeleteTag = %v, want it sent to %s", err, sent)
	}
}
