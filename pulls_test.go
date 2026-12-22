package forgeapi

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

// Expected values come from each forge's pull request sources at its pin:
// GitHub's GraphQL schema (PullRequest, MergeableState, MergeStateStatus,
// PullRequestReviewState, the rollup's per-state counts); GitLab v19.6.3-ee
// app/graphql/types/merge_request_type.rb (:67 iid, :76 projectId, :155
// detailedMergeStatus, :314 approvedBy), project_type.rb:24 (id) and
// merge_requests/detailed_merge_status_enum.rb; Gitea v1.27.3 and Forgejo
// v17.0.3 modules/structs/pull.go (PRBranchInfo.RepoID) and
// pull_review.go (ReviewStateType), routers/api/v1/repo/pull.go:71-81.

// githubPullNode is one PRList or PRRead node: open, mergeable and clean,
// its rollup answering nodes with count arrays counts and a further page at
// end where end is not empty.
func githubPullNode(counts, end string, nodes ...string) string {
	return `{"number":1,"title":"t","body":"b","url":"https://github.example/pull/1","createdAt":"2026-01-01T00:00:00Z","updatedAt":"2026-01-02T00:00:00Z",` +
		`"isDraft":false,"state":"OPEN","author":{"__typename":"Bot","login":"ci"},"headRefName":"f","headRepository":{"nameWithOwner":"fork/example"},` +
		`"baseRefName":"main","headRefOid":"` + githubTestSHA + `","mergeable":"MERGEABLE","mergeStateStatus":"HAS_HOOKS","autoMergeRequest":{"enabledAt":"2026-01-02T00:00:00Z"},` +
		`"labels":{"totalCount":0,"nodes":[]},"totalCommentsCount":4,` +
		`"latestOpinionatedReviews":{"totalCount":2,"nodes":[{"state":"APPROVED"},{"state":"CHANGES_REQUESTED"}]},` +
		`"commits":{"nodes":[{"commit":{"id":"` + githubTestCommitID + `","oid":"` + githubTestSHA + `","statusCheckRollup":{"contexts":{"totalCount":9,` + counts +
		`,"pageInfo":{"hasNextPage":` + strconv.FormatBool(end != "") + `,"endCursor":"` + end + `"},"nodes":[` + strings.Join(nodes, ",") + `]}}}}]}}`
}

// githubPullsAnswer is a PRList answer from the repository named, id 7.
func githubPullsAnswer(name string, rows ...string) string {
	return `{"data":{"rateLimit":{"cost":1},"repository":{"databaseId":7,"nameWithOwner":"` + name + `","pullRequests":{"totalCount":` +
		strconv.Itoa(len(rows)) + `,"pageInfo":{"hasNextPage":false,"endCursor":""},"nodes":[` + strings.Join(rows, ",") + `]}}}}`
}

const githubNinePassing = `"checkRunCountsByState":[{"state":"SKIPPED","count":1}],"statusContextCountsByState":[{"state":"SUCCESS","count":8}]`

func TestGitHubListPRsFoldsEachRowExactlyFromItsCounts(t *testing.T) {
	h := githubNewHarness(t, map[string]string{githubGraphQLRoute: githubPullsAnswer("Example/Example",
		githubPullNode(githubNinePassing, "c1", `{"__typename":"StatusContext","context":"ci","state":"SUCCESS"}`))})
	page, err := h.client.ListPRs(t.Context(), githubTestRef(), WithState(ListStateAll))
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("ListPRs = (%+v, %v), want one row", page, err)
	}
	got := page.Items[0]
	if a := got.Action; a.Checks != CheckPassing || a.ChecksPassing != 8 || a.ChecksSkipped != 1 || a.ChecksTotal != 9 {
		t.Errorf("ListPRs row checks = %+v, want passing over the whole collection's 8 passing and 1 skipped", a)
	}
	if got.Partial == nil || got.Partial.Reason != PartialPaginationCap {
		t.Errorf("ListPRs row Partial = %+v, want the page cap on the names past the first", got.Partial)
	}
	if a := got.Action; a.Mergeable != SupportYes || a.MergeBlocked != MergeBlockNone || a.AutoMergeArmed != SupportYes || a.Approvals != 1 || a.ChangesRequested != 1 {
		t.Errorf("ListPRs row action = %+v, want mergeable, HAS_HOOKS read as nothing blocking, armed, one approval and one change request", a)
	}
	if got.RepoForgeID != 7 || page.RepoForgeID != 7 || page.Moved != nil || got.AuthorKind != AccountKindBot || got.Comments != 4 {
		t.Errorf("ListPRs = row %+v page id %d moved %+v, want id 7 from databaseId, no move for a name differing in case alone", got, page.RepoForgeID, page.Moved)
	}
	if got.SourceRepo.Selector != "fork/example" || page.Total == nil || *page.Total != 1 {
		t.Errorf("ListPRs = source %+v total %v, want the fork and totalCount", got.SourceRepo, page.Total)
	}
	vars := githubSearchSent(t, h)
	if vars["states"] != nil || vars["first"] != float64(30) || vars["mergeState"] != true || vars["reviews"] != true {
		t.Errorf("ListPRs sent %v, want every state, 30 a page, the merge state and reviews read", vars)
	}
}

