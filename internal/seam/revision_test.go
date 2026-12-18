package seam

import "testing"

type revisionCommit struct {
	sha      string
	branches []string
}

func revisions() Revisions[revisionCommit] {
	commits := []revisionCommit{
		{sha: "1111111111111111111111111111111111111111", branches: []string{"main", "tags/odd"}},
		{sha: "2222222222222222222222222222222222222222", branches: []string{"v1", "3333"}},
		{sha: "3333333333333333333333333333333333333333"},
		{sha: "abcdef0000000000000000000000000000000000"},
		{sha: "abcdef1111111111111111111111111111111111"},
	}
	return Revisions[revisionCommit]{
		Commits:  commits,
		ID:       func(c *revisionCommit) string { return c.sha },
		Branches: func(c *revisionCommit) []string { return c.branches },
		Tags:     map[string]string{"v1": commits[2].sha, "release/v2": commits[1].sha},
	}
}

func TestRevisionFollowsGitsOrder(t *testing.T) {
	v := revisions()
	for _, tc := range []struct{ ref, want string }{
		{v.Commits[1].sha, v.Commits[1].sha},
		{"main", v.Commits[0].sha},
		{"heads/main", v.Commits[0].sha},
		{"refs/heads/main", v.Commits[0].sha},
		{"v1", v.Commits[2].sha},
		{"tags/v1", v.Commits[2].sha},
		{"refs/tags/v1", v.Commits[2].sha},
		{"heads/v1", v.Commits[1].sha},
		{"release/v2", v.Commits[1].sha},
		{"tags/release/v2", v.Commits[1].sha},
		{"tags/odd", v.Commits[0].sha},
		{"111111111111", v.Commits[0].sha},
		{"33333", v.Commits[2].sha},
		{"3333", v.Commits[1].sha},
		{"abcdef1", v.Commits[4].sha},
		{"heads/release/v2", ""},
		{"tags/main", ""},
		{"gone", ""},
		{"abcdef", ""},
		{"abcd", ""},
		{"222", ""},
		{"ABCDEF1", ""},
	} {
		got, ok := v.Revision(tc.ref)
		if ok != (tc.want != "") || got.sha != tc.want {
			t.Errorf("Revision(%q) = (%q, %t), want %q", tc.ref, got.sha, ok, tc.want)
		}
	}
}

func TestBranchAndCommitTakeTheirOwnFormAlone(t *testing.T) {
	v := revisions()
	for _, tc := range []struct {
		lookup    func(string) (revisionCommit, bool)
		name, ref string
		want      string
	}{
		{v.Branch, "Branch", "v1", v.Commits[1].sha},
		{v.Branch, "Branch", "main", v.Commits[0].sha},
		{v.Branch, "Branch", "release/v2", ""},
		{v.Branch, "Branch", "heads/main", ""},
		{v.Branch, "Branch", v.Commits[0].sha, ""},
		{v.Commit, "Commit", v.Commits[2].sha, v.Commits[2].sha},
		{v.Commit, "Commit", "3333", v.Commits[2].sha},
		{v.Commit, "Commit", "abcd", ""},
		{v.Commit, "Commit", "main", ""},
		{v.Commit, "Commit", "v1", ""},
	} {
		got, ok := tc.lookup(tc.ref)
		if ok != (tc.want != "") || got.sha != tc.want {
			t.Errorf("%s(%q) = (%q, %t), want %q", tc.name, tc.ref, got.sha, ok, tc.want)
		}
	}
}
