package security_test

import (
	"errors"
	"os"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/gitlab/security"
	"github.com/cplieger/go/core/masked"
)

// The live lane's GitLab variables, the conformance suite's, and the one
// naming an Ultimate project the lane does not have yet. Unset, every case
// skips, so the default run is offline.
const (
	liveURLVar      = "FORGEAPI_LIVE_GITLAB_URL"
	liveTokenVar    = "FORGEAPI_LIVE_GITLAB_TOKEN"
	liveSandboxVar  = "FORGEAPI_LIVE_GITLAB_SANDBOX"
	liveUltimateVar = "FORGEAPI_LIVE_GITLAB_ULTIMATE"
	liveFGTokenVar  = "FORGEAPI_LIVE_GITLAB_FG_TOKEN"
)

// livePending is why the Ultimate cases do not run in the live lane.
const livePending = "pending: the live lane holds no GitLab Ultimate project, so GitLab's vulnerability documents answer it nothing to read; " +
	liveUltimateVar + " names one when it does"

func liveClient(t *testing.T, tokenVar string) *forgeapi.Client {
	t.Helper()
	base, tok := os.Getenv(liveURLVar), os.Getenv(tokenVar)
	if base == "" || tok == "" {
		t.Skipf("%s or %s is unset, so no live GitLab is named", liveURLVar, tokenVar)
	}
	conn := forgeapi.Connection{WebBaseURL: base, Family: forgeapi.FamilyGitLab}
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
	return c
}

var liveClasses = map[string]security.Class{
	"code": security.ClassCode, "dependency": security.ClassDependency, "secret": security.ClassSecret, "other": security.ClassOther,
}

// Below Ultimate, GitLab answers each class's document with an empty
// connection and a null vulnerabilitySeveritiesCount
// (ee/app/graphql/resolvers/vulnerabilities_resolver.rb and
// vulnerability_severities_count_resolver.rb at v19.6.3-ee), which reads as
// no finding with the coverage unknown, never as an empty whole set.
func TestLiveFindingsBelowUltimateAreEmptyWithCoverageUnknown(t *testing.T) {
	c := liveClient(t, liveTokenVar)
	sandbox := os.Getenv(liveSandboxVar)
	if sandbox == "" {
		t.Skipf("%s is unset, so no sandbox below Ultimate is named", liveSandboxVar)
	}
	scope := security.ProjectScope(forgeapi.RepoRef{Family: forgeapi.FamilyGitLab, Selector: sandbox})
	for name, class := range liveClasses {
		t.Run(name, func(t *testing.T) {
			got, err := security.ListFindings(t.Context(), c, scope, class, nil)
			if err != nil || len(got.Items) != 0 || got.Coverage != security.CoverageUnknown {
				t.Errorf("ListFindings = (%d finding(s), coverage %v, %v), want none with the coverage unknown", len(got.Items), got.Coverage, err)
			}
		})
	}
}

// On Ultimate, a classic token reads GitLab's count beside the nodes, so a
// whole walk answers its coverage complete.
func TestLiveFindingsOnUltimateAreCountedWhole(t *testing.T) {
	project := os.Getenv(liveUltimateVar)
	if project == "" {
		t.Skip(livePending)
	}
	c := liveClient(t, liveTokenVar)
	scope := security.ProjectScope(forgeapi.RepoRef{Family: forgeapi.FamilyGitLab, Selector: project})
	for name, class := range liveClasses {
		t.Run(name, func(t *testing.T) {
			got, err := security.ListFindings(t.Context(), c, scope, class, nil)
			if err != nil || got.Coverage != security.CoverageComplete || got.Counted != len(got.Items) {
				t.Errorf("ListFindings = (%d finding(s), counted %d, coverage %v, %v), want every finding counted", len(got.Items), got.Counted, got.Coverage, err)
			}
		})
	}
}

// A fine-grained token without Vulnerability: Read is answered GitLab's
// denial entry or, as GitLab's code gives below Ultimate, no node and a null
// count (ee/app/graphql/types/vulnerability_severities_count_type.rb,
// app/graphql/concerns/granular_scope_authorization.rb at v19.6.3-ee): a
// refusal naming the scope, or no finding with the coverage unknown.
func TestLiveFindingsForAFineGrainedTokenAreRefusedOrUncounted(t *testing.T) {
	c := liveClient(t, liveFGTokenVar)
	sandbox := os.Getenv(liveSandboxVar)
	if sandbox == "" {
		t.Skipf("%s is unset, so no sandbox is named", liveSandboxVar)
	}
	scope := security.ProjectScope(forgeapi.RepoRef{Family: forgeapi.FamilyGitLab, Selector: sandbox})
	for name, class := range liveClasses {
		t.Run(name, func(t *testing.T) {
			got, err := security.ListFindings(t.Context(), c, scope, class, nil)
			t.Logf("ListFindings answered %d finding(s), coverage %v, %v", len(got.Items), got.Coverage, err)
			if fe, ok := errors.AsType[*forgeapi.Error](err); ok && fe.Code == forgeapi.CodeScopeInsufficient {
				return
			}
			if err != nil || len(got.Items) != 0 || got.Coverage != security.CoverageUnknown {
				t.Errorf("ListFindings = (%d finding(s), coverage %v, %v), want a scope refusal or none with the coverage unknown", len(got.Items), got.Coverage, err)
			}
		})
	}
}