func TestGitHubListPRsLeavesOutWhatItWasAskedNotToRead(t *testing.T) {
	h := githubNewHarness(t, map[string]string{githubGraphQLRoute: githubPullsAnswer("example/example", githubPullNode(githubNinePassing, ""))})
	page, err := h.client.ListPRs(t.Context(), githubTestRef(), WithMergeState(false), WithReviews(false), WithState(ListStateMerged))
	if err != nil {
		t.Fatalf("ListPRs = %v, want the page", err)
	}
	if a := page.Items[0].Action; a.Mergeable != SupportUnknown || a.MergeBlocked != MergeBlockUnknown || a.Approvals != CountUnknown || a.ChangesRequested != CountUnknown {
		t.Errorf("ListPRs row action = %+v, want the merge state and review counts unknown", a)
	}
	vars := githubSearchSent(t, h)
	if s, _ := vars["states"].([]any); len(s) != 1 || s[0] != "MERGED" || vars["mergeState"] != false || vars["reviews"] != false {
		t.Errorf("ListPRs sent %v, want MERGED and neither selection", vars)
	}
}

func TestGitHubListPRsMarksARowWhoseChecksCarriedErrors(t *testing.T) {
	for kind, want := range map[string]PartialReason{"FORBIDDEN": PartialForbidden, "INTERNAL": PartialGraphQLPartial} {
		t.Run(kind, func(t *testing.T) {
			answer := strings.TrimSuffix(githubPullsAnswer("example/example", githubPullNode(githubNinePassing, ""), githubPullNode(githubNinePassing, "")), "}") +
				`,"errors":[{"type":"` + kind + `","message":"Resource not accessible","path":["repository","pullRequests","nodes",1,"commits","nodes",0,"commit","statusCheckRollup"]}]}`
			h := githubNewHarness(t, map[string]string{githubGraphQLRoute: answer})
			page, err := h.client.ListPRs(t.Context(), githubTestRef())
			if err != nil || len(page.Items) != 2 {
				t.Fatalf("ListPRs = (%+v, %v), want two rows", page, err)
			}
			if r := page.Items[1]; r.Partial == nil || r.Partial.Reason != want || r.Action.Checks != CheckUnknown || r.Action.ChecksTotal != 0 {
				t.Errorf("ListPRs row whose rollup carried a %s error = %+v, want %v with no verdict and no count", kind, r, want)
			}
			if r := page.Items[0]; r.Partial != nil || r.Action.Checks != CheckPassing || page.Partial != nil {
				t.Errorf("ListPRs = row 0 %+v page %+v, want the other row whole and the page unmarked", r, page.Partial)
			}
		})
	}
}

func TestGitHubReadPRReadsARollupCarryingErrorsWithNoVerdict(t *testing.T) {
	answer := `{"data":{"rateLimit":{"cost":1},"repository":{"databaseId":7,"nameWithOwner":"example/example","pullRequest":` + githubPullNode(githubNinePassing, "") +
		`}},"errors":[{"type":"INTERNAL","message":"m","path":["repository","pullRequest","commits","nodes",0,"commit","statusCheckRollup","checkRunCountsByState"]}]}`
	h := githubNewHarness(t, map[string]string{githubGraphQLRoute: answer})
	got, err := h.client.ReadPR(t.Context(), githubTestRef(), PRRef{Number: 1})
	if err != nil || got.Partial == nil || got.Partial.Reason != PartialGraphQLPartial || got.Action.Checks != CheckUnknown || got.Action.ChecksTotal != 0 {
		t.Errorf("ReadPR whose rollup carried an error = (%+v, %v), want graphql_partial with no verdict and no count", got, err)
	}
}

