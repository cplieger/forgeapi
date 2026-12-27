package forgewire_test

import (
	"testing"

	"github.com/cplieger/go/apptest/importrules"
)

// TestConnectReachesNoExtension holds the module's whole production
// dependency graph to the base's own packages: forgewire serves every forge
// alike, so no forge's extension package is reachable from it, directly or
// through another package.
func TestConnectReachesNoExtension(t *testing.T) {
	const because = "forgewire serves every forge alike"
	var rules []importrules.Rule
	for _, ext := range []string{"github", "gitlab", "gitea"} {
		rules = append(rules, importrules.NeverReach("github.com/cplieger/forgeapi/v3/"+ext+"/...", "./...").Production().Because(because))
	}
	importrules.Check(t, rules)
}
