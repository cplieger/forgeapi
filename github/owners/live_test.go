package owners_test

import (
	"os"
	"slices"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/owners"
	"github.com/cplieger/go/core/masked"
)

// The live lane's GitHub variables, the conformance suite's: the instance and
// a read-only token. Unset, every case skips, so the default run is offline.
const (
	liveURLVar   = "FORGEAPI_LIVE_GITHUB_URL"
	liveTokenVar = "FORGEAPI_LIVE_GITHUB_TOKEN"
)

// githubOrgID is the github organization's account id, a public and fixed
// record (GET /users/github answers id 9919), which answers no plan to an
// account that does not own it.
const githubOrgID = 9919

// TestLiveOwners reads the token's own account and the github organization
// by id, and that organization's plan, which GitHub withholds from a
// non-owner. It only reads.
func TestLiveOwners(t *testing.T) {
	base, tok := os.Getenv(liveURLVar), os.Getenv(liveTokenVar)
	if base == "" || tok == "" {
		t.Skipf("%s or %s is unset, so no live instance is named", liveURLVar, liveTokenVar)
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

	t.Run("offered", func(t *testing.T) {
		for _, f := range []owners.Feature{owners.FeatureByID, owners.FeaturePlan} {
			if s, ev := owners.Offered(c, f); s != forgeapi.SupportYes {
				t.Errorf("Offered(%d) = (%v, %+v), want yes", f, s, ev)
			}
		}
	})
	t.Run("the_tokens_own_account", func(t *testing.T) {
		me, err := c.Whoami(t.Context())
		if err != nil {
			t.Fatalf("Whoami: %v", err)
		}
		own, err := c.ResolveOwner(t.Context(), me.Login)
		if err != nil {
			t.Fatalf("ResolveOwner(%q): %v", me.Login, err)
		}
		got, err := owners.ReadByID(t.Context(), c, own.ForgeID)
		if err != nil || got.ForgeID != own.ForgeID || got.Login != me.Login || got.Kind != forgeapi.OwnerUser {
			t.Errorf("ReadByID(%d) = (%+v, %v), want the user %q", own.ForgeID, got, err, me.Login)
		}
	})
	t.Run("an_organization", func(t *testing.T) {
		got, err := owners.ReadByID(t.Context(), c, githubOrgID)
		if err != nil || got.Login != "github" || got.Kind != forgeapi.OwnerOrg {
			t.Errorf("ReadByID(%d) = (%+v, %v), want the organization github", githubOrgID, got, err)
		}
	})
	t.Run("a_plan_withheld", func(t *testing.T) {
		got, err := owners.ReadPlan(t.Context(), c, "github")
		e := asError(t, err)
		if e.Kind != forgeapi.KindForbidden || e.Code != forgeapi.CodeScopeInsufficient ||
			!slices.Equal(e.Needs, []string{"organization_plan"}) || got != (owners.Plan{}) {
			t.Errorf("ReadPlan(github) = (%+v; %v, %q, needs %q), want forbidden needing organization_plan", got, e.Kind, e.Code, e.Needs)
		}
	})
}
