package gitlabtest_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/gitlab/gitlabtest"
)

// writer is a client on f sending its writes with no gap between them.
func writer(t *testing.T, f *gitlabtest.Fake) *forgeapi.Client {
	t.Helper()
	return f.Client(t, "glpat-example", forgeapi.WithMutationInterval(0))
}

func TestFakeServesTheBaseReads(t *testing.T) {
	f := seeded(t)
	c, ctx := f.Client(t, "glpat-example"), t.Context()
	if a, err := c.Whoami(ctx); err != nil || a.Login != user.Username || a.ID != user.ID || !a.CreatedAt.Equal(user.CreatedAt) {
		t.Errorf("Whoami = (%+v, %v), want %s with its creation", a, err, user.Username)
	}
	if o, err := c.ResolveOwner(ctx, "example"); err != nil || o.ForgeID != group.ID || o.Kind != forgeapi.OwnerOrg {
		t.Errorf("ResolveOwner = (%+v, %v), want the group", o, err)
	}
	r, err := c.ReadRepo(ctx, forgeapi.ByRef(exampleRef))
	if err != nil || r.ForgeID != projectID || r.Visibility != forgeapi.VisibilityPublic || !slices.Equal(r.Topics, []string{"example"}) {
		t.Errorf("ReadRepo = (%+v, %v), want the public project with its topic", r, err)
	}
	if page, err := c.ListRepos(ctx); err != nil || len(page.Items) != 1 || page.Items[0].ForgeID != projectID {
		t.Errorf("ListRepos = (%+v, %v), want the one project", page, err)
	}
	if page, err := c.ListRepos(ctx, forgeapi.WithOwner("example")); err != nil || len(page.Items) != 1 {
		t.Errorf("ListRepos under the group = (%+v, %v), want the one project", page, err)
	}
	if page, err := c.ListOwners(ctx); err != nil || len(page.Items) != 2 || page.Items[0].Login != user.Username || page.Items[1].Login != "example" {
		t.Errorf("ListOwners = (%+v, %v), want the user's namespace then the group", page, err)
	}
}

func TestFakeServesTheIssueRoutes(t *testing.T) {
	f := seeded(t)
	c, ctx := writer(t, f), t.Context()
	if page, err := c.ListIssues(ctx, exampleRef); err != nil || len(page.Items) != 1 || page.Items[0].Labels[0].Color != "#ededed" {
		t.Errorf("ListIssues = (%+v, %v), want the open issue with its label's colour", page, err)
	}
	if page, err := c.ListMyIssues(ctx); err != nil || len(page.Items) != 1 || page.Items[0].ForgeID != 11 {
		t.Errorf("ListMyIssues = (%+v, %v), want the user's own issue", page, err)
	}
	created, err := c.CreateIssue(ctx, exampleRef, forgeapi.NewIssue{Title: "Second", Body: "Body.", Labels: []string{"fresh-label"}})
	if err != nil || created.Ref.Number != 2 || created.State != forgeapi.IssueStateOpen {
		t.Fatalf("CreateIssue = (%+v, %v), want issue #2, open", created, err)
	}
	// add_labels and labels create a project label for a name the project
	// lacks (gitlab-src lib/api/issues.rb:126-127).
	if !slices.ContainsFunc(f.Issues.Labels(projectID), func(l gitlabtest.Label) bool { return l.Name == "fresh-label" && l.Color == "#6699cc" }) {
		t.Errorf("the project's labels = %+v, want fresh-label created at GitLab's default colour", f.Issues.Labels(projectID))
	}
	two := forgeapi.IssueRef{Number: 2}
	if closed, err := c.CloseIssue(ctx, exampleRef, two, forgeapi.IssueClose{}); err != nil || closed.State != forgeapi.IssueStateClosed || closed.ClosedAt.IsZero() {
		t.Errorf("CloseIssue = (%+v, %v), want closed with its time", closed, err)
	}
	if reopened, err := c.ReopenIssue(ctx, exampleRef, two); err != nil || reopened.State != forgeapi.IssueStateOpen || !reopened.ClosedAt.IsZero() {
		t.Errorf("ReopenIssue = (%+v, %v), want open with no closing time", reopened, err)
	}
	if err := c.LockIssue(ctx, exampleRef, two, forgeapi.IssueLock{}); err != nil {
		t.Errorf("LockIssue = %v", err)
	}
	if held, _ := f.Issues.Issue(projectID, 2); !held.Locked {
		t.Error("the issue after LockIssue is not discussion-locked")
	}
	comment, err := c.AddComment(ctx, exampleRef, two, forgeapi.NewComment{Body: "A note."})
	if err != nil || comment.Body != "A note." || comment.Author != user.Username {
		t.Errorf("AddComment = (%+v, %v), want the note by %s", comment, err, user.Username)
	}
	target := forgeapi.LabelTarget{Issue: two}
	if err := c.AddLabels(ctx, exampleRef, target, []string{"example-label"}); err != nil {
		t.Errorf("AddLabels = %v", err)
	}
	if err := c.RemoveLabels(ctx, exampleRef, target, []string{"fresh-label"}); err != nil {
		t.Errorf("RemoveLabels = %v", err)
	}
	if held, _ := f.Issues.Issue(projectID, 2); !slices.Equal(held.Labels, []string{"example-label"}) {
		t.Errorf("the issue's labels = %q, want example-label alone", held.Labels)
	}
}

