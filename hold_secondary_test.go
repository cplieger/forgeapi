package forgeapi

import (
	"errors"
	"net/http"
	"slices"
	"testing"
	"time"
)

// TestAHeldReadSaysASecondaryLimitSetItsHold: after GitHub answers a
// secondary limit, a read inside the hold it set is CodeReserveHeld with
// Secondary set and Reset at the hold's end, and nothing is sent for it.
func TestAHeldReadSaysASecondaryLimitSetItsHold(t *testing.T) {
	h := githubNewHarness(t, map[string]string{
		"GET /api/v3/user":       `{"message":"You have exceeded a secondary rate limit."}`,
		"GET /api/v3/user/repos": "[]",
		"GET /api/v3/versions":   githubServedVersions,
	})
	h.instance.status("GET /api/v3/user", http.StatusForbidden)
	h.instance.answerHeaders("GET /api/v3/user", http.Header{"Retry-After": {"60"}})
	start := time.Now()
	if _, err := h.client.Whoami(t.Context()); err == nil {
		t.Fatal("Setup: Whoami under a secondary limit = nil, want its refusal")
	}
	_, err := h.client.ListRepos(t.Context())
	end := time.Now()
	fe, ok := errors.AsType[*Error](err)
	if !ok || fe.Code != CodeReserveHeld || fe.Kind != KindDeferred || fe.Status != 0 {
		t.Fatalf("ListRepos inside the secondary limit's hold = %v, want %q with nothing sent", err, CodeReserveHeld)
	}
	if !fe.Secondary {
		t.Error("Secondary = false, want true: a secondary limit set the hold the read met")
	}
	if fe.Reset.Before(start.Add(time.Minute)) || fe.Reset.After(end.Add(time.Minute)) || fe.RetryAfter <= 0 || fe.RetryAfter > time.Minute {
		t.Errorf("Reset %v RetryAfter %v, want the hold's end a minute after the limit and the wait to it", fe.Reset, fe.RetryAfter)
	}
	if slices.Contains(h.instance.arrived(), "GET /api/v3/user/repos") {
		t.Errorf("the instance saw %v, want no ListRepos request", h.instance.arrived())
	}
}
