package gitlabtest_test

import (
	"net/http"
	"testing"

	"github.com/cplieger/forgeapi/v3/gitlab/gitlabtest"
)

// get sends one unauthenticated GET to url outside any forgeapi client and
// answers its status.
func get(t *testing.T, url string) (int, error) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		return 0, err
	}
	resp.Body.Close()
	return resp.StatusCode, nil
}

// headerOf sends one unauthenticated GET to url outside any client and
// answers the header values of name, as the answer carried them.
func headerOf(t *testing.T, url, name string) []string {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	resp.Body.Close()
	return resp.Header.Values(name)
}

// A header name spelled in lower case, as HTTP/2 sends every name
// (RFC 9113 section 8.2.2), still replaces the fake's own of that name.
func TestAnAnswersLowerCaseHeaderReplacesTheFakesOwn(t *testing.T) {
	f := gitlabtest.New(t)
	f.Answer("GET /metadata", http.StatusOK, http.Header{"x-request-id": {"example-request"}}, `{}`)
	if got := headerOf(t, f.APIURL()+"/metadata", "X-Request-Id"); len(got) != 1 || got[0] != "example-request" {
		t.Errorf("X-Request-Id = %q, want the answer's one value example-request", got)
	}
}

func TestNewServerServesUntilItsClose(t *testing.T) {
	f, err := gitlabtest.NewServer()
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	url := f.WebURL() + "/api/v4/metadata"
	if status, err := get(t, url); err != nil || status != http.StatusUnauthorized {
		f.Close()
		t.Fatalf("GET /metadata: %d, %v, want the anonymous 401 before Close", status, err)
	}
	if len(f.Requests()) != 1 {
		t.Errorf("Requests() = %d, want the one GET recorded", len(f.Requests()))
	}
	f.Close()
	if _, err := get(t, url); err == nil {
		t.Error("a request after Close was answered, want the server stopped")
	}
}

func TestNewClosesTheFakeAtTheTestsEnd(t *testing.T) {
	var url string
	t.Run("using", func(t *testing.T) {
		url = gitlabtest.New(t).WebURL() + "/api/v4/metadata"
		if status, err := get(t, url); err != nil || status != http.StatusUnauthorized {
			t.Fatalf("GET /metadata: %d, %v, want the anonymous 401 while the test runs", status, err)
		}
	})
	if _, err := get(t, url); err == nil {
		t.Error("a request after the test ended was answered, want the fake closed")
	}
}
