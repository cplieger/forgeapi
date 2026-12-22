package forgeapi

import (
	"errors"
	"strings"
	"testing"
)

// githubWithErrors is answer with the envelope errors errs beside its data.
func githubWithErrors(answer string, errs ...string) string {
	return strings.TrimSuffix(answer, "}") + `,"errors":[` + strings.Join(errs, ",") + `]}`
}

// githubDocErr is one envelope error of type kind, at path where it is not
// empty.
func githubDocErr(kind, path string) string {
	if path == "" {
		return `{"type":"` + kind + `","message":"m"}`
	}
	return `{"type":"` + kind + `","message":"m","path":` + path + `}`
}

// githubMarkersCounted is how many partial markers h counted, by reason.
func githubMarkersCounted(h *githubHarness) map[PartialReason]int {
	out := map[PartialReason]int{}
	for _, reason := range []PartialReason{PartialGraphQLPartial, PartialForbidden, PartialPaginationCap, PartialResultWindow} {
		if n := h.spy.times("PartialResult:" + reason.String()); n > 0 {
			out[reason] = n
		}
	}
	return out
}

const githubPullRollupPath = `["repository","pullRequest","commits","nodes",0,"commit","statusCheckRollup"]`

func TestGitHubAPullRequestPublishesOneMarkerCountedOnce(t *testing.T) {
	pull := `{"data":{"rateLimit":{"cost":1},"repository":{"databaseId":7,"nameWithOwner":"example/example","pullRequest":`
	for _, test := range []struct {
		name, node string
		errs       []string
		want       PartialReason
	}{
		{
			name: "a_refused_rollup_and_an_error_beside_it", node: githubPullNode(githubNinePassing, ""),
			errs: []string{githubDocErr("FORBIDDEN", githubPullRollupPath), githubDocErr("INTERNAL", `["repository","pullRequest","labels"]`)}, want: PartialGraphQLPartial,
		},
		{
			name: "a_refused_rollup_and_capped_review_requests", node: withMembers(githubPullNode(githubNinePassing, ""), githubRequests(3)),
			errs: []string{githubDocErr("FORBIDDEN", githubPullRollupPath)}, want: PartialForbidden,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := githubNewHarness(t, map[string]string{githubGraphQLRoute: githubWithErrors(pull+test.node+`}}}`, test.errs...)})
			got, err := h.client.ReadPR(t.Context(), githubTestRef(), PRRef{Number: 1})
			if err != nil || got.Partial == nil || got.Partial.Reason != test.want || got.Action.Checks != CheckUnknown {
				t.Fatalf("ReadPR = (%+v, %v), want one %v marker and no verdict", got.Partial, err, test.want)
			}
			if counted := githubMarkersCounted(h); len(counted) != 1 || counted[test.want] != 1 {
				t.Errorf("the markers counted = %v, want the one published, %v, once", counted, test.want)
			}
		})
	}
}

func TestGitHubListMyPRsMarksARowOnlyErrorOnTheRowAlone(t *testing.T) {
	row := withMembers(`{"__typename":"PullRequest",`+strings.TrimPrefix(githubPullNode(githubNinePassing, ""), "{"),
		`"repository":{"databaseId":9,"nameWithOwner":"other/elsewhere"}`)
	rollup := `["search","nodes",0,"commits","nodes",0,"commit","statusCheckRollup"]`
	for _, test := range []struct {
		name   string
		answer string
		rows   int
		page   PartialReason
	}{
		{name: "an_error_under_a_published_rollup", answer: githubWithErrors(githubPullSearch(2, row), githubDocErr("INTERNAL", rollup)), rows: 1, page: PartialResultWindow},
		{name: "a_row_dropped_beside_it", answer: githubWithErrors(githubPullSearch(2, row, "null"), githubDocErr("INTERNAL", rollup), githubDocErr("INTERNAL", `["search","nodes",1]`)), rows: 1, page: PartialGraphQLPartial},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := githubNewHarness(t, map[string]string{githubGraphQLRoute: test.answer})
			page, err := h.client.ListMyPRs(t.Context())
			if err != nil || len(page.Items) != test.rows {
				t.Fatalf("ListMyPRs = (%+v, %v), want %d row(s)", page, err, test.rows)
			}
			if r := page.Items[0]; r.Partial == nil || r.Partial.Reason != PartialGraphQLPartial || r.Action.Checks != CheckUnknown {
				t.Errorf("ListMyPRs row 0 = %+v, want graphql_partial with no verdict", r.Partial)
			}
			if page.Partial == nil || page.Partial.Reason != test.page {
				t.Errorf("ListMyPRs page marker = %+v, want %v", page.Partial, test.page)
			}
		})
	}
}

