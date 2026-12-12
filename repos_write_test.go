package forgeapi

import (
	"errors"
	"net/http"
	"slices"
	"testing"
)

// Expected values are each forge's repository writes at its pin: GitHub's
// "Update a repository" (description, visibility, default_branch, archived)
// and "Replace all repository topics" (names, an empty list clearing them)
// at API version 2026-03-10; GitLab v19.6.3-ee lib/api/projects.rb:780 (PUT
// with description, visibility, default_branch and topics,
// lib/api/helpers/projects_helpers.rb:12, :63, :71) and :831, :853 (archive
// and unarchive); Gitea v1.27.3 and Forgejo v17.0.3 modules/structs/repo.go
// EditRepoOption (description, private, default_branch, archived) and
// modules/structs/repo_topic.go RepoTopicOptions (topics).

const (
	githubRepoRecord = `{"id":3,"full_name":"example/example","description":"New.","visibility":"private","topics":["go"],"default_branch":"trunk"}`
	gitlabRepoRecord = `{"id":3,"path_with_namespace":"example/example","description":"New.","visibility":"private","topics":["go"],"default_branch":"trunk"}`
	giteaRepoRecord  = `{"id":3,"full_name":"example/example","description":"New.","private":true,"topics":["go"],"default_branch":"trunk","owner":{"id":7,"login":"example"}}`
)

// wholeEdit is an edit setting every field.
func wholeEdit() RepoEdit {
	return RepoEdit{Description: new("New."), Visibility: new(VisibilityPrivate), Topics: &[]string{"go"}, DefaultBranch: new("trunk")}
}

func TestGitHubEditRepoWritesTheTopicsThenTheRecord(t *testing.T) {
	const (
		topics = "PUT /api/v3/repos/example/example/topics"
		edit   = "PATCH /api/v3/repos/example/example"
	)
	h := githubNewHarness(t, map[string]string{topics: `{"names":["go"]}`, edit: githubRepoRecord})
	got, err := h.client.EditRepo(t.Context(), githubTestRef(), wholeEdit())
	if err != nil || got.Description != "New." || got.Visibility != VisibilityPrivate || !slices.Equal(got.Topics, []string{"go"}) || got.Affordances.DefaultBranch != "trunk" {
		t.Fatalf("EditRepo = (%+v, %v), want the record the edit answers", got, err)
	}
	var writes []string
	for _, sent := range h.instance.arrived() {
		if sent != "GET /api/v3/versions" {
			writes = append(writes, sent)
		}
	}
	if !slices.Equal(writes, []string{topics, edit}) {
		t.Errorf("EditRepo sent %v, want the topics, then the record", writes)
	}
	h.instance.mu.Lock()
	topicBody, editBody := h.instance.bodies[topics], h.instance.bodies[edit]
	h.instance.mu.Unlock()
	if topicBody != `{"names":["go"]}` {
		t.Errorf("EditRepo's topics = %s, want the names", topicBody)
	}
	if editBody != `{"description":"New.","default_branch":"trunk","visibility":"private"}` {
		t.Errorf("EditRepo's record = %s, want description, visibility and default_branch", editBody)
	}
}

func TestEditRepoOfOneRecordFieldSendsTheRecordAlone(t *testing.T) {
	const edit = "PATCH /api/v3/repos/example/example"
	for name, req := range map[string]RepoEdit{
		"description":    {Description: new("")},
		"visibility":     {Visibility: new(VisibilityPublic)},
		"default_branch": {DefaultBranch: new("trunk")},
	} {
		t.Run(name, func(t *testing.T) {
			h := githubNewHarness(t, map[string]string{edit: githubRepoRecord})
			if _, err := h.client.EditRepo(t.Context(), githubTestRef(), req); err != nil {
				t.Fatalf("EditRepo = %v", err)
			}
			var sent []string
			for _, s := range h.instance.arrived() {
				if s != "GET /api/v3/versions" {
					sent = append(sent, s)
				}
			}
			if !slices.Equal(sent, []string{edit}) {
				t.Errorf("EditRepo of the %s alone sent %v, want the record's write alone", name, sent)
			}
		})
	}
}

