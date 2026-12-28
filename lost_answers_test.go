package forgeapi

import (
	"errors"
	"strings"
	"testing"
)

// GraphQL answers a field that failed by nulling its nearest nullable parent,
// the error naming the field
// (https://spec.graphql.org/October2021/#sec-Handling-Field-Errors). So a null
// beside an error is a value nobody could read, never one that is not there.

const (
	lostRepository = `{"data":{"rateLimit":{"cost":1},"repository":null}}`
	lostPull       = `{"data":{"rateLimit":{"cost":1},"repository":{"databaseId":7,"nameWithOwner":"example/example","pullRequest":null}}}`
	lostCommit     = `{"data":{"rateLimit":{"cost":1},"repository":{"databaseId":7,"nameWithOwner":"example/example","object":null}}}`
)

func TestGitHubAValueItCouldNotReadIsNeverAnsweredAsAbsent(t *testing.T) {
	commit := func(c *Client) error { _, err := c.CommitStatus(t.Context(), githubTestRef(), "main"); return err }
	read := func(c *Client) error { _, err := c.ReadPR(t.Context(), githubTestRef(), PRRef{Number: 1}); return err }
	status := func(c *Client) error {
		_, err := c.MergeStatus(t.Context(), githubTestRef(), PRRef{Number: 1}, 7)
		return err
	}
	list := func(c *Client) error { _, err := c.ListPRs(t.Context(), githubTestRef()); return err }
	for _, tc := range []struct {
		name, answer, code string
		call               func(*Client) error
		errs               []string
		unread             bool
	}{
		{name: "a_commit", answer: lostCommit, call: commit, errs: []string{githubDocErr("INTERNAL", `["repository","object","oid"]`)}},
		{name: "a_commit_with_no_path", answer: lostCommit, call: commit, errs: []string{githubDocErr("INTERNAL", "")}},
		{name: "a_commit_beside_an_absence", answer: lostCommit, call: commit, errs: []string{githubDocErr("NOT_FOUND", `["repository","object"]`), githubDocErr("INTERNAL", `["repository","object"]`)}},
		{name: "no_commit", answer: lostCommit, call: commit, code: CodeRefInvalid},
		{name: "a_commit_not_found", answer: lostCommit, call: commit, errs: []string{githubDocErr("NOT_FOUND", `["repository","object"]`)}, code: CodeRefInvalid},
		{name: "a_pull_request", answer: lostPull, call: read, errs: []string{githubDocErr("INTERNAL", `["repository","pullRequest","title"]`)}},
		{name: "no_pull_request", answer: lostPull, call: read, errs: []string{githubDocErr("NOT_FOUND", `["repository","pullRequest"]`)}, code: CodePRNotFound},
		{name: "a_repository_read", answer: lostRepository, call: read, errs: []string{githubDocErr("INTERNAL", "")}},
		{name: "a_repository_listed", answer: lostRepository, call: list, errs: []string{githubDocErr("INTERNAL", `["repository"]`)}},
		{name: "a_pull_request_nulled_by_a_missing_part", answer: lostPull, call: read, errs: []string{githubDocErr("NOT_FOUND", `["repository","pullRequest","author"]`)}},
		{name: "no_pull_request_beside_a_failed_rate_limit", answer: lostPull, call: read, errs: []string{githubDocErr("NOT_FOUND", `["repository","pullRequest"]`), githubDocErr("INTERNAL", `["rateLimit"]`)}, code: CodePRNotFound},
		{name: "a_merge_status", answer: lostPull, call: status, errs: []string{githubDocErr("NOT_FOUND", `["repository","pullRequest"]`)}, code: CodePRNotFound},
		{name: "a_merge_status_of_no_repository", answer: lostRepository, call: status, errs: []string{githubDocErr("NOT_FOUND", `["repository"]`)}, code: CodeRepoOrPRNotVisible},
		{name: "no_data_at_all", answer: `{"data":null}`, call: read, unread: true},
		{name: "no_repository", answer: lostRepository, call: list, errs: []string{githubDocErr("NOT_FOUND", `["repository"]`)}, code: CodeRepoOrPRNotVisible},
	} {
		t.Run(tc.name, func(t *testing.T) {
			answer := tc.answer
			if len(tc.errs) > 0 {
				answer = githubWithErrors(answer, tc.errs...)
			}
			h := githubNewHarness(t, map[string]string{githubGraphQLRoute: answer})
			err := tc.call(h.client)
			e, ok := errors.AsType[*Error](err)
			want := KindUpstream
			switch {
			case tc.unread:
				tc.code = CodeValidation
			case tc.code != "":
				want = KindNotFound
			}
			if !ok || e.Code != tc.code || e.Kind != want {
				t.Errorf("the call = %v, want %v with code %q", err, want, tc.code)
			}
		})
	}
}