func TestGitHubAnErrorThatCanReachTheChecksEndsTheirFold(t *testing.T) {
	pull := `{"data":{"rateLimit":{"cost":1},"repository":{"databaseId":7,"nameWithOwner":"example/example","pullRequest":` + githubPullNode(githubNinePassing, "c1") + `}}}`
	for _, test := range []struct {
		name, path string
		stops      bool
	}{
		{name: "no_path", stops: true},
		{name: "the_repository", path: `["repository"]`, stops: true},
		{name: "the_pull_request", path: `["repository","pullRequest"]`, stops: true},
		{name: "its_commits", path: `["repository","pullRequest","commits"]`, stops: true},
		{name: "its_head_commit", path: `["repository","pullRequest","commits","nodes",0,"commit"]`, stops: true},
		{name: "its_labels", path: `["repository","pullRequest","labels"]`},
		{name: "the_rate_limit", path: `["rateLimit"]`},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := githubNewHarness(t, nil)
			sent := githubChecksPager(t, h, func(n int) string {
				if n == 1 {
					return githubWithErrors(pull, githubDocErr("INTERNAL", test.path))
				}
				return githubRollupPage
			})
			got, err := h.client.ReadPR(t.Context(), githubTestRef(), PRRef{Number: 1})
			if err != nil || got.Partial == nil || got.Partial.Reason != PartialGraphQLPartial {
				t.Fatalf("ReadPR with an error at %q = (%+v, %v), want graphql_partial", test.path, got.Partial, err)
			}
			if stopped := len(sent()) == 1 && got.Action.Checks == CheckUnknown && got.Action.ChecksTotal == 0; stopped != test.stops {
				t.Errorf("ReadPR with an error at %q sent %d page(s) for checks %v total %d, want the fold stopped %t", test.path, len(sent()), got.Action.Checks, got.Action.ChecksTotal, test.stops)
			}
		})
	}
}

func TestGitHubListPRsStopsTheFoldsAnErrorCanReach(t *testing.T) {
	two := githubPullsAnswer("example/example", githubPullNode(githubNinePassing, ""), githubPullNode(githubNinePassing, ""))
	for _, test := range []struct {
		name, path string
		stopped    []bool
	}{
		{name: "the_rows_list", path: `["repository","pullRequests"]`, stopped: []bool{true, true}},
		{name: "a_rows_head_commit", path: `["repository","pullRequests","nodes",1,"commits","nodes",0,"commit"]`, stopped: []bool{false, true}},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := githubNewHarness(t, map[string]string{githubGraphQLRoute: githubWithErrors(two, githubDocErr("INTERNAL", test.path))})
			page, err := h.client.ListPRs(t.Context(), githubTestRef())
			if err != nil || len(page.Items) != 2 {
				t.Fatalf("ListPRs = (%+v, %v), want two rows", page, err)
			}
			for i, want := range test.stopped {
				if r := page.Items[i]; (r.Action.Checks == CheckUnknown && r.Partial != nil) != want {
					t.Errorf("ListPRs row %d = checks %v marker %+v, want the fold stopped %t", i, r.Action.Checks, r.Partial, want)
				}
			}
			if marked := page.Partial != nil; marked != test.stopped[0] {
				t.Errorf("ListPRs page marker = %+v, want one %t", page.Partial, test.stopped[0])
			}
		})
	}
}

func TestTheCheckWalksTellACommitLostToAnErrorFromNoCommit(t *testing.T) {
	const object = `"object":{"__typename":"Commit"`
	lostAt := func(body string) string {
		head, _, _ := strings.Cut(body, object)
		return head + `"object":null}}}`
	}
	for _, walk := range githubCheckWalks(t) {
		for _, test := range []struct {
			name, page string
			refused    bool
		}{
			{name: "an_error_at_the_commit", page: githubWithErrors(lostAt(githubRollupPage), githubDocErr("INTERNAL", `["repository","object"]`))},
			{name: "no_error", page: lostAt(githubRollupPage), refused: true},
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
				got, err := walk.read(h.client)
				var fe *Error
				if refused := errors.As(err, &fe) && fe.Code == CodeAnswerMismatch; refused != test.refused || len(sent()) != 2 {
					t.Fatalf("a walk whose second page answers no commit (%s) = %v after %d page(s), want answer_mismatch %t", test.name, err, len(sent()), test.refused)
				}
				if !test.refused && (got.partial == nil || got.partial.Reason != PartialGraphQLPartial || got.state != CheckUnknown || got.contexts > 1) {
					t.Errorf("a walk whose second page lost its commit to an error = %+v, want graphql_partial, no verdict, the first page's context kept", got)
				}
			})
		}
	}
}

func TestGitHubCommitStatusReadsAFirstPageLostToAnErrorAsNoRefusalOfTheRef(t *testing.T) {
	head, _, _ := strings.Cut(githubRollupPage, `"object":{"__typename":"Commit"`)
	answer := githubWithErrors(head+`"object":null}}}`, githubDocErr("INTERNAL", `["repository","object"]`))
	h := githubNewHarness(t, map[string]string{githubGraphQLRoute: answer})
	_, err := h.client.CommitStatus(t.Context(), githubTestRef(), "main")
	var fe *Error
	if !errors.As(err, &fe) || fe.Code == CodeRefInvalid || !strings.Contains(err.Error(), "could not resolve the commit") {
		t.Errorf("CommitStatus whose commit an error left null = %v, want the upstream failure, not %s", err, CodeRefInvalid)
	}
}