func TestFakeServesTheLabelWrites(t *testing.T) {
	f := seeded(t)
	c, ctx := writer(t, f), t.Context()
	if _, err := c.CreateLabel(ctx, exampleRef, forgeapi.NewLabel{Name: "bug", Color: "#d73a4a"}); err != nil {
		t.Fatalf("CreateLabel = %v", err)
	}
	if _, err := c.CreateLabel(ctx, exampleRef, forgeapi.NewLabel{Name: "bug", Color: "#d73a4a"}); err == nil {
		t.Error("CreateLabel of a taken name = nil, want GitLab's 409")
	}
	renamed := "defect"
	if l, err := c.EditLabel(ctx, exampleRef, "bug", forgeapi.LabelEdit{Name: &renamed}); err != nil || l.Name != renamed {
		t.Errorf("EditLabel = (%+v, %v), want the new name", l, err)
	}
	page, err := c.ListLabels(ctx, exampleRef)
	if err != nil || len(page.Items) != 2 || page.Items[0].OpenIssues != 1 {
		t.Errorf("ListLabels = (%+v, %v), want both labels, the seeded one counting its open issue", page.Items, err)
	}
	if err := c.DeleteLabel(ctx, exampleRef, renamed); err != nil {
		t.Errorf("DeleteLabel = %v", err)
	}
}

func TestFakeServesTheStatusAndRunRoutes(t *testing.T) {
	f := seeded(t)
	c, ctx := writer(t, f), t.Context()
	if _, err := c.SetCommitStatus(ctx, exampleRef, sha, forgeapi.NewCommitStatus{Context: "example/lint", State: forgeapi.StatusFailure}); err != nil {
		t.Fatalf("SetCommitStatus = %v", err)
	}
	checks, err := c.CommitStatus(ctx, exampleRef, "main")
	if err != nil || checks.Total != 2 || checks.Failing != 1 || checks.Passing != 1 {
		t.Errorf("CommitStatus of main = (%+v, %v), want the seeded success and the written failure", checks, err)
	}
	page, err := c.ListRuns(ctx, exampleRef)
	if err != nil || len(page.Items) != 1 || page.Items[0].Ref.ID != 31 {
		t.Fatalf("ListRuns = (%+v, %v), want the one pipeline", page, err)
	}
	run := forgeapi.RunRef{ID: 31}
	if err := c.CancelRun(ctx, exampleRef, run, forgeapi.RunCancel{}); err != nil {
		t.Errorf("CancelRun = %v", err)
	}
	if held, _ := f.Pipelines.Pipeline(projectID, 31); held.Status != "canceled" || held.FinishedAt.IsZero() {
		t.Errorf("the pipeline after CancelRun = %s, finished %v, want canceled with its end", held.Status, held.FinishedAt)
	}
	if got, err := c.ReadRun(ctx, exampleRef, run); err != nil || got.Conclusion != forgeapi.CheckCancelled {
		t.Errorf("ReadRun = (%+v, %v), want the cancelled run", got, err)
	}
	if err := c.RerunFailedRun(ctx, exampleRef, run); err != nil {
		t.Errorf("RerunFailedRun = %v", err)
	}
	if held, _ := f.Pipelines.Pipeline(projectID, 31); held.Status != "pending" {
		t.Errorf("the pipeline after RerunFailedRun = %s, want pending", held.Status)
	}
}

