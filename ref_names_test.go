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
