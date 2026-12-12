package forgeapi

import (
	"net/http"
	"strconv"
	"strings"
	"testing"
)

// The expected values in this file are each forge's label routes at its
// pin: GitHub's "Labels" REST routes at API version 2026-03-10 (per_page max
// 100; add, remove by name, a bare hex colour) and GraphQL Label; GitLab's at
// v19.6.3-ee (lib/api/labels.rb:33 with_counts, :136 by name or id;
// lib/api/entities/label.rb:6-18; lib/api/issues.rb:127 add_labels creating
// a missing label); Gitea v1.27.3's routers/api/v1/repo/issue_label.go
// DeleteIssueLabel by id, Forgejo v17.0.3's by name.

func TestGitHubAddLabelsWritesOnlyNamesTheRepositoryDefines(t *testing.T) {
	const (
		labels = "GET /api/v3/repos/example/example/labels"
		write  = "POST /api/v3/repos/example/example/issues/3/labels"
	)
	full := make([]string, githubLabelPageMax)
	for i := range full {
		full[i] = `{"name":"l` + strconv.Itoa(i) + `"}`
	}
	for _, test := range []struct {
		name, page, code string
	}{
		{name: "defined", page: `[{"name":"bug"}]`},
		{name: "the_whole_list_lacks_it", page: `[{"name":"other"}]`, code: CodeValidation},
		{name: "a_full_page_lacks_it", page: "[" + strings.Join(full, ",") + "]", code: CodeLabelPageTruncated},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := githubNewHarness(t, map[string]string{labels: test.page, write: `[]`})
			err := h.client.AddLabels(t.Context(), githubTestRef(), LabelTarget{PR: PRRef{Number: 3}}, []string{"bug"})
			wrote := false
			for _, sent := range h.instance.arrived() {
				wrote = wrote || sent == write
			}
			var fe *Error
			switch {
			case test.code == "" && (err != nil || !wrote):
				t.Errorf("AddLabels of a defined name = %v, wrote %t, want the item route written", err, wrote)
			case test.code != "" && (!githubAsError(err, &fe) || fe.Code != test.code || wrote):
				t.Errorf("AddLabels of an undefined name = %v, wrote %t, want %s with nothing written", err, wrote, test.code)
			}
			if q := h.instance.queries[labels]; q.Get("per_page") != "100" {
				t.Errorf("the label read sent %v, want per_page=100", q)
			}
		})
	}
}

func TestGitHubRemoveLabelsReadsTheItemOnceAtTheFirst404(t *testing.T) {
	const (
		first  = "DELETE /api/v3/repos/example/example/issues/1/labels/type%2Fbug"
		second = "DELETE /api/v3/repos/example/example/issues/1/labels/gone"
		item   = "GET /api/v3/repos/example/example/issues/1"
	)
	h := githubNewHarness(t, map[string]string{first: `{"message":"Label does not exist"}`, second: `{"message":"Label does not exist"}`, item: githubIssueRecord})
	h.instance.status(first, 404)
	h.instance.status(second, 404)
	if err := h.client.RemoveLabels(t.Context(), githubTestRef(), LabelTarget{Issue: IssueRef{Number: 1}}, []string{"type/bug", "gone", "gone"}); err != nil {
		t.Fatalf("RemoveLabels of names the item lacks = %v, want nil", err)
	}
	reads, deletes := 0, 0
	for _, sent := range h.instance.arrived() {
		switch sent {
		case item:
			reads++
		case first, second:
			deletes++
		}
	}
	if reads != 1 || deletes != 2 {
		t.Errorf("RemoveLabels sent %v, want two removals, the slash escaped and the repeat sent once, and one item read", h.instance.arrived())
	}
}

// GitHub answers an issue's label routes 410 Gone where the repository has
// its issues turned off ("Add labels to an issue" and "Remove a label from an
// issue" list it among their answers).
func TestGitHubAnIssueLabelRouteAnswering410IsUnsupported(t *testing.T) {
	const (
		labels = "GET /api/v3/repos/example/example/labels"
		add    = "POST /api/v3/repos/example/example/issues/1/labels"
		remove = "DELETE /api/v3/repos/example/example/issues/1/labels/bug"
	)
	gone := `{"message":"Issues are disabled for this repo"}`
	target := LabelTarget{Issue: IssueRef{Number: 1}}
	for name, write := range map[string]struct {
		route string
		call  func(h *githubHarness) error
	}{
		"add": {route: add, call: func(h *githubHarness) error {
			return h.client.AddLabels(t.Context(), githubTestRef(), target, []string{"bug"})
		}},
		"remove": {route: remove, call: func(h *githubHarness) error {
			return h.client.RemoveLabels(t.Context(), githubTestRef(), target, []string{"bug"})
		}},
	} {
		t.Run(name, func(t *testing.T) {
			h := githubNewHarness(t, map[string]string{labels: `[{"name":"bug"}]`, write.route: gone})
			h.instance.status(write.route, http.StatusGone)
			var fe *Error
			if err := write.call(h); !githubAsError(err, &fe) || fe.Code != CodeCapabilityUnsupported || fe.Kind != KindUnsupported {
				t.Errorf("the label %s answered 410 = %v, want %s at %v", name, err, CodeCapabilityUnsupported, KindUnsupported)
			}
		})
	}
}

