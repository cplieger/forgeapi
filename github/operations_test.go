package github

import (
	"net/http"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v4"
)

// The routes this family reaches on an instance whose API root is the appliance one,
// which is what a connection naming only a web base derives.
const (
	repoRouteBase  = "GET /api/v3/repos/example/example"
	pullsRoute     = "GET /api/v3/repos/example/example/pulls/1"
	issuesRoute    = "GET /api/v3/repos/example/example/issues"
	labelsRoute    = "GET /api/v3/repos/example/example/labels"
	releasesRoute  = "GET /api/v3/repos/example/example/releases"
	reposRoute     = "GET /api/v3/user/repos"
	runsRoute      = "GET /api/v3/repos/example/example/actions/runs"
	rerunRoute     = "POST /api/v3/repos/example/example/actions/runs/1/rerun-failed-jobs"
	mergeRoute     = "PUT /api/v3/repos/example/example/pulls/1/merge-async"
	statusRoute    = "GET /api/v3/repos/example/example/commits/" + testHeadSHA + "/status"
	checkRunsRoute = "GET /api/v3/repos/example/example/commits/" + testHeadSHA + "/check-runs"
)

// TestAnAnnouncedWindowClosingIsCounted holds the one thing a library can do about a
// dated pin at run time, which is to make it visible: the remedy is moving the constant
// in a release, so the header is counted rather than acted on.
func TestAnAnnouncedWindowClosingIsCounted(t *testing.T) {
	recorded := readCaptures(t)
	h := newHarness(t, map[string]string{userRoute: recorded.raw(t, "rest_user")})
	h.instance.answerHeader(headerSunset, "Wed, 10 Mar 2028 00:00:00 GMT")
	if _, err := h.client.Whoami(t.Context()); err != nil {
		t.Fatalf("Whoami = %v, want the account", err)
	}
	if n := h.spy.times("SunsetSeen"); n != 1 {
		t.Errorf("the sunset counter fired %d time(s), want 1", n)
	}
}

// TestTheBudgetIsReadFromTheResponseAndNeverFromTheRateLimitEndpoint holds the budget's
// source at the family's grain: the figure comes from the signal riding the answer, and no
// operation of this family reaches the endpoint that reports a full pool with a fresh
// window while the same credential's document budget is drawn down.
func TestTheBudgetIsReadFromTheResponseAndNeverFromTheRateLimitEndpoint(t *testing.T) {
	recorded := readCaptures(t)
	h := newHarness(t, map[string]string{reposRoute: `[` + recorded.raw(t, "rest_repo_listing_row") + `]`})
	h.instance.answerHeaders(reposRoute, http.Header{
		"X-Ratelimit-Remaining": []string{"4990"},
		"X-Ratelimit-Reset":     []string{"1790000000"},
		"X-Ratelimit-Resource":  []string{"core"},
	})
	if got := h.client.BudgetState().Remaining; got != forgeapi.BudgetRemainingUnknown {
		t.Errorf("BudgetState before any call = %d, want %d: a connection that has sent nothing has no figure", got, forgeapi.BudgetRemainingUnknown)
	}
	if _, err := h.client.ListRepos(t.Context()); err != nil {
		t.Fatalf("Setup: ListRepos = %v", err)
	}
	got := h.client.BudgetState()
	if got.Remaining != 4990 {
		t.Errorf("BudgetState = remaining %d, want the 4990 the answer's own header carried", got.Remaining)
	}
	if got.Reset.IsZero() {
		t.Error("BudgetState carries no reset instant, want the one the header names")
	}
	if got.LastCost != 1 {
		t.Errorf("BudgetState = last cost %d, want 1: a REST call is one unit of this product's core resource", got.LastCost)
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
