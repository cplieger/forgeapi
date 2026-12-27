package forgeapi

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// The expected values in this file are GitHub's search grammar
// (https://docs.github.com/en/search-github/searching-on-github/searching-issues-and-pull-requests:
// type:issue, author:@me, user:, state:open) and its GraphQL search
// connection; GitLab's issues and projects routes at v19.6.3-ee
// (doc/api/issues.md "List issues", doc/api/projects.md "List a user's
// projects", "If the user profile is private, returns an empty list",
// doc/api/namespaces.md); Gitea's issue search parameters
// (routers/api/v1/repo/issue.go SearchIssues on v1.27.3).

const githubGraphQLRoute = "POST /api/graphql"

// githubSearchAnswer is a search document's answer of nodes, issueCount
// total, and a next page at end where end is not empty.
func githubSearchAnswer(total int, end string, nodes ...string) string {
	return `{"data":{"rateLimit":{"cost":1},"search":{"issueCount":` + strconv.Itoa(total) +
		`,"pageInfo":{"hasNextPage":` + strconv.FormatBool(end != "") + `,"endCursor":"` + end + `"},"nodes":[` + strings.Join(nodes, ",") + `]}}}`
}

const githubSearchIssue = `{"__typename":"Issue","databaseId":11,"number":1,"state":"OPEN","stateReason":"REOPENED",
"lastEditedAt":"2026-01-03T00:00:00Z","publishedAt":"2026-01-01T00:00:00Z","locked":true,"activeLockReason":"TOO_HEATED",
"duplicateOf":{"number":4,"repository":{"databaseId":77}},"author":{"__typename":"Bot","login":"helper"},
"comments":{"totalCount":2},"repository":{"nameWithOwner":"example/elsewhere"}}`

// githubSearchSent is the variables the search document was sent with.
func githubSearchSent(t *testing.T, h *githubHarness) map[string]any {
	t.Helper()
	h.instance.mu.Lock()
	body := h.instance.bodies[githubGraphQLRoute]
	h.instance.mu.Unlock()
	var sent struct {
		Variables map[string]any `json:"variables"`
	}
	if err := json.Unmarshal([]byte(body), &sent); err != nil {
		t.Fatalf("Setup: decoding the document sent: %v", err)
	}
	return sent.Variables
}

func TestGitHubListMyIssuesSearchesTheAccountsOrTheOwnersOpenIssues(t *testing.T) {
	for _, test := range []struct {
		name, query string
		opts        []ListOption
	}{
		{name: "the_account", query: "type:issue author:@me state:open"},
		{name: "an_owner", query: "type:issue user:example state:open", opts: []ListOption{WithOwner("example")}},
		{name: "assigned", query: "type:issue assignee:@me state:open", opts: []ListOption{WithAssigned(true)}},
		{name: "assigned_by_owner", query: "type:issue user:example assignee:@me state:open", opts: []ListOption{WithAssigned(true), WithOwner("example")}},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := githubNewHarness(t, map[string]string{githubGraphQLRoute: githubSearchAnswer(1, "", githubSearchIssue)})
			page, err := h.client.ListMyIssues(t.Context(), append(test.opts, WithPageBound(20))...)
			if err != nil {
				t.Fatalf("ListMyIssues = %v, want the page", err)
			}
			if vars := githubSearchSent(t, h); vars["q"] != test.query || vars["first"] != float64(20) || vars["after"] != nil {
				t.Errorf("ListMyIssues sent %v, want q=%q first=20 and no after", vars, test.query)
			}
			if !page.Indexed || len(page.Items) != 1 {
				t.Fatalf("ListMyIssues = %+v, want one Indexed row", page)
			}
			got := page.Items[0]
			if got.Repo != githubRepoRef("example/elsewhere") || got.ForgeID != 11 || got.AuthorKind != AccountKindBot ||
				got.CloseReason != CloseReopened || got.LockReason != LockTooHeated || got.Comments != 2 ||
				got.BodyEditedAt.IsZero() || got.PublishedAt.IsZero() || got.DuplicateOf != (IssueLink{RepoForgeID: 77, Ref: IssueRef{Number: 4}}) {
				t.Errorf("ListMyIssues row = %+v, want every field the search row carries", got)
			}
		})
	}
}

