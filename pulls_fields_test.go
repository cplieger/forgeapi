package forgeapi

import (
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/giteawire"
)

// Expected values come from each forge's sources at its pin: GitHub's
// GraphQL schema (PullRequest's mergedAt, closedAt, lastEditedAt,
// publishedAt and reviewRequests; ReviewRequest.requestedReviewer;
// User.isViewer); GitLab v19.6.3-ee app/graphql/types/merge_request_type.rb
// (:29 closedAt, :72 mergedAt, :139 mergeAfter, :385 preparedAt, :292
// reviewers), merge_request_review_state_enum.rb, query_type.rb:78
// (currentUser) and lib/api/entities/merge_request.rb:24-49; Gitea v1.27.3
// modules/structs/pull.go, repo_branch.go:11-30, models/issues/pull.go:757-817,
// services/pull/merge.go:580-624 and services/pull/commit_status.go:26-70.

// withMembers appends raw JSON members to the object node.
func withMembers(node, fields string) string {
	return strings.TrimSuffix(node, "}") + "," + fields + "}"
}

// githubRequests is a reviewRequests selection of total requests whose nodes
// are the reviewers given.
func githubRequests(total int, reviewers ...string) string {
	return `"reviewRequests":{"totalCount":` + strconv.Itoa(total) + `,"nodes":[` + strings.Join(reviewers, ",") + `]}`
}

const (
	githubViewer   = `{"requestedReviewer":{"__typename":"User","isViewer":true}}`
	githubOther    = `{"requestedReviewer":{"__typename":"User","isViewer":false}}`
	githubTeamAsks = `{"requestedReviewer":{"__typename":"Team"}}`
)

func TestGitHubPullRequestsCarryTheirTimesAndTheAccountsReviewRequest(t *testing.T) {
	times := `"mergedAt":"2026-01-04T00:00:00Z","closedAt":"2026-01-04T00:00:00Z","lastEditedAt":"2026-01-03T00:00:00Z","publishedAt":"2026-01-01T00:00:00Z"`
	asked := withMembers(githubPullNode(githubNinePassing, ""), times+","+githubRequests(2, githubTeamAsks, githubViewer))
	others := withMembers(githubPullNode(githubNinePassing, ""), githubRequests(1, githubOther))
	ten := slices.Repeat([]string{githubOther}, 10)
	beyond := withMembers(githubPullNode(githubNinePassing, ""), githubRequests(12, ten...))
	h := githubNewHarness(t, map[string]string{githubGraphQLRoute: githubPullsAnswer("example/example", asked, others, beyond)})
	page, err := h.client.ListPRs(t.Context(), githubTestRef())
	if err != nil || len(page.Items) != 3 {
		t.Fatalf("ListPRs = (%+v, %v), want three rows", page, err)
	}
	day := func(d int) time.Time { return time.Date(2026, 1, d, 0, 0, 0, 0, time.UTC) }
	got := page.Items[0]
	if !got.MergedAt.Equal(day(4)) || !got.ClosedAt.Equal(day(4)) || !got.BodyEditedAt.Equal(day(3)) || !got.PublishedAt.Equal(day(1)) {
		t.Errorf("ListPRs row times = merged %v closed %v edited %v published %v, want the document's", got.MergedAt, got.ClosedAt, got.BodyEditedAt, got.PublishedAt)
	}
	if !got.ReviewRequested || got.Partial != nil {
		t.Errorf("ListPRs row asking the account = %+v, want ReviewRequested past a team's request", got)
	}
	if r := page.Items[1]; r.ReviewRequested || r.Partial != nil || !r.MergedAt.IsZero() {
		t.Errorf("ListPRs row asking another user = %+v, want no request of the account and no merge time", r)
	}
	if r := page.Items[2]; r.ReviewRequested || r.Partial == nil || r.Partial.Reason != PartialPaginationCap || r.Partial.OmittedAtLeast != 2 {
		t.Errorf("ListPRs row with 12 requests = %+v, want the page cap with 2 requests unread", r.Partial)
	}
}

// gitlabReviewed is a GitLab node's reviewers and the query's current user.
func gitlabReviewed(node, reviewers string) string {
	before, _, _ := strings.Cut(node, `"reviewers":`)
	_, after, _ := strings.Cut(node, `,"headPipeline"`)
	return before + `"reviewers":{"pageInfo":{"hasNextPage":false},"nodes":[` + reviewers + `]},"headPipeline"` + after
}

