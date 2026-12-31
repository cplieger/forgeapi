package forgeapi

import (
	"context"
	"testing"
	"time"
)

// TestHowLongALimitCounts reads one list at each family whose answer states a limit, as
// GitHub and GitLab document the time it is for.
func TestHowLongALimitCounts(t *testing.T) {
	var got []Limit
	hook := WithAttemptHook(AttemptHook{After: func(_ context.Context, _ Attempt, a Answer) { got = append(got, a.Limit) }})
	last := func(what string, limit int, per time.Duration) {
		t.Helper()
		if len(got) == 0 || got[len(got)-1].Limit != limit || got[len(got)-1].Per != per {
			t.Errorf("%s: %+v, want %d for each %v", what, got, limit, per)
		}
		got = nil
	}
	hub := githubNewHarness(t, map[string]string{"GET /api/v3/user/repos": "[]", "GET /api/v3/versions": githubServedVersions}, hook)
	for _, tc := range []struct {
		pool string
		per  time.Duration
	}{{"core", time.Hour}, {"graphql", time.Hour}, {"search", time.Minute}, {"code_search", time.Minute}, {"audit_log", 0}} {
		hub.instance.answerHeader("X-RateLimit-Limit", "30")
		hub.instance.answerHeader("X-RateLimit-Resource", tc.pool)
		if _, err := hub.client.ListRepos(t.Context()); err != nil {
			t.Fatal(err)
		}
		last("GitHub's "+tc.pool, 30, tc.per)
	}
	lab := gitlabNewHarness(t, map[string]string{gitlabMetadataRoute: `{"version":"17.5.0"}`}, hook)
	lab.instance.answerHeader("RateLimit-Name", "throttle_authenticated_api")
	lab.instance.answerHeader("RateLimit-Limit", "2000")
	_, _ = detect(t.Context(), lab.client)
	last("GitLab", 2000, time.Minute)
}
