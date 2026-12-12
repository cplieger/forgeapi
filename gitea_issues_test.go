package forgeapi

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"
)

// The expected values in this file are the Gitea family's: the Issue,
// Label and User structs of modules/structs at Gitea v1.27.3 and v28.4.0
// (user_type.go:13-17) and Forgejo v17.0.3, Forgejo's is_bot on its
// development branch (modules/structs/user.go:51 at fd3f0d9b), and the
// issue list's parameters (routers/api/v1/repo/issue.go:271-291 on Gitea).

const (
	giteaIssuesRoute = "GET /api/v1/repos/example/example/issues"
	giteaIssueRoute  = "GET /api/v1/repos/example/example/issues/7"
)

func TestGiteaReadIssueAnswersEveryFieldTheRecordSends(t *testing.T) {
	h := giteaNewHarness(t, map[string]string{giteaIssueRoute: `{"id":70,"html_url":"https://forge.example/example/example/issues/7",
"number":7,"user":{"id":1,"login":"alice","type":"User"},"title":"t","body":"b",
"labels":[{"id":5,"name":"kind/bug","color":"ee0701","description":"d","exclusive":true}],"state":"closed","is_locked":true,
"comments":4,"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-02T00:00:00Z","closed_at":"2026-01-03T00:00:00Z",
"due_date":"2026-01-20T23:59:59Z","pull_request":null}`})
	got, err := h.client.ReadIssue(t.Context(), giteaTestRef(), IssueRef{Number: 7})
	if err != nil {
		t.Fatalf("ReadIssue = %v, want the issue", err)
	}
	if got.Ref.Number != 7 || got.ForgeID != 70 || got.Author != "alice" || got.AuthorKind != AccountKindUser ||
		!slices.Equal(got.Labels, []Label{{Name: "kind/bug", Color: "#ee0701", Description: "d", Exclusive: true, OpenIssues: CountUnknown, ClosedIssues: CountUnknown, OpenPullRequests: CountUnknown}}) || got.State != IssueStateClosed ||
		!got.Locked || got.Comments != 4 || !got.ClosedAt.Equal(time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC)) ||
		!got.DueDate.Equal(time.Date(2026, 1, 20, 23, 59, 59, 0, time.UTC)) {
		t.Errorf("ReadIssue = %+v, want the record's every field", got)
	}
}

func TestGiteaFamilyReadsTheAuthorKindEachProductSends(t *testing.T) {
	for _, test := range []struct {
		name, user string
		want       AccountKind
	}{
		{name: "gitea_28_user", user: `{"login":"a","type":"User"}`, want: AccountKindUser},
		{name: "gitea_28_organization", user: `{"login":"a","type":"Organization"}`, want: AccountKindOrganization},
		{name: "gitea_28_bot", user: `{"login":"a","type":"Bot"}`, want: AccountKindBot},
		{name: "forgejo_bot_mark", user: `{"login":"a","is_bot":true}`, want: AccountKindBot},
		{name: "forgejo_person_mark", user: `{"login":"a","is_bot":false}`, want: AccountKindUser},
		{name: "no_mark", user: `{"login":"a"}`, want: AccountKindUnknown},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := giteaNewHarness(t, map[string]string{giteaIssueRoute: `{"id":70,"number":7,"state":"open","user":` + test.user + `}`})
			got, err := h.client.ReadIssue(t.Context(), giteaTestRef(), IssueRef{Number: 7})
			if err != nil {
				t.Fatalf("ReadIssue = %v, want the issue", err)
			}
			if got.AuthorKind != test.want {
				t.Errorf("ReadIssue author %s = %v, want %v", test.user, got.AuthorKind, test.want)
			}
		})
	}
}

func TestGiteaReadIssueOfAPullRequestsNumberIsNotFound(t *testing.T) {
	h := giteaNewHarness(t, map[string]string{giteaIssueRoute: `{"id":70,"number":7,"state":"open","pull_request":{"merged":false}}`})
	_, err := h.client.ReadIssue(t.Context(), giteaTestRef(), IssueRef{Number: 7})
	var fe *Error
	if !giteaAsError(err, &fe) || fe.Kind != KindNotFound || fe.Code != "" {
		t.Fatalf("ReadIssue of a pull request's number = %v, want KindNotFound with no code", err)
	}
}

func TestGiteaListIssuesSendsItsFiltersAndDropsPullRequests(t *testing.T) {
	rows := `[{"id":70,"number":7,"state":"open"},{"id":71,"number":8,"state":"open","pull_request":{"merged":false}}]`
	for _, test := range []struct {
		name        string
		opts        []ListOption
		state, lbls string
	}{
		{name: "no_option", state: "open"},
		{name: "closed", opts: []ListOption{WithState(ListStateClosed)}, state: "closed"},
		{name: "all", opts: []ListOption{WithState(ListStateAll)}, state: "all"},
		{name: "labels", opts: []ListOption{WithLabels("bug", "ui")}, state: "open", lbls: "bug,ui"},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := giteaNewHarness(t, map[string]string{giteaIssuesRoute: rows})
			page, err := h.client.ListIssues(t.Context(), giteaTestRef(), test.opts...)
			if err != nil {
				t.Fatalf("ListIssues = %v, want the page", err)
			}
			if len(page.Items) != 1 || page.Items[0].Ref.Number != 7 || !page.Indexed {
				t.Errorf("ListIssues = %+v, want issue #7 alone on an Indexed page: the route reads the issue indexer", page)
			}
			q := h.instance.queries[giteaIssuesRoute]
			if q.Get("state") != test.state || q.Get("labels") != test.lbls || q.Get("type") != "issues" {
				t.Errorf("ListIssues sent %v, want state=%q labels=%q type=issues", q, test.state, test.lbls)
			}
		})
	}
}

// Both products answer a moved repository's old path with a 301 to its new
// path (routers/api/v1/api.go's repoAssignment redirect).
func TestGiteaListIssuesOnAMovedRepositoryNamesItsNewHome(t *testing.T) {
	in := giteaNewInstance()
	in.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		in.mu.Lock()
		in.requests = append(in.requests, r.Method+" "+r.URL.EscapedPath())
		in.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.EscapedPath() {
		case "/api/v1/repos/example/example/issues":
			http.Redirect(w, r, "/api/v1/repos/example/renamed/issues?"+r.URL.RawQuery, http.StatusMovedPermanently)
		case "/api/v1/repos/example/renamed/issues":
			_, _ = w.Write([]byte(`[{"id":70,"number":7,"state":"open"}]`))
		case "/api/v1/repos/example/renamed":
			_, _ = w.Write([]byte(`{"id":9,"full_name":"example/renamed","owner":{"id":7,"login":"example"}}`))
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	t.Cleanup(in.server.Close)
	h := giteaNewHarnessOver(t, in, time.Now)
	page, err := h.client.ListIssues(t.Context(), giteaTestRef())
	if err != nil {
		t.Fatalf("ListIssues on a moved repository = %v, want its new home's rows", err)
	}
	if page.Moved == nil || page.Moved.ForgeID != 9 || page.Moved.To == nil || page.Moved.To.Ref.Selector != "example/renamed" {
		t.Fatalf("ListIssues on a moved repository = moved %+v, want example/renamed", page.Moved)
	}
	if len(page.Items) != 1 || page.Items[0].Repo.Selector != "example/renamed" {
		t.Errorf("ListIssues on a moved repository = %+v, want one row of example/renamed", page.Items)
	}
}
