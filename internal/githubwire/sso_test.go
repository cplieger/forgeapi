package githubwire

import (
	"net/http"
	"testing"
)

func TestTheSSOHeaderIsReadByItsFirstTokenAlone(t *testing.T) {
	for value, want := range map[string]bool{
		"partial-results; organizations=21955855,20582480": true,
		"partial-results":                    true,
		" Partial-Results ; organizations=1": true,
		"partial-results, required":          true,
		"required; url=https://github.com/orgs/example/sso?authorization_request=1": false,
		"organizations=1; partial-results":                                          false,
		"partial-results-later":                                                     false,
		"partial-re\u017Fults":                                                      false,
		"":                                                                          false,
	} {
		h := http.Header{}
		if value != "" {
			h.Set("X-GitHub-SSO", value)
		}
		if got := SSOWithheld(h); got != want {
			t.Errorf("SSOWithheld(X-GitHub-SSO: %q) = %t, want %t", value, got, want)
		}
	}
}
