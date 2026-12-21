package forgeapi

import (
	"errors"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3/internal/gitlabwire"
	"github.com/cplieger/forgeapi/v3/internal/relay"
)

// GraphQL answers a failed non-null field by nulling its nearest nullable
// parent while the error names the field, so these rows place each error
// under the node that came back null.

func TestGitHubCommitStatusTellsACommitAnErrorNulledFromNoCommit(t *testing.T) {
	head, _, _ := strings.Cut(githubRollupPage, `"object":{"__typename":"Commit"`)
	for _, test := range []struct {
		name, err string
		code      string
	}{
		{name: "an_error_at_the_commit", err: githubDocErr("INTERNAL", `["repository","object"]`)},
		{name: "an_error_under_the_commit", err: githubDocErr("INTERNAL", `["repository","object","oid"]`)},
		{name: "an_error_with_no_path", err: githubDocErr("INTERNAL", "")},
		{name: "a_not_found_at_the_commit", err: githubDocErr("NOT_FOUND", `["repository","object"]`), code: CodeRefInvalid},
		{name: "an_error_beside_the_commit", err: githubDocErr("INTERNAL", `["rateLimit"]`), code: CodeRefInvalid},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := githubNewHarness(t, map[string]string{githubGraphQLRoute: githubWithErrors(head+`"object":null}}}`, test.err)})
			_, err := h.client.CommitStatus(t.Context(), githubTestRef(), "main")
			var fe *Error
			if !errors.As(err, &fe) || fe.Code != test.code || (test.code == "" && !strings.Contains(err.Error(), "could not resolve the commit")) {
				t.Errorf("CommitStatus with a null commit and %s = %v, want code %q", test.name, err, test.code)
			}
		})
	}
}

func TestTheCheckWalksJudgeALaterPageBeforeTheyReadItsCommitAsLost(t *testing.T) {
	tree := strings.Replace(githubRollupPage, `"object":{"__typename":"Commit"`, `"object":{"__typename":"Tree"`, 1)
	unnamed := strings.Replace(githubRollupPage, `"nameWithOwner":"example/example"`, `"nameWithOwner":""`, 1)
	nulled, _, _ := strings.Cut(githubRollupPage, `"object":{"__typename":"Commit"`)
	for _, walk := range githubCheckWalks(t) {
		for _, test := range []struct {
			name, page string
			code       string
		}{
			{name: "an_error_under_the_commit", page: githubWithErrors(nulled+`"object":null}}}`, githubDocErr("INTERNAL", `["repository","object","id"]`))},
			{name: "another_object_beside_an_error", page: githubWithErrors(tree, githubDocErr("INTERNAL", "")), code: CodeAnswerMismatch},
			{name: "a_repository_without_its_name", page: githubWithErrors(unnamed, githubDocErr("INTERNAL", "")), code: CodeValidation},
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
				if code := ""; errors.As(err, &fe) {
					code = fe.Code
					if code != test.code || len(*sent) != 2 {
						t.Fatalf("a second page with %s = %v after %d page(s), want code %q", test.name, err, len(*sent), test.code)
					}
				} else if test.code != "" || err != nil {
					t.Fatalf("a second page with %s = %v, want code %q", test.name, err, test.code)
				}
				if test.code == "" && (got.partial == nil || got.partial.Reason != PartialGraphQLPartial || got.state != CheckUnknown || got.contexts > 1) {
					t.Errorf("a second page whose commit an error nulled = %+v, want graphql_partial, no verdict, the first page's context kept", got)
				}
			})
		}
	}
}

func TestGitHubReadPRTellsAPullRequestAnErrorNulledFromNoPullRequest(t *testing.T) {
	answer := `{"data":{"rateLimit":{"cost":1},"repository":{"databaseId":7,"nameWithOwner":"example/example","pullRequest":null}}}`
	for _, test := range []struct {
		name, err string
		code      string
	}{
		{name: "an_error_under_it", err: githubDocErr("INTERNAL", `["repository","pullRequest","title"]`)},
		{name: "a_not_found_at_it", err: githubDocErr("NOT_FOUND", `["repository","pullRequest"]`), code: CodePRNotFound},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := githubNewHarness(t, map[string]string{githubGraphQLRoute: githubWithErrors(answer, test.err)})
			_, err := h.client.ReadPR(t.Context(), githubTestRef(), PRRef{Number: 1})
			var fe *Error
			if !errors.As(err, &fe) || fe.Code != test.code || (test.code == "" && !strings.Contains(err.Error(), "could not resolve the pull request")) {
				t.Errorf("ReadPR with a null pull request and %s = %v, want code %q", test.name, err, test.code)
			}
		})
	}
}

