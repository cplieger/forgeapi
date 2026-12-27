package forgeapi

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// Expected values come from each forge's cross-repository list at its pin:
// GitHub's search qualifiers type:pr, author:@me, user: and user-review-requested:@me
// (https://docs.github.com/en/search-github/searching-on-github/searching-issues-and-pull-requests)
// and the search connection's PullRequest node; GitLab v19.6.3-ee
// doc/api/merge_requests.md:104 (scope created_by_me, reviews_for_me) and
// lib/api/entities/merge_request_basic.rb (project_id, source_project_id,
// references.full "<path>!<iid>"); Gitea v1.27.3 and Forgejo v17.0.3
// routers/api/v1/repo/issue.go:91-230 (type=pulls, created, review_requested).

// githubPullSearch is a PRMine answer of total results holding rows.
func githubPullSearch(total int, rows ...string) string {
	return `{"data":{"rateLimit":{"cost":1},"search":{"issueCount":` + strconv.Itoa(total) +
		`,"pageInfo":{"hasNextPage":false,"endCursor":null},"nodes":[` + strings.Join(rows, ",") + `]}}}`
}

func TestGitHubListMyPRsSearchesWhatEachScopeAsksAndNamesEachRowsRepository(t *testing.T) {
	row := withMembers(`{"__typename":"PullRequest",`+strings.TrimPrefix(githubPullNode(githubNinePassing, ""), "{"),
		`"repository":{"databaseId":9,"nameWithOwner":"other/elsewhere"}`)
	for name, test := range map[string]struct {
		opts []ListOption
		want string
	}{
		"the_accounts_own":           {want: "type:pr author:@me state:open"},
		"an_owners":                  {opts: []ListOption{WithOwner("example")}, want: "type:pr user:example state:open"},
		"asking_its_review":          {opts: []ListOption{WithReviewRequested(true)}, want: "type:pr user-review-requested:@me state:open"},
		"asking_its_review_by_owner": {opts: []ListOption{WithOwner("example"), WithReviewRequested(true)}, want: "type:pr user:example user-review-requested:@me state:open"},
		"assigned_to_it":             {opts: []ListOption{WithAssigned(true)}, want: "type:pr assignee:@me state:open"},
		"assigned_to_it_by_owner":    {opts: []ListOption{WithOwner("example"), WithAssigned(true)}, want: "type:pr user:example assignee:@me state:open"},
		"the_review_filter_left_off": {opts: []ListOption{WithReviewRequested(false)}, want: "type:pr author:@me state:open"},
	} {
		t.Run(name, func(t *testing.T) {
			h := githubNewHarness(t, map[string]string{githubGraphQLRoute: githubPullSearch(2, row)})
			page, err := h.client.ListMyPRs(t.Context(), test.opts...)
			if err != nil || len(page.Items) != 1 {
				t.Fatalf("ListMyPRs = (%+v, %v), want one row", page, err)
			}
			if got := page.Items[0]; got.RepoForgeID != 9 || got.Repo.Selector != "other/elsewhere" || got.Action.Checks != CheckPassing || !page.Indexed {
				t.Errorf("ListMyPRs row = %+v indexed %t, want the row's own repository id 9 and path, its fold, an indexed page", got, page.Indexed)
			}
			if page.Partial == nil || page.Partial.Reason != PartialResultWindow || page.Partial.OmittedAtLeast != 1 {
				t.Errorf("ListMyPRs Partial = %+v, want the search's second result past the walk", page.Partial)
			}
			if vars := githubSearchSent(t, h); vars["q"] != test.want || vars["first"] != float64(15) {
				t.Errorf("ListMyPRs sent %v, want q %q and 15 rows", vars, test.want)
			}
		})
	}
}

func TestTheReviewRequestFilterIsTheCrossRepositoryPullRequestListsAlone(t *testing.T) {
	h := githubNewHarness(t, nil)
	for name, call := range map[string]func() error{
		"ListPRs": func() error {
			_, err := h.client.ListPRs(t.Context(), githubTestRef(), WithReviewRequested(true))
			return err
		},
		"ListMyIssues": func() error { _, err := h.client.ListMyIssues(t.Context(), WithReviewRequested(false)); return err },
		"ListIssues": func() error {
			_, err := h.client.ListIssues(t.Context(), githubTestRef(), WithReviewRequested(true))
			return err
		},
	} {
		if err := call(); !refusedWith(err, CodeRequestInvalid) {
			t.Errorf("%s(WithReviewRequested) = %v, want %s", name, err, CodeRequestInvalid)
		}
	}
	if _, err := h.client.ListMyPRs(t.Context(), WithState(ListStateClosed)); !refusedWith(err, CodeRequestInvalid) {
		t.Errorf("ListMyPRs(WithState) = %v, want %s", err, CodeRequestInvalid)
	}
	if n := h.instance.count(); n != 0 {
		t.Errorf("the refusals sent %d requests, want none", n)
	}
}

