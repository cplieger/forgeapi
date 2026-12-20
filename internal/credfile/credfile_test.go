package credfile

import (
	"testing"

	"github.com/cplieger/go/filesafe"
)

func TestReachTextNamesEachClass(t *testing.T) {
	for _, test := range []struct {
		reach filesafe.Reach
		want  string
	}{
		{filesafe.Reach{Kind: filesafe.ReachDir, Principals: filesafe.PrincipalGroupBits | filesafe.PrincipalOtherBits}, "reachable by group bits, other bits"},
		{filesafe.Reach{Kind: filesafe.ReachDir, Principals: filesafe.PrincipalOwningGroup | filesafe.PrincipalEveryone}, "reachable by the owning group, everyone"},
		{filesafe.Reach{Kind: filesafe.ReachDir, Principals: filesafe.PrincipalNamedUser | filesafe.PrincipalNamedGroup}, "reachable by a named user, a named group"},
		{filesafe.Reach{Kind: filesafe.ReachUnproven}, "unproven"},
		{filesafe.Reach{Kind: filesafe.ReachUnproven, Principals: filesafe.PrincipalGroupBits}, "unproven; observed group bits"},
	} {
		if got := reachText(&test.reach); got != test.want {
			t.Errorf("reachText(%v) = %q, want %q", test.reach, got, test.want)
		}
	}
}
