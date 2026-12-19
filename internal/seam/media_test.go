package seam

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

// The answers below are api.github.com's to a blob read under each Accept
// (octocat/Hello-World, 18 Dec 2026): raw bytes or the JSON form.
func TestAnAcceptListNamesGitHubsRawTypeAsGitHubReadsIt(t *testing.T) {
	for accept, raw := range map[string]bool{
		"application/vnd.github.raw":                        true,
		"application/vnd.github.raw+json":                   true,
		"application/vnd.github.raw+jsonish":                true,
		"application/vnd.github.v3.raw":                     true,
		"application/vnd.github.raw+json, application/json": true,
		"application/json, application/vnd.github.raw+json": true,
		"application/vnd.github+json":                       false,
		"application/vnd.github.html+json":                  false,
		"application/vnd.github.rawx":                       false,
		"application/json":                                  false,
		"":                                                  false,
	} {
		if got := GitHubMedia([]string{accept}, "raw"); got != raw {
			t.Errorf("GitHubMedia(%q, raw) = %v, want %v", accept, got, raw)
		}
	}
}

// An Accept field is a list over its lines, and a quoted string may hold a
// comma (RFC 9110 sections 5.3, 5.6.1 and 5.6.4).
func TestAnAcceptListReadsEveryLineAndQuotedCommas(t *testing.T) {
	for name, lines := range map[string][]string{
		"raw on the second line":         {"application/json", "application/vnd.github.raw+json"},
		"raw beside a quoted comma":      {`text/plain; x="a,b", application/vnd.github.raw`},
		"raw with a quoted comma of its": {`application/vnd.github.raw; x="a,b"`},
	} {
		if !GitHubMedia(lines, "raw") {
			t.Errorf("GitHubMedia(%s %q) = false, want true", name, lines)
		}
	}
}

func TestANextLinkNamesTheURLTheRequestArrivedAt(t *testing.T) {
	for _, target := range []string{"/fake1/api/v4/projects/a%2Fb/repository/tree?page=1", "http://forge.test/fake1/api/v4/projects/a%2Fb/repository/tree?page=1"} {
		r := httptest.NewRequest(http.MethodGet, target, nil)
		r.Host = "forge.test"
		r.URL.Path, r.URL.RawPath = "/projects/a/b/repository/tree", "/projects/a%2Fb/repository/tree"
		if got, want := NextLink(r, url.Values{"page": {"2"}}), `<http://forge.test/fake1/api/v4/projects/a%2Fb/repository/tree?page=2>; rel="next"`; got != want {
			t.Errorf("NextLink of a request for %s = %s, want %s", target, got, want)
		}
	}
}
