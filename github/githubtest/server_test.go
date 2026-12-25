package githubtest_test

import (
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
	"github.com/cplieger/go/core/masked"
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

// A header set on an answer reaches the client in place of the fake's own of
// that name, and the fake's other limit headers stay: a 403 carrying
// Retry-After and GitHub's secondary-limit message is a secondary limit
// whose wait is the Retry-After's
// (https://docs.github.com/en/rest/using-the-rest-api/rate-limits-for-the-rest-api#exceeding-the-rate-limit).
func TestAnAnswersHeaderReplacesTheFakesOwnOfItsName(t *testing.T) {
	f := githubtest.New(t, forgeapi.ProductGitHubCom)
	f.Answer("GET /user", http.StatusForbidden, http.Header{"Retry-After": {"30"}, "X-Ratelimit-Remaining": {"0"}},
		`{"message":"You have exceeded a secondary rate limit. Please wait a few minutes before you try again."}`)
	_, err := f.Client(t, "example-token").Whoami(t.Context())
	var fe *forgeapi.Error
	if !errors.As(err, &fe) {
		t.Fatalf("Whoami: %v, want a *forgeapi.Error", err)
	}
	if fe.Kind != forgeapi.KindRateLimited || !fe.Secondary {
		t.Errorf("Kind, Secondary = %v, %v, want rate_limited, true", fe.Kind, fe.Secondary)
	}
	if fe.RetryAfter != 30*time.Second {
		t.Errorf("RetryAfter = %v, want the header's 30s", fe.RetryAfter)
	}
	if fe.Remaining != 0 {
		t.Errorf("Remaining = %d, want the header's 0 in place of the fake's own", fe.Remaining)
	}
	if fe.Pool != "core" {
		t.Errorf("Pool = %q, want the fake's own X-RateLimit-Resource, core, kept", fe.Pool)
	}
}

// A header name spelled in lower case, as HTTP/2 sends every name
// (RFC 9113 section 8.2.2), still replaces the fake's own of that name.
func TestAnAnswersLowerCaseHeaderReplacesTheFakesOwn(t *testing.T) {
	f := githubtest.New(t, forgeapi.ProductGitHubCom)
	f.Answer("GET /user", http.StatusOK, http.Header{"x-ratelimit-remaining": {"7"}}, `{}`)
	if got := headerOf(t, f.APIURL()+"/user", "X-Ratelimit-Remaining"); len(got) != 1 || got[0] != "7" {
		t.Errorf("X-Ratelimit-Remaining = %q, want the answer's one value 7", got)
	}
}

func TestNewServerServesUntilItsClose(t *testing.T) {
	for name, start := range map[string]func(forgeapi.Product) (*githubtest.Fake, error){
		"plaintext": githubtest.NewServer, "tls": githubtest.NewTLSServer,
	} {
		t.Run(name, func(t *testing.T) {
			f, err := start(forgeapi.ProductGHES)
			if err != nil {
				t.Fatalf("start: %v", err)
			}
			conn, opts := f.Connection()
			src, err := forgeapi.NewStaticSource(conn, masked.NewSecret("example-token"), opts...)
			if err != nil {
				f.Close()
				t.Fatalf("NewStaticSource: %v", err)
			}
			conn.Credential = src
			c, err := forgeapi.Open(t.Context(), conn, opts...)
			if err != nil {
				f.Close()
				t.Fatalf("Open: %v", err)
			}
			defer c.Close()
			if _, err := c.Whoami(t.Context()); len(f.Requests()) == 0 {
				t.Errorf("Whoami: %v, and the fake answered no request", err)
			}
			f.Close()
			if _, err := get(t, f.APIURL()+"/versions"); err == nil {
				t.Error("a request after Close was answered, want the server stopped")
			}
		})
	}
	if _, err := githubtest.NewServer(forgeapi.ProductGitLab); err == nil {
		t.Error("NewServer(ProductGitLab) answered a fake, want an error")
	}
}

func TestNewClosesTheFakeAtTheTestsEnd(t *testing.T) {
	var url string
	t.Run("using", func(t *testing.T) {
		f := githubtest.New(t, forgeapi.ProductGHES)
		url = f.APIURL() + "/versions"
		if status, err := get(t, url); err != nil || status != http.StatusOK {
			t.Fatalf("GET /versions: %d, %v, want 200 while the test runs", status, err)
		}
	})
	if _, err := get(t, url); err == nil {
		t.Error("a request after the test ended was answered, want the fake closed")
	}
}
