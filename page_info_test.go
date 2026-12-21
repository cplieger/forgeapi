package forgeapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"testing"
)

// Expected values come from the Relay cursor connections specification's
// PageInfo (hasNextPage: Boolean!) as GitHub's schema and GitLab's
// connections answer it: a page that says more rows follow names the cursor
// to read them after, and a cursor already asked after reads the same page.

// unstatedPageInfos are the positions a page after the cursor c1 cannot
// be followed from.
var unstatedPageInfos = map[string]string{
	"no_has_next_page": `"pageInfo":{"endCursor":"c2"}`,
	"a_null_cursor":    `"pageInfo":{"hasNextPage":true,"endCursor":null}`,
	"no_cursor":        `"pageInfo":{"hasNextPage":true}`,
	"an_empty_cursor":  `"pageInfo":{"hasNextPage":true,"endCursor":""}`,
	"the_cursor_sent":  `"pageInfo":{"hasNextPage":true,"endCursor":"c1"}`,
}

const pageInfoAfterC1 = `"pageInfo":{"hasNextPage":true,"endCursor":"c1"}`

var pageInfoField = regexp.MustCompile(`"pageInfo":\{[^}]*\}`)

// withPageInfo is body, which holds one connection position, holding info
// in its place.
func withPageInfo(t *testing.T, body, info string) string {
	t.Helper()
	if n := len(pageInfoField.FindAllString(body, -1)); n != 1 {
		t.Fatalf("Setup: the answer holds %d connection positions, want 1", n)
	}
	return pageInfoField.ReplaceAllLiteralString(body, info)
}

func TestEveryDocumentListRefusesAPageThatCannotSayWhereItGoesOn(t *testing.T) {
	type list func(h *Client, opts ...ListOption) (Cursor, error)
	recorded := githubReadCaptures(t)
	for _, c := range []struct {
		name, route string
		routes      map[string]string
		answer      string
		gitlab      bool
		read        list
	}{
		{
			name: "github_owner_repositories", route: githubDocumentRoute, answer: githubOwnedPage(),
			routes: map[string]string{githubVersionsRoute: githubServedVersions, githubUserRoute: recorded.raw(t, "rest_user")},
			read: func(h *Client, opts ...ListOption) (Cursor, error) {
				p, err := h.ListRepos(t.Context(), append(opts, WithOwner("example"))...)
				return p.Next, err
			},
		},
		{
			name: "github_labels", route: githubGraphQLRoute,
			answer: `{"data":{"rateLimit":{"cost":1},"repository":{"databaseId":7,"nameWithOwner":"example/example","labels":{"totalCount":0,"pageInfo":{"hasNextPage":false},"nodes":[]}}}}`,
			read: func(h *Client, opts ...ListOption) (Cursor, error) {
				p, err := h.ListLabels(t.Context(), githubTestRef(), opts...)
				return p.Next, err
			},
		},
		{
			name: "github_pulls", route: githubGraphQLRoute, answer: githubPullsAnswer("example/example"),
			read: func(h *Client, opts ...ListOption) (Cursor, error) {
				p, err := h.ListPRs(t.Context(), githubTestRef(), opts...)
				return p.Next, err
			},
		},
		{
			name: "github_issue_search", route: githubGraphQLRoute, answer: githubSearchAnswer(1, "", githubSearchIssue),
			read: func(h *Client, opts ...ListOption) (Cursor, error) {
				p, err := h.ListMyIssues(t.Context(), opts...)
				return p.Next, err
			},
		},
		{
			name: "github_pull_search", route: githubGraphQLRoute, answer: githubPullSearch(0),
			read: func(h *Client, opts ...ListOption) (Cursor, error) {
				p, err := h.ListMyPRs(t.Context(), opts...)
				return p.Next, err
			},
		},
		{
			name: "gitlab_merge_requests", route: gitlabDocumentRoute + " PRList", answer: gitlabPullsAnswer("gid://gitlab/Project/42"), gitlab: true,
			read: func(h *Client, opts ...ListOption) (Cursor, error) {
				p, err := h.ListPRs(t.Context(), gitlabRepoRef(gitlabTestSelector), opts...)
				return p.Next, err
			},
		},
	} {
		for name, info := range unstatedPageInfos {
			t.Run(c.name+"/"+name, func(t *testing.T) {
				routes := map[string]string{c.route: withPageInfo(t, c.answer, pageInfoAfterC1)}
				for k, v := range c.routes {
					routes[k] = v
				}
				var client *Client
				var serve func(string)
				if c.gitlab {
					h := gitlabNewHarness(t, routes)
					client, serve = h.client, func(body string) { h.instance.mu.Lock(); h.instance.routes[c.route] = body; h.instance.mu.Unlock() }
				} else {
					h := githubNewHarness(t, routes)
					client, serve = h.client, func(body string) { h.instance.mu.Lock(); h.instance.routes[c.route] = body; h.instance.mu.Unlock() }
				}
				next, err := c.read(client)
				if err != nil || next == "" {
					t.Fatalf("Setup: the first page = (%q, %v), want a continuation after c1", next, err)
				}
				serve(withPageInfo(t, c.answer, info))
				var fe *Error
				if next, err := c.read(client, WithAfter(next)); !errors.As(err, &fe) || fe.Code != CodeAnswerMismatch || fe.Kind != KindUpstream {
					t.Errorf("the page after c1 answering %s = (%q, %v), want %s at %v", info, next, err, CodeAnswerMismatch, KindUpstream)
				}
			})
		}
	}
}