func TestFakeServesTheReleaseAndTagRoutes(t *testing.T) {
	f := seeded(t)
	c, ctx := writer(t, f), t.Context()
	if latest, err := c.LatestRelease(ctx, exampleRef); err != nil || latest.TagName != "v1.0.0" {
		t.Errorf("LatestRelease = (%+v, %v), want v1.0.0", latest, err)
	}
	rel, err := c.CreateRelease(ctx, exampleRef, forgeapi.NewRelease{TagName: "v2.0.0", Name: "Two", Target: "main"})
	if err != nil || rel.TagName != "v2.0.0" || rel.Target != sha {
		t.Fatalf("CreateRelease = (%+v, %v), want v2.0.0 tagged at main's commit", rel, err)
	}
	asset, err := c.AddReleaseAsset(ctx, exampleRef, "v2.0.0", forgeapi.NewAsset{Name: "two.tar.gz", URL: "https://forge.example/two.tar.gz", LinkType: forgeapi.AssetLinkPackage})
	if err != nil || asset.Name != "two.tar.gz" {
		t.Fatalf("AddReleaseAsset = (%+v, %v), want the link", asset, err)
	}
	if err := c.DeleteReleaseAsset(ctx, exampleRef, "v2.0.0", "two.tar.gz"); err != nil {
		t.Errorf("DeleteReleaseAsset = %v", err)
	}
	name := "Second"
	if edited, err := c.EditRelease(ctx, exampleRef, "v2.0.0", forgeapi.ReleaseEdit{Name: &name}); err != nil || edited.Name != name {
		t.Errorf("EditRelease = (%+v, %v), want the new name", edited, err)
	}
	if err := c.DeleteRelease(ctx, exampleRef, "v2.0.0"); err != nil {
		t.Errorf("DeleteRelease = %v", err)
	}
	tag, err := c.CreateTag(ctx, exampleRef, forgeapi.NewTag{Name: "v3.0.0", Target: "main", Message: "Three."})
	if err != nil || tag.Commit != sha || tag.Message != "Three." {
		t.Errorf("CreateTag = (%+v, %v), want main's commit and the message", tag, err)
	}
	if page, err := c.ListTags(ctx, exampleRef, forgeapi.WithTagPrefix("v3")); err != nil || len(page.Items) != 1 || page.Items[0].Name != "v3.0.0" {
		t.Errorf("ListTags under v3 = (%+v, %v), want v3.0.0 alone", page, err)
	}
	if err := c.DeleteTag(ctx, exampleRef, "v3.0.0"); err != nil {
		t.Errorf("DeleteTag = %v", err)
	}
}

func TestFakeServesTheProjectWrites(t *testing.T) {
	f := seeded(t)
	c, ctx := writer(t, f), t.Context()
	description, private := "Edited.", forgeapi.VisibilityPrivate
	if got, err := c.EditRepo(ctx, exampleRef, forgeapi.RepoEdit{Description: &description, Visibility: &private}); err != nil || got.Description != description || got.Visibility != private {
		t.Errorf("EditRepo = (%+v, %v), want the description and private", got, err)
	}
	if archived, err := c.ArchiveRepo(ctx, exampleRef); err != nil || !archived.Archived {
		t.Fatalf("ArchiveRepo = (%+v, %v), want archived", archived, err)
	}
	if _, err := c.CreateIssue(ctx, exampleRef, forgeapi.NewIssue{Title: "Refused"}); asError(t, err).Kind != forgeapi.KindForbidden {
		t.Errorf("CreateIssue on the archived project = %v, want forbidden", err)
	}
	if unarchived, err := c.UnarchiveRepo(ctx, exampleRef); err != nil || unarchived.Archived {
		t.Errorf("UnarchiveRepo = (%+v, %v), want unarchived", unarchived, err)
	}
}