func TestGitHubAPullRequestWhoseLastCommitIsNotItsHeadIsRefused(t *testing.T) {
	node := strings.Replace(githubPullNode(githubNinePassing, ""), `"headRefOid":"`+githubTestSHA, `"headRefOid":"9d3c5e7a1f2b4068ce91d0a7b3f5e2c4a6b8d0f1`, 1)
	for name, read := range map[string]func(*Client) error{
		"read": func(c *Client) error {
			_, err := c.ReadPR(t.Context(), githubTestRef(), PRRef{Number: 1})
			return err
		},
		"list": func(c *Client) error {
			_, err := c.ListPRs(t.Context(), githubTestRef())
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			answer := githubPullsAnswer("example/example", node)
			if name == "read" {
				answer = `{"data":{"rateLimit":{"cost":1},"repository":{"databaseId":7,"nameWithOwner":"example/example","pullRequest":` + node + `}}}`
			}
			h := githubNewHarness(t, map[string]string{githubGraphQLRoute: answer})
			var fe *Error
			if err := read(h.client); !errors.As(err, &fe) || fe.Code != CodeAnswerMismatch {
				t.Errorf("a pull request whose last commit is not its head = %v, want %s", err, CodeAnswerMismatch)
			}
		})
	}
}

func TestGitHubListPRsNamesTheNewHomeOfARenamedRepository(t *testing.T) {
	h := githubServedHarness(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.EscapedPath() {
		case "/api/graphql":
			githubWrite(t, w, githubPullsAnswer("other/renamed"))
		case "/api/v3/repositories/7":
			githubWrite(t, w, `{"id":7,"full_name":"other/renamed","owner":{"login":"other","id":8,"type":"Organization"}}`)
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	})
	page, err := h.client.ListPRs(t.Context(), githubTestRef())
	if err != nil || page.Moved == nil || page.Moved.ForgeID != 7 || page.Moved.To == nil || page.Moved.To.Ref.Selector != "other/renamed" || page.RepoForgeID != 7 {
		t.Errorf("ListPRs of a renamed repository = (%+v, %v), want its new home and id 7", page, err)
	}
}

func TestGitHubReadPRFollowsItsChecksToTheBound(t *testing.T) {
	const counts = `"checkRunCountsByState":[],"statusContextCountsByState":[{"state":"FAILURE","count":300}]`
	first := `{"data":{"rateLimit":{"cost":1},"repository":{"databaseId":7,"nameWithOwner":"example/example","pullRequest":` +
		githubPullNode(counts, "c1", `{"__typename":"StatusContext","context":"ci/1","state":"FAILURE"}`) + `}}}`
	pages := map[int]string{1: first}
	for n := 2; n <= DefaultStatusPages; n++ {
		pages[n] = githubRollupAnswer(counts, "c"+strconv.Itoa(n), `{"__typename":"StatusContext","context":"ci/`+strconv.Itoa(n)+`","state":"FAILURE"}`)
	}
	h := githubNewHarness(t, nil)
	sent := githubChecksPager(t, h, func(n int) string { return pages[n] })
	got, err := h.client.ReadPR(t.Context(), githubTestRef(), PRRef{Number: 1})
	if err != nil {
		t.Fatalf("ReadPR = %v, want the pull request", err)
	}
	if len(sent()) != DefaultStatusPages || sent()[0].OperationName != "PRReadEnterprise" {
		t.Fatalf("ReadPR sent %d document(s), the first %s, want %d, the pull request read first", len(sent()), sent()[0].OperationName, DefaultStatusPages)
	}
	for n, later := range sent()[1:] {
		if later.OperationName != "CommitRollup" || later.Variables["ref"] != githubTestSHA || later.Variables["after"] != "c"+strconv.Itoa(n+1) {
			t.Errorf("ReadPR page %d sent %s %v, want CommitRollup at the head commit after the last page's cursor", n+2, later.OperationName, later.Variables)
		}
	}
	if got.Action.Checks != CheckFailing || got.Action.ChecksFailing != 300 || got.Partial == nil || got.Partial.Reason != PartialPaginationCap {
		t.Errorf("ReadPR = %+v partial %+v, want failing over the whole collection and the names capped", got.Action, got.Partial)
	}
	moved := map[int]string{1: first, 2: strings.NewReplacer(`"databaseId":7`, `"databaseId":8`, githubTestCommitID, "C_8_"+githubTestSHA).Replace(pages[2])}
	sent = githubChecksPager(t, h, func(n int) string { return moved[n] })
	var fe *Error
	if _, err := h.client.ReadPR(t.Context(), githubTestRef(), PRRef{Number: 1}); !errors.As(err, &fe) || fe.Code != CodeAnswerMismatch || len(sent()) != 2 {
		t.Errorf("ReadPR whose second page names another repository = %v after %d page(s), want %s after two", err, len(sent()), CodeAnswerMismatch)
	}
}