// githubChecksPager serves a document whose rollup answers page n's
// position as info(n), and records each page's cursor variable.
func githubChecksPager(t *testing.T, h *githubHarness, variable string, answer func(info string) string, info func(n int) string) *[]any {
	t.Helper()
	afters := new([]any)
	h.instance.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var sent struct {
			Variables map[string]any `json:"variables"`
		}
		if err := json.NewDecoder(r.Body).Decode(&sent); err != nil {
			t.Errorf("Setup: decoding the document: %v", err)
		}
		*afters = append(*afters, sent.Variables[variable])
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(withPageInfo(t, answer(""), info(len(*afters)))))
	})
	return afters
}

func TestTheCheckWalksRefuseAPageThatCannotSayWhereTheyGoOn(t *testing.T) {
	rollup := func(string) string {
		return githubRollupAnswer(`"checkRunCountsByState":[],"statusContextCountsByState":[{"state":"SUCCESS","count":3}]`, "", `{"__typename":"StatusContext","context":"ci/a","state":"SUCCESS"}`)
	}
	pull := func(string) string {
		return `{"data":{"rateLimit":{"cost":1},"repository":{"databaseId":7,"nameWithOwner":"example/example","pullRequest":` +
			githubPullNode(`"checkRunCountsByState":[],"statusContextCountsByState":[{"state":"SUCCESS","count":3}]`, "", `{"__typename":"StatusContext","context":"ci/a","state":"SUCCESS"}`) + `}}}`
	}
	cases := map[string]string{"an_earlier_cursor": `"pageInfo":{"hasNextPage":true,"endCursor":"c1"}`}
	for name, info := range unstatedPageInfos {
		cases[name] = info
	}
	for _, walk := range []struct {
		name, variable string
		answer         func(string) string
		read           func(h *Client) error
	}{
		{name: "commit_status", variable: "after", answer: rollup, read: func(h *Client) error {
			_, err := h.CommitStatus(t.Context(), githubTestRef(), githubTestSHA)
			return err
		}},
		{name: "pull_request", variable: "checksAfter", answer: pull, read: func(h *Client) error {
			_, err := h.ReadPR(t.Context(), githubTestRef(), PRRef{Number: 1})
			return err
		}},
	} {
		for name, info := range cases {
			t.Run(walk.name+"/"+name, func(t *testing.T) {
				h := githubNewHarness(t, nil)
				afters := githubChecksPager(t, h, walk.variable, walk.answer, func(n int) string {
					switch {
					case n == 1:
						return pageInfoAfterC1
					case n == 2 && name == "an_earlier_cursor":
						return `"pageInfo":{"hasNextPage":true,"endCursor":"c2"}`
					}
					return info
				})
				pages := 2
				if name == "an_earlier_cursor" {
					pages = 3
				}
				var fe *Error
				if err := walk.read(h.client); !errors.As(err, &fe) || fe.Code != CodeAnswerMismatch || len(*afters) != pages {
					t.Errorf("a walk whose page %d answers %s = %v after %d page(s), want %s and no page after it", pages, info, err, len(*afters), CodeAnswerMismatch)
				}
			})
		}
	}
}

func TestAListedPullRequestsChecksRefuseAPositionTheyCannotFollow(t *testing.T) {
	for name, info := range unstatedPageInfos {
		if name == "the_cursor_sent" {
			continue
		}
		t.Run(name, func(t *testing.T) {
			node := withPageInfo(t, githubPullNode(githubNinePassing, ""), info)
			h := githubNewHarness(t, map[string]string{githubGraphQLRoute: githubPullsAnswer("example/example", node)})
			var fe *Error
			if page, err := h.client.ListPRs(t.Context(), githubTestRef()); !errors.As(err, &fe) || fe.Code != CodeAnswerMismatch {
				t.Errorf("ListPRs whose row's checks answer %s = (%d rows, %v), want %s", info, len(page.Items), err, CodeAnswerMismatch)
			}
		})
	}
}

func TestGitLabMergeRequestMarkersReadAnUnstatedEndAsMore(t *testing.T) {
	for _, field := range []string{"labels", "reviewers"} {
		t.Run(field, func(t *testing.T) {
			node := gitlabPullNode("5", 42)
			from := `"` + field + `":{"count":0,"pageInfo":{"hasNextPage":false}`
			if field == "reviewers" {
				from = `"reviewers":{"pageInfo":{"hasNextPage":false}`
			}
			to := regexp.MustCompile(`"pageInfo":\{"hasNextPage":false\}`).ReplaceAllLiteralString(from, `"pageInfo":{}`)
			re := regexp.MustCompile(regexp.QuoteMeta(from))
			if !re.MatchString(node) {
				t.Fatalf("Setup: the node holds no %s connection", field)
			}
			h := gitlabNewHarness(t, map[string]string{gitlabDocumentRoute + " PRList": gitlabPullsAnswer("gid://gitlab/Project/42", re.ReplaceAllLiteralString(node, to))})
			page, err := h.client.ListPRs(t.Context(), gitlabRepoRef(gitlabTestSelector))
			if err != nil || len(page.Items) != 1 {
				t.Fatalf("ListPRs = (%+v, %v), want one row", page, err)
			}
			if p := page.Items[0].Partial; p == nil || p.Reason != PartialPaginationCap {
				t.Errorf("a row whose %s answer no hasNextPage = partial %+v, want %s", field, p, PartialPaginationCap)
			}
			if field == "reviewers" && page.Items[0].Action.ChangesRequested != CountUnknown {
				t.Errorf("a row whose reviewers answer no hasNextPage counts %d changes requested, want %d", page.Items[0].Action.ChangesRequested, CountUnknown)
			}
		})
	}
}
