package seam

import "testing"

type revisionCommit struct {
	sha      string
	branches []string
}

func revisions() Revisions[revisionCommit] {
	commits := []revisionCommit{
		{sha: "1111111111111111111111111111111111111111", branches: []string{"main", "tags/odd", "4444444444444444444444444444444444444444"}},
		{sha: "2222222222222222222222222222222222222222", branches: []string{"v1", "3333", "ABCDEF0000000000000000000000000000000000"}},
		{sha: "3333333333333333333333333333333333333333", branches: []string{"5555555555555555555555555555555555555555555555555555555555555555"}},
		{sha: "abcdef0000000000000000000000000000000000"},
		{sha: "abcdef1111111111111111111111111111111111"},
	}
	return Revisions[revisionCommit]{
		Commits:  commits,
		ID:       func(c *revisionCommit) string { return c.sha },
		Branches: func(c *revisionCommit) []string { return c.branches },
		Tags:     map[string]string{"v1": commits[2].sha, "release/v2": commits[1].sha},
		Head:     "main",
	}
}

func TestRevisionFollowsGitsOrder(t *testing.T) {
	v := revisions()
	for _, tc := range []struct{ ref, want string }{
		{v.Commits[1].sha, v.Commits[1].sha},
		{"ABCDEF0000000000000000000000000000000000", v.Commits[3].sha},
		{"HEAD", v.Commits[0].sha},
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
		{"ABCDEF1", v.Commits[4].sha},
		{"ABCDEF", ""},
		{"head", ""},
		{"4444444444444444444444444444444444444444", ""},
		{"5555555555555555555555555555555555555555555555555555555555555555", v.Commits[2].sha},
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
		{v.Branch, "Branch", "4444444444444444444444444444444444444444", v.Commits[0].sha},
		{v.Commit, "Commit", v.Commits[2].sha, v.Commits[2].sha},
		{v.Commit, "Commit", "3333", v.Commits[2].sha},
		{v.Commit, "Commit", "ABCDEF1111111111111111111111111111111111", v.Commits[4].sha},
		{v.Commit, "Commit", "HEAD", ""},
		{v.Commit, "Commit", "abcd", ""},
		{v.Commit, "Commit", "main", ""},
		{v.Commit, "Commit", "v1", ""},
		{v.Commit, "Commit", "4444444444444444444444444444444444444444", ""},
		{v.Object, "Object", "ABCDEF1111111111111111111111111111111111", v.Commits[4].sha},
		{v.Object, "Object", "abcdef1", ""},
		{v.Object, "Object", "abcdef11111111111111111111111111111111111", ""},
		{v.Object, "Object", "4444444444444444444444444444444444444444", ""},
		{v.Object, "Object", "main", ""},
		{v.Tag, "Tag", "v1", v.Commits[2].sha},
		{v.Tag, "Tag", "release/v2", v.Commits[1].sha},
		{v.Tag, "Tag", "tags/v1", ""},
		{v.Tag, "Tag", "main", ""},
	} {
		got, ok := tc.lookup(tc.ref)
		if ok != (tc.want != "") || got.sha != tc.want {
			t.Errorf("%s(%q) = (%q, %t), want %q", tc.name, tc.ref, got.sha, ok, tc.want)
		}
	}
}

func TestACommitHeldTwiceIsOneAbbreviation(t *testing.T) {
	v := revisions()
	v.Commits = append(v.Commits, v.Commits[4])
	if got, ok := v.Revision("abcdef1"); !ok || got.sha != v.Commits[4].sha {
		t.Errorf("Revision(abcdef1) with the commit held twice = (%q, %t), want %q", got.sha, ok, v.Commits[4].sha)
	}
	if _, ok := v.Commit("abcdef"); ok {
		t.Error("Commit(abcdef) named one of two commits")
	}
}

// git keeps a branch at one commit, so a commit added later on a branch is
// where the branch and HEAD now stand.
func TestABranchNamesTheLastCommitListingIt(t *testing.T) {
	v := revisions()
	moved := revisionCommit{sha: "6666666666666666666666666666666666666666", branches: []string{"main"}}
	v.Commits = append(v.Commits, moved)
	for _, lookup := range []struct {
		name string
		find func(string) (revisionCommit, bool)
		ref  string
	}{{"Branch", v.Branch, "main"}, {"Revision", v.Revision, "main"}, {"Revision", v.Revision, "heads/main"}, {"Revision", v.Revision, "HEAD"}} {
		if got, ok := lookup.find(lookup.ref); !ok || got.sha != moved.sha {
			t.Errorf("%s(%q) after a commit added on main = (%q, %t), want %q", lookup.name, lookup.ref, got.sha, ok, moved.sha)
		}
	}
	if got, ok := v.Branch("tags/odd"); !ok || got.sha != v.Commits[0].sha {
		t.Errorf("Branch(tags/odd), a branch the added commit does not list = (%q, %t), want %q", got.sha, ok, v.Commits[0].sha)
	}
}

func TestHEADWithNoDefaultBranchNamesNothing(t *testing.T) {
	v := revisions()
	v.Head = ""
	if got, ok := v.Revision("HEAD"); ok {
		t.Errorf("Revision(HEAD) with no default branch = %q", got.sha)
	}
}