func TestGitLabMergeRequestsCarryTheirTimesAndTheAccountsReviewRequest(t *testing.T) {
	times := `"mergedAt":null,"closedAt":"2026-01-05T00:00:00Z","preparedAt":"2026-01-01T00:01:00Z","mergeAfter":"2026-01-20T00:00:00Z"`
	waiting := gitlabReviewed(withMembers(gitlabPullNode("5", 42), times),
		`{"id":"gid://gitlab/User/7","mergeRequestInteraction":{"reviewState":"APPROVED"}},{"id":"gid://gitlab/User/9","mergeRequestInteraction":{"reviewState":"UNREVIEWED"}}`)
	started := gitlabReviewed(gitlabPullNode("6", 42), `{"id":"gid://gitlab/User/9","mergeRequestInteraction":{"reviewState":"REVIEW_STARTED"}}`)
	reviewed := gitlabReviewed(gitlabPullNode("7", 42), `{"id":"gid://gitlab/User/9","mergeRequestInteraction":{"reviewState":"REVIEWED"}}`)
	answer := strings.Replace(gitlabPullsAnswer("gid://gitlab/Project/42", waiting, started, reviewed), `,"queryComplexity"`, `,"currentUser":{"id":"gid://gitlab/User/9"},"queryComplexity"`, 1)
	h := gitlabNewHarness(t, map[string]string{gitlabDocumentRoute + " PRList": answer})
	page, err := h.client.ListPRs(t.Context(), gitlabRepoRef(gitlabTestSelector))
	if err != nil || len(page.Items) != 3 {
		t.Fatalf("ListPRs = (%+v, %v), want three rows", page, err)
	}
	got := page.Items[0]
	if !got.ClosedAt.Equal(time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)) || !got.MergedAt.IsZero() ||
		!got.PreparedAt.Equal(time.Date(2026, 1, 1, 0, 1, 0, 0, time.UTC)) || !got.MergeAfter.Equal(time.Date(2026, 1, 20, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("ListPRs row times = %+v, want the document's closed, prepared and merge-after times", got)
	}
	if !got.ReviewRequested || !page.Items[1].ReviewRequested || page.Items[2].ReviewRequested {
		t.Errorf("ListPRs ReviewRequested = %t, %t, %t, want an unreviewed and a started review asked, a submitted one not",
			got.ReviewRequested, page.Items[1].ReviewRequested, page.Items[2].ReviewRequested)
	}
	anonymous := gitlabNewHarness(t, map[string]string{gitlabDocumentRoute + " PRList": gitlabPullsAnswer("gid://gitlab/Project/42", waiting)})
	if page, err := anonymous.client.ListPRs(t.Context(), gitlabRepoRef(gitlabTestSelector)); err != nil || page.Items[0].ReviewRequested {
		t.Errorf("ListPRs with no current user = (%+v, %v), want no request of the account", page, err)
	}
}

// gitlabPullRead is a PRRead answer holding node in project 42.
func gitlabPullRead(node string) string {
	return `{"data":{"project":{"id":"gid://gitlab/Project/42","fullPath":"example/group/example","mergeRequest":` + node + `}}}`
}

func TestGitLabReadPRReadsTheBuildTimesOfTheSingleAnswer(t *testing.T) {
	const single = "GET /api/v4/projects/42/merge_requests/5"
	h := gitlabNewHarness(t, map[string]string{
		gitlabDocumentRoute + " PRRead": gitlabPullRead(gitlabPullNode("5", 42)),
		single:                          `{"iid":5,"project_id":42,"latest_build_started_at":"2026-01-02T01:00:00Z","latest_build_finished_at":"2026-01-02T02:00:00Z","first_deployed_to_production_at":null}`,
	})
	got, err := h.client.ReadPR(t.Context(), gitlabRepoRef(gitlabTestSelector), PRRef{Number: 5})
	if err != nil || !got.LatestBuildStartedAt.Equal(time.Date(2026, 1, 2, 1, 0, 0, 0, time.UTC)) ||
		!got.LatestBuildFinishedAt.Equal(time.Date(2026, 1, 2, 2, 0, 0, 0, time.UTC)) || !got.FirstDeployedToProductionAt.IsZero() {
		t.Errorf("ReadPR = (%+v, %v), want the single answer's build times and no deployment", got, err)
	}
	h = gitlabNewHarness(t, map[string]string{
		gitlabDocumentRoute + " PRRead": gitlabPullRead(gitlabPullNode("5", 42)),
		single:                          `{"iid":5,"project_id":43}`,
	})
	if _, err := h.client.ReadPR(t.Context(), gitlabRepoRef(gitlabTestSelector), PRRef{Number: 5}); !refusedWith(err, CodeAnswerMismatch) {
		t.Errorf("ReadPR whose single answer names another project = %v, want %s", err, CodeAnswerMismatch)
	}
}

