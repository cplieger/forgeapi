package forgeapi

import (
	"slices"
	"testing"
	"time"
)

var (
	repoCreated = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	repoPushed  = time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC)
)

// GitHub's full-repository schema (2026-03-10 REST description) carries
// created_at, pushed_at, visibility "public, private, or internal",
// is_template, mirror_url, topics and, on the single read, parent.
func TestGitHubReadRepoReadsEveryTimeFlagAndTopic(t *testing.T) {
	h := githubNewHarness(t, map[string]string{"GET /api/v3/repos/example/example": `{"id":3,"full_name":"example/example","private":true,"visibility":"internal",` +
		`"created_at":"2026-01-01T00:00:00Z","pushed_at":"2026-01-03T00:00:00Z","is_template":true,"mirror_url":"https://mirror.example/r.git",` +
		`"topics":["go","forge"],"fork":true,"parent":{"full_name":"upstream/example"},"owner":{"id":7,"login":"example","type":"Organization"}}`})
	got, err := h.client.ReadRepo(t.Context(), ByRef(githubTestRef()))
	if err != nil {
		t.Fatalf("ReadRepo = %v", err)
	}
	if got.Visibility != VisibilityInternal || !got.CreatedAt.Equal(repoCreated) || !got.PushedAt.Equal(repoPushed) || !got.IsTemplate || !got.Mirror ||
		!slices.Equal(got.Topics, []string{"go", "forge"}) || got.Parent.Selector != "upstream/example" || got.Parent.Family != FamilyGitHub {
		t.Errorf("ReadRepo = %+v, want every field the record carries", got)
	}
}

// The schema's Repository carries visibility (RepositoryVisibility), the
// times, isTemplate, isMirror, isEmpty, parent and repositoryTopics
// (https://docs.github.com/public/fpt/schema.docs.graphql, and GHES 3.19's).
func TestGitHubTheOwnerDocumentReadsEveryRepositoryField(t *testing.T) {
	node := `{"databaseId":3,"nameWithOwner":"example/r3","url":"https://forge.example/example/r3","visibility":"INTERNAL","isTemplate":true,"isMirror":true,` +
		`"isEmpty":true,"parent":{"nameWithOwner":"upstream/r3"},"createdAt":"2026-01-01T00:00:00Z","pushedAt":"2026-01-03T00:00:00Z",` +
		`"archivedAt":"2026-01-03T00:00:00Z","repositoryTopics":{"nodes":[{"topic":{"name":"go"}}]}}`
	f := newRepoListForge(map[string]repoListAnswer{repoListGitHubOwned: {body: githubOwnedPage(node)}})
	page, err := repoListClient(t, "github", f, "").ListRepos(t.Context(), WithOwner("example"), WithVisibility(VisibilityInternal))
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("ListRepos(WithOwner) = (%+v, %v), want the row", page, err)
	}
	got := page.Items[0]
	if got.Visibility != VisibilityInternal || !got.CreatedAt.Equal(repoCreated) || !got.PushedAt.Equal(repoPushed) || !got.ArchivedAt.Equal(repoPushed) ||
		!got.IsTemplate || !got.Mirror || !got.Empty || got.Parent.Selector != "upstream/r3" || !slices.Equal(got.Topics, []string{"go"}) {
		t.Errorf("the document's row = %+v, want every field it selects", got)
	}
	if vars := documentVariables(t, f.last(t, repoListGitHubOwned)); vars["privacy"] != "PRIVATE" {
		t.Errorf("RepoOwned under the internal filter sent privacy %v, want PRIVATE, which counts an internal repository", vars["privacy"])
	}
}

// GitLab's Project entity carries created_at (project_identity.rb:12),
// topics (basic_project_details.rb:13), empty_repo (project.rb:48), the EE
// mirror (ee/lib/ee/api/entities/project.rb:20) and forked_from_project, a
// BasicProjectDetails (project_details.rb:6-11).
func TestGitLabAProjectReadsItsParentTopicsAndFlags(t *testing.T) {
	h := gitlabNewHarness(t, map[string]string{gitlabProjectsListRoute: `[{"id":3,"path_with_namespace":"example/r3","namespace":{"id":7,"kind":"group","full_path":"example"},` +
		`"visibility":"internal","created_at":"2026-01-01T00:00:00Z","topics":["go"],"empty_repo":true,"mirror":true,` +
		`"forked_from_project":{"id":1,"path_with_namespace":"upstream/r3"}}]`})
	page, err := h.client.ListRepos(t.Context())
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("ListRepos = (%+v, %v), want the row", page, err)
	}
	got := page.Items[0]
	if got.Visibility != VisibilityInternal || !got.CreatedAt.Equal(repoCreated) || !slices.Equal(got.Topics, []string{"go"}) || !got.Empty || !got.Mirror ||
		!got.Fork || got.Parent.Selector != "upstream/r3" || got.Parent.Family != FamilyGitLab {
		t.Errorf("ListRepos row = %+v, want every field the entity carries", got)
	}
}