func TestGitHubReadPRTellsAMissingNumberFromAnUnseenRepository(t *testing.T) {
	for name, test := range map[string]struct {
		answer, code string
	}{
		"no_pull_request": {`{"data":{"rateLimit":{"cost":1},"repository":{"databaseId":7,"nameWithOwner":"example/example","pullRequest":null}}}`, CodePRNotFound},
		"no_repository":   {`{"data":{"rateLimit":{"cost":1},"repository":null},"errors":[{"type":"NOT_FOUND","path":["repository"],"message":"Could not resolve"}]}`, CodeRepoOrPRNotVisible},
	} {
		t.Run(name, func(t *testing.T) {
			h := githubNewHarness(t, map[string]string{githubGraphQLRoute: test.answer})
			var fe *Error
			if _, err := h.client.ReadPR(t.Context(), githubTestRef(), PRRef{Number: 9}); !errors.As(err, &fe) || fe.Code != test.code {
				t.Errorf("ReadPR = %v, want %s", err, test.code)
			}
		})
	}
}

func TestGitHubMapsEveryMergeStateItsSchemaDeclares(t *testing.T) {
	for _, member := range []string{"BEHIND", "BLOCKED", "CLEAN", "DIRTY", "DRAFT", "HAS_HOOKS", "UNKNOWN", "UNSTABLE"} {
		if _, ok := githubMergeStates[githubMember(member)]; !ok {
			t.Errorf("githubMergeStates has no row for MergeStateStatus %s", member)
		}
	}
	for _, member := range []string{"CONFLICTING", "MERGEABLE", "UNKNOWN"} {
		if _, ok := githubMergeable[githubMember(member)]; !ok {
			t.Errorf("githubMergeable has no row for MergeableState %s", member)
		}
	}
	for _, member := range []string{"CLOSED", "MERGED", "OPEN"} {
		if _, ok := githubPRStates[githubMember(member)]; !ok {
			t.Errorf("githubPRStates has no row for PullRequestState %s", member)
		}
	}
}

// gitlabPullNode is one PRList or PRRead node of project projectID.
func gitlabPullNode(iid string, projectID int) string {
	return `{"iid":"` + iid + `","projectId":` + strconv.Itoa(projectID) + `,"title":"t","description":"b","webUrl":"https://gitlab.example/-/merge_requests/1",` +
		`"createdAt":"2026-01-01T00:00:00Z","updatedAt":"2026-01-02T00:00:00Z","state":"opened","draft":true,"author":{"username":"ci","bot":true},` +
		`"sourceBranch":"f","sourceProject":{"fullPath":"example/group/example"},"targetBranch":"main","diffHeadSha":"` + githubTestSHA + `",` +
		`"mergeable":false,"detailedMergeStatus":"NOT_APPROVED","autoMergeEnabled":true,"labels":{"count":0,"pageInfo":{"hasNextPage":false},"nodes":[]},` +
		`"userNotesCount":2,"approvedBy":{"count":1},"reviewers":{"pageInfo":{"hasNextPage":false},"nodes":[{"mergeRequestInteraction":{"reviewState":"REQUESTED_CHANGES"}}]},` +
		`"headPipeline":{"status":"RUNNING"}}`
}

