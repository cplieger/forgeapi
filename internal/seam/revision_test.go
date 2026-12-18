package seam

import "testing"

type revisionCommit struct {
	sha      string
	branches []string
}

func TestResolveRevisionFollowsGitsOrder(t *testing.T) {
	commits := []revisionCommit{
		{sha: "1111111111111111111111111111111111111111", branches: []string{"main", "tags/odd"}},
		{sha: "2222222222222222222222222222222222222222", branches: []string{"v1"}},
		{sha: "3333333333333333333333333333333333333333"},
	}
	tags := map[string]string{"v1": commits[2].sha, "release/v2": commits[1].sha}
	id := func(c *revisionCommit) string { return c.sha }
	branches := func(c *revisionCommit) []string { return c.branches }
	for _, tc := range []struct{ ref, want string }{
		{commits[1].sha, commits[1].sha},
		{"main", commits[0].sha},
		{"heads/main", commits[0].sha},
		{"refs/heads/main", commits[0].sha},
		{"v1", commits[2].sha},
		{"tags/v1", commits[2].sha},
		{"refs/tags/v1", commits[2].sha},
		{"heads/v1", commits[1].sha},
		{"release/v2", commits[1].sha},
		{"tags/release/v2", commits[1].sha},
		{"tags/odd", commits[0].sha},
		{"heads/release/v2", ""},
		{"tags/main", ""},
		{"gone", ""},
		{"111111111111", ""},
	} {
		got, ok := ResolveRevision(commits, id, branches, tags, tc.ref)
		if ok != (tc.want != "") || got.sha != tc.want {
			t.Errorf("ResolveRevision(%q) = (%q, %t), want %q", tc.ref, got.sha, ok, tc.want)
		}
	}
}