// TestGitHubALaterPageOfChecksItCouldNotReadKeepsTheEarlierOnes: the error
// names a field of the commit, whose failure nulled the commit.
func TestGitHubALaterPageOfChecksItCouldNotReadKeepsTheEarlierOnes(t *testing.T) {
	for _, lost := range []string{githubDocErr("INTERNAL", `["repository","object","oid"]`), githubDocErr("NOT_FOUND", `["repository","object"]`)} {
		for _, walk := range githubCheckWalks(t) {
			first := withPageInfo(t, walk.first, pageInfoAfterC1)
			h := githubNewHarness(t, nil)
			sent := githubChecksPager(t, h, func(n int) string {
				if n == 1 {
					return first
				}
				return githubWithErrors(lostCommit, lost)
			})
			got, err := walk.read(h.client)
			if err != nil || len(sent()) != 2 || got.partial == nil || got.partial.Reason != PartialGraphQLPartial || got.state != CheckUnknown {
				t.Errorf("%s beside %s = (%+v, %v) after %d pages, want no verdict and the mark after 2", walk.name, lost, got, err, len(sent()))
			}
		}
	}
}

func TestGitHubARowWhoseChecksItCouldNotReadIsMarked(t *testing.T) {
	const commits = `"commits":{"nodes":[`
	node := githubPullNode(githubNinePassing, "")
	i := strings.Index(node, commits)
	if i < 0 {
		t.Fatal("Setup: the row holds no commits")
	}
	end := i + strings.Index(node[i:], `]}`)
	for depth, j := 0, i+len(commits); j < len(node); j++ {
		switch node[j] {
		case '{', '[':
			depth++
		case '}', ']':
			if depth == 0 {
				end, j = j, len(node)
			}
			depth--
		}
	}
	lost := node[:i+len(commits)] + "null" + node[end:]
	h := githubNewHarness(t, map[string]string{githubGraphQLRoute: githubWithErrors(githubPullsAnswer("example/example", lost),
		githubDocErr("INTERNAL", `["repository","pullRequests","nodes",0,"commits","nodes",0,"commit","oid"]`))})
	page, err := h.client.ListPRs(t.Context(), githubTestRef())
	if err != nil || len(page.Items) != 1 || page.Items[0].Partial == nil || page.Items[0].Action.Checks != CheckUnknown {
		t.Errorf("ListPRs = (%+v, %v), want the row marked with no verdict", page.Items, err)
	}
}

func TestGitHubListPRsLeavesOutARowItCouldNotReadAndSaysSo(t *testing.T) {
	two := githubPullsAnswer("example/example", "null", githubPullNode(githubNinePassing, ""))
	t.Run("beside_an_error", func(t *testing.T) {
		h := githubNewHarness(t, map[string]string{githubGraphQLRoute: githubWithErrors(two, githubDocErr("INTERNAL", `["repository","pullRequests","nodes",0,"title"]`))})
		page, err := h.client.ListPRs(t.Context(), githubTestRef())
		if err != nil || len(page.Items) != 1 || page.Items[0].Ref.Number != 1 || page.Partial == nil || page.Partial.Reason != PartialGraphQLPartial {
			t.Fatalf("ListPRs = (%+v, %v), want the one row and a page marked", page, err)
		}
		if r := page.Items[0]; r.Partial != nil || r.Action.Checks != CheckPassing {
			t.Errorf("the row after the lost one = %+v, checks %v, want it whole", r.Partial, r.Action.Checks)
		}
	})
	t.Run("with_no_error", func(t *testing.T) {
		h := githubNewHarness(t, map[string]string{githubGraphQLRoute: two})
		_, err := h.client.ListPRs(t.Context(), githubTestRef())
		if e, ok := errors.AsType[*Error](err); !ok || e.Code != CodeValidation {
			t.Errorf("ListPRs = %v, want %s", err, CodeValidation)
		}
	})
}

