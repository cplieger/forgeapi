package gitea

import (
	"net/http"
	"testing"

	"github.com/cplieger/forgeapi/v4"
)

// answered is the *forgeapi.Error a ListRepos answered 429 with a RateLimit
// header of raw, none where raw is empty, earns.
func answered(t *testing.T, raw string) *forgeapi.Error {
	t.Helper()
	header := http.Header{}
	if raw != "" {
		header.Set("RateLimit", raw)
	}
	h := newAnsweringHarness(t, http.StatusTooManyRequests, header, `{"message":"refused"}`)
	_, err := h.client.ListRepos(t.Context())
	var fe *forgeapi.Error
	if !asForgeError(err, &fe) {
		t.Fatalf("ListRepos answered 429 = %v, want a *forgeapi.Error", err)
	}
	return fe
}

// TestErrorSecondary holds Error.Secondary to GitHub's limit alone: neither
// product of this family sets it.
func TestErrorSecondary(t *testing.T) {
	if fe := answered(t, `"baseline";r=0;t=60`); fe.Kind != forgeapi.KindRateLimited || fe.Secondary {
		t.Errorf("Error = kind %v, secondary %t, want kind %v, secondary false", fe.Kind, fe.Secondary, forgeapi.KindRateLimited)
	}
}
