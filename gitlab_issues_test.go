package forgeapi

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"
)

// The expected values in this file are GitLab's at v19.6.3-ee: the issue
// example of doc/api/issues.md ("Single project issue"), the entities of
// lib/api/entities/issue.rb and issue_basic.rb, the list's parameters in
// lib/api/issues.rb:100-135 and the base types of
// app/models/work_items/types_framework/provider.rb:17-29.

const (
	gitlabIssuesRoute = "GET /api/v4/projects/example%2Fexample/issues"
	gitlabIssueRoute  = "GET /api/v4/projects/example%2Fexample/issues/23"
)

func gitlabTestRepo() RepoRef { return gitlabRepoRef("example/example") }

func TestGitLabReadIssueAnswersEveryFieldTheRecordSends(t *testing.T) {
	h := gitlabNewHarness(t, nil)
	h.instance.mu.Lock()
	h.instance.routes[gitlabIssueRoute] = `{"id":41,"iid":23,"project_id":4,"title":"Ut commodi ullam eos dolores perferendis nihil sunt.",
"description":"Omnis vero earum sunt corporis dolor et placeat.","state":"closed","created_at":"2016-01-04T15:31:46.176Z",
"updated_at":"2016-01-04T15:31:46.176Z","closed_at":"2016-01-05T15:31:46.176Z","labels":["foo","bar"],
"author":{"id":1,"username":"john_smith","name":"John Smith"},"user_notes_count":1,"due_date":"2016-07-22",
"discussion_locked":true,"issue_type":"incident","web_url":"http://gitlab.example.com/my-group/my-project/issues/23",
"moved_to_id":42,"_links":{"closed_as_duplicate_of":"` + h.instance.server.URL + `/api/v4/projects/1/issues/75"}}`
	h.instance.mu.Unlock()
	got, err := h.client.ReadIssue(t.Context(), gitlabTestRepo(), IssueRef{Number: 23})
	if err != nil {
		t.Fatalf("ReadIssue = %v, want the issue", err)
	}
	want := Issue{
		Ref: IssueRef{Number: 23}, Repo: gitlabTestRepo(), ForgeID: 41, Title: "Ut commodi ullam eos dolores perferendis nihil sunt.",
		Body: "Omnis vero earum sunt corporis dolor et placeat.", Author: "john_smith",
		WebURL: "http://gitlab.example.com/my-group/my-project/issues/23", Labels: []Label{{Name: "foo", OpenIssues: CountUnknown, ClosedIssues: CountUnknown, OpenPullRequests: CountUnknown}, {Name: "bar", OpenIssues: CountUnknown, ClosedIssues: CountUnknown, OpenPullRequests: CountUnknown}},
		Comments: 1, CreatedAt: time.Date(2016, 1, 4, 15, 31, 46, 176e6, time.UTC), UpdatedAt: time.Date(2016, 1, 4, 15, 31, 46, 176e6, time.UTC),
		ClosedAt: time.Date(2016, 1, 5, 15, 31, 46, 176e6, time.UTC), DueDate: time.Date(2016, 7, 22, 0, 0, 0, 0, time.UTC),
		State: IssueStateClosed, DuplicateOf: IssueLink{RepoForgeID: 1, Ref: IssueRef{Number: 75}}, MovedTo: 42,
		Type: IssueTypeIncident, Locked: true,
	}
	if got.Ref != want.Ref || got.Repo != want.Repo || got.ForgeID != want.ForgeID || got.Title != want.Title ||
		got.Body != want.Body || got.Author != want.Author || got.AuthorKind != AccountKindUnknown || got.WebURL != want.WebURL ||
		!slices.Equal(got.Labels, want.Labels) || got.Comments != want.Comments || !got.CreatedAt.Equal(want.CreatedAt) ||
		!got.UpdatedAt.Equal(want.UpdatedAt) || !got.ClosedAt.Equal(want.ClosedAt) || !got.DueDate.Equal(want.DueDate) ||
		got.State != want.State || got.DuplicateOf != want.DuplicateOf || got.MovedTo != want.MovedTo || got.Type != want.Type ||
		got.Locked != want.Locked {
		t.Errorf("ReadIssue = %+v, want %+v", got, want)
	}
}

func TestGitLabMapsEveryIssueType(t *testing.T) {
	for raw, want := range map[string]IssueType{
		"issue": IssueTypeIssue, "incident": IssueTypeIncident, "test_case": IssueTypeTestCase,
		"requirement": IssueTypeRequirement, "task": IssueTypeTask, "ticket": IssueTypeTicket,
	} {
		t.Run(raw, func(t *testing.T) {
			h := gitlabNewHarness(t, map[string]string{gitlabIssueRoute: `{"id":41,"iid":23,"state":"opened","issue_type":"` + raw + `"}`})
			got, err := h.client.ReadIssue(t.Context(), gitlabTestRepo(), IssueRef{Number: 23})
			if err != nil {
				t.Fatalf("ReadIssue = %v, want the issue", err)
			}
			if got.Type != want || got.State != IssueStateOpen {
				t.Errorf("ReadIssue of issue_type %q = %v %v, want %v open", raw, got.Type, got.State, want)
			}
		})
	}
}