func TestGitHubASearchWalkResumesAndEndsAtItsWindow(t *testing.T) {
	h := githubNewHarness(t, map[string]string{githubGraphQLRoute: githubSearchAnswer(1500, "Y3Vyc29yOjk5OQ", githubSearchIssue)})
	first, err := h.client.ListMyIssues(t.Context())
	if err != nil || first.Next == "" || first.Partial != nil {
		t.Fatalf("ListMyIssues first page = (%+v, %v), want a continuation and no marker", first, err)
	}
	h.instance.mu.Lock()
	h.instance.routes[githubGraphQLRoute] = githubSearchAnswer(1500, "", githubSearchIssue)
	h.instance.mu.Unlock()
	last, err := h.client.ListMyIssues(t.Context(), WithAfter(first.Next))
	if err != nil {
		t.Fatalf("ListMyIssues resumed = %v, want the last page", err)
	}
	if vars := githubSearchSent(t, h); vars["after"] != "Y3Vyc29yOjk5OQ" {
		t.Errorf("the resumed page sent after=%v, want the position the first page ended at", vars["after"])
	}
	if p := last.Partial; p == nil || p.Reason != PartialResultWindow || p.Fetched != 2 || p.OmittedAtLeast != 1498 || last.Next != "" {
		t.Errorf("the page ending short of the search's 1500 = %+v %q, want result_window counting the 2 rows served", p, last.Next)
	}
	if _, err := h.client.ListIssues(t.Context(), githubTestRef(), WithAfter(first.Next)); err == nil {
		t.Error("ListIssues handed a search continuation = nil error, want it refused")
	}
}

func TestGitHubASearchRowThatIsNoIssueIsRefusedUnlessAnErrorExplainsIt(t *testing.T) {
	h := githubNewHarness(t, map[string]string{githubGraphQLRoute: githubSearchAnswer(2, "", `{"__typename":"PullRequest"}`, githubSearchIssue)})
	_, err := h.client.ListMyIssues(t.Context())
	var fe *Error
	if !githubAsError(err, &fe) || fe.Code != CodeValidation {
		t.Errorf("a search row of another type with no error = %v, want %s", err, CodeValidation)
	}
	partial := strings.TrimSuffix(githubSearchAnswer(2, "", "null", githubSearchIssue), "}") + `,"errors":[{"type":"FORBIDDEN","message":"m","path":["search","nodes",0]}]}`
	h = githubNewHarness(t, map[string]string{githubGraphQLRoute: partial})
	page, err := h.client.ListMyIssues(t.Context())
	if err != nil || len(page.Items) != 1 || page.Partial == nil || page.Partial.Reason != PartialGraphQLPartial {
		t.Errorf("a nulled row beside its error = (%+v, %v), want the other row marked graphql_partial", page, err)
	}
}

const (
	gitlabNamespacesRoute = "GET /api/v4/namespaces/"
	gitlabProjectIssues   = `[{"id":41,"iid":23,"state":"opened"}]`
	gitlabAliceLookup     = `{"data":{"group":null,"user":{"id":"gid://gitlab/User/456","username":"alice","namespace":{"id":"gid://gitlab/Namespaces::UserNamespace/900"}},"queryComplexity":{"score":3,"limit":200}}}`
)

func TestGitLabListMyIssuesReadsTheAccountsIssues(t *testing.T) {
	h := gitlabNewHarness(t, map[string]string{"GET /api/v4/issues": `[{"id":41,"iid":23,"state":"opened","references":{"full":"group/project#23"}}]`})
	page, err := h.client.ListMyIssues(t.Context())
	if err != nil || len(page.Items) != 1 || page.Items[0].Repo != gitlabRepoRef("group/project") {
		t.Fatalf("ListMyIssues = (%+v, %v), want the row in group/project", page, err)
	}
	q := h.instance.queries["GET /api/v4/issues"]
	if q.Get("scope") != "created_by_me" || q.Get("state") != "opened" || q.Get("with_labels_details") != "true" {
		t.Errorf("ListMyIssues sent %v, want scope=created_by_me state=opened with_labels_details=true", q)
	}
}

