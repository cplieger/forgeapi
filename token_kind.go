package forgeapi

import (
	"fmt"
	"strings"
)

// TokenKind is what the forge calls the token a connection authenticates with,
// as [Account.Credential] reports it. It is a forge fact, apart from
// [CredKind], which says how the credential source behaves.
type TokenKind int

// The TokenKind members.
const (
	// TokenUnknown is the zero value: the forge's answer did not say.
	TokenUnknown TokenKind = iota
	// TokenClassic is a token holding its account's reach under the scopes it
	// was given: a GitHub classic personal token, a GitLab personal, group or
	// project token, or a Gitea or Forgejo token.
	TokenClassic
	// TokenFineGrained is a token scoped to chosen owners, repositories or
	// permissions: GitHub's fine-grained personal token, GitLab's granular one.
	TokenFineGrained
	// TokenOAuth is an OAuth app's access token.
	TokenOAuth
	// TokenAppUser is a GitHub App's token acting for a user.
	TokenAppUser
	// TokenAppInstallation is a GitHub App installation's token.
	TokenAppInstallation
)

// String returns the member's spelling: "unknown", "classic", "fine_grained",
// "oauth", "app_user" or "app_installation".
func (k TokenKind) String() string {
	return nameOf([]string{nameUnknown, "classic", "fine_grained", "oauth", "app_user", "app_installation"}, k)
}

var _ fmt.Stringer = TokenKind(0)

// githubTokenPrefixes is GitHub's documented token formats ("GitHub's token
// formats", https://docs.github.com/en/authentication/keeping-your-account-and-data-secure/about-authentication-to-github).
// A token in none of them, such as an older 40-character one, is unknown.
var githubTokenPrefixes = []struct {
	prefix string
	kind   TokenKind
}{
	{"github_pat_", TokenFineGrained},
	{"ghp_", TokenClassic},
	{"gho_", TokenOAuth},
	{"ghu_", TokenAppUser},
	{"ghs_", TokenAppInstallation},
}

// githubTokenKind is token's kind by its prefix.
func githubTokenKind(token string) TokenKind {
	for _, p := range githubTokenPrefixes {
		if strings.HasPrefix(token, p.prefix) {
			return p.kind
		}
	}
	return TokenUnknown
}
