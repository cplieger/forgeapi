package forgeapi

import (
	"net/http"
	"testing"
)

// gitlabHeaderPairs is a header holding each name and value pair.
func gitlabHeaderPairs(pairs ...string) http.Header {
	h := http.Header{}
	for i := 0; i+1 < len(pairs); i += 2 {
		h.Set(pairs[i], pairs[i+1])
	}
	return h
}

// gitlabAnswered is the *forgeapi.Error a ListRepos answered with status, header and
// body earns.
func gitlabAnswered(t *testing.T, status int, header http.Header, body string) *Error {
	t.Helper()
	h := gitlabNewAnsweringHarness(t, status, header, body)
	_, err := h.client.ListRepos(t.Context())
	var fe *Error
	if !gitlabAsError(err, &fe) {
		t.Fatalf("ListRepos answered %d = %v, want a *forgeapi.Error", status, err)
	}
	return fe
}

// TestGitLabErrorSecondary holds Error.Secondary to GitHub's limit alone: a GitLab
// throttle never sets it, whatever its headers and message say.
func TestGitLabErrorSecondary(t *testing.T) {
	fe := gitlabAnswered(t, http.StatusTooManyRequests,
		gitlabHeaderPairs("Retry-After", "60", "RateLimit-Remaining", "0", "RateLimit-Name", "throttle_authenticated_api"),
		`{"message":"You have exceeded a secondary rate limit"}`)
	if fe.Kind != KindRateLimited || fe.Secondary {
		t.Errorf("Error = kind %v, secondary %t, want kind %v, secondary false", fe.Kind, fe.Secondary, KindRateLimited)
	}
}

type gitlabRoundTrip func(*http.Request) (*http.Response, error)

func (f gitlabRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