// gitlabPullsAnswer is a PRList answer from the project with global id gid.
func gitlabPullsAnswer(gid string, rows ...string) string {
	return `{"data":{"project":{"id":"` + gid + `","fullPath":"example/group/example","mergeRequests":{"pageInfo":{"hasNextPage":false,"endCursor":null},"nodes":[` +
		strings.Join(rows, ",") + `]}},"queryComplexity":{"score":9,"limit":250}}}`
}

func TestGitLabListPRsReadsEachRowAndItsProject(t *testing.T) {
	h := gitlabNewHarness(t, map[string]string{gitlabDocumentRoute + " PRList": gitlabPullsAnswer("gid://gitlab/Project/42", gitlabPullNode("5", 42))})
	page, err := h.client.ListPRs(t.Context(), gitlabRepoRef(gitlabTestSelector))
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("ListPRs = (%+v, %v), want one row", page, err)
	}
	got := page.Items[0]
	if got.Ref.Number != 5 || got.RepoForgeID != 42 || page.RepoForgeID != 42 || got.AuthorKind != AccountKindBot || !got.Draft || got.Comments != 2 {
		t.Errorf("ListPRs row = %+v page id %d, want iid 5, project 42, a bot's draft", got, page.RepoForgeID)
	}
	if a := got.Action; a.Checks != CheckPending || a.ChecksTotal != 0 || a.Mergeable != SupportNo || a.MergeBlocked != MergeBlockApprovals ||
		a.AutoMergeArmed != SupportYes || a.Approvals != 1 || a.ChangesRequested != 1 {
		t.Errorf("ListPRs row action = %+v, want a running pipeline with no count, not_approved read as missing approvals, armed, one approval and one change request", a)
	}
	if got.SourceRepo != gitlabRepoRef(gitlabTestSelector) {
		t.Errorf("ListPRs row source = %+v, want the project itself", got.SourceRepo)
	}
}

func TestGitLabListPRsRefusesAnAnswerOfAnotherProject(t *testing.T) {
	for name, test := range map[string]struct {
		answer, code string
	}{
		"an_id_of_another_form":    {gitlabPullsAnswer("gid://gitlab/Group/42"), CodeValidation},
		"a_row_of_another_project": {gitlabPullsAnswer("gid://gitlab/Project/42", gitlabPullNode("5", 43)), CodeAnswerMismatch},
	} {
		t.Run(name, func(t *testing.T) {
			h := gitlabNewHarness(t, map[string]string{gitlabDocumentRoute + " PRList": test.answer})
			var fe *Error
			if _, err := h.client.ListPRs(t.Context(), gitlabRepoRef(gitlabTestSelector)); !errors.As(err, &fe) || fe.Code != test.code {
				t.Errorf("ListPRs = %v, want %s", err, test.code)
			}
		})
	}
}

func TestGitLabReadPRAnswersANumberTheProjectLacksAsNotFound(t *testing.T) {
	h := gitlabNewHarness(t, map[string]string{gitlabDocumentRoute + " PRRead": `{"data":{"project":{"id":"gid://gitlab/Project/42","fullPath":"example/group/example","mergeRequest":null}}}`})
	var fe *Error
	if _, err := h.client.ReadPR(t.Context(), gitlabRepoRef(gitlabTestSelector), PRRef{Number: 9}); !errors.As(err, &fe) || fe.Code != CodePRNotFound {
		t.Errorf("ReadPR of a number the project lacks = %v, want %s", err, CodePRNotFound)
	}
}

