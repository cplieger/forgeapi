package forgeapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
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

// githubSent is one document request a test double read: its operation
// and its variables.
type githubSent struct {
	Variables     map[string]any `json:"variables"`
	OperationName string         `json:"operationName"`
}

// githubChecksPager answers the nth document request page(n), counting from
// 1, and returns the requests sent so far, read under the lock the server's
// handler appends under.
func githubChecksPager(t *testing.T, h *githubHarness, page func(n int) string) func() []githubSent {
	t.Helper()
	return githubChecksPagerBy(t, h, func(n int, _ githubSent) string { return page(n) })
}

// githubChecksPagerBy is [githubChecksPager] answering from the request
// too, so that a row can answer each operation in its own shape.
func githubChecksPagerBy(t *testing.T, h *githubHarness, page func(n int, got githubSent) string) func() []githubSent {
	t.Helper()
	var (
		mu   sync.Mutex
		sent []githubSent
	)
	h.instance.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var got githubSent
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("Setup: decoding the document: %v", err)
		}
		mu.Lock()
		sent = append(sent, got)
		n := len(sent)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(page(n, got)))
	})
	return func() []githubSent {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(sent)
	}
}

// githubWalkChecks is what a check walk answered: its verdict, its count,
// its marker, and how many contexts it holds, -1 where the read carries
// none.
type githubWalkChecks struct {
	partial  *Partial
	state    CheckState
	total    int
	contexts int
}

// githubCheckWalks are the two walks that read a commit's checks past
// their first page, each with its first page's answer, which ends.
func githubCheckWalks(t *testing.T) []struct {
	name, first string
	read        func(h *Client) (githubWalkChecks, error)
} {
	t.Helper()
	const counts = `"checkRunCountsByState":[],"statusContextCountsByState":[{"state":"SUCCESS","count":3}]`
	const node = `{"__typename":"StatusContext","context":"ci/a","state":"SUCCESS"}`
	return []struct {
		name, first string
		read        func(h *Client) (githubWalkChecks, error)
	}{
		{name: "commit_status", first: githubRollupAnswer(counts, "", node), read: func(h *Client) (githubWalkChecks, error) {
			got, err := h.CommitStatus(t.Context(), githubTestRef(), "main")
			return githubWalkChecks{partial: got.Partial, state: got.State, total: got.Total, contexts: len(got.Contexts)}, err
		}},
		{name: "pull_request", first: `{"data":{"rateLimit":{"cost":1},"repository":{"databaseId":7,"nameWithOwner":"example/example","pullRequest":` +
			githubPullNode(counts, "", node) + `}}}`, read: func(h *Client) (githubWalkChecks, error) {
			got, err := h.ReadPR(t.Context(), githubTestRef(), PRRef{Number: 1})
			return githubWalkChecks{partial: got.Partial, state: got.Action.Checks, total: got.Action.ChecksTotal, contexts: -1}, err
		}},
	}
}

// githubRollupPage is a CommitRollup answer of one passing context of
// three, at the commit githubTestSHA, which ends.
const githubRollupPage = `{"data":{"rateLimit":{"cost":1},"repository":{"databaseId":7,"nameWithOwner":"example/example","object":{"__typename":"Commit","id":"` + githubTestCommitID + `","oid":"` + githubTestSHA + `",` +
	`"statusCheckRollup":{"contexts":{"totalCount":3,"checkRunCountsByState":[],"statusContextCountsByState":[{"state":"SUCCESS","count":3}],"pageInfo":{"hasNextPage":false,"endCursor":""},` +
	`"nodes":[{"__typename":"StatusContext","context":"ci/b","state":"SUCCESS"}]}}}}}}`

func TestTheCheckWalksRefuseAPageThatCannotSayWhereTheyGoOn(t *testing.T) {
	cases := map[string]string{"an_earlier_cursor": `"pageInfo":{"hasNextPage":true,"endCursor":"c1"}`}
	for name, info := range unstatedPageInfos {
		cases[name] = info
	}
	for _, walk := range githubCheckWalks(t) {
		for name, info := range cases {
			t.Run(walk.name+"/"+name, func(t *testing.T) {
				const c2 = `"pageInfo":{"hasNextPage":true,"endCursor":"c2"}`
				first := withPageInfo(t, walk.first, pageInfoAfterC1)
				ownAfter, ownLast := withPageInfo(t, walk.first, c2), withPageInfo(t, walk.first, info)
				rollupAfter, rollupLast := withPageInfo(t, githubRollupPage, c2), withPageInfo(t, githubRollupPage, info)
				h := githubNewHarness(t, nil)
				// A later page answers the operation asked in its own shape, the
				// same position in both, so that a walk asking the pull request
				// again reads the position under test.
				sent := githubChecksPagerBy(t, h, func(n int, got githubSent) string {
					after, last := ownAfter, ownLast
					if got.OperationName == "CommitRollup" {
						after, last = rollupAfter, rollupLast
					}
					switch {
					case n == 1:
						return first
					case n == 2 && name == "an_earlier_cursor":
						return after
					}
					return last
				})
				pages := 2
				if name == "an_earlier_cursor" {
					pages = 3
				}
				var fe *Error
				if _, err := walk.read(h.client); !errors.As(err, &fe) || fe.Code != CodeAnswerMismatch || len(sent()) != pages {
					t.Errorf("a walk whose page %d answers %s = %v after %d page(s), want %s and no page after it", pages, info, err, len(sent()), CodeAnswerMismatch)
				}
			})
		}
	}
}

