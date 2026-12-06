package gitlab

import (
	"net/http"
	"testing"

	"github.com/cplieger/forgeapi/v4"
)

// headerPairs is a header holding each name and value pair.
func headerPairs(pairs ...string) http.Header {
	h := http.Header{}
	for i := 0; i+1 < len(pairs); i += 2 {
		h.Set(pairs[i], pairs[i+1])
	}
	return h
}

// answered is the *forgeapi.Error a ListRepos answered with status, header and
// body earns.
func answered(t *testing.T, status int, header http.Header, body string) *forgeapi.Error {
	t.Helper()
	h := newAnsweringHarness(t, status, header, body)
	_, err := h.client.ListRepos(t.Context())
	var fe *forgeapi.Error
	if !asForgeError(err, &fe) {
		t.Fatalf("ListRepos answered %d = %v, want a *forgeapi.Error", status, err)
	}
	return fe
}

// TestErrorSecondary holds Error.Secondary to GitHub's limit alone: a GitLab
// throttle never sets it, whatever its headers and message say.
func TestErrorSecondary(t *testing.T) {
	fe := answered(t, http.StatusTooManyRequests,
		headerPairs("Retry-After", "60", "RateLimit-Remaining", "0", "RateLimit-Name", "throttle_authenticated_api"),
		`{"message":"You have exceeded a secondary rate limit"}`)
	if fe.Kind != forgeapi.KindRateLimited || fe.Secondary {
		t.Errorf("Error = kind %v, secondary %t, want kind %v, secondary false", fe.Kind, fe.Secondary, forgeapi.KindRateLimited)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