func TestEditRepoOfTheTopicsAloneReadsTheRepositoryAfter(t *testing.T) {
	const (
		githubTopics = "PUT /api/v3/repos/example/example/topics"
		githubRead   = "GET /api/v3/repos/example/example"
		giteaTopics  = "PUT /api/v1/repos/example/example/topics"
		giteaRead    = "GET /api/v1/repos/example/example"
	)
	var none []string
	clear := RepoEdit{Topics: &none}
	github := githubNewHarness(t, map[string]string{githubTopics: `{"names":[]}`, githubRead: githubRepoRecord})
	gitea := giteaNewHarness(t, map[string]string{giteaTopics: ``, giteaRead: giteaRepoRecord})
	for name, test := range map[string]struct {
		edit     func() (Repository, error)
		sent     func() []string
		body     func() string
		want     []string
		wantBody string
	}{
		"github": {
			edit: func() (Repository, error) { return github.client.EditRepo(t.Context(), githubTestRef(), clear) },
			sent: github.instance.arrived, want: []string{githubTopics, githubRead}, wantBody: `{"names":[]}`,
			body: func() string {
				github.instance.mu.Lock()
				defer github.instance.mu.Unlock()
				return github.instance.bodies[githubTopics]
			},
		},
		"gitea": {
			edit: func() (Repository, error) { return gitea.client.EditRepo(t.Context(), giteaTestRef(), clear) },
			sent: gitea.instance.arrived, want: []string{giteaTopics, giteaRead}, wantBody: `{"topics":[]}`,
			body: func() string {
				gitea.instance.mu.Lock()
				defer gitea.instance.mu.Unlock()
				return gitea.instance.bodies[giteaTopics]
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := test.edit()
			if err != nil || got.ForgeID != 3 {
				t.Fatalf("EditRepo = (%+v, %v), want the repository read after", got, err)
			}
			var sent []string
			for _, s := range test.sent() {
				if s == githubTopics || s == githubRead || s == giteaTopics || s == giteaRead {
					sent = append(sent, s)
				}
			}
			if !slices.Equal(sent, test.want) {
				t.Errorf("EditRepo sent %v, want %v", sent, test.want)
			}
			if body := test.body(); body != test.wantBody {
				t.Errorf("EditRepo's topics = %s, want %s, the empty list clearing them", body, test.wantBody)
			}
		})
	}
}

func TestGitLabEditRepoSendsOneProjectUpdate(t *testing.T) {
	const edit = "PUT /api/v4/projects/example%2Fexample"
	h := gitlabNewHarness(t, map[string]string{edit: gitlabRepoRecord})
	got, err := h.client.EditRepo(t.Context(), gitlabRepoRef("example/example"), wholeEdit())
	if err != nil || got.Description != "New." || got.Visibility != VisibilityPrivate || !slices.Equal(got.Topics, []string{"go"}) {
		t.Fatalf("EditRepo = (%+v, %v), want the project the update answers", got, err)
	}
	if s, ev := got.Affordances.Support(CapCanPush); s != SupportUnknown || ev.Source != EvidenceDefault {
		t.Errorf("EditRepo = CapCanPush (%v, %v), want unknown: the update answers a Project entity, which carries no access", s, ev.Source)
	}
	h.instance.mu.Lock()
	body := h.instance.bodies[edit]
	h.instance.mu.Unlock()
	if body != `{"description":"New.","topics":["go"],"default_branch":"trunk","visibility":"private"}` {
		t.Errorf("EditRepo sent %s, want description, visibility, topics and default_branch", body)
	}
	if sent := h.instance.arrived(); !slices.Equal(sent, []string{edit}) {
		t.Errorf("EditRepo sent %v, want the one update", sent)
	}
	clearing := gitlabNewHarness(t, map[string]string{edit: gitlabRepoRecord})
	if _, err := clearing.client.EditRepo(t.Context(), gitlabRepoRef("example/example"), RepoEdit{Topics: &[]string{}}); err != nil {
		t.Fatalf("EditRepo clearing the topics = %v", err)
	}
	clearing.instance.mu.Lock()
	body = clearing.instance.bodies[edit]
	clearing.instance.mu.Unlock()
	if body != `{"topics":[]}` {
		t.Errorf("EditRepo clearing the topics sent %s, want the empty list", body)
	}
}

func TestGiteaEditRepoSendsPrivateForTheVisibility(t *testing.T) {
	const (
		topics = "PUT /api/v1/repos/example/example/topics"
		edit   = "PATCH /api/v1/repos/example/example"
	)
	for name, test := range map[string]struct {
		visibility Visibility
		want       string
	}{
		"private": {VisibilityPrivate, `{"description":"New.","private":true,"default_branch":"trunk"}`},
		"public":  {VisibilityPublic, `{"description":"New.","private":false,"default_branch":"trunk"}`},
	} {
		t.Run(name, func(t *testing.T) {
			h := giteaNewHarness(t, map[string]string{topics: ``, edit: giteaRepoRecord})
			req := wholeEdit()
			req.Visibility = new(test.visibility)
			got, err := h.client.EditRepo(t.Context(), giteaTestRef(), req)
			if err != nil || got.Description != "New." || !slices.Equal(got.Topics, []string{"go"}) {
				t.Fatalf("EditRepo = (%+v, %v), want the repository the edit answers", got, err)
			}
			h.instance.mu.Lock()
			topicBody, editBody := h.instance.bodies[topics], h.instance.bodies[edit]
			h.instance.mu.Unlock()
			if topicBody != `{"topics":["go"]}` || editBody != test.want {
				t.Errorf("EditRepo sent topics %s and record %s, want %s", topicBody, editBody, test.want)
			}
			if sent := h.instance.arrived(); slices.Contains(sent, "GET /api/v1/orgs/example") {
				t.Errorf("EditRepo sent %v, want no owner read after the write", sent)
			}
		})
	}
}

