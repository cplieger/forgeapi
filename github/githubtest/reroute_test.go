package githubtest

import (
	"net/http"
	"testing"

	"github.com/cplieger/forgeapi/v3"
)

// api.github.com serves HTTPS alone, so its Link names https
// (https://docs.github.com/en/rest/using-the-rest-api/using-pagination-in-the-rest-api).
func TestAGitHubComNextLinkIsHTTPSBehindThePlaintextReroute(t *testing.T) {
	f := New(t, forgeapi.ProductGitHubCom)
	f.SetUser(&User{ID: 42, Login: "example-user"})
	f.AddRepo(&Repo{ID: 3, Owner: forgeapi.Owner{ForgeID: 7, Login: "example", Kind: forgeapi.OwnerOrg}, Name: "example", DefaultBranch: "main"})
	for _, name := range []string{"first", "second"} {
		f.Issues.AddLabel("example/example", &Label{Name: name, Color: "ededed"})
	}
	client := http.Client{Transport: rerouted{scheme: "http", host: f.srv.Listener.Addr().String(), rt: f.srv.Client().Transport}}
	r, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://api.github.com/repos/example/example/labels?per_page=1", http.NoBody)
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	r.Header.Set("Authorization", "Bearer ghp_example")
	resp, err := client.Do(r)
	if err != nil {
		t.Fatalf("GET the labels: %v", err)
	}
	defer resp.Body.Close()
	if got, want := resp.Header.Get("Link"), `<https://api.github.com/repos/example/example/labels?page=2&per_page=1>; rel="next"`; got != want {
		t.Errorf("the first page's Link = %q, want %q", got, want)
	}
}