func TestTheCheckWalksReadEveryLaterPageAtTheCommitTheFirstAnswered(t *testing.T) {
	const pushed = "9d3c5e7a1f2b4068ce91d0a7b3f5e2c4a6b8d0f1"
	commit := `{"data":{"rateLimit":{"cost":1},"repository":{"databaseId":7,"nameWithOwner":"example/example","object":{"__typename":"Commit","id":"` + githubTestCommitID + `","oid":"` + githubTestSHA + `",`
	for _, walk := range githubCheckWalks(t) {
		for _, test := range []struct {
			name, page string
			refused    bool
		}{
			{name: "the_same_commit", page: githubRollupPage},
			{name: "another_commit", page: strings.ReplaceAll(githubRollupPage, githubTestSHA, pushed), refused: true},
			{name: "another_connection", page: strings.Replace(githubRollupPage, githubTestCommitID, "C_8_"+githubTestSHA, 1), refused: true},
			{name: "no_rollup", page: commit + `"statusCheckRollup":null}}}}`, refused: true},
			{name: "no_contexts", page: commit + `"statusCheckRollup":{"contexts":null}}}}}`, refused: true},
		} {
			t.Run(walk.name+"/"+test.name, func(t *testing.T) {
				first := withPageInfo(t, walk.first, pageInfoAfterC1)
				h := githubNewHarness(t, nil)
				sent := githubChecksPager(t, h, func(n int) string {
					if n == 1 {
						return first
					}
					return test.page
				})
				_, err := walk.read(h.client)
				var fe *Error
				if refused := errors.As(err, &fe) && fe.Code == CodeAnswerMismatch; refused != test.refused || !test.refused && err != nil {
					t.Errorf("a walk whose second page answers %s = %v, want answer_mismatch %t", test.name, err, test.refused)
				}
				if len(sent()) != 2 {
					t.Fatalf("the walk sent %d page(s), want two", len(sent()))
				}
				if later := sent()[1]; later.OperationName != "CommitRollup" || later.Variables["ref"] != githubTestSHA || later.Variables["after"] != "c1" {
					t.Errorf("the second page sent %s %v, want CommitRollup at the first page's commit %s after c1", later.OperationName, later.Variables, githubTestSHA)
				}
			})
		}
	}
}

func TestTheCheckWalksGoOnOnlyFromACommitTheFirstPageNames(t *testing.T) {
	for _, walk := range githubCheckWalks(t) {
		t.Run(walk.name, func(t *testing.T) {
			first := strings.Replace(withPageInfo(t, walk.first, pageInfoAfterC1), `"id":"`+githubTestCommitID+`",`, "", 1)
			h := githubNewHarness(t, nil)
			sent := githubChecksPager(t, h, func(int) string { return first })
			var fe *Error
			if _, err := walk.read(h.client); !errors.As(err, &fe) || fe.Code != CodeAnswerMismatch || len(sent()) != 1 {
				t.Errorf("a walk whose first page says more follow and names no commit id = %v after %d page(s), want %s and no second page", err, len(sent()), CodeAnswerMismatch)
			}
		})
	}
}