func TestArchiveRepoSendsEachForgesArchive(t *testing.T) {
	const (
		githubEdit = "PATCH /api/v3/repos/example/example"
		giteaEdit  = "PATCH /api/v1/repos/example/example"
	)
	for _, archived := range []bool{true, false} {
		flag := `{"archived":false}`
		gitlabRoute := "POST /api/v4/projects/example%2Fexample/unarchive"
		if archived {
			flag, gitlabRoute = `{"archived":true}`, "POST /api/v4/projects/example%2Fexample/archive"
		}
		github := githubNewHarness(t, map[string]string{githubEdit: githubRepoRecord})
		gitlab := gitlabNewHarness(t, map[string]string{gitlabRoute: gitlabRepoRecord})
		gitlab.instance.status(gitlabRoute, http.StatusCreated)
		gitea := giteaNewHarness(t, map[string]string{giteaEdit: giteaRepoRecord})
		call := func(c *Client, ref RepoRef) error {
			var err error
			if archived {
				_, err = c.ArchiveRepo(t.Context(), ref)
			} else {
				_, err = c.UnarchiveRepo(t.Context(), ref)
			}
			return err
		}
		for name, err := range map[string]error{
			"github": call(github.client, githubTestRef()),
			"gitlab": call(gitlab.client, gitlabRepoRef("example/example")),
			"gitea":  call(gitea.client, giteaTestRef()),
		} {
			if err != nil {
				t.Errorf("archived=%v on %s = %v, want nil", archived, name, err)
			}
		}
		github.instance.mu.Lock()
		githubBody := github.instance.bodies[githubEdit]
		github.instance.mu.Unlock()
		gitea.instance.mu.Lock()
		giteaBody := gitea.instance.bodies[giteaEdit]
		gitea.instance.mu.Unlock()
		if githubBody != flag || giteaBody != flag {
			t.Errorf("archived=%v sent GitHub %s and Gitea %s, want %s", archived, githubBody, giteaBody, flag)
		}
		if sent := gitlab.instance.arrived(); !slices.Equal(sent, []string{gitlabRoute}) {
			t.Errorf("archived=%v on GitLab sent %v, want %s", archived, sent, gitlabRoute)
		}
	}
}

func TestAnArchivedGitHubRepositorysEditIsRefusedRepoArchived(t *testing.T) {
	const edit = "PATCH /api/v3/repos/example/example"
	h := githubNewHarness(t, map[string]string{edit: githubArchivedRefusal})
	h.instance.status(edit, http.StatusForbidden)
	_, err := h.client.EditRepo(t.Context(), githubTestRef(), RepoEdit{Description: new("New.")})
	if fe, ok := errors.AsType[*Error](err); !ok || fe.Code != CodeRepoArchived {
		t.Errorf("EditRepo of an archived repository = %v, want %s", err, CodeRepoArchived)
	}
}

func TestARepoEditNoForgeTakesIsRefusedBeforeAnyRequest(t *testing.T) {
	readOnly := githubNewHarness(t, nil, WithMutations(false))
	github := githubNewHarness(t, nil)
	gitea := giteaNewHarness(t, nil)
	for name, call := range map[string]func() error{
		"read_only": func() error {
			_, err := readOnly.client.EditRepo(t.Context(), githubTestRef(), wholeEdit())
			return err
		},
		"changes_nothing": func() error { _, err := github.client.EditRepo(t.Context(), githubTestRef(), RepoEdit{}); return err },
		"unknown_visibility": func() error {
			_, err := github.client.EditRepo(t.Context(), githubTestRef(), RepoEdit{Visibility: new(VisibilityUnknown)})
			return err
		},
		"empty_default_branch": func() error {
			_, err := github.client.EditRepo(t.Context(), githubTestRef(), RepoEdit{DefaultBranch: new(" ")})
			return err
		},
		"internal_on_gitea": func() error {
			_, err := gitea.client.EditRepo(t.Context(), giteaTestRef(), RepoEdit{Visibility: new(VisibilityInternal)})
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			want := CodeRequestInvalid
			if name == "read_only" {
				want = CodeMutationsDisabled
			}
			if fe, ok := errors.AsType[*Error](call()); !ok || fe.Code != want {
				t.Errorf("%s answered %v, want %s", name, fe, want)
			}
		})
	}
	if sent := gitea.instance.arrived(); len(sent) != 0 {
		t.Errorf("a refused repository edit sent %v, want nothing", sent)
	}
	for _, sent := range append(readOnly.instance.arrived(), github.instance.arrived()...) {
		if sent != "GET /api/v3/versions" {
			t.Errorf("a refused repository edit sent %s, want no write", sent)
		}
	}
}
