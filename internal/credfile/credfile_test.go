package credfile

import (
	"os"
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

func TestAHeldOwnerOnlyDirectoryKeepsOnlyTheCreatesUnprovenReach(t *testing.T) {
	unproven := &filesafe.Reach{Kind: filesafe.ReachUnproven}
	for _, test := range []struct {
		name    string
		created *filesafe.Reach
		want    *filesafe.Reach
	}{
		{"nothing_created", nil, nil},
		{"a_grant_gone_by_the_hold", &filesafe.Reach{Kind: filesafe.ReachDir, Principals: filesafe.PrincipalGroupBits}, nil},
		{"a_mode_not_stored", unproven, unproven},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Chmod(dir, 0o700); err != nil {
				t.Fatalf("Setup: %v", err)
			}
			d, reach, err := hold(dir, test.created)
			if err != nil {
				t.Fatalf("hold = %v, want the directory", err)
			}
			t.Cleanup(func() { _ = d.Close() })
			if got := reach.r; (got == nil) != (test.want == nil) || (got != nil && *got != *test.want) {
				t.Errorf("hold's reach = %v, want %v", got, test.want)
			}
		})
	}
}
