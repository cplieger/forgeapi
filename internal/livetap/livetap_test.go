package livetap_test

import (
	"slices"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
	"github.com/cplieger/forgeapi/v3/internal/livetap"
)

// The tap records each request the client's wire is handed after the mark,
// its method, its path as sent and the status answered, and nothing the
// client sent before the mark.
func TestATapRecordsWhatTheWireIsHandedAfterItsMark(t *testing.T) {
	f := githubtest.New(t, forgeapi.ProductGitHubCom)
	f.SetUser(&githubtest.User{ID: 42, Login: "example-user"})
	f.AddRepo(&githubtest.Repo{ID: 3, Owner: forgeapi.Owner{ForgeID: 7, Login: "example", Kind: forgeapi.OwnerOrg}, Name: "example", DefaultBranch: "main"})
	tap := &livetap.Tap{}
	c := f.Client(t, "ghp_example", tap.Option())
	if _, err := c.Whoami(t.Context()); err != nil {
		t.Fatalf("Setup: Whoami = %v", err)
	}
	tap.Mark()
	if _, err := c.ListReleases(t.Context(), forgeapi.RepoRef{Family: forgeapi.FamilyGitHub, Selector: "example/example"}); err != nil {
		t.Fatalf("ListReleases = %v", err)
	}
	got := tap.Since()
	if want := []livetap.Record{{Method: "GET", Path: "/repos/example/example/releases", Status: 200}}; !slices.Equal(got, want) {
		t.Errorf("the tap recorded %+v after the mark, want %+v", got, want)
	}
}