func TestGitLabMapsEveryDetailedMergeStatusItsSchemaDeclares(t *testing.T) {
	// Each GraphQL name of app/graphql/types/merge_requests/
	// detailed_merge_status_enum.rb:9-74 and its ee/ prepend at v19.6.3-ee,
	// beside its REST value where the two differ, to the cause its
	// description names (doc/api/merge_requests.md:1331-1356).
	for member, want := range map[string]MergeBlockReason{
		"UNCHECKED": MergeBlockUnknown, "CHECKING": MergeBlockUnknown, "PREPARING": MergeBlockUnknown, "APPROVALS_SYNCING": MergeBlockUnknown,
		"MERGEABLE": MergeBlockNone, "COMMITS_STATUS": MergeBlockSourceBranch, "CI_MUST_PASS": MergeBlockChecksFailing,
		"CI_STILL_RUNNING": MergeBlockChecksRunning, "DISCUSSIONS_NOT_RESOLVED": MergeBlockDiscussions, "DRAFT_STATUS": MergeBlockDraft,
		"NOT_OPEN": MergeBlockNotOpen, "NOT_APPROVED": MergeBlockApprovals, "CONFLICT": MergeBlockConflicts, "NEED_REBASE": MergeBlockBehind,
		"LOCKED_PATHS": MergeBlockLockedPaths, "LOCKED_LFS_FILES": MergeBlockLockedFiles, "MERGE_TIME": MergeBlockMergeTime,
		"REQUESTED_CHANGES": MergeBlockChangesRequested, "SECURITY_POLICY_PIPELINE_CHECK": MergeBlockPolicyPipelines,
		"BLOCKED_STATUS": MergeBlockDependencies, "merge_request_blocked": MergeBlockDependencies,
		"EXTERNAL_STATUS_CHECKS": MergeBlockExternalChecks, "status_checks_must_pass": MergeBlockExternalChecks,
		"JIRA_ASSOCIATION": MergeBlockJiraIssue, "jira_association_missing": MergeBlockJiraIssue,
		"SECURITY_POLICIES_VIOLATIONS": MergeBlockPolicyViolations, "security_policy_violations": MergeBlockPolicyViolations,
		"TITLE_NOT_MATCHING": MergeBlockTitle, "title_regex": MergeBlockTitle,
	} {
		if got, ok := gitlabMergeStatuses[strings.ToLower(member)]; !ok || got != want {
			t.Errorf("gitlabMergeStatuses[%s] = (%v, %t), want %v", member, got, ok, want)
		}
	}
}

// giteaPullRow is one pull record of repository id repoID.
func giteaPullRow(number, repoID int, merged bool) string {
	return `{"number":` + strconv.Itoa(number) + `,"title":"t","state":"closed","merged":` + strconv.FormatBool(merged) + `,"mergeable":true,` +
		`"user":{"login":"u"},"comments":1,"review_comments":2,"created_at":"2026-01-01T00:00:00Z",` +
		`"head":{"ref":"f","sha":"` + githubTestSHA + `","repo_id":` + strconv.Itoa(repoID) + `,"repo":{"full_name":"example/example"}},` +
		`"base":{"ref":"main","repo_id":` + strconv.Itoa(repoID) + `,"repo":{"full_name":"example/example"}}}`
}

const (
	giteaPullsRoute  = "GET /api/v1/repos/example/example/pulls"
	giteaStatusRoute = "GET /api/v1/repos/example/example/commits/" + githubTestSHA + "/status"
)

func giteaReviewsRoute(n int) string {
	return "GET /api/v1/repos/example/example/pulls/" + strconv.Itoa(n) + "/reviews"
}

func TestGiteaListPRsFoldsEachRowAndNamesItsRepository(t *testing.T) {
	h := giteaNewHarness(t, map[string]string{
		giteaPullsRoute:  `[` + giteaPullRow(1, 9, true) + `,` + giteaPullRow(2, 9, false) + `]`,
		giteaStatusRoute: `{"sha":"` + githubTestSHA + `","statuses":[{"context":"ci","status":"success"}]}`,
		giteaReviewsRoute(1): `[{"id":1,"user":{"id":1},"state":"APPROVED"},{"id":2,"user":{"id":1},"state":"REQUEST_CHANGES"},` +
			`{"id":3,"user":{"id":2},"state":"APPROVED","stale":true},{"id":4,"user":{"id":3},"state":"COMMENT"}]`,
	})
	h.instance.answerHeader("X-Total-Count", "2")
	page, err := h.client.ListPRs(t.Context(), giteaTestRef(), WithState(ListStateMerged))
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("ListPRs(merged) = (%+v, %v), want the merged row alone", page, err)
	}
	got := page.Items[0]
	if got.State != PRStateMerged || got.RepoForgeID != 9 || page.RepoForgeID != 9 || got.Comments != 3 || page.Total != nil {
		t.Errorf("ListPRs(merged) = row %+v page id %d total %v, want merged, id 9, both comment counts and no total", got, page.RepoForgeID, page.Total)
	}
	if a := got.Action; a.Checks != CheckPassing || a.ChecksPassing != 1 || a.Approvals != 0 || a.ChangesRequested != 1 || a.AutoMergeArmed != SupportUnknown {
		t.Errorf("ListPRs row action = %+v, want the fold, the latest opinion of each reviewer with a stale one dropped", a)
	}
	if q := h.instance.queries[giteaPullsRoute]; q.Get("state") != "closed" || q.Get("sort") != "recentupdate" {
		t.Errorf("ListPRs sent %v, want state=closed and sort=recentupdate", q)
	}
}

