package seam

import (
	"cmp"
	"strings"
	"testing"
)

// The answers below are api.github.com's to a blob read under each Accept
// (octocat/Hello-World, 18 and 19 Dec 2026): raw bytes or the JSON form.
func TestAnAcceptListNamesGitHubsRawTypeAsGitHubReadsIt(t *testing.T) {
	for accept, raw := range map[string]bool{
		"application/vnd.github.raw":                        true,
		"application/vnd.github.raw+json":                   true,
		"application/vnd.github.raw+jsonish":                true,
		"application/vnd.github.v3.raw":                     true,
		"application/vnd.github.raw+json, application/json": true,
		"application/json, application/vnd.github.raw+json": true,
		"application/vnd.github.raw+json;q=0":               true,
		"application/vnd.github.raw;q=0, application/json":  true,
		"application/vnd.github.v3.raw;q=0.5":               true,
		"application/vnd.github.v4.raw":                     true,
		"application/vnd.github.bogus.raw":                  true,
		"application/vnd.github.raw; =x":                    true,
		"application/vnd.github..raw":                       false,
		"application/vnd.github+json":                       false,
		"application/vnd.github.html+json":                  false,
		"application/vnd.github.rawx":                       false,
		"application/json":                                  false,
		"":                                                  false,
	} {
		t.Run(cmp.Or(strings.ReplaceAll(accept, "/", " "), "none"), func(t *testing.T) {
			if got := GitHubRaw([]string{accept}); got != raw {
				t.Errorf("GitHubRaw(%q) = %v, want %v", accept, got, raw)
			}
		})
	}
}

// An Accept field is a list over its lines, and a quoted string may hold a
// comma or an escaped quote (RFC 9110 sections 5.3, 5.6.1 and 5.6.4).
func TestAnAcceptListReadsEveryLineAndQuotedStrings(t *testing.T) {
	for name, want := range map[string]struct {
		lines []string
		raw   bool
	}{
		"raw on the second line":         {[]string{"application/json", "application/vnd.github.raw+json"}, true},
		"raw beside a quoted comma":      {[]string{`text/plain; x="a,b", application/vnd.github.raw`}, true},
		"raw with a quoted comma of its": {[]string{`application/vnd.github.raw; x="a,b"`}, true},
		"raw inside a quoted string":     {[]string{`text/plain; x="a, application/vnd.github.raw, b"`}, false},
		"raw after an escaped quote":     {[]string{`text/plain; x="a\", application/vnd.github.raw, b"`}, false},
	} {
		t.Run(name, func(t *testing.T) {
			if got := GitHubRaw(want.lines); got != want.raw {
				t.Errorf("GitHubRaw(%q) = %v, want %v", want.lines, got, want.raw)
			}
		})
	}
}
