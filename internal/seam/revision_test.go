package seam

import (
	"slices"
	"testing"
	"time"
)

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

// historyCommit is a History case's commit; entry is its entry at the listed
// path.
type historyCommit struct {
	sha, entry    string
	parents       []string
	minute, milli int
}

// history lists from commits[0] under the path where under is set.
func history(under bool, commits ...historyCommit) ([]string, error) {
	v := Revisions[historyCommit]{Commits: commits, ID: func(c *historyCommit) string { return c.sha }}
	var at func(*historyCommit) string
	if under {
		at = func(c *historyCommit) string { return c.entry }
	}
	listed, err := v.History(commits[0], func(c *historyCommit) []string { return c.parents }, func(c *historyCommit) time.Time {
		return time.Date(2026, 1, 1, 0, c.minute, 0, c.milli*int(time.Millisecond), time.UTC)
	}, at)
	shas := make([]string, len(listed))
	for i := range listed {
		shas[i] = listed[i].sha
	}
	return shas, err
}

// git log takes the newest committed commit the walk has reached, so a parent
// committed after its child still follows it, and two sides of a merge
// interleave by time.
func TestHistoryFollowsGitLogsWalkOrder(t *testing.T) {
	skewed, err := history(false,
		historyCommit{sha: "c", parents: []string{"b"}, minute: 5},
		historyCommit{sha: "b", parents: []string{"a"}, minute: 1},
		historyCommit{sha: "a", minute: 3},
	)
	if want := []string{"c", "b", "a"}; err != nil || !slices.Equal(skewed, want) {
		t.Errorf("a parent committed after its child = (%v, %v), want %v", skewed, err, want)
	}
	merged, err := history(false,
		historyCommit{sha: "m", parents: []string{"y", "z"}, minute: 9},
		historyCommit{sha: "y", parents: []string{"x"}, minute: 4},
		historyCommit{sha: "z", parents: []string{"x"}, minute: 6},
		historyCommit{sha: "x", minute: 1},
	)
	if want := []string{"m", "z", "y", "x"}; err != nil || !slices.Equal(merged, want) {
		t.Errorf("a merge's sides = (%v, %v), want %v", merged, err, want)
	}
}

// Under a path, git log -- path lists a commit whose entry differs from every
// parent's and walks only the first parent holding its entry where one does.
func TestHistoryUnderAPathSimplifiesAsGitLogDoes(t *testing.T) {
	for name, c := range map[string]struct {
		commits []historyCommit
		want    []string
	}{
		"a_merged_side_changed_the_path": {commits: []historyCommit{
			{sha: "m", entry: "2", parents: []string{"y", "f"}, minute: 9},
			{sha: "y", entry: "1", parents: []string{"x"}, minute: 5},
			{sha: "f", entry: "2", parents: []string{"x"}, minute: 4},
			{sha: "x", entry: "1", parents: []string{"r"}, minute: 2},
			{sha: "r", entry: "", minute: 1},
		}, want: []string{"f", "x"}},
		"a_merge_both_sides_changed": {commits: []historyCommit{
			{sha: "m", entry: "3", parents: []string{"y", "f"}, minute: 9},
			{sha: "y", entry: "1", parents: []string{"r"}, minute: 5},
			{sha: "f", entry: "2", parents: []string{"r"}, minute: 4},
			{sha: "r", entry: "", minute: 1},
		}, want: []string{"m", "y", "f"}},
		"a_root_holding_the_path": {commits: []historyCommit{
			{sha: "b", entry: "1", parents: []string{"a"}, minute: 2},
			{sha: "a", entry: "1", minute: 1},
		}, want: []string{"a"}},
	} {
		t.Run(name, func(t *testing.T) {
			if got, err := history(true, c.commits...); err != nil || !slices.Equal(got, c.want) {
				t.Errorf("History under the path = (%v, %v), want %v", got, err, c.want)
			}
		})
	}
}

// git dates a commit to the second, so two reached commits committed within
// one second tie, and the walk takes the first it reached.
func TestHistoryTakesTheFirstReachedOfCommitsInOneSecond(t *testing.T) {
	got, err := history(false,
		historyCommit{sha: "m", parents: []string{"y", "z"}, minute: 9},
		historyCommit{sha: "y", parents: []string{"x"}, minute: 4, milli: 100},
		historyCommit{sha: "z", parents: []string{"x"}, minute: 4, milli: 900},
		historyCommit{sha: "x", minute: 1},
	)
	if want := []string{"m", "y", "z", "x"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("a merge's sides committed in one second = (%v, %v), want %v", got, err, want)
	}
}

// A merge whose first parent the fake lacks would read that parent's entry
// as absent and drop the second parent's history, so the walk refuses it.
func TestHistoryRefusesAParentTheFakeHoldsNoCommitOf(t *testing.T) {
	for name, under := range map[string]bool{"without_a_path": false, "under_a_path": true} {
		t.Run(name, func(t *testing.T) {
			got, err := history(under,
				historyCommit{sha: "m", parents: []string{"gone", "y"}, minute: 9},
				historyCommit{sha: "y", entry: "1", minute: 4},
			)
			if want := "commit m names parent gone, which the fake holds no commit of"; err == nil || err.Error() != want || len(got) != 0 {
				t.Errorf("History over a parent the fake holds no commit of = (%v, %v), want no commit and %q", got, err, want)
			}
		})
	}
}