func TestGiteaListPRsRefusesRowsOfTwoRepositories(t *testing.T) {
	h := giteaNewHarness(t, map[string]string{giteaPullsRoute: `[` + giteaPullRow(1, 9, false) + `,` + giteaPullRow(2, 8, false) + `]`})
	h.instance.answerHeader("X-Total-Count", "2")
	var fe *Error
	if _, err := h.client.ListPRs(t.Context(), giteaTestRef()); !errors.As(err, &fe) || fe.Code != CodeAnswerMismatch {
		t.Errorf("ListPRs whose rows name two repositories = %v, want %s", err, CodeAnswerMismatch)
	}
}

func TestGiteaListPRsWithNoRowReadsTheRepositoryOnce(t *testing.T) {
	h := giteaNewHarness(t, map[string]string{giteaPullsRoute: `[]`, "GET /api/v1/repos/example/example": `{"id":12,"full_name":"example/example"}`})
	h.instance.answerHeader("X-Total-Count", "0")
	page, err := h.client.ListPRs(t.Context(), giteaTestRef())
	if err != nil || page.RepoForgeID != 12 {
		t.Errorf("ListPRs of an empty page = (%+v, %v), want the repository read's id 12", page, err)
	}
	reads := 0
	for _, r := range h.instance.arrived() {
		if r == "GET /api/v1/repos/example/example" {
			reads++
		}
	}
	if reads != 1 {
		t.Errorf("ListPRs of an empty page read the repository %d time(s), want once", reads)
	}
}

func TestGiteaListPRsFoldsNoMoreRowsThanItsIntervalAdmits(t *testing.T) {
	rows := make([]string, 3)
	for i := range rows {
		rows[i] = giteaPullRow(i+1, 9, false)
	}
	routes := map[string]string{
		giteaPullsRoute:  `[` + strings.Join(rows, ",") + `]`,
		giteaStatusRoute: `{"sha":"` + githubTestSHA + `","statuses":[{"context":"ci","status":"success"}]}`,
	}
	h := giteaNewHarness(t, routes, WithStatusReadsPerInterval(2))
	h.instance.answerHeader("X-Total-Count", "3")
	page, err := h.client.ListPRs(t.Context(), giteaTestRef(), WithReviews(false))
	if err != nil {
		t.Fatalf("ListPRs = %v, want the page", err)
	}
	if p := page.Items[2].Partial; p == nil || p.Reason != PartialBudget || page.Items[2].Action.Checks != CheckUnknown {
		t.Errorf("ListPRs row 3 past a cap of 2 = %+v, want it marked budget with no verdict", page.Items[2])
	}
	cursor := h.client.BudgetState().RotationCursor
	if cursor == "" {
		t.Fatal("BudgetState().RotationCursor after two folds = empty, want the second row's key")
	}
	h = giteaNewHarness(t, routes, WithStatusReadsPerInterval(1), WithRotationCursor(cursor))
	h.instance.answerHeader("X-Total-Count", "3")
	page, err = h.client.ListPRs(t.Context(), giteaTestRef(), WithReviews(false))
	if err != nil || page.Items[2].Partial != nil || page.Items[0].Partial == nil {
		t.Errorf("ListPRs resumed after the second row = (%+v, %v), want the third row folded first", page.Items, err)
	}
}