func TestACheckPageCarryingErrorsEndsTheFoldWithNoVerdict(t *testing.T) {
	later := strings.TrimSuffix(withPageInfo(t, githubRollupPage, `"pageInfo":{"hasNextPage":true,"endCursor":"c2"}`), "}")
	for _, walk := range githubCheckWalks(t) {
		for _, test := range []struct {
			name, kind, path string
			want             PartialReason
		}{
			{name: "refused_at_the_rollup", kind: "FORBIDDEN", path: `["repository","object","statusCheckRollup"]`, want: PartialForbidden},
			{name: "refused_under_the_rollup", kind: "FORBIDDEN", path: `["repository","object","statusCheckRollup","contexts","nodes",0]`, want: PartialForbidden},
			{name: "a_failed_resolver", kind: "INTERNAL", path: `["repository","object","statusCheckRollup","contexts"]`, want: PartialGraphQLPartial},
		} {
			t.Run(walk.name+"/"+test.name, func(t *testing.T) {
				first := withPageInfo(t, walk.first, pageInfoAfterC1)
				page := later + `,"errors":[{"type":"` + test.kind + `","message":"m","path":` + test.path + `}]}`
				h := githubNewHarness(t, nil)
				sent := githubChecksPager(t, h, func(n int) string {
					if n == 1 {
						return first
					}
					return page
				})
				got, err := walk.read(h.client)
				if err != nil || got.partial == nil || got.partial.Reason != test.want || got.state != CheckUnknown || got.total != 0 {
					t.Errorf("a walk whose second page carries a %s error at %s = (%+v, %v), want %v with no verdict and no count", test.kind, test.path, got, err, test.want)
				}
				if len(sent()) != 2 || got.contexts > 1 {
					t.Errorf("the walk sent %d page(s) and holds %d context(s), want two pages and the first page's context alone", len(sent()), got.contexts)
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

// A marker's OmittedAtLeast claims a row left out only where the answer
// shows one: a count past the rows read, or hasNextPage true.
func TestGitLabMergeRequestMarkersReadAnUnstatedEndAsMore(t *testing.T) {
	for _, test := range []struct {
		field, name, count, info string
		omitted                  int
	}{
		{field: "labels", name: "unstated", count: "0", info: `{}`},
		{field: "labels", name: "more", count: "0", info: `{"hasNextPage":true}`, omitted: 1},
		{field: "labels", name: "a_count_past_the_rows", count: "3", info: `{}`, omitted: 3},
		{field: "reviewers", name: "unstated", info: `{}`},
		{field: "reviewers", name: "more", info: `{"hasNextPage":true}`, omitted: 1},
	} {
		field := test.field
		t.Run(field+"/"+test.name, func(t *testing.T) {
			node := gitlabPullNode("5", 42)
			from := `"` + field + `":{"count":0,"pageInfo":{"hasNextPage":false}`
			to := `"` + field + `":{"count":` + test.count + `,"pageInfo":` + test.info
			if field == "reviewers" {
				from, to = `"reviewers":{"pageInfo":{"hasNextPage":false}`, `"reviewers":{"pageInfo":`+test.info
			}
			re := regexp.MustCompile(regexp.QuoteMeta(from))
			if !re.MatchString(node) {
				t.Fatalf("Setup: the node holds no %s connection", field)
			}
			h := gitlabNewHarness(t, map[string]string{gitlabDocumentRoute + " PRList": gitlabPullsAnswer("gid://gitlab/Project/42", re.ReplaceAllLiteralString(node, to))})
			page, err := h.client.ListPRs(t.Context(), gitlabRepoRef(gitlabTestSelector))
			if err != nil || len(page.Items) != 1 {
				t.Fatalf("ListPRs = (%+v, %v), want one row", page, err)
			}
			if p := page.Items[0].Partial; p == nil || p.Reason != PartialPaginationCap || p.OmittedAtLeast != test.omitted {
				t.Errorf("a row whose %s answer %s = partial %+v, want %s omitting at least %d", field, test.info, p, PartialPaginationCap, test.omitted)
			}
			if field == "reviewers" && page.Items[0].Action.ChangesRequested != CountUnknown {
				t.Errorf("a row whose reviewers answer %s counts %d changes requested, want %d", test.info, page.Items[0].Action.ChangesRequested, CountUnknown)
			}
		})
	}
}

// An error beside the fold on a later page, at rateLimit, neither stops
// the walk nor marks it: the page answers nothing else than the commit.
func TestACheckPageWithAnErrorBesideTheFoldReadsOn(t *testing.T) {
	later := strings.Replace(strings.TrimSuffix(withPageInfo(t, githubRollupPage, `"pageInfo":{"hasNextPage":true,"endCursor":"c2"}`), "}"), `"rateLimit":{"cost":1}`, `"rateLimit":null`, 1)
	for _, walk := range githubCheckWalks(t) {
		t.Run(walk.name, func(t *testing.T) {
			first := withPageInfo(t, walk.first, pageInfoAfterC1)
			h := githubNewHarness(t, nil)
			sent := githubChecksPager(t, h, func(n int) string {
				switch n {
				case 1:
					return first
				case 2:
					return later + `,"errors":[{"type":"FORBIDDEN","message":"m","path":["rateLimit"]}]}`
				}
				return githubRollupPage
			})
			got, err := walk.read(h.client)
			if err != nil || got.partial != nil || got.state != CheckPassing || got.total != 3 {
				t.Errorf("a walk whose second page carries an error at rateLimit = (%+v, %v), want the whole verdict, unmarked", got, err)
			}
			if len(sent()) != 3 || got.contexts != -1 && got.contexts != 3 {
				t.Errorf("the walk sent %d page(s) and holds %d context(s), want three of each", len(sent()), got.contexts)
			}
		})
	}
}
