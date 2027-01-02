package creds_test

import (
	"slices"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
)

// TestWhatADeviceSignInAsksFor holds the scopes to what each site's page says that reading
// and changing repositories, workflow files and an account's organizations takes
// (https://docs.github.com/en/apps/oauth-apps/building-oauth-apps/scopes-for-oauth-apps,
// https://docs.gitlab.com/integration/oauth_provider/#view-all-authorized-applications).
func TestWhatADeviceSignInAsksFor(t *testing.T) {
	for family, want := range map[forgeapi.Family][]string{
		forgeapi.FamilyGitHub: {"repo", "read:org", "workflow"}, forgeapi.FamilyGitLab: {"api"}, forgeapi.FamilyGitea: nil, forgeapi.FamilyUnknown: nil,
	} {
		got := creds.DeviceScopes(family)
		if !slices.Equal(got, want) {
			t.Errorf("%v asks for %q, want %q", family, got, want)
		}
		if len(got) > 0 {
			got[0] = "changed by a caller"
			if again := creds.DeviceScopes(family); !slices.Equal(again, want) {
				t.Errorf("%v asks for %q after a caller changed its answer", family, again)
			}
		}
	}
}