func TestGitHubAnErrorUnderTheHeadCommitEndsTheFold(t *testing.T) {
	pull := `{"data":{"rateLimit":{"cost":1},"repository":{"databaseId":7,"nameWithOwner":"example/example","pullRequest":` + githubPullNode(githubNinePassing, "c1") + `}}}`
	h := githubNewHarness(t, nil)
	sent := githubChecksPager(t, h, func(n int) string {
		if n == 1 {
			return githubWithErrors(pull, githubDocErr("INTERNAL", `["repository","pullRequest","commits","nodes",0,"commit","oid"]`))
		}
		return githubRollupPage
	})
	got, err := h.client.ReadPR(t.Context(), githubTestRef(), PRRef{Number: 1})
	if err != nil || got.Partial == nil || got.Partial.Reason != PartialGraphQLPartial || got.Action.Checks != CheckUnknown || got.Action.ChecksTotal != 0 || len(*sent) != 1 {
		t.Errorf("ReadPR with an error under its head commit = (%+v, %v) checks %v total %d after %d page(s), want the fold stopped at one page",
			got.Partial, err, got.Action.Checks, got.Action.ChecksTotal, len(*sent))
	}
}

func TestGitHubListPRsDropsARowAnErrorNulled(t *testing.T) {
	two := githubPullsAnswer("example/example", githubPullNode(githubNinePassing, ""), "null")
	t.Run("an_error_under_it", func(t *testing.T) {
		h := githubNewHarness(t, map[string]string{githubGraphQLRoute: githubWithErrors(two, githubDocErr("INTERNAL", `["repository","pullRequests","nodes",1,"title"]`))})
		page, err := h.client.ListPRs(t.Context(), githubTestRef())
		if err != nil || len(page.Items) != 1 || page.Items[0].Ref.Number != 1 || page.Partial == nil || page.Partial.Reason != PartialGraphQLPartial {
			t.Fatalf("ListPRs with a nulled row = (%+v, %v), want the one row and a graphql_partial page", page, err)
		}
		if r := page.Items[0]; r.Partial != nil || r.Action.Checks != CheckPassing {
			t.Errorf("ListPRs row 0 = %+v checks %v, want no marker and its verdict", r.Partial, r.Action.Checks)
		}
	})
	t.Run("no_error", func(t *testing.T) {
		h := githubNewHarness(t, map[string]string{githubGraphQLRoute: two})
		_, err := h.client.ListPRs(t.Context(), githubTestRef())
		var fe *Error
		if !errors.As(err, &fe) || fe.Code != CodeValidation {
			t.Errorf("ListPRs with a null row and no error = %v, want %s", err, CodeValidation)
		}
	})
}

func TestGitHubReviewTalliesAreUnknownWhereAnErrorNulledAReview(t *testing.T) {
	node := strings.Replace(githubPullNode(githubNinePassing, ""), `"nodes":[{"state":"APPROVED"},{"state":"CHANGES_REQUESTED"}]`, `"nodes":[{"state":"APPROVED"},null]`, 1)
	answer := `{"data":{"rateLimit":{"cost":1},"repository":{"databaseId":7,"nameWithOwner":"example/example","pullRequest":` + node + `}}}`
	h := githubNewHarness(t, map[string]string{githubGraphQLRoute: githubWithErrors(answer, githubDocErr("INTERNAL", `["repository","pullRequest","latestOpinionatedReviews","nodes",1,"state"]`))})
	got, err := h.client.ReadPR(t.Context(), githubTestRef(), PRRef{Number: 1})
	if err != nil || got.Action.Approvals != CountUnknown || got.Action.ChangesRequested != CountUnknown {
		t.Errorf("ReadPR with a nulled review = (approvals %d, changes %d, %v), want both unknown", got.Action.Approvals, got.Action.ChangesRequested, err)
	}
}

func TestGitLabChangesRequestedIsUnknownWhereAReviewerCameBackNull(t *testing.T) {
	requested := &struct {
		ReviewState string `json:"reviewState"`
	}{ReviewState: "REQUESTED_CHANGES"}
	for _, test := range []struct {
		name  string
		nodes []*gitlabwire.DocReviewer
		want  int
	}{
		{name: "every_reviewer", nodes: []*gitlabwire.DocReviewer{{ID: "a", Interaction: requested}, {ID: "b", Interaction: requested}}, want: 2},
		{name: "a_null_reviewer", nodes: []*gitlabwire.DocReviewer{{ID: "a", Interaction: requested}, nil}, want: CountUnknown},
		{name: "a_null_interaction", nodes: []*gitlabwire.DocReviewer{{ID: "a", Interaction: requested}, {ID: "b"}}, want: CountUnknown},
	} {
		t.Run(test.name, func(t *testing.T) {
			in := &gitlabwire.DocReviewers{Nodes: test.nodes, PageInfo: relay.PageInfo{HasNextPage: new(false)}}
			if got := gitlabChangesRequested(in); got != test.want {
				t.Errorf("gitlabChangesRequested(%s) = %d, want %d", test.name, got, test.want)
			}
		})
	}
}