// GitLab numbers namespaces apart from users, and GET /namespaces/{id}
// answers only the token's own user and its groups (lib/api/helpers.rb:290-294),
// so a user owner is resolved by name through the OwnerLookup document and
// addressed by the user id it names, never by the namespace id or the login.
func TestGitLabListMyIssuesAddressesAUserByTheUserIDItsLookupNames(t *testing.T) {
	for _, owner := range []string{"alice", "123"} {
		t.Run(owner, func(t *testing.T) {
			const want = "GET /api/v4/users/456/projects"
			h := gitlabNewHarness(t, map[string]string{
				gitlabDocumentRoute + " OwnerLookup": `{"data":{"group":null,"user":{"id":"gid://gitlab/User/456","username":"` + owner +
					`","namespace":{"id":"gid://gitlab/Namespaces::UserNamespace/900"}},"queryComplexity":{"score":3,"limit":200}}}`,
				want:                            `[{"id":5,"path_with_namespace":"` + owner + `/tool"}]`,
				"GET /api/v4/projects/5/issues": gitlabProjectIssues,
			})
			page, err := h.client.ListMyIssues(t.Context(), WithOwner(owner))
			if err != nil || len(page.Items) != 1 || page.Items[0].Repo != gitlabRepoRef(owner+"/tool") {
				t.Fatalf("ListMyIssues(WithOwner(%q)) = (%+v, %v), want the project's one issue", owner, page, err)
			}
			for _, got := range h.instance.arrived() {
				if strings.HasPrefix(got, gitlabNamespacesRoute) || strings.HasPrefix(got, "GET /api/v4/users/") && got != want || strings.HasPrefix(got, "GET /api/v4/groups/") {
					t.Errorf("ListMyIssues sent %s, want the lookup then %s", got, want)
				}
			}
			q := h.instance.queries["GET /api/v4/projects/5/issues"]
			if q.Get("state") != "opened" || q.Get("per_page") != "100" || h.instance.queries[want].Get("simple") != "true" || h.instance.queries[want].Get("per_page") != "20" {
				t.Errorf("the walk sent %v and %v, want simple projects 20 a page and their open issues 100 a page", h.instance.queries[want], q)
			}
		})
	}
}

// The group is resolved by its full path, a subgroup's or a name of digits
// alone, and its issues read by the id the lookup names.
func TestGitLabListMyIssuesReadsAGroupByTheIDItsLookupNames(t *testing.T) {
	for _, owner := range []string{"123", "parent/child"} {
		t.Run(strings.ReplaceAll(owner, "/", "_"), func(t *testing.T) {
			h := gitlabNewHarness(t, map[string]string{
				gitlabDocumentRoute + " OwnerLookup": `{"data":{"group":{"id":"gid://gitlab/Group/789","fullPath":"` + owner + `","webUrl":"w"},"user":null,"queryComplexity":{"score":3,"limit":200}}}`,
				"GET /api/v4/groups/789/issues":      `[{"id":41,"iid":23,"state":"opened","references":{"full":"` + owner + `/tool#23"}}]`,
			})
			page, err := h.client.ListMyIssues(t.Context(), WithOwner(owner))
			if err != nil || len(page.Items) != 1 {
				t.Fatalf("ListMyIssues(WithOwner(%q)) = (%+v, %v), want the group's issue", owner, page, err)
			}
			for _, got := range h.instance.arrived() {
				if strings.HasPrefix(got, gitlabNamespacesRoute) || strings.HasPrefix(got, "GET /api/v4/groups/") && got != "GET /api/v4/groups/789/issues" {
					t.Errorf("ListMyIssues sent %s, want the group's id route", got)
				}
			}
		})
	}
}

func TestGitLabListMyIssuesRefusesAnOwnerTheLookupFindsNot(t *testing.T) {
	h := gitlabNewHarness(t, map[string]string{
		gitlabDocumentRoute + " OwnerLookup": `{"data":{"group":null,"user":null,"queryComplexity":{"score":3,"limit":200}}}`,
	})
	_, err := h.client.ListMyIssues(t.Context(), WithOwner("nobody"))
	var fe *Error
	if !gitlabAsError(err, &fe) || fe.Code != CodeOwnerUnresolved {
		t.Errorf("ListMyIssues of an owner no lookup finds = %v, want %s", err, CodeOwnerUnresolved)
	}
}