func TestGiteaReadPRFoldsItsChecksAndReadsItsReviews(t *testing.T) {
	h := giteaNewHarness(t, map[string]string{
		"GET /api/v1/repos/example/example/pulls/4": giteaPullRow(4, 9, false),
		giteaStatusRoute:     `{"sha":"` + githubTestSHA + `","statuses":[{"context":"ci","status":"failure"}]}`,
		giteaReviewsRoute(4): `[{"id":1,"user":{"id":1},"state":"APPROVED"}]`,
	})
	h.instance.answerHeader("X-Total-Count", "1")
	got, err := h.client.ReadPR(t.Context(), giteaTestRef(), PRRef{Number: 4})
	if err != nil || got.Action.Checks != CheckFailing || got.Action.Approvals != 1 || got.RepoForgeID != 9 {
		t.Errorf("ReadPR = (%+v, %v), want failing checks, one approval, id 9", got, err)
	}
	got, err = h.client.ReadPR(t.Context(), giteaTestRef(), PRRef{Number: 4}, WithReviews(false))
	if err != nil || got.Action.Approvals != CountUnknown {
		t.Errorf("ReadPR(WithReviews(false)) = (%+v, %v), want the review counts unknown", got.Action, err)
	}
}

// refusedWith reports whether err is this library's refusal with code.
func refusedWith(err error, code string) bool {
	var fe *Error
	return errors.As(err, &fe) && fe.Code == code
}

func TestThePullRequestChoicesAreRefusedOnEveryOtherList(t *testing.T) {
	h := giteaNewHarness(t, nil)
	for name, test := range map[string]struct {
		opt  ListOption
		code string
	}{
		"merge_state": {WithMergeState(true), CodeListMergeStateInvalid},
		"reviews":     {WithReviews(true), CodeListReviewsInvalid},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := h.client.ListIssues(t.Context(), giteaTestRef(), test.opt); !refusedWith(err, test.code) {
				t.Errorf("ListIssues(%s) = %v, want %s", name, err, test.code)
			}
			if _, err := h.client.ListLabels(t.Context(), giteaTestRef(), test.opt); !refusedWith(err, test.code) {
				t.Errorf("ListLabels(%s) = %v, want %s", name, err, test.code)
			}
		})
	}
	if _, err := h.client.ListPRs(t.Context(), giteaTestRef(), WithLabels("bug")); !refusedWith(err, CodeRequestInvalid) {
		t.Errorf("ListPRs(WithLabels) = %v, want %s", err, CodeRequestInvalid)
	}
	if len(h.instance.arrived()) != 0 {
		t.Errorf("the refused lists sent %v, want nothing", h.instance.arrived())
	}
}

func TestGitHubCountsAPullRequestStateOutsideItsSchema(t *testing.T) {
	row := strings.Replace(githubPullNode(githubNinePassing, ""), `"state":"OPEN"`, `"state":"QUEUED"`, 1)
	h := githubNewHarness(t, map[string]string{githubGraphQLRoute: githubPullsAnswer("example/example", row)})
	page, err := h.client.ListPRs(t.Context(), githubTestRef())
	if err != nil || page.Items[0].State != PRStateUnknown {
		t.Fatalf("ListPRs of a row in state QUEUED = (%+v, %v), want PRStateUnknown", page.Items, err)
	}
	if n := h.spy.times("UnknownEnumValue:pull request state (document)"); n != 1 {
		t.Errorf("UnknownEnumValue for the pull request state fired %d time(s), want 1", n)
	}
}

func TestGiteaListPRsUnderAZeroClockAllowanceFoldsNoRow(t *testing.T) {
	h := giteaNewHarness(t, map[string]string{giteaPullsRoute: `[` + giteaPullRow(1, 9, false) + `]`}, WithStatusTimePerInterval(0))
	h.instance.answerHeader("X-Total-Count", "1")
	page, err := h.client.ListPRs(t.Context(), giteaTestRef())
	if err != nil || page.Items[0].Partial == nil || page.Items[0].Partial.Reason != PartialBudget {
		t.Errorf("ListPRs under WithStatusTimePerInterval(0) = (%+v, %v), want the row marked budget", page.Items, err)
	}
	for _, r := range h.instance.arrived() {
		if strings.Contains(r, "/status") || strings.Contains(r, "/reviews") {
			t.Errorf("ListPRs under WithStatusTimePerInterval(0) sent %s, want no fold read", r)
		}
	}
}
