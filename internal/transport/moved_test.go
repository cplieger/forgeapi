package transport

import (
	"net/http"
	"strconv"
	"testing"

	"github.com/cplieger/forgeapi/v3/internal/codes"
)

// TestAWriteAnsweredARedirectIsMovedNamingTheForgeIDItsLocationRoutes holds the write
// rule on the products whose moved repository's old path answers
// an id-addressed Location: the write is refused KindMoved before the hop is
// sent, Move.ForgeID read from the Location only where the one path comparison
// places it as the product's instance route under the API root.
func TestAWriteAnsweredARedirectIsMovedNamingTheForgeIDItsLocationRoutes(t *testing.T) {
	for _, test := range []struct {
		name, location string
		family         Product
		forgeID        int64
	}{
		{name: "github_repositories_route", family: ProductGitHub, location: "/api/v1/repositories/42/issues", forgeID: 42},
		{name: "github_repositories_route_itself", family: ProductGitHub, location: "/api/v1/repositories/42", forgeID: 42},
		{name: "gitlab_projects_route", family: ProductGitLab, location: "/api/v1/projects/9/issues", forgeID: 9},
		{name: "github_a_projects_route", family: ProductGitHub, location: "/api/v1/projects/9/issues"},
		{name: "gitlab_a_repositories_route", family: ProductGitLab, location: "/api/v1/repositories/42"},
		{name: "gitea_names_no_id", family: ProductGitea, location: "/api/v1/repositories/42"},
		{name: "a_segment_deeper_than_the_route", family: ProductGitHub, location: "/api/v1/repos/x/repositories/42"},
		{name: "outside_the_api_root", family: ProductGitHub, location: "/repositories/42"},
		{name: "an_id_that_is_not_digits", family: ProductGitHub, location: "/api/v1/repositories/4a2"},
		{name: "a_zero_id", family: ProductGitHub, location: "/api/v1/repositories/0"},
		{name: "an_id_past_int64", family: ProductGitHub, location: "/api/v1/repositories/9223372036854775808"},
		{name: "an_encoded_slash", family: ProductGitHub, location: "/api/v1/repositories%2F42"},
		{name: "an_encoded_dot_segment", family: ProductGitHub, location: "/api/v1/x/%2e%2e/repositories/42"},
		{name: "another_origin", family: ProductGitHub, location: "https://elsewhere.example/api/v1/repositories/42"},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := newHopServer(t, "/api/v1/repos/example/old/issues", http.StatusPermanentRedirect, at(test.location))
			opts := testOptions()
			opts.Family = test.family
			c := openConnWith(t, Config{WebBaseURL: h.srv.URL}, opts, withMutations(true))
			_, err := c.Do(t.Context(), &Request{
				Op: "CreateIssue", Method: http.MethodPost, Exchange: ExchangeWrite, Replay: ReplayNone,
				Path: "/repos/example/old/issues", Body: map[string]any{"title": "t"},
			})
			checkRefusedHop(t, h, err, codes.RepoRefStale)
			var fe *Failure
			if asError(err, &fe) && fe.Moved != nil && fe.Moved.ForgeID != test.forgeID {
				t.Errorf("the write's move = forge id %d, want %d", fe.Moved.ForgeID, test.forgeID)
			}
		})
	}
}

// TestForgeIDInReadsOnlyAnInstanceRouteUnderTheAPIRoot holds the reading a
// followed read's final address takes, on an API root below a mount: a
// sibling mount's route and the web base's are not the instance's.
func TestForgeIDInReadsOnlyAnInstanceRouteUnderTheAPIRoot(t *testing.T) {
	const web = "https://forge.example/a"
	opts := testOptions()
	opts.Family = ProductGitLab
	c := openConnWith(t, Config{WebBaseURL: web}, opts)
	for address, want := range map[string]int64{
		web + "/api/v1/projects/9":                  9,
		web + "/api/v1/projects/9?page=2":           9,
		web + "/api/v1/PROJECTS/9":                  0,
		web + "/api/v1/projects/":                   0,
		web + "/api/v1/projects/-9":                 0,
		"https://forge.example/b/api/v1/projects/9": 0,
		web + "/projects/9":                         0,
		web + "/api/v1/projects/9%5C":               0,
		web + "/api/v1/projects/%39":                9,
		"://not a url":                              0,
	} {
		if got := c.ForgeIDIn(address); got != want {
			t.Errorf("ForgeIDIn(%q) = %d, want %d", address, got, want)
		}
	}
	if got := c.ForgeIDIn(web + "/api/v1/projects/" + strconv.Itoa(1<<30)); got != 1<<30 {
		t.Errorf("ForgeIDIn(a large id) = %d, want %d", got, 1<<30)
	}
}