func TestGitHubListLabelsReadsEachLabelsTimesAndNamesAMove(t *testing.T) {
	answer := func(owner string) string {
		return `{"data":{"rateLimit":{"cost":1},"repository":{"databaseId":7,"nameWithOwner":"` + owner + `","labels":{"totalCount":1,` +
			`"pageInfo":{"hasNextPage":false},"nodes":[{"name":"bug","color":"D73A4A","isDefault":true,"createdAt":"2026-01-01T00:00:00Z","updatedAt":"2026-01-02T00:00:00Z"}]}}}}`
	}
	h := githubNewHarness(t, map[string]string{githubGraphQLRoute: answer("Example/Example")})
	page, err := h.client.ListLabels(t.Context(), githubTestRef())
	if err != nil || len(page.Items) != 1 || page.Moved != nil {
		t.Fatalf("ListLabels = (%+v, %v), want one label and no move, the name compared ignoring case", page, err)
	}
	if l := page.Items[0]; l.Color != "#d73a4a" || !l.IsDefault || l.CreatedAt.IsZero() || l.UpdatedAt.IsZero() || l.OpenIssues != CountUnknown {
		t.Errorf("ListLabels row = %+v, want the colour normalized, the default mark, both times and no count", l)
	}
	if vars := githubSearchSent(t, h); vars["owner"] != "example" || vars["name"] != "example" {
		t.Errorf("ListLabels sent %v, want owner and name", vars)
	}
	h = githubNewHarness(t, map[string]string{
		githubGraphQLRoute:           answer("example/renamed"),
		"GET /api/v3/repositories/7": `{"id":7,"full_name":"example/renamed","owner":{"login":"example","id":1,"type":"User"},"visibility":"public"}`,
	})
	page, err = h.client.ListLabels(t.Context(), githubTestRef())
	if err != nil || page.Moved == nil || page.Moved.ForgeID != 7 {
		t.Errorf("ListLabels of a renamed repository = (%+v, %v), want its move by forge id", page, err)
	}
}

func TestGitLabLabelChangesSendTheItemUpdate(t *testing.T) {
	const (
		labels = "GET /api/v4/projects/group%2Fproject/labels"
		mr     = "PUT /api/v4/projects/group%2Fproject/merge_requests/5"
		issue  = "PUT /api/v4/projects/group%2Fproject/issues/5"
	)
	repo := gitlabRepoRef("group/project")
	h := gitlabNewHarness(t, map[string]string{labels: `[{"name":"bug"}]`, mr: `{}`, issue: `{}`})
	if err := h.client.AddLabels(t.Context(), repo, LabelTarget{PR: PRRef{Number: 5}}, []string{"bug"}); err != nil {
		t.Fatalf("AddLabels = %v, want nil", err)
	}
	if err := h.client.RemoveLabels(t.Context(), repo, LabelTarget{Issue: IssueRef{Number: 5}}, []string{"bug", "bug"}); err != nil {
		t.Fatalf("RemoveLabels = %v, want nil", err)
	}
	h.instance.mu.Lock()
	added, removedBody := sentJSON(t, h.instance.bodies[mr]), sentJSON(t, h.instance.bodies[issue])
	h.instance.mu.Unlock()
	if got, _ := added["add_labels"].([]any); len(got) != 1 || got[0] != "bug" {
		t.Errorf("AddLabels sent %v to the merge request, want add_labels [bug]", added)
	}
	if got, _ := removedBody["remove_labels"].([]any); len(got) != 1 || got[0] != "bug" {
		t.Errorf("RemoveLabels sent %v to the issue, want remove_labels [bug] once", removedBody)
	}
	if got := h.instance.arrived(); len(got) != 3 {
		t.Errorf("the two changes sent %v, want the label read, the add and the removal", got)
	}
}

func TestGitLabListLabelsReadsTheCounts(t *testing.T) {
	const route = "GET /api/v4/projects/group%2Fproject/labels"
	h := gitlabNewHarness(t, map[string]string{route: `[{"id":1,"name":"bug","color":"#d9534f","text_color":"#FFFFFF","open_issues_count":1,"closed_issues_count":0,"open_merge_requests_count":2,"archived":true}]`})
	page, err := h.client.ListLabels(t.Context(), gitlabRepoRef("group/project"))
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("ListLabels = (%+v, %v), want one label", page, err)
	}
	if l := page.Items[0]; l.TextColor != "#ffffff" || l.OpenIssues != 1 || l.ClosedIssues != 0 || l.OpenPullRequests != 2 || !l.Archived {
		t.Errorf("ListLabels row = %+v, want its text colour, counts and archived mark", l)
	}
	if q := h.instance.queries[route]; q.Get("with_counts") != "true" {
		t.Errorf("ListLabels sent %v, want with_counts=true", q)
	}
}