// giteaOpenRow is an open, mergeable pull record of repository 9 into base,
// its head on the base's head unless behind is set.
func giteaOpenRow(number int, base string, behind bool) *giteawire.Pull {
	mergeable := true
	mergeBase := "b1"
	if behind {
		mergeBase = "b0"
	}
	return &giteawire.Pull{
		Number: number, State: stateOpenName, Mergeable: &mergeable, MergeBase: mergeBase,
		Base: &giteawire.PullBranch{Ref: base, SHA: "b1", RepoID: 9},
	}
}

func TestGiteaReadsAMergeBlockAsItsBranchProtectionDecides(t *testing.T) {
	protected := func(approvals int64, contexts ...string) *giteawire.Branch {
		return &giteawire.Branch{Protected: true, RequiredApprovals: approvals, EnableStatusCheck: contexts != nil, StatusCheckContexts: contexts}
	}
	checks := func(states ...CheckState) *CommitChecks {
		cc := &CommitChecks{}
		for i, s := range states {
			cc.Contexts = append(cc.Contexts, CheckContext{Name: []string{"build", "lint", "test"}[i], State: s})
		}
		return cc
	}
	official := func(approvals, fresh int64, rejected, requested bool) *giteaOfficial {
		return &giteaOfficial{approvals: approvals, fresh: fresh, rejected: rejected, requested: requested}
	}
	clean := official(1, 1, false, false)
	for name, test := range map[string]struct {
		branch *giteawire.Branch
		read   giteaRowRead
		behind bool
		want   MergeBlockReason
	}{
		"an_unread_branch":                      {want: MergeBlockUnknown},
		"an_unprotected_branch":                 {branch: &giteawire.Branch{}, want: MergeBlockNone},
		"a_failing_required_context":            {branch: protected(0, "build"), read: giteaRowRead{checks: checks(CheckFailing), official: clean}, want: MergeBlockChecksFailing},
		"a_warning_counts_as_failure":           {branch: protected(0, "build"), read: giteaRowRead{checks: checks(CheckNeutral), official: clean}, want: MergeBlockChecksFailing},
		"a_pending_required_context":            {branch: protected(0, "build"), read: giteaRowRead{checks: checks(CheckPending), official: clean}, want: MergeBlockChecksRunning},
		"a_required_context_no_status_matches":  {branch: protected(0, "build", "deploy"), read: giteaRowRead{checks: checks(CheckPassing), official: clean}, want: MergeBlockChecksRunning},
		"no_status_at_all":                      {branch: protected(0, []string{}...), read: giteaRowRead{checks: checks(), official: clean}, want: MergeBlockChecksRunning},
		"every_status_when_none_is_named":       {branch: protected(0, []string{}...), read: giteaRowRead{checks: checks(CheckPassing, CheckFailing), official: clean}, want: MergeBlockChecksFailing},
		"a_glob_pattern":                        {branch: protected(0, "ci/*"), read: giteaRowRead{checks: checks(CheckPassing), official: clean}, want: MergeBlockUnknown},
		"statuses_not_read":                     {branch: protected(0, "build"), read: giteaRowRead{official: clean}, want: MergeBlockUnknown},
		"passed_and_skipped_contexts":           {branch: protected(1, "build", "lint"), read: giteaRowRead{checks: checks(CheckPassing, CheckSkipped), official: clean}, want: MergeBlockNone},
		"too_few_official_approvals":            {branch: protected(2), read: giteaRowRead{official: clean}, want: MergeBlockApprovals},
		"a_stale_approval_decides":              {branch: protected(1), read: giteaRowRead{official: official(1, 0, false, false)}, want: MergeBlockUnknown},
		"reviews_not_read":                      {branch: protected(0), want: MergeBlockUnknown},
		"an_official_request_for_changes":       {branch: protected(0), read: giteaRowRead{official: official(0, 0, true, false)}, want: MergeBlockUnknown},
		"an_official_review_request":            {branch: protected(0), read: giteaRowRead{official: official(0, 0, false, true)}, want: MergeBlockUnknown},
		"a_head_behind_its_base":                {branch: protected(0), read: giteaRowRead{official: clean}, behind: true, want: MergeBlockUnknown},
		"every_rule_the_records_show_clears":    {branch: protected(1), read: giteaRowRead{official: clean}, want: MergeBlockNone},
		"status_checks_on_are_read_before_all":  {branch: protected(3, "build"), read: giteaRowRead{checks: checks(CheckFailing), official: clean}, want: MergeBlockChecksFailing},
		"approvals_are_read_before_review_rule": {branch: protected(2), read: giteaRowRead{official: official(1, 1, true, true)}, want: MergeBlockApprovals},
	} {
		t.Run(name, func(t *testing.T) {
			if got := giteaMergeBlock(giteaOpenRow(1, "main", test.behind), test.branch, &test.read); got != test.want {
				t.Errorf("giteaMergeBlock = %v, want %v", got, test.want)
			}
		})
	}
}