func TestTheAssignmentFilterIsTheCrossRepositoryListsAlone(t *testing.T) {
	h := githubNewHarness(t, nil)
	for name, call := range map[string]func() error{
		"ListPRs": func() error { _, err := h.client.ListPRs(t.Context(), githubTestRef(), WithAssigned(true)); return err },
		"ListIssues": func() error {
			_, err := h.client.ListIssues(t.Context(), githubTestRef(), WithAssigned(false))
			return err
		},
		"ListRuns": func() error {
			_, err := h.client.ListRuns(t.Context(), githubTestRef(), WithAssigned(true))
			return err
		},
		"ListRepos": func() error { _, err := h.client.ListRepos(t.Context(), WithAssigned(true)); return err },
		"ListMyPRs beside a review request": func() error {
			_, err := h.client.ListMyPRs(t.Context(), WithAssigned(true), WithReviewRequested(true))
			return err
		},
	} {
		if err := call(); !refusedWith(err, CodeRequestInvalid) {
			t.Errorf("%s(WithAssigned) = %v, want %s", name, err, CodeRequestInvalid)
		}
	}
	if n := h.instance.count(); n != 0 {
		t.Errorf("the refusals sent %d requests, want none", n)
	}
}

// gitlabListedPull is a merge request list row of project 3 by iid, from
// source project source, naming reviewers by id.
func gitlabListedPull(iid, source, reviewers string) string {
	return `{"iid":` + iid + `,"project_id":3,"source_project_id":` + source + `,"target_project_id":3,"title":"t","state":"opened",` +
		`"author":{"username":"u","bot":false},"reviewers":[` + reviewers + `],"source_branch":"f","target_branch":"main","sha":"` + githubTestSHA + `",` +
		`"detailed_merge_status":"not_approved","merge_when_pipeline_succeeds":true,"labels":[],"references":{"full":"example/group/example!` + iid + `"}}`
}

func TestGitLabListMyPRsNamesEachForkOnceAndTheTokensOwnReviews(t *testing.T) {
	const (
		list = "GET /api/v4/merge_requests"
		fork = "GET /api/v4/projects/8"
		user = "GET /api/v4/user"
	)
	h := gitlabNewHarness(t, map[string]string{
		list: `[` + gitlabListedPull("1", "8", `{"id":5}`) + `,` + gitlabListedPull("2", "8", `{"id":6}`) + `,` + gitlabListedPull("3", "3", "") + `]`,
		fork: `{"id":8,"path_with_namespace":"fork/example"}`,
		user: `{"id":5,"username":"me"}`,
	})
	page, err := h.client.ListMyPRs(t.Context(), WithReviewRequested(true))
	if err != nil || len(page.Items) != 3 {
		t.Fatalf("ListMyPRs = (%+v, %v), want three rows", page, err)
	}
	if q := h.instance.queries[list]; q.Get("scope") != "reviews_for_me" || q.Get("state") != "opened" || q.Get("with_labels_details") != "true" {
		t.Errorf("ListMyPRs sent %v, want scope=reviews_for_me, state=opened and the label details", q)
	}
	got := page.Items[0]
	if got.Repo.Selector != "example/group/example" || got.RepoForgeID != 3 || got.SourceRepo.Selector != "fork/example" || page.Items[2].SourceRepo != got.Repo {
		t.Errorf("ListMyPRs rows = %+v, %+v, want the full reference's project, id 3, the fork named and the third row's own project", got, page.Items[2])
	}
	if a := got.Action; a.MergeBlocked != MergeBlockApprovals || a.AutoMergeArmed != SupportYes || a.Checks != CheckUnknown || a.Approvals != CountUnknown {
		t.Errorf("ListMyPRs row action = %+v, want not_approved read as approvals, armed, no head pipeline and no review count", a)
	}
	if asked := []bool{got.ReviewRequested, page.Items[1].ReviewRequested, page.Items[2].ReviewRequested}; !slices.Equal(asked, []bool{true, false, false}) {
		t.Errorf("ListMyPRs ReviewRequested = %v, want the token's user among the first row's reviewers alone", asked)
	}
	if _, err := h.client.ListMyPRs(t.Context()); err != nil {
		t.Fatalf("ListMyPRs = %v", err)
	}
	reads := map[string]int{}
	for _, r := range h.instance.requests {
		reads[r]++
	}
	if reads[fork] != 2 || reads[user] != 1 || h.instance.queries[list].Get("scope") != "created_by_me" {
		t.Errorf("two calls read the fork %d times and the user %d times, last scope %q, want the fork once a call, the user once, created_by_me",
			reads[fork], reads[user], h.instance.queries[list].Get("scope"))
	}
}