func TestGitLabAnUnknownIssueTypeIsCountedAndReadUnknown(t *testing.T) {
	h := gitlabNewHarness(t, map[string]string{gitlabIssueRoute: `{"id":41,"iid":23,"state":"opened","issue_type":"objective"}`})
	got, err := h.client.ReadIssue(t.Context(), gitlabTestRepo(), IssueRef{Number: 23})
	if err != nil {
		t.Fatalf("ReadIssue = %v, want the issue", err)
	}
	if got.Type != IssueTypeUnknown {
		t.Errorf("ReadIssue of issue_type objective = %v, want IssueTypeUnknown: it is no base type an issue takes", got.Type)
	}
	if n := h.spy.fired["UnknownEnumValue:issue type (rest)"]; n != 1 {
		t.Errorf("the unknown-value counter fired %d time(s), want 1", n)
	}
}

func TestGitLabListIssuesSendsItsFilters(t *testing.T) {
	rows := `[{"id":41,"iid":23,"state":"opened","labels":[{"name":"bug","color":"#D9534F","description":"Bug reported by user"}]}]`
	for _, test := range []struct {
		name        string
		opts        []ListOption
		state, lbls string
	}{
		{name: "no_option", state: "opened"},
		{name: "closed", opts: []ListOption{WithState(ListStateClosed)}, state: "closed"},
		{name: "all", opts: []ListOption{WithState(ListStateAll)}, state: "all"},
		{name: "labels", opts: []ListOption{WithLabels("bug", "ui")}, state: "opened", lbls: "bug,ui"},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := gitlabNewHarness(t, map[string]string{gitlabIssuesRoute: rows})
			page, err := h.client.ListIssues(t.Context(), gitlabTestRepo(), test.opts...)
			if err != nil {
				t.Fatalf("ListIssues = %v, want the page", err)
			}
			if len(page.Items) != 1 || !slices.Equal(page.Items[0].Labels, []Label{{Name: "bug", Color: "#d9534f", Description: "Bug reported by user", OpenIssues: CountUnknown, ClosedIssues: CountUnknown, OpenPullRequests: CountUnknown}}) {
				t.Errorf("ListIssues = %+v, want the one issue with its label", page.Items)
			}
			q := h.instance.queries[gitlabIssuesRoute]
			if q.Get("state") != test.state || q.Get("labels") != test.lbls || q.Get("with_labels_details") != "true" || q.Has("issue_type") {
				t.Errorf("ListIssues sent %v, want state=%q labels=%q with_labels_details=true and no issue_type", q, test.state, test.lbls)
			}
		})
	}
}

// GitLab answers a GET under a moved project's path with a 301 to the route
// by its id (lib/api/helpers.rb:200-204).
func TestGitLabListIssuesOnAMovedProjectNamesItsNewHome(t *testing.T) {
	in := gitlabNewInstance()
	in.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		in.mu.Lock()
		in.requests = append(in.requests, r.Method+" "+r.URL.EscapedPath())
		in.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.EscapedPath() {
		case "/api/v4/projects/example%2Fexample/issues":
			http.Redirect(w, r, "/api/v4/projects/9/issues?"+r.URL.RawQuery, http.StatusMovedPermanently)
		case "/api/v4/projects/example%2Fexample/issues/23":
			http.Redirect(w, r, "/api/v4/projects/9/issues/23", http.StatusMovedPermanently)
		case "/api/v4/projects/9/issues":
			w.Header().Set("X-Next-Page", "")
			_, _ = w.Write([]byte(`[{"id":41,"iid":23,"state":"opened"}]`))
		case "/api/v4/projects/9/issues/23":
			_, _ = w.Write([]byte(`{"id":41,"iid":23,"state":"opened"}`))
		case "/api/v4/projects/9":
			_, _ = w.Write([]byte(`{"id":9,"path_with_namespace":"example/renamed","namespace":{"id":7,"kind":"group","full_path":"example"}}`))
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	t.Cleanup(in.server.Close)
	h := gitlabNewHarnessOver(t, in)
	page, err := h.client.ListIssues(t.Context(), gitlabTestRepo())
	if err != nil {
		t.Fatalf("ListIssues on a moved project = %v, want its new home's rows", err)
	}
	if page.Moved == nil || page.Moved.ForgeID != 9 || page.Moved.To == nil || page.Moved.To.Ref.Selector != "example/renamed" {
		t.Fatalf("ListIssues on a moved project = moved %+v, want example/renamed", page.Moved)
	}
	if len(page.Items) != 1 || page.Items[0].Repo.Selector != "example/renamed" {
		t.Errorf("ListIssues on a moved project = %+v, want one row of example/renamed", page.Items)
	}
	_, err = h.client.ReadIssue(t.Context(), gitlabTestRepo(), IssueRef{Number: 23})
	var fe *Error
	if !gitlabAsError(err, &fe) || fe.Code != CodeRepoRefStale || fe.Moved == nil || fe.Moved.ForgeID != 9 {
		t.Errorf("ReadIssue on a moved project = %v, want %s naming project 9", err, CodeRepoRefStale)
	}
}