func TestGiteaTalliesReviewsAsItsBranchProtectionCountsThem(t *testing.T) {
	got := giteaOfficialOf([]giteawire.Review{
		{ID: 1, State: giteaReviewApproved, Official: true},
		{ID: 2, State: giteaReviewApproved, Official: true, Stale: true},
		{ID: 3, State: giteaReviewApproved, Official: true, Dismissed: true},
		{ID: 4, State: giteaReviewApproved},
		{ID: 5, State: giteaReviewChanges, Official: true, Dismissed: true},
		{ID: 6, State: giteaReviewRequest},
	})
	if *got != (giteaOfficial{approvals: 2, fresh: 1}) {
		t.Errorf("giteaOfficialOf = %+v, want two official approvals not dismissed, one of them fresh, no standing rejection or official request", *got)
	}
	if got := giteaOfficialOf([]giteawire.Review{{State: giteaReviewChanges, Official: true}, {State: giteaReviewRequest, Official: true}}); !got.rejected || !got.requested {
		t.Errorf("giteaOfficialOf = %+v, want an official rejection and an official request standing", *got)
	}
}

// giteaOpenRecord is an open, mergeable pull record of repository 9 into
// base, asking reviewer for a review where one is given.
func giteaOpenRecord(number int, base, reviewer string) string {
	asked := `[]`
	if reviewer != "" {
		asked = `[{"id":` + reviewer + `,"login":"r"}]`
	}
	return `{"number":` + strconv.Itoa(number) + `,"title":"t","state":"open","merged":false,"mergeable":true,"user":{"login":"u"},` +
		`"created_at":"2026-01-01T00:00:00Z","merged_at":null,"closed_at":null,"due_date":"2026-01-20T00:00:00Z","merge_base":"b1",` +
		`"requested_reviewers":` + asked + `,` +
		`"head":{"ref":"f","sha":"` + githubTestSHA + `","repo_id":9,"repo":{"full_name":"example/example"}},` +
		`"base":{"ref":"` + base + `","sha":"b1","repo_id":9,"repo":{"full_name":"example/example"}}}`
}

