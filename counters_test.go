package forgeapi

import (
	"errors"
	"sync"
	"testing"
)

// TestCountersDeferredForwardsTheHeldCallsFamilyAndOp holds the root adapter's
// Deferred forward: a read the reserve holds fires it once, with the client's
// family and the held call's Error.Op.
func TestCountersDeferredForwardsTheHeldCallsFamilyAndOp(t *testing.T) {
	type fire struct {
		family Family
		op     string
	}
	var mu sync.Mutex
	var fires []fire
	counters := Counters{Deferred: func(family Family, op string) {
		mu.Lock()
		defer mu.Unlock()
		fires = append(fires, fire{family, op})
	}}
	h := githubNewHarness(t, map[string]string{"GET /api/v3/user/repos": "[]", "GET /api/v3/versions": githubServedVersions},
		WithMutationReserve(1), WithCounters(counters))
	h.instance.answerHeader("X-RateLimit-Remaining", "1")
	h.instance.answerHeader("X-RateLimit-Limit", "5000")
	h.instance.answerHeader("X-RateLimit-Resource", "core")
	_, err := h.client.ListRepos(t.Context())
	fe, ok := errors.AsType[*Error](err)
	if !ok || fe.Code != CodeReserveHeld {
		t.Fatalf("Setup: ListRepos at the reserve = %v, want %q", err, CodeReserveHeld)
	}
	mu.Lock()
	defer mu.Unlock()
	if want := (fire{FamilyGitHub, fe.Op}); len(fires) != 1 || fires[0] != want {
		t.Errorf("Counters.Deferred fired %+v, want once with %+v", fires, want)
	}
}
