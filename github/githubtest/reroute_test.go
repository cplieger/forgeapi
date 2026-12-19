package githubtest

import (
	"net/http"
	"testing"

	"github.com/cplieger/forgeapi/v3"
)

// api.github.com serves HTTPS alone, so its Link names https
// (https://docs.github.com/en/rest/using-the-rest-api/using-pagination-in-the-rest-api),
// over the plaintext reroute and over the TLS one, which speaks HTTP/2.
func TestAGitHubComNextLinkIsHTTPSBehindTheReroute(t *testing.T) {
	for name, c := range map[string]struct {
		f      *Fake
		scheme string
		proto  string
	}{
		"plaintext": {New(t, forgeapi.ProductGitHubCom), "http", "HTTP/1.1"},
		"TLS":       {NewTLS(t, forgeapi.ProductGitHubCom), "https", "HTTP/2.0"},
	} {
		t.Run(name, func(t *testing.T) {
			f := c.f
			f.SetUser(&User{ID: 42, Login: "example-user"})
			f.AddRepo(&Repo{ID: 3, Owner: forgeapi.Owner{ForgeID: 7, Login: "example", Kind: forgeapi.OwnerOrg}, Name: "example", DefaultBranch: "main"})
			for _, name := range []string{"first", "second"} {
				f.Issues.AddLabel("example/example", &Label{Name: name, Color: "ededed"})
			}
			client := http.Client{Transport: rerouted{scheme: c.scheme, host: f.srv.Listener.Addr().String(), rt: f.srv.Client().Transport}}
			if got, want := linkOf(t, client, "https://api.github.com/repos/example/example/labels?per_page=1"), `<https://api.github.com/repos/example/example/labels?page=2&per_page=1>; rel="next"`; got != want {
				t.Errorf("the first page's Link = %q, want %q", got, want)
			}
			requests := f.Requests()
			if got := requests[len(requests)-1]; got.Route != "GET /repos/example/example/labels" || got.Query != "per_page=1" || got.Proto != c.proto {
				t.Errorf("the fake recorded %+v, want the labels route, per_page=1, over %s", got, c.proto)
			}
			linkOf(t, client, "https://api.github.com")
			if got := f.Requests(); len(got) != len(requests)+1 || got[len(got)-1].Route != "GET /" {
				t.Errorf("a request with no path recorded %+v, want GET /", got[len(requests):])
			}
		})
	}
}

// linkOf is the Link field client's answer to a GET of target carries.
func linkOf(t *testing.T, client http.Client, target string) string {
	t.Helper()
	r, err := http.NewRequestWithContext(t.Context(), http.MethodGet, target, http.NoBody)
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	r.Header.Set("Authorization", "Bearer ghp_example")
	resp, err := client.Do(r)
	if err != nil {
		t.Fatalf("GET %s: %v", target, err)
	}
	defer resp.Body.Close()
	return resp.Header.Get("Link")
}