func TestGitHubListsLeaveOutARepositoryOrALabelTheyCouldNotRead(t *testing.T) {
	const info = `"pageInfo":{"hasNextPage":false},`
	h := githubNewHarness(t, map[string]string{githubGraphQLRoute: githubWithErrors(
		`{"data":{"rateLimit":{"cost":1},"repository":{"databaseId":7,"nameWithOwner":"example/example","labels":{"totalCount":2,`+info+`"nodes":[null,{"name":"bug"}]}}}}`,
		githubDocErr("INTERNAL", `["repository","labels","nodes",0,"name"]`),
	)})
	labels, err := h.client.ListLabels(t.Context(), githubTestRef())
	if err != nil || len(labels.Items) != 1 || labels.Items[0].Name != "bug" || labels.Partial == nil {
		t.Errorf("ListLabels = (%+v, %v), want the one label and a page marked", labels, err)
	}
	h = githubNewHarness(t, map[string]string{githubGraphQLRoute: githubWithErrors(
		`{"data":{"rateLimit":{"cost":1},"repositoryOwner":{"__typename":"Organization","databaseId":9,"login":"example","url":"https://github.example/example","repositories":{`+info+`"nodes":[null]}}}}`,
		githubDocErr("INTERNAL", `["repositoryOwner","repositories","nodes",0,"name"]`),
	)})
	repos, err := h.client.ListRepos(t.Context(), WithOwner("example"))
	if err != nil || len(repos.Items) != 0 || repos.Partial == nil {
		t.Errorf("ListRepos = (%+v, %v), want no row and a page marked", repos, err)
	}
}

func TestGitHubReviewsAreUnknownWhereOneCouldNotBeRead(t *testing.T) {
	const whole = `"nodes":[{"state":"APPROVED"},{"state":"CHANGES_REQUESTED"}]`
	node := githubPullNode(githubNinePassing, "")
	if !strings.Contains(node, whole) {
		t.Fatalf("Setup: the row holds no %s", whole)
	}
	for name, tc := range map[string]struct {
		nodes              string
		approvals, changes int
	}{
		"whole":    {whole, 1, 1},
		"one_lost": {`"nodes":[{"state":"APPROVED"},null]`, CountUnknown, CountUnknown},
	} {
		answer := strings.Replace(lostPull, `"pullRequest":null`, `"pullRequest":`+strings.Replace(node, whole, tc.nodes, 1), 1)
		h := githubNewHarness(t, map[string]string{githubGraphQLRoute: githubWithErrors(answer, githubDocErr("INTERNAL", `["repository","pullRequest","latestOpinionatedReviews","nodes",1,"state"]`))})
		got, err := h.client.ReadPR(t.Context(), githubTestRef(), PRRef{Number: 1})
		if a := got.Action; err != nil || a.Approvals != tc.approvals || a.ChangesRequested != tc.changes {
			t.Errorf("%s: ReadPR = (approvals %d, changes %d, %v), want %d and %d", name, a.Approvals, a.ChangesRequested, err, tc.approvals, tc.changes)
		}
	}
}