func TestGiteaListPRsReadsEachTargetBranchOnceAndTheAccountOnce(t *testing.T) {
	const (
		mainBranch = "GET /api/v1/repos/example/example/branches/main"
		devBranch  = "GET /api/v1/repos/example/example/branches/dev"
		user       = "GET /api/v1/user"
	)
	h := giteaNewHarness(t, map[string]string{
		giteaPullsRoute:      `[` + giteaOpenRecord(1, "main", "5") + `,` + giteaOpenRecord(2, "main", "6") + `,` + giteaOpenRecord(3, "dev", "") + `]`,
		giteaStatusRoute:     `{"sha":"` + githubTestSHA + `","statuses":[{"context":"build","status":"success"}]}`,
		giteaReviewsRoute(1): `[{"id":1,"user":{"id":2},"state":"APPROVED","official":true}]`,
		giteaReviewsRoute(2): `[]`,
		giteaReviewsRoute(3): `[]`,
		mainBranch:           `{"name":"main","protected":true,"required_approvals":1,"enable_status_check":true,"status_check_contexts":["build"]}`,
		devBranch:            `{"name":"dev","protected":false,"required_approvals":0,"enable_status_check":false,"status_check_contexts":[]}`,
		user:                 `{"id":5,"login":"me"}`,
	})
	h.instance.answerHeader("X-Total-Count", "3")
	for range 2 {
		page, err := h.client.ListPRs(t.Context(), giteaTestRef())
		if err != nil || len(page.Items) != 3 {
			t.Fatalf("ListPRs = (%+v, %v), want three rows", page, err)
		}
		blocks := []MergeBlockReason{page.Items[0].Action.MergeBlocked, page.Items[1].Action.MergeBlocked, page.Items[2].Action.MergeBlocked}
		if !slices.Equal(blocks, []MergeBlockReason{MergeBlockNone, MergeBlockApprovals, MergeBlockNone}) {
			t.Errorf("ListPRs blocks = %v, want main's rule met, main's approval missing, dev unprotected", blocks)
		}
		asked := []bool{page.Items[0].ReviewRequested, page.Items[1].ReviewRequested, page.Items[2].ReviewRequested}
		if !slices.Equal(asked, []bool{true, false, false}) || !page.Items[0].DueDate.Equal(time.Date(2026, 1, 20, 0, 0, 0, 0, time.UTC)) {
			t.Errorf("ListPRs = asked %v due %v, want the account asked on the first row alone and its due date", asked, page.Items[0].DueDate)
		}
	}
	reads := map[string]int{}
	for _, r := range h.instance.arrived() {
		reads[r]++
	}
	if reads[mainBranch] != 2 || reads[devBranch] != 2 || reads[user] != 1 {
		t.Errorf("two ListPRs calls read main %d, dev %d and the account %d times, want each branch once a call and the account once", reads[mainBranch], reads[devBranch], reads[user])
	}
	before := len(h.instance.arrived())
	if page, err := h.client.ListPRs(t.Context(), giteaTestRef(), WithMergeState(false)); err != nil || page.Items[1].Action.MergeBlocked != MergeBlockUnknown {
		t.Errorf("ListPRs(WithMergeState(false)) = (%+v, %v), want no block read", page, err)
	}
	if after := h.instance.arrived()[before:]; slices.Contains(after, mainBranch) || slices.Contains(after, devBranch) {
		t.Errorf("ListPRs(WithMergeState(false)) sent %v, want no branch read", after)
	}
}

func TestGiteaReadPRAnswersABlockItsBranchCannotShowAsUnknown(t *testing.T) {
	h := giteaNewHarness(t, map[string]string{
		"GET /api/v1/repos/example/example/pulls/4": strings.Replace(giteaOpenRecord(4, "main", ""), `"merge_base":"b1"`, `"merge_base":"b0"`, 1),
		giteaStatusRoute:     `{"sha":"` + githubTestSHA + `","statuses":[]}`,
		giteaReviewsRoute(4): `[]`,
		"GET /api/v1/repos/example/example/branches/main": `{"name":"main","protected":true,"required_approvals":0}`,
	})
	h.instance.answerHeader("X-Total-Count", "0")
	got, err := h.client.ReadPR(t.Context(), giteaTestRef(), PRRef{Number: 4})
	if err != nil || got.Action.MergeBlocked != MergeBlockUnknown {
		t.Errorf("ReadPR of a head behind its protected base = (%+v, %v), want unknown, the outdated-branch rule unread", got.Action, err)
	}
}

func TestEveryProductReadsTheReviewRequestAndTheMergeBlock(t *testing.T) {
	for _, p := range []Product{ProductGitHubCom, ProductGHES, ProductGitLab, ProductGitea, ProductForgejo} {
		t.Run(p.String(), func(t *testing.T) {
			caps := ConnectionCaps{Product: p}
			withFields(&caps)
			asked, _ := caps.Field(FieldReviewRequested)
			blocked, ev := caps.Field(FieldMergeBlocked)
			family := p == ProductGitea || p == ProductForgejo
			if asked != SupportYes || blocked != SupportYes || strings.Contains(ev.Detail, "protection") != family {
				t.Errorf("Field(review_requested) = %v, Field(merge_blocked) = %v %q, want yes on both, read from the branch protection on the Gitea family alone", asked, blocked, ev.Detail)
			}
		})
	}
}
