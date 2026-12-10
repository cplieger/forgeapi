package forgeapi

import (
	"slices"
	"testing"
)

// The hosts [Instance]'s members document for their web and API bases.
func TestKnownHostsAreTheKnownInstancesWebAndAPIHosts(t *testing.T) {
	if want := []string{"github.com", "api.github.com", "gitlab.com", "codeberg.org"}; !slices.Equal(knownHosts, want) {
		t.Errorf("knownHosts = %v, want %v", knownHosts, want)
	}
}