func TestGitLabAValueItCouldNotReadIsNeverAnsweredAsAbsent(t *testing.T) {
	const failed = `,"errors":[{"message":"Timeout on validation of query","path":["project"]}]}`
	project := `{"data":{"project":null}`
	pull := `{"data":{"project":{"id":"gid://gitlab/Project/42","fullPath":"example/group/example","mergeRequest":null}}`
	for _, tc := range []struct {
		name, document, answer, code string
	}{
		{name: "a_project_listed", document: "PRList", answer: project + failed},
		{name: "a_project_read", document: "PRRead", answer: project + failed},
		{name: "a_merge_request", document: "PRRead", answer: pull + failed},
		{name: "no_project_listed", document: "PRList", answer: project + `}`, code: CodeRepoOrPRNotVisible},
		{name: "no_project_read", document: "PRRead", answer: project + `}`, code: CodeRepoOrPRNotVisible},
		{name: "no_merge_request", document: "PRRead", answer: pull + `}`, code: CodePRNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := gitlabNewHarness(t, map[string]string{gitlabDocumentRoute + " " + tc.document: tc.answer})
			var err error
			if tc.document == "PRList" {
				_, err = h.client.ListPRs(t.Context(), gitlabRepoRef(gitlabTestSelector))
			} else {
				_, err = h.client.ReadPR(t.Context(), gitlabRepoRef(gitlabTestSelector), PRRef{Number: 5})
			}
			want := KindUpstream
			if tc.code != "" {
				want = KindNotFound
			}
			if e, ok := errors.AsType[*Error](err); !ok || e.Code != tc.code || e.Kind != want {
				t.Errorf("the call = %v, want %v with code %q", err, want, tc.code)
			}
		})
	}
}

func TestGitLabChangesRequestedIsUnknownWhereAReviewerCouldNotBeRead(t *testing.T) {
	const asked = `{"mergeRequestInteraction":{"reviewState":"REQUESTED_CHANGES"}}`
	for name, tc := range map[string]struct {
		nodes string
		want  int
	}{
		"two":              {`[` + asked + `,` + asked + `]`, 2},
		"none":             {`[]`, 0},
		"a_lost_reviewer":  {`[` + asked + `,null]`, CountUnknown},
		"a_lost_state":     {`[` + asked + `,{"mergeRequestInteraction":{"reviewState":null}}]`, CountUnknown},
		"a_lost_list":      {`null`, CountUnknown},
		"a_lost_interplay": {`[` + asked + `,{"mergeRequestInteraction":null}]`, CountUnknown},
	} {
		whole := gitlabPullNode("5", 42)
		row := strings.Replace(whole, `"nodes":[`+asked+`]`, `"nodes":`+tc.nodes, 1)
		if row == whole {
			t.Fatal("Setup: the row holds no such reviewers")
		}
		h := gitlabNewHarness(t, map[string]string{gitlabDocumentRoute + " PRList": gitlabPullsAnswer("gid://gitlab/Project/42", row)})
		page, err := h.client.ListPRs(t.Context(), gitlabRepoRef(gitlabTestSelector))
		if err != nil || len(page.Items) != 1 || page.Items[0].Action.ChangesRequested != tc.want {
			t.Errorf("%s: ListPRs = (%+v, %v), want %d", name, page.Items, err, tc.want)
		}
	}
}

func TestGitLabListPRsLeavesOutARowItCouldNotReadAndSaysSo(t *testing.T) {
	answer := gitlabPullsAnswer("gid://gitlab/Project/42", "null", gitlabPullNode("5", 42))
	h := gitlabNewHarness(t, map[string]string{gitlabDocumentRoute + " PRList": strings.TrimSuffix(answer, "}") + `,"errors":[{"message":"boom","path":["project","mergeRequests","nodes",0,"title"]}]}`})
	page, err := h.client.ListPRs(t.Context(), gitlabRepoRef(gitlabTestSelector))
	if err != nil || len(page.Items) != 1 || page.Items[0].Ref.Number != 5 || page.Partial == nil {
		t.Errorf("ListPRs = (%+v, %v), want the one row and a page marked", page, err)
	}
}

func TestGitLabAProjectItCouldNotReadIsNotGoneForARerun(t *testing.T) {
	h := gitlabNewHarness(t, map[string]string{gitlabDocumentRoute + " RerunHead": `{"data":{"project":null},"errors":[{"message":"boom","path":["project"]}]}`}, WithMutations(true))
	err := h.client.RerunFailedChecks(t.Context(), gitlabRepoRef(gitlabTestSelector), PRRef{Number: 5}, "")
	if e, ok := errors.AsType[*Error](err); !ok || e.Kind != KindUpstream {
		t.Errorf("RerunFailedChecks = %v, want %v", err, KindUpstream)
	}
}