func TestGitLabAnEmptyUserProjectListIsProfileHidden(t *testing.T) {
	h := gitlabNewHarness(t, map[string]string{
		gitlabDocumentRoute + " OwnerLookup": gitlabAliceLookup,
		"GET /api/v4/users/456/projects":     `[]`,
	})
	page, err := h.client.ListMyIssues(t.Context(), WithOwner("alice"))
	if err != nil {
		t.Fatalf("ListMyIssues of a private profile = %v, want a partial page", err)
	}
	if page.Partial == nil || page.Partial.Reason != PartialProfileHidden || len(page.Items) != 0 || page.Next != "" {
		t.Errorf("ListMyIssues of an empty user project list = %+v, want profile_hidden, never a complete empty page", page)
	}
}

func TestGitLabAUserWalkContinuesInsideAProjectAndOntoTheNextProjectPage(t *testing.T) {
	h := gitlabNewHarness(t, map[string]string{
		gitlabDocumentRoute + " OwnerLookup": gitlabAliceLookup,
		"GET /api/v4/users/456/projects":     `[{"id":6,"path_with_namespace":"alice/b"},{"id":5,"path_with_namespace":"alice/a"}]`,
		"GET /api/v4/projects/5/issues":      gitlabProjectIssues,
		"GET /api/v4/projects/6/issues":      gitlabProjectIssues,
	})
	h.instance.answerHeader("X-Next-Page", "2")
	page, err := h.client.ListMyIssues(t.Context(), WithOwner("alice"))
	if err != nil || len(page.Items) != 1 || page.Next == "" {
		t.Fatalf("ListMyIssues = (%+v, %v), want project b's first page and a continuation inside it", page, err)
	}
	if q := h.instance.queries["GET /api/v4/users/456/projects"]; q.Get("order_by") != "id" || q.Get("sort") != "desc" || q.Has("id_before") {
		t.Errorf("the walk read the projects with %v, want them by id, newest first, from the first", q)
	}
	h.instance.answerHeader("X-Next-Page", "")
	page, err = h.client.ListMyIssues(t.Context(), WithOwner("alice"), WithAfter(page.Next))
	if err != nil || len(page.Items) != 2 || page.Next != "" {
		t.Fatalf("ListMyIssues resumed = (%+v, %v), want project b's second page and project a's", page, err)
	}
	if q := h.instance.queries["GET /api/v4/users/456/projects"]; q.Get("page") != "1" || q.Get("id_before") != "7" {
		t.Errorf("the resumed walk read the projects with %v, want page 1 below id 7, from project b", q)
	}
}

