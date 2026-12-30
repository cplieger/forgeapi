package githubwire

import (
	"net/http"
	"strings"

	"github.com/cplieger/go/core/urlform"
)

// SSOWithheld reports whether an answer's X-GitHub-SSO header says GitHub left
// out the results of organizations the token is not authorized for by SAML
// single sign-on: its first token is partial-results ("Authenticating to the
// REST API", "Personal access tokens and SAML SSO"). Nothing else of the value
// is read, since it names organizations and no row.
func SSOWithheld(h http.Header) bool {
	first, _, _ := strings.Cut(h.Get("X-GitHub-SSO"), ";")
	first, _, _ = strings.Cut(first, ",")
	return urlform.EqualASCIIFold(strings.TrimSpace(first), "partial-results")
}