func TestFakeAnswersTheMetadataAsSet(t *testing.T) {
	f := seeded(t)
	get := func() (int, string) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, f.APIURL()+"/metadata", http.NoBody)
		if err != nil {
			t.Fatalf("Setup: %v", err)
		}
		req.Header.Set("PRIVATE-TOKEN", "glpat-example")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET /metadata: %v", err)
		}
		defer resp.Body.Close()
		var body struct {
			Version string `json:"version"`
			Error   string `json:"error"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
			t.Fatalf("decoding GET /metadata: %v", err)
		}
		return resp.StatusCode, body.Version + body.Error
	}
	f.SetMetadata("18.4.0", "abcdef1", false)
	if status, got := get(); status != http.StatusOK || got != "18.4.0" {
		t.Errorf("GET /metadata = %d %q, want 18.4.0", status, got)
	}
	f.RefuseMetadata(true)
	if status, got := get(); status != http.StatusForbidden || got != "insufficient_granular_scope" {
		t.Errorf("GET /metadata refused = %d %q, want the fine-grained 403", status, got)
	}
	f.RefuseMetadata(false)
	f.SetMetadataStatus(http.StatusServiceUnavailable)
	if status, _ := get(); status != http.StatusServiceUnavailable {
		t.Errorf("GET /metadata failing = %d, want 503", status)
	}
	if n := f.Sent("GET /metadata"); n != 3 {
		t.Errorf("recorded %d metadata reads, want 3", n)
	}
}

func TestEachFakeIsAnInstanceOfItsOwn(t *testing.T) {
	a, b := gitlabtest.New(t), gitlabtest.New(t)
	pathOf := func(f *gitlabtest.Fake) string {
		u, err := url.Parse(f.WebURL())
		if err != nil {
			t.Fatalf("Setup: %v", err)
		}
		return u.Path
	}
	if pathOf(a) == pathOf(b) || pathOf(a) == "" {
		t.Errorf("two fakes mount at %q and %q, want each its own mount, so a fake on a recycled port is another instance", pathOf(a), pathOf(b))
	}
}

func TestAnAnonymousClientReadsOnlyPublicProjects(t *testing.T) {
	f := seeded(t)
	secret := project
	secret.ID, secret.Path, secret.Visibility = 4, "example/secret", "private"
	f.AddProject(&secret)
	c := f.Client(t, "")
	if _, err := c.ReadRepo(t.Context(), forgeapi.ByForgeID(projectID)); err != nil {
		t.Errorf("ReadRepo of the public project = %v", err)
	}
	_, err := c.ReadRepo(t.Context(), forgeapi.ByForgeID(4))
	if e := asError(t, err); e.Kind != forgeapi.KindNotFound {
		t.Errorf("ReadRepo of the private project = %v, want not found", e.Kind)
	}
	f.Pipelines.AddCommit(4, &gitlabtest.Commit{SHA: sha, Branches: []string{"main"}})
	if got, err := c.ResolveRef(t.Context(), exampleRef, "main"); err != nil || got.SHA != sha {
		t.Errorf("anonymous ResolveRef of the public project = (%+v, %v), want %s", got, err, sha)
	}
	_, err = c.ResolveRef(t.Context(), forgeapi.RepoRef{Family: forgeapi.FamilyGitLab, Selector: "example/secret"}, "main")
	if e := asError(t, err); e.Kind != forgeapi.KindNotFound {
		t.Errorf("anonymous ResolveRef of the private project = %v, want not found", e.Kind)
	}
}

// GitLab resolves a ref by git's rules (lib/api/commits.rb:454 reads it
// through the repository): a full or unique abbreviated id, a branch or a
// tag, bare or qualified as heads/ and tags/, an annotated tag peeled to its
// commit.
func TestTheFakeResolvesEveryRefFormGitLabTakes(t *testing.T) {
	const tagged = "2b1c0d9e8f7a6b5c4d3e2f1a0b9c8d7e6f5a4b3c"
	f := seeded(t)
	f.Pipelines.AddCommit(projectID, &gitlabtest.Commit{SHA: tagged, Title: "Tagged commit", Message: "Tagged commit", Parents: []string{sha}})
	f.Releases.AddTag(projectID, &gitlabtest.Tag{Name: "v2.0.0", Commit: tagged, Target: strings.Repeat("a", 40), Message: "Annotated."})
	f.Releases.AddTag(projectID, &gitlabtest.Tag{Name: "v2.0.1", Commit: tagged, Target: tagged})
	c := f.Client(t, "glpat-example")
	for name, want := range map[string]string{
		sha: sha, "main": sha, "heads/main": sha, "v1.0.0": sha, "tags/v1.0.0": sha, sha[:12]: sha,
		tagged: tagged, "v2.0.0": tagged, "tags/v2.0.0": tagged, "v2.0.1": tagged, "tags/v2.0.1": tagged, tagged[:7]: tagged,
		"HEAD": sha, strings.ToUpper(tagged[:7]): tagged, strings.ToUpper(sha): sha,
	} {
		if got, err := c.ResolveRef(t.Context(), exampleRef, name); err != nil || got.SHA != want {
			t.Errorf("ResolveRef(%q) = (%q, %v), want %s", name, got.SHA, err, want)
		}
	}
	for _, name := range []string{"gone", "heads/v1.0.0", "tags/main"} {
		_, err := c.ResolveRef(t.Context(), exampleRef, name)
		if e := asError(t, err); e.Kind != forgeapi.KindNotFound {
			t.Errorf("ResolveRef(%q) = %v, want not found: the project holds no commit there", name, e.Kind)
		}
	}
}

// GitLab makes a tag, and a release's missing tag, from a commit id,
// another tag or a branch (https://docs.gitlab.com/api/tags/#create-a-tag,
// https://docs.gitlab.com/api/releases/#create-a-release), an annotated
// source tag peeled to its commit; a merge request's source is a branch
// alone, never a tag of the same name.
func TestTheFakeTagsFromAnotherTagAndOpensAMergeRequestFromABranch(t *testing.T) {
	const tagged = "2b1c0d9e8f7a6b5c4d3e2f1a0b9c8d7e6f5a4b3c"
	f := seeded(t)
	f.Pipelines.AddCommit(projectID, &gitlabtest.Commit{SHA: tagged, Title: "Tagged commit", Message: "Tagged commit", Parents: []string{sha}})
	f.Releases.AddTag(projectID, &gitlabtest.Tag{Name: "heavy", Commit: tagged, Target: strings.Repeat("a", 40), Message: "Annotated."})
	f.Releases.AddTag(projectID, &gitlabtest.Tag{Name: "example-feature", Commit: tagged, Target: tagged})
	c := f.Client(t, "glpat-example")
	for name, source := range map[string]string{"from-light": "v1.0.0", "from-heavy": "heavy"} {
		want := map[string]string{"v1.0.0": sha, "heavy": tagged}[source]
		if tag, err := c.CreateTag(t.Context(), exampleRef, forgeapi.NewTag{Name: name, Target: source}); err != nil || tag.Commit != want {
			t.Errorf("CreateTag(%s from %s) = (%q, %v), want %s", name, source, tag.Commit, err, want)
		}
	}
	if _, err := c.CreateRelease(t.Context(), exampleRef, forgeapi.NewRelease{TagName: "v3.0.0", Name: "Three", Target: "heavy"}); err != nil {
		t.Fatalf("CreateRelease from the tag heavy = %v", err)
	}
	if got, err := c.ResolveRef(t.Context(), exampleRef, "v3.0.0"); err != nil || got.SHA != tagged {
		t.Errorf("the release's tag names (%q, %v), want %s", got.SHA, err, tagged)
	}
	pr, err := c.CreatePR(t.Context(), exampleRef, forgeapi.NewPullRequest{SourceBranch: "example-feature", TargetBranch: "main", Title: "Feature"})
	if err != nil || pr.HeadSHA != sha {
		t.Errorf("CreatePR from the branch example-feature = (%q, %v), want its head %s, not the tag's", pr.HeadSHA, err, sha)
	}
	if _, err := c.CreatePR(t.Context(), exampleRef, forgeapi.NewPullRequest{SourceBranch: tagged, TargetBranch: "main", Title: "By id"}); err == nil {
		t.Error("CreatePR from a commit id = nil, want the refusal of a source naming no branch")
	}
}

// GitLab stores a status written by any revision at that revision's commit
// (lib/api/commit_statuses.rb reads it through user_project.commit).
func TestAStatusWrittenByATagIsTheTaggedCommits(t *testing.T) {
	f := seeded(t)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, f.APIURL()+"/projects/3/statuses/v1.0.0", strings.NewReader(`{"state":"failed","name":"example/tagged"}`))
	if err != nil {
		t.Fatalf("Setup: NewRequest: %v", err)
	}
	req.Header.Set("Authorization", "Bearer glpat-example")
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		t.Fatalf("POST the status: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST the status = %d, want 201", resp.StatusCode)
	}
	checks, err := f.Client(t, "glpat-example").CommitStatus(t.Context(), exampleRef, sha)
	if err != nil || checks.Failing != 1 {
		t.Errorf("CommitStatus(%s) = (%+v, %v), want the status written by the tag v1.0.0", sha, checks, err)
	}
}

// GitLab's commit answers the whole message beside its first line, and the
// author's time beside the committer's (lib/api/entities/commit.rb:6-49).
func TestTheFakeAnswersACommitsWholeMessageAndBothTimes(t *testing.T) {
	const tagged = "2b1c0d9e8f7a6b5c4d3e2f1a0b9c8d7e6f5a4b3c"
	authored, committed := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 3, 4, 0, 0, 0, 0, time.UTC)
	f := seeded(t)
	f.Pipelines.AddCommit(projectID, &gitlabtest.Commit{
		SHA: tagged, Title: "Fix the reader", Message: "Fix the reader\n\nThe body.", Author: "Ada", AuthoredAt: authored, CommittedAt: committed,
		Branches: []string{"topic"}, Parents: []string{sha},
	})
	got, err := f.Client(t, "glpat-example").ResolveRef(t.Context(), exampleRef, "topic")
	if err != nil || got.Message != "Fix the reader\n\nThe body." || !got.AuthoredAt.Equal(authored) || !got.CommittedAt.Equal(committed) || got.Author != "Ada" {
		t.Errorf("ResolveRef = (%+v, %v), want the whole message, authored %s and committed %s", got, err, authored, committed)
	}
}

// GitLab answers GET /namespaces/{id} only to the namespace's owner or a
// group's member (lib/api/helpers.rb:290-294), and the OwnerLookup document
// to any signed-in user (app/policies/user_policy.rb:20, group_policy.rb:135),
// so another user's issues and a public group's are listed by a stranger.
func TestFakeListsAnotherUsersAndAPublicGroupsIssuesToAStranger(t *testing.T) {
	f := seeded(t)
	f.Add(gitlabtest.Namespace{ID: 90, Path: "alice", Name: "Alice", UserID: 91, Kind: forgeapi.OwnerUser})
	f.Add(gitlabtest.Namespace{ID: 80, Path: "outside", Name: "outside", Kind: forgeapi.OwnerOrg, Outsider: true})
	for id, path := range map[int64]string{5: "alice/tool", 6: "outside/tool"} {
		f.AddProject(&gitlabtest.Project{ID: id, Path: path, Name: "tool", DefaultBranch: "main", Visibility: "public", IssuesEnabled: true})
		f.Issues.Add(id, &gitlabtest.Issue{ID: 100 + id, IID: 1, Title: "Theirs", State: "opened", IssueType: "issue", Author: "alice"})
	}
	c := f.Client(t, "glpat-example")
	for _, test := range []struct{ owner, repo string }{{"alice", "alice/tool"}, {"outside", "outside/tool"}} {
		page, err := c.ListMyIssues(t.Context(), forgeapi.WithOwner(test.owner))
		if err != nil || len(page.Items) != 1 || page.Items[0].Repo.Selector != test.repo {
			t.Errorf("ListMyIssues(WithOwner(%q)) = (%+v, %v), want the one open issue of %s", test.owner, page, err, test.repo)
		}
	}
	for _, route := range []string{"/namespaces/alice", "/namespaces/outside"} {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, f.APIURL()+route, http.NoBody)
		req.Header.Set("Private-Token", "glpat-example")
		got, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET %s: %v", route, err)
		}
		got.Body.Close()
		if got.StatusCode != http.StatusNotFound {
			t.Errorf("GET %s with the token = %d, want 404 to a non-owner, non-member", route, got.StatusCode)
		}
	}
}