// A user's projects are walked by id, newest first, from the project the
// continuation names, so a project the user creates or removes between two
// pages moves no other, and an answer out of that order is refused.
func TestGitLabAUserWalkResumesAtItsProjectWhatTheUserCreatesOrRemoves(t *testing.T) {
	for name, test := range map[string]struct {
		change  func(map[int64]bool)
		want    []string
		refused bool
	}{
		"nothing_changed":   {change: func(map[int64]bool) {}, want: []string{"alice/b", "alice/a"}},
		"a_project_created": {change: func(held map[int64]bool) { held[7] = true }, want: []string{"alice/b", "alice/a"}},
		"its_project_gone":  {change: func(held map[int64]bool) { delete(held, 6) }, want: []string{"alice/a"}},
		"oldest_first":      {change: func(map[int64]bool) {}, refused: true},
	} {
		t.Run(name, func(t *testing.T) {
			held := map[int64]bool{5: true, 6: true}
			paths := map[int64]string{5: "alice/a", 6: "alice/b", 7: "alice/c"}
			h := gitlabNewHarness(t, nil)
			resumed := false
			h.instance.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("X-Next-Page", "")
				switch {
				case r.Method == http.MethodPost:
					_, _ = w.Write([]byte(gitlabAliceLookup))
				case r.URL.Path == "/api/v4/users/456/projects":
					before, err := strconv.ParseInt(r.URL.Query().Get("id_before"), 10, 64)
					var rows []string
					for _, id := range []int64{7, 6, 5} {
						if held[id] && (err != nil || id < before) {
							rows = append(rows, `{"id":`+strconv.FormatInt(id, 10)+`,"path_with_namespace":"`+paths[id]+`"}`)
						}
					}
					if resumed && name == "oldest_first" {
						slices.Reverse(rows)
					}
					_, _ = w.Write([]byte("[" + strings.Join(rows, ",") + "]"))
				default:
					project, page := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/v4/projects/"), "/issues"), r.URL.Query().Get("page")
					if project == "6" && page == "1" {
						w.Header().Set("X-Next-Page", "2")
					}
					_, _ = w.Write([]byte(`[{"id":` + project + page + `,"iid":` + page + `,"state":"opened"}]`))
				}
			})
			first, err := h.client.ListMyIssues(t.Context(), WithOwner("alice"))
			if err != nil || len(first.Items) != 1 || first.Items[0].Repo != gitlabRepoRef("alice/b") || first.Next == "" {
				t.Fatalf("ListMyIssues = (%+v, %v), want project b's first page and a continuation inside it", first, err)
			}
			test.change(held)
			resumed = true
			page, err := h.client.ListMyIssues(t.Context(), WithOwner("alice"), WithAfter(first.Next))
			var fe *Error
			if test.refused {
				if !gitlabAsError(err, &fe) || fe.Code != CodeAnswerMismatch {
					t.Errorf("a resumed walk answered oldest first = (%+v, %v), want %s", page, err, CodeAnswerMismatch)
				}
				return
			}
			var got []string
			for _, item := range page.Items {
				got = append(got, item.Repo.Selector)
			}
			if err != nil || !slices.Equal(got, test.want) || page.Next != "" {
				t.Errorf("the resumed walk = (%v, %v), want %v", got, err, test.want)
			}
			if test.want[0] == "alice/b" && page.Items[0].Ref.Number != 2 {
				t.Errorf("the resumed walk read project b's issue %d, want its second page's", page.Items[0].Ref.Number)
			}
		})
	}
}

func TestGiteaListMyIssuesSearchesTheAccountsOrTheOwnersOpenIssues(t *testing.T) {
	const route = "GET /api/v1/repos/issues/search"
	for _, test := range []struct {
		name, created, owner string
		opts                 []ListOption
	}{
		{name: "the_account", created: "true"},
		{name: "an_owner", owner: "example", opts: []ListOption{WithOwner("example")}},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := giteaNewHarness(t, map[string]string{route: `[{"id":70,"number":7,"state":"open","repository":{"id":3,"full_name":"example/other"}}]`})
			page, err := h.client.ListMyIssues(t.Context(), test.opts...)
			if err != nil || !page.Indexed || len(page.Items) != 1 || page.Items[0].Repo != giteaRepoRef("example/other") {
				t.Fatalf("ListMyIssues = (%+v, %v), want one Indexed row of example/other", page, err)
			}
			q := h.instance.queries[route]
			if q.Get("type") != "issues" || q.Get("state") != "open" || q.Get("created") != test.created || q.Get("owner") != test.owner {
				t.Errorf("ListMyIssues sent %v, want type=issues state=open created=%q owner=%q", q, test.created, test.owner)
			}
		})
	}
}