// GitLab answers 403 for the merge requests of a project that has them
// switched off or for its members alone (lib/api/merge_requests.rb:
// authorize! :read_merge_request), and with_merge_requests_enabled leaves such
// a project out of the user's (app/finders/projects_finder.rb:
// with_merge_requests_available_for_user).
func TestGitLabAProjectWithMergeRequestsOffHidesNoOtherProjects(t *testing.T) {
	h := gitlabNewHarness(t, nil)
	h.instance.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Next-Page", "")
		status, body := http.StatusNotFound, `{"message":"404 Not Found"}`
		switch r.URL.Path {
		case "/api/graphql":
			status, body = http.StatusOK, gitlabAliceLookup
		case "/api/v4/users/456/projects":
			status, body = http.StatusOK, `[{"id":6,"path_with_namespace":"alice/off"},{"id":3,"path_with_namespace":"alice/on"}]`
			if r.URL.Query().Get("with_merge_requests_enabled") == "true" {
				body = `[{"id":3,"path_with_namespace":"alice/on"}]`
			}
		case "/api/v4/projects/6/merge_requests":
			status, body = http.StatusForbidden, `{"message":"403 Forbidden"}`
		case "/api/v4/projects/3/merge_requests":
			status, body = http.StatusOK, `[`+gitlabListedPull("1", "3", "")+`]`
		}
		w.WriteHeader(status)
		if _, err := w.Write([]byte(body)); err != nil {
			t.Errorf("Setup: writing an answer: %v", err)
		}
	})
	page, err := h.client.ListMyPRs(t.Context(), WithOwner("alice"))
	if err != nil || len(page.Items) != 1 || page.Partial != nil || page.Next != "" {
		t.Errorf("ListMyPRs of a user with merge requests off in one project = (%+v, %v), want the other project's one, whole", page, err)
	}
}

// GitLab answers a private profile no project at all, with the filter and
// without it ("List a user's projects", doc/api/projects.md).
func TestGitLabAUserWithMergeRequestsOffEverywhereIsNotHidden(t *testing.T) {
	for name, test := range map[string]struct {
		projects string
		hidden   bool
	}{
		"every_project_has_them_off": {projects: `[{"id":6,"path_with_namespace":"alice/off"}]`},
		"a_private_profile":          {projects: `[]`, hidden: true},
	} {
		t.Run(name, func(t *testing.T) {
			h := gitlabNewHarness(t, nil)
			h.instance.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("X-Next-Page", "")
				body := test.projects
				switch {
				case r.URL.Path == "/api/graphql":
					body = gitlabAliceLookup
				case r.URL.Path != "/api/v4/users/456/projects":
					w.WriteHeader(http.StatusForbidden)
					body = `{"message":"403 Forbidden"}`
				case r.URL.Query().Get("with_merge_requests_enabled") == "true":
					body = `[]`
				}
				if _, err := w.Write([]byte(body)); err != nil {
					t.Errorf("Setup: writing an answer: %v", err)
				}
			})
			page, err := h.client.ListMyPRs(t.Context(), WithOwner("alice"))
			if err != nil || len(page.Items) != 0 || page.Next != "" {
				t.Fatalf("ListMyPRs = (%+v, %v), want an empty page and no continuation", page, err)
			}
			if hidden := page.Partial != nil && page.Partial.Reason == PartialProfileHidden; hidden != test.hidden || !hidden && page.Partial != nil {
				t.Errorf("ListMyPRs = partial %+v, want profile_hidden %t", page.Partial, test.hidden)
			}
		})
	}
}

