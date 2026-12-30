package security_test

import (
	"errors"
	"os"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/security"
	"github.com/cplieger/go/core/masked"
)

// The live lane's GitHub variables, the conformance suite's. Unset, every
// case skips, so the default run is offline.
const (
	liveURLVar     = "FORGEAPI_LIVE_GITHUB_URL"
	liveTokenVar   = "FORGEAPI_LIVE_GITHUB_TOKEN"
	liveSandboxVar = "FORGEAPI_LIVE_GITHUB_SANDBOX"
)

// TestLiveSecurity reads each class's findings of the public sandbox, which
// runs no code scanning analysis and has Dependabot alerts off, and holds
// each answer to the refusal GitHub documents for that state, or to a page
// whose rows carry no secret value, since the list asks hide_secret
// (https://docs.github.com/en/rest/code-scanning/code-scanning#list-code-scanning-alerts-for-a-repository,
// https://docs.github.com/en/rest/dependabot/alerts#list-dependabot-alerts-for-a-repository,
// https://docs.github.com/en/rest/secret-scanning/secret-scanning#list-secret-scanning-alerts-for-a-repository).
func TestLiveSecurity(t *testing.T) {
	base, tok, sandbox := os.Getenv(liveURLVar), os.Getenv(liveTokenVar), os.Getenv(liveSandboxVar)
	if base == "" || tok == "" || sandbox == "" {
		t.Skipf("%s, %s or %s is unset, so no live sandbox is named", liveURLVar, liveTokenVar, liveSandboxVar)
	}
	conn := forgeapi.Connection{WebBaseURL: base, Family: forgeapi.FamilyGitHub}
	src, err := forgeapi.NewStaticSource(conn, masked.NewSecret(tok))
	if err != nil {
		t.Fatalf("Setup: NewStaticSource: %v", err)
	}
	conn.Credential = src
	c, err := forgeapi.Open(t.Context(), conn)
	if err != nil {
		t.Fatalf("Setup: Open: %v", err)
	}
	t.Cleanup(c.Close)
	repo := forgeapi.RepoRef{Family: forgeapi.FamilyGitHub, Selector: sandbox}
	for name, test := range map[string]struct {
		class security.Class
		// answered is whether a refusal is the one GitHub documents for
		// the sandbox's state of this class.
		answered func(*forgeapi.Error) bool
	}{
		"code": {class: security.ClassCode, answered: func(e *forgeapi.Error) bool { return e.Code == forgeapi.CodeFeatureOff }},
		"dependency": {class: security.ClassDependency, answered: func(e *forgeapi.Error) bool {
			return e.Kind == forgeapi.KindForbidden || e.Code == forgeapi.CodeFeatureOff
		}},
		"secret": {class: security.ClassSecret, answered: func(e *forgeapi.Error) bool {
			return e.Code == forgeapi.CodeAnswerAmbiguous || e.Code == forgeapi.CodeFeatureOff
		}},
	} {
		t.Run(name, func(t *testing.T) {
			page, err := security.ListFindings(t.Context(), c, repo, test.class, nil)
			var fe *forgeapi.Error
			switch {
			case err == nil:
				t.Logf("ListFindings answered %d finding(s)", len(page.Items))
			case errors.As(err, &fe) && test.answered(fe):
				t.Logf("ListFindings answered %v (status %d)", err, fe.Status)
				return
			default:
				t.Fatalf("ListFindings = %v, want a page or the refusal GitHub documents for the sandbox", err)
			}
			for i := range page.Items {
				if f := &page.Items[i]; f.Class != test.class || f.ID == "" {
					t.Errorf("finding %d = class %v, id %q, want class %v and an id", i, f.Class, f.ID, test.class)
				}
			}
		})
	}
}