// Gitea's and Forgejo's Repository struct carries created_at, archived_at,
// internal beside private, template, mirror, empty, topics and parent
// (modules/structs/repo.go at v1.27.3 and v17.0.3); an unset time is the
// epoch (modules/timeutil/timestamp.go).
func TestGiteaARepositoryReadsItsFlagsAndAnUnsetArchiveTimeIsZero(t *testing.T) {
	const route = "GET /api/v1/repos/example/example"
	for name, test := range map[string]struct {
		archivedAt string
		want       time.Time
	}{
		"archived": {archivedAt: "2026-01-03T00:00:00Z", want: repoPushed},
		"unset":    {archivedAt: "1970-01-01T00:00:00Z"},
	} {
		t.Run(name, func(t *testing.T) {
			h := giteaNewHarness(t, map[string]string{route: `{"id":3,"full_name":"example/example","private":false,"internal":true,"template":true,"mirror":true,"empty":true,` +
				`"created_at":"2026-01-01T00:00:00Z","archived_at":"` + test.archivedAt + `","topics":["go"],"fork":true,"parent":{"full_name":"upstream/example"},` +
				`"owner":{"id":7,"login":"example"}}`, "GET /api/v1/orgs/example": `{"id":7,"name":"example","username":"example"}`})
			got, err := h.client.ReadRepo(t.Context(), ByRef(giteaTestRef()))
			if err != nil {
				t.Fatalf("ReadRepo = %v", err)
			}
			if got.Visibility != VisibilityInternal || !got.CreatedAt.Equal(repoCreated) || !got.ArchivedAt.Equal(test.want) || !got.IsTemplate || !got.Mirror ||
				!got.Empty || !slices.Equal(got.Topics, []string{"go"}) || got.Parent.Selector != "upstream/example" {
				t.Errorf("ReadRepo = %+v, want every field the record carries, ArchivedAt %v", got, test.want)
			}
		})
	}
}

// Each own-account record's kind and creation: GitHub's private-user type
// and created_at, GitLab's User entity bot and created_at (user.rb:10, :27),
// Gitea 28's type (modules/structs/user_type.go:14-16 at v28.4.0) and the
// Gitea family's created (modules/structs/user.go:39).
func TestWhoamiReadsTheAccountsKindAndCreation(t *testing.T) {
	github := githubNewHarness(t, map[string]string{"GET /api/v3/user": `{"id":5,"login":"bot","type":"Bot","created_at":"2026-01-01T00:00:00Z"}`})
	gitlab := gitlabNewHarness(t, map[string]string{"GET /api/v4/user": `{"id":5,"username":"bot","bot":true,"created_at":"2026-01-01T00:00:00Z"}`})
	gitea := giteaNewHarness(t, map[string]string{"GET /api/v1/user": `{"id":5,"login":"bot","type":"Bot","created":"2026-01-01T00:00:00Z"}`})
	forgejo := giteaNewHarness(t, map[string]string{"GET /api/v1/user": `{"id":5,"login":"someone","created":"2026-01-01T00:00:00Z"}`})
	for name, test := range map[string]struct {
		client *Client
		kind   AccountKind
	}{
		"github": {github.client, AccountKindBot}, "gitlab": {gitlab.client, AccountKindBot},
		"gitea_28": {gitea.client, AccountKindBot}, "forgejo_17": {forgejo.client, AccountKindUnknown},
	} {
		got, err := test.client.Whoami(t.Context())
		if err != nil || got.Kind != test.kind || !got.CreatedAt.Equal(repoCreated) {
			t.Errorf("Whoami on %s = (%+v, %v), want kind %v created %v", name, got, err, test.kind, repoCreated)
		}
	}
}

// An archived repository refuses every push whatever role the reader holds:
// GitHub makes it read-only to all users
// (https://docs.github.com/en/repositories/archiving-a-github-repository/archiving-repositories),
// and Gitea and Forgejo refuse a push to it (routers/private/serv.go:311 at
// v1.27.3 and v17.0.3), so a record granting push still reads no push.
func TestAnArchivedRepositoryReadsNoPush(t *testing.T) {
	github := githubNewHarness(t, map[string]string{"GET /api/v3/repos/example/example": `{"id":3,"full_name":"example/example","archived":true,` +
		`"permissions":{"admin":true,"push":true,"pull":true},"owner":{"id":7,"login":"example","type":"Organization"}}`})
	gitea := giteaNewHarness(t, map[string]string{"GET /api/v1/repos/example/example": `{"id":3,"full_name":"example/example","archived":true,` +
		`"permissions":{"admin":true,"push":true,"pull":true},"owner":{"id":7,"login":"example"}}`, "GET /api/v1/orgs/example": `{"id":7,"name":"example","username":"example"}`})
	node := `{"databaseId":3,"nameWithOwner":"example/r3","url":"https://forge.example/example/r3","isArchived":true,"viewerPermission":"ADMIN"}`
	f := newRepoListForge(map[string]repoListAnswer{repoListGitHubOwned: {body: githubOwnedPage(node)}})
	owned, err := repoListClient(t, "github", f, "").ListRepos(t.Context(), WithOwner("example"))
	if err != nil || len(owned.Items) != 1 {
		t.Fatalf("ListRepos(WithOwner) = (%+v, %v), want the row", owned, err)
	}
	answers := map[string]RepoAffordances{"github_document": owned.Items[0].Affordances}
	for name, read := range map[string]struct {
		client *Client
		ref    RepoRef
	}{"github": {github.client, githubTestRef()}, "gitea": {gitea.client, giteaTestRef()}} {
		repo, err := read.client.ReadRepo(t.Context(), ByRef(read.ref))
		if err != nil {
			t.Fatalf("ReadRepo on %s = %v", name, err)
		}
		answers[name] = repo.Affordances
	}
	for name, a := range answers {
		if s, ev := a.Support(CapCanPush); s != SupportNo || ev.Source != EvidenceResponseBody {
			t.Errorf("%s: an archived repository = CapCanPush (%v, %v %q), want (%v, %v)", name, s, ev.Source, ev.Detail, SupportNo, EvidenceResponseBody)
		}
	}
}