// A search continuation names the call, the owner scope and the connection
// that minted it and no page bound, so only that call on that connection
// resumes it, at any bound, and every other refuses it before any request.
func TestASearchContinuationResumesOnlyTheSearchThatMintedIt(t *testing.T) {
	mint := func(t *testing.T, opts ...ListOption) Cursor {
		t.Helper()
		h := githubNewHarness(t, map[string]string{githubGraphQLRoute: githubSearchAnswer(2, "Y3Vyc29yOjE", githubSearchIssue)})
		page, err := h.client.ListMyIssues(t.Context(), opts...)
		if err != nil || page.Next == "" {
			t.Fatalf("Setup: ListMyIssues = (%+v, %v), want a continuation", page, err)
		}
		return page.Next
	}
	refused := func(t *testing.T, call string, err error, sent []string) {
		t.Helper()
		var fe *Error
		if !githubAsError(err, &fe) || fe.Code != CodeCursorInvalid {
			t.Errorf("%s = %v, want %s", call, err, CodeCursorInvalid)
		}
		for _, got := range sent {
			if got == githubGraphQLRoute || got == "GET /api/v1/repos/issues/search" {
				t.Errorf("%s sent %s, want nothing sent", call, got)
			}
		}
	}

	t.Run("at_another_bound", func(t *testing.T) {
		h := githubNewHarness(t, map[string]string{githubGraphQLRoute: githubSearchAnswer(2, "Y3Vyc29yOjE", githubSearchIssue)})
		first, err := h.client.ListMyIssues(t.Context())
		if err != nil || first.Next == "" {
			t.Fatalf("Setup: ListMyIssues = (%+v, %v), want a continuation", first, err)
		}
		h.instance.mu.Lock()
		h.instance.routes[githubGraphQLRoute] = githubSearchAnswer(2, "", githubSearchIssue)
		h.instance.mu.Unlock()
		if _, err := h.client.ListMyIssues(t.Context(), WithPageBound(7), WithAfter(first.Next)); err != nil {
			t.Fatalf("ListMyIssues resumed at bound 7 = %v, want the next page", err)
		}
		if vars := githubSearchSent(t, h); vars["after"] != "Y3Vyc29yOjE" || vars["first"] != float64(7) {
			t.Errorf("the resumed page sent %v, want after=Y3Vyc29yOjE first=7", vars)
		}
	})
	t.Run("on_another_instance", func(t *testing.T) {
		next := mint(t)
		other := githubNewHarness(t, map[string]string{githubGraphQLRoute: githubSearchAnswer(2, "", githubSearchIssue)})
		_, err := other.client.ListMyIssues(t.Context(), WithAfter(next))
		refused(t, "ListMyIssues on another GitHub instance", err, other.instance.arrived())
	})
	t.Run("under_another_owner", func(t *testing.T) {
		h := githubNewHarness(t, map[string]string{githubGraphQLRoute: githubSearchAnswer(2, "Y3Vyc29yOjE", githubSearchIssue)})
		first, err := h.client.ListMyIssues(t.Context(), WithOwner("example"))
		if err != nil || first.Next == "" {
			t.Fatalf("Setup: ListMyIssues = (%+v, %v), want a continuation", first, err)
		}
		before := len(h.instance.arrived())
		_, err = h.client.ListMyIssues(t.Context(), WithAfter(first.Next))
		refused(t, "ListMyIssues of the account handed an owner's continuation", err, h.instance.arrived()[before:])
	})
	t.Run("on_gitea", func(t *testing.T) {
		next := mint(t)
		h := giteaNewHarness(t, map[string]string{"GET /api/v1/repos/issues/search": `[]`})
		_, err := h.client.ListMyIssues(t.Context(), WithAfter(next))
		refused(t, "Gitea's ListMyIssues handed GitHub's search continuation", err, h.instance.arrived())
	})
	t.Run("from_gitea", func(t *testing.T) {
		g := giteaNewHarness(t, map[string]string{"GET /api/v1/repos/issues/search": `[{"id":70,"number":7,"state":"open","repository":{"id":3,"full_name":"example/other"}}]`})
		g.instance.answerHeader("X-Total-Count", "2")
		page, err := g.client.ListMyIssues(t.Context(), WithPageBound(1))
		if err != nil || page.Next == "" {
			t.Fatalf("Setup: Gitea's ListMyIssues = (%+v, %v), want a continuation", page, err)
		}
		h := githubNewHarness(t, map[string]string{githubGraphQLRoute: githubSearchAnswer(2, "", githubSearchIssue)})
		_, err = h.client.ListMyIssues(t.Context(), WithAfter(page.Next))
		refused(t, "GitHub's ListMyIssues handed Gitea's continuation", err, h.instance.arrived())
	})
}
