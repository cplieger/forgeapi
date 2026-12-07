package forgeapi

import (
	"net/http"
	"strings"
	"testing"
)

// The routes this family reaches on an instance whose API root is the appliance one,
// which is what a connection naming only a web base derives.
const (
	githubRepoRouteBase  = "GET /api/v3/repos/example/example"
	githubPullsRoute     = "GET /api/v3/repos/example/example/pulls/1"
	githubIssuesRoute    = "GET /api/v3/repos/example/example/issues"
	githubLabelsRoute    = "GET /api/v3/repos/example/example/labels"
	githubReleasesRoute  = "GET /api/v3/repos/example/example/releases"
	githubReposRoute     = "GET /api/v3/user/repos"
	githubRunsRoute      = "GET /api/v3/repos/example/example/actions/runs"
	githubRerunRoute     = "POST /api/v3/repos/example/example/actions/runs/1/rerun-failed-jobs"
	githubMergeRoute     = "PUT /api/v3/repos/example/example/pulls/1/merge-async"
	githubStatusRoute    = "GET /api/v3/repos/example/example/commits/" + githubTestHeadSHA + "/status"
	githubCheckRunsRoute = "GET /api/v3/repos/example/example/commits/" + githubTestHeadSHA + "/check-runs"
)

// TestGitHubAnAnnouncedWindowClosingIsCounted holds the one thing a library can do about a
// dated pin at run time, which is to make it visible: the remedy is moving the constant
// in a release, so the header is counted rather than acted on.
func TestGitHubAnAnnouncedWindowClosingIsCounted(t *testing.T) {
	recorded := githubReadCaptures(t)
	h := githubNewHarness(t, map[string]string{githubUserRoute: recorded.raw(t, "rest_user")})
	h.instance.answerHeaders(githubUserRoute, http.Header{githubHeaderSunset: {"Wed, 10 Mar 2028 00:00:00 GMT"}})
	if _, err := h.client.Whoami(t.Context()); err != nil {
		t.Fatalf("Whoami = %v, want the account", err)
	}
	if n := h.spy.times("SunsetSeen"); n != 1 {
		t.Errorf("the sunset counter fired %d time(s), want 1", n)
	}
}

// TestGitHubTheBudgetIsReadFromTheResponseAndNeverFromTheRateLimitEndpoint holds the budget's
// source at the family's grain: the figure comes from the signal riding the answer, and no
// operation of this family reaches the endpoint that reports a full pool with a fresh
// window while the same credential's document budget is drawn down.
func TestGitHubTheBudgetIsReadFromTheResponseAndNeverFromTheRateLimitEndpoint(t *testing.T) {
	recorded := githubReadCaptures(t)
	h := githubNewHarness(t, map[string]string{githubReposRoute: `[` + recorded.raw(t, "rest_repo_listing_row") + `]`})
	h.instance.answerHeaders(githubReposRoute, http.Header{
		"X-Ratelimit-Remaining": []string{"4990"},
		"X-Ratelimit-Reset":     []string{"1790000000"},
		"X-Ratelimit-Resource":  []string{"core"},
	})
	if got := h.client.BudgetState().Remaining; got != BudgetRemainingUnknown {
		t.Errorf("BudgetState before any call = %d, want %d: a connection that has sent nothing has no figure", got, BudgetRemainingUnknown)
	}
	for range 2 {
		if _, err := h.client.ListRepos(t.Context()); err != nil {
			t.Fatalf("Setup: ListRepos = %v", err)
		}
	}
	got := h.client.BudgetState()
	if got.Remaining != 4990 {
		t.Errorf("BudgetState = remaining %d, want the 4990 the answer's own header carried", got.Remaining)
	}
	if got.Reset.IsZero() {
		t.Error("BudgetState carries no reset instant, want the one the header names")
	}
	if got.LastCost != 1 {
		t.Errorf("BudgetState = last cost %d, want 1: a REST call after the connection's versions read is one unit of this product's core resource", got.LastCost)
	}
	if got.RotationCursor != "" {
		t.Errorf("BudgetState = rotation cursor %q, want empty: nothing on this family spends a per-row fold budget, so there is no position to keep", got.RotationCursor)
	}
	for _, arrived := range h.instance.arrived() {
		if strings.Contains(arrived, "rate_limit") {
			t.Errorf("an operation reached %q, want no read of the rate-limit endpoint: it is measured to report a full pool while the budget is gone", arrived)
		}
	}
}
