package gitlabwire

import (
	"net/url"
	"testing"
)

// The GraphQL endpoint sits beside /api/v4 under the API base's mount, spelled
// as the base escapes it, and a base not ending in /api/v4 names none.
func TestTheDocumentEndpointSitsBesideTheRESTRoot(t *testing.T) {
	for _, test := range []struct {
		api, want string
		ok        bool
	}{
		{api: "https://gitlab.example/api/v4", want: "https://gitlab.example/api/graphql", ok: true},
		{api: "https://gitlab.example/git/api/v4/", want: "https://gitlab.example/git/api/graphql", ok: true},
		{api: "https://gitlab.example/team%3Ablue/api/v4", want: "https://gitlab.example/team%3Ablue/api/graphql", ok: true},
		{api: "https://gitlab.example/api/%76%34", want: "https://gitlab.example/api/graphql", ok: true},
		{api: "https://gitlab.example/gitlab-api"},
	} {
		t.Run(test.api, func(t *testing.T) {
			api, err := url.Parse(test.api)
			if err != nil {
				t.Fatalf("Setup: parsing %q: %v", test.api, err)
			}
			if got, ok := DocumentURL(api); got != test.want || ok != test.ok {
				t.Errorf("DocumentURL(%q) = %q, %t, want %q, %t", test.api, got, ok, test.want, test.ok)
			}
		})
	}
}