func TestGiteaRemoveLabelsRemovesByIDOnGiteaAndByNameOnForgejo(t *testing.T) {
	const carried = "GET /api/v1/repos/example/example/issues/7/labels"
	for _, test := range []struct {
		name    string
		forgejo bool
		want    []string
	}{
		{name: "gitea", want: []string{"DELETE /api/v1/repos/example/example/issues/7/labels/5", "DELETE /api/v1/repos/example/example/issues/7/labels/9"}},
		{name: "forgejo", forgejo: true, want: []string{"DELETE /api/v1/repos/example/example/issues/7/labels/bug"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			routes := map[string]string{carried: `[{"id":5,"name":"bug"},{"id":9,"name":"bug"},{"id":6,"name":"other"}]`}
			for _, r := range test.want {
				routes[r] = ""
			}
			h := giteaNewHarness(t, routes)
			h.driver.forgejo = test.forgejo
			if err := h.client.RemoveLabels(t.Context(), giteaTestRef(), LabelTarget{Issue: IssueRef{Number: 7}}, []string{"bug", "absent"}); err != nil {
				t.Fatalf("RemoveLabels = %v, want nil", err)
			}
			got := h.instance.arrived()
			if len(got) != len(test.want)+1 || got[0] != carried {
				t.Fatalf("RemoveLabels sent %v, want the carried read then %v", got, test.want)
			}
			for i, want := range test.want {
				if got[i+1] != want {
					t.Errorf("removal %d = %s, want %s", i, got[i+1], want)
				}
			}
		})
	}
}

func TestGiteaEditLabelAddressesTheLabelByTheIDItsNameReads(t *testing.T) {
	const edit = "PATCH /api/v1/repos/example/example/labels/31"
	h := giteaNewHarness(t, map[string]string{giteaLabelsRoute: `[{"id":31,"name":"bug"}]`, edit: `{"id":31,"name":"defect","color":"ededed","exclusive":true}`})
	got, err := h.client.EditLabel(t.Context(), giteaTestRef(), "bug", LabelEdit{Name: new("defect"), Exclusive: new(true)})
	if err != nil || got.Name != "defect" || !got.Exclusive || got.Color != "#ededed" {
		t.Fatalf("EditLabel = (%+v, %v), want the renamed exclusive label", got, err)
	}
	h.instance.mu.Lock()
	sent := sentJSON(t, h.instance.bodies[edit])
	h.instance.mu.Unlock()
	if sent["name"] != "defect" || sent["exclusive"] != true || len(sent) != 2 {
		t.Errorf("EditLabel sent %v, want name and exclusive alone", sent)
	}
}

func TestALabelWriteItsForgeCannotSendIsRefusedBeforeAnyRequest(t *testing.T) {
	github := githubNewHarness(t, nil)
	gitlab := gitlabNewHarness(t, nil)
	for name, call := range map[string]func() error{
		"github_exclusive": func() error {
			_, err := github.client.CreateLabel(t.Context(), githubTestRef(), NewLabel{Name: "a", Color: "#ededed", Exclusive: true})
			return err
		},
		"github_archived": func() error {
			_, err := github.client.EditLabel(t.Context(), githubTestRef(), "a", LabelEdit{Archived: new(true)})
			return err
		},
		"bare_colour": func() error {
			_, err := github.client.CreateLabel(t.Context(), githubTestRef(), NewLabel{Name: "a", Color: "ededed"})
			return err
		},
		"edit_changing_nothing": func() error {
			_, err := github.client.EditLabel(t.Context(), githubTestRef(), "a", LabelEdit{})
			return err
		},
		"gitlab_exclusive": func() error {
			_, err := gitlab.client.EditLabel(t.Context(), gitlabRepoRef("group/project"), "a", LabelEdit{Exclusive: new(false)})
			return err
		},
		"a_name_with_a_comma": func() error {
			return gitlab.client.AddLabels(t.Context(), gitlabRepoRef("group/project"), LabelTarget{Issue: IssueRef{Number: 1}}, []string{"a,b"})
		},
		"a_target_naming_both": func() error {
			return github.client.RemoveLabels(t.Context(), githubTestRef(), LabelTarget{Issue: IssueRef{Number: 1}, PR: PRRef{Number: 2}}, []string{"a"})
		},
	} {
		t.Run(name, func(t *testing.T) {
			var fe *Error
			if err := call(); !githubAsError(err, &fe) || (fe.Code != CodeRequestInvalid && fe.Code != CodeRepoRefInvalid) {
				t.Errorf("the write = %v, want it refused before any request", err)
			}
		})
	}
	if sent := append(github.instance.arrived(), gitlab.instance.arrived()...); len(sent) != 0 {
		t.Errorf("the refused writes sent %v, want nothing", sent)
	}
}