// A scope the token lacks is no property of the fork, so its refusal warns.
func TestGitLabAForkRefusedForAMissingScopeWarns(t *testing.T) {
	h := gitlabNewHarness(t, map[string]string{
		"GET /api/v4/merge_requests": `[` + gitlabListedPull("1", "8", "") + `]`,
		"GET /api/v4/projects/8":     `{"error":"insufficient_scope","error_description":"The request requires higher privileges than provided by the access token.","scope":"read_api"}`,
	})
	h.instance.status("GET /api/v4/projects/8", http.StatusForbidden)
	if _, err := h.client.ListMyPRs(t.Context()); err != nil {
		t.Fatalf("ListMyPRs = %v", err)
	}
	if log := h.logs.String(); !strings.Contains(log, "level=WARN") || !strings.Contains(log, CodeScopeInsufficient) {
		t.Errorf("the refusal for a missing scope left no warning:\n%s", log)
	}
}

func TestGitLabListMyPRsLeavesAForkItCannotReadUnnamed(t *testing.T) {
	for name, status := range map[string]int{"not_found": http.StatusNotFound, "forbidden": http.StatusForbidden} {
		t.Run(name, func(t *testing.T) {
			h := gitlabNewHarness(t, map[string]string{
				"GET /api/v4/merge_requests": `[` + gitlabListedPull("1", "8", "") + `]`,
				"GET /api/v4/projects/8":     `{"message":"` + strconv.Itoa(status) + ` ` + http.StatusText(status) + `"}`,
			})
			h.instance.status("GET /api/v4/projects/8", status)
			page, err := h.client.ListMyPRs(t.Context())
			if err != nil || page.Items[0].SourceRepo != (RepoRef{}) {
				t.Errorf("ListMyPRs = (%+v, %v), want the unreadable fork left zero", page, err)
			}
			if strings.Contains(h.logs.String(), "level=WARN") {
				t.Errorf("the list that worked warned:\n%s", h.logs)
			}
		})
	}
}

func TestGiteaListMyPRsSearchesPullRequestsForEachScope(t *testing.T) {
	row := `{"number":4,"title":"t","state":"open","user":{"login":"u"},"comments":2,"created_at":"2026-01-01T00:00:00Z",` +
		`"pull_request":{"merged":false,"draft":true},"repository":{"id":9,"full_name":"other/elsewhere"}}`
	for name, test := range map[string]struct {
		opts []ListOption
		want map[string]string
	}{
		"the_accounts_own":  {want: map[string]string{"type": "pulls", "state": "open", "created": "true"}},
		"an_owners":         {opts: []ListOption{WithOwner("example")}, want: map[string]string{"type": "pulls", "owner": "example"}},
		"asking_its_review": {opts: []ListOption{WithReviewRequested(true)}, want: map[string]string{"type": "pulls", "review_requested": "true"}},
	} {
		t.Run(name, func(t *testing.T) {
			h := giteaNewHarness(t, map[string]string{"GET /api/v1/repos/issues/search": `[` + row + `]`})
			h.instance.answerHeader("X-Total-Count", "1")
			page, err := h.client.ListMyPRs(t.Context(), test.opts...)
			if err != nil || len(page.Items) != 1 {
				t.Fatalf("ListMyPRs = (%+v, %v), want one row", page, err)
			}
			got := page.Items[0]
			if got.RepoForgeID != 9 || got.Repo.Selector != "other/elsewhere" || !got.Draft || got.HeadSHA != "" || !page.Indexed {
				t.Errorf("ListMyPRs row = %+v, want the row's repository, a draft with no head", got)
			}
			if got.ReviewRequested != (name == "asking_its_review") {
				t.Errorf("ListMyPRs row ReviewRequested = %t, want true under WithReviewRequested alone", got.ReviewRequested)
			}
			for k, v := range test.want {
				if q := h.instance.query("GET /api/v1/repos/issues/search", k); q != v {
					t.Errorf("ListMyPRs sent %s=%q, want %q", k, q, v)
				}
			}
			if name == "an_owners" && h.instance.query("GET /api/v1/repos/issues/search", "created") != "" {
				t.Errorf("ListMyPRs under an owner sent created, want the owner's every pull request")
			}
		})
	}
}

func TestOnlyGitHubsCrossRepositoryRowsCarryTheirHead(t *testing.T) {
	for p, want := range map[Product]Support{
		ProductGitHubCom: SupportYes, ProductGHES: SupportYes, ProductGitLab: SupportNo, ProductGitea: SupportNo, ProductForgejo: SupportNo,
	} {
		caps := ConnectionCaps{Product: p}
		withFields(&caps)
		if got, ev := caps.Field(FieldMyPRsHead); got != want || ev.Detail == "" {
			t.Errorf("%v Field(my_prs_head) = %v %q, want %v with its evidence", p, got, ev.Detail, want)
		}
	}
}
