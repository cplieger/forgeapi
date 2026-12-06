package forgeapi

import (
	"net/http"
	"testing"
)

// giteaAnswered is the *forgeapi.Error a ListRepos answered 429 with a RateLimit
// header of raw, none where raw is empty, earns.
func giteaAnswered(t *testing.T, raw string) *Error {
	t.Helper()
	header := http.Header{}
	if raw != "" {
		header.Set("RateLimit", raw)
	}
	h := giteaNewAnsweringHarness(t, http.StatusTooManyRequests, header, `{"message":"refused"}`)
	_, err := h.client.ListRepos(t.Context())
	var fe *Error
	if !giteaAsError(err, &fe) {
		t.Fatalf("ListRepos answered 429 = %v, want a *forgeapi.Error", err)
	}
	return fe
}

// TestGiteaErrorSecondary holds Error.Secondary to GitHub's limit alone: neither
// product of this family sets it.
func TestGiteaErrorSecondary(t *testing.T) {
	if fe := giteaAnswered(t, `"baseline";r=0;t=60`); fe.Kind != KindRateLimited || fe.Secondary {
		t.Errorf("Error = kind %v, secondary %t, want kind %v, secondary false", fe.Kind, fe.Secondary, KindRateLimited)
	}
}
