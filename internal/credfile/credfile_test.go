package credfile

import (
	"testing"

	"github.com/cplieger/go/filesafe"
)

func TestReachTextNamesEachClass(t *testing.T) {
	for _, test := range []struct {
		name  string
		reach filesafe.Reach
		want  string
	}{
		{"mode_bits", filesafe.Reach{Kind: filesafe.ReachDir, Principals: filesafe.PrincipalGroupBits | filesafe.PrincipalOtherBits}, "reachable by group bits, other bits"},
		{"list_classes", filesafe.Reach{Kind: filesafe.ReachDir, Principals: filesafe.PrincipalOwningGroup | filesafe.PrincipalEveryone}, "reachable by the owning group, everyone"},
		{"named_entries", filesafe.Reach{Kind: filesafe.ReachDir, Principals: filesafe.PrincipalNamedUser | filesafe.PrincipalNamedGroup}, "reachable by a named user, a named group"},
		{"unproven", filesafe.Reach{Kind: filesafe.ReachUnproven}, "unproven"},
		{"unproven_observed", filesafe.Reach{Kind: filesafe.ReachUnproven, Principals: filesafe.PrincipalGroupBits}, "unproven; observed group bits"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := reachText(&test.reach); got != test.want {
				t.Errorf("reachText(%v) = %q, want %q", test.reach, got, test.want)
			}
		})
	}
}
