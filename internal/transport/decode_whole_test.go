package transport

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/cplieger/forgeapi/v3/internal/codes"
)

// countingServer answers every request with status and body, as JSON, and counts
// the requests it saw and those carrying a validator.
func countingServer(t *testing.T, status int, body string) (*httptest.Server, *atomic.Int64, *atomic.Int64) {
	t.Helper()
	seen, conditional := &atomic.Int64{}, &atomic.Int64{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.Add(1)
		if r.Header.Get("If-None-Match") != "" {
			conditional.Add(1)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("ETag", `"v1"`)
		w.WriteHeader(status)
		if _, err := io.WriteString(w, body); err != nil {
			t.Errorf("Setup: writing the answer: %v", err)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, seen, conditional
}

// stringArray renders a JSON array of n one-letter strings.
func stringArray(n int) string {
	return "[" + strings.TrimSuffix(strings.Repeat(`"a",`, n), ",") + "]"
}

// TestAWholeBodyIsValidatedBeforeAnythingReadsIt holds the rule that every
// answer is judged whole beneath the retry layer: a request naming no Into, as a
// caller decoding after Do does, still meets the bound, the refusal is sent
// once and kept nowhere, and the hook's After is told of the attempt.
func TestAWholeBodyIsValidatedBeforeAnythingReadsIt(t *testing.T) {
	for _, test := range []struct {
		name string
		body string
	}{
		{name: "100,001_elements", body: stringArray(100_001)},
		{name: "a_repeated_member", body: `[{"name":"a","Name":"b"}]`},
		{name: "trailing_data", body: `[] []`},
	} {
		t.Run(test.name, func(t *testing.T) {
			srv, seen, conditional := countingServer(t, http.StatusOK, test.body)
			var after atomic.Int64
			c := openTestConn(t, Config{WebBaseURL: srv.URL}, withRetries(3), withAttemptHook(AttemptHook{
				After: func(_ context.Context, _ Attempt, ans Answered) {
					if ans.Status == http.StatusOK {
						after.Add(1)
					}
				},
			}))
			for range 2 {
				resp, err := c.Do(Call(t.Context(), "ListRepos"), &Request{Op: "ListRepos", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user/repos"})
				var fe *Failure
				if !asError(err, &fe) || fe.Code != codes.Validation || fe.Kind != codes.KindUpstream || fe.Retryable {
					t.Fatalf("a refused body = %v, want a permanent validation failure of kind upstream", err)
				}
				if fe.Status != http.StatusOK || resp == nil || resp.Status != http.StatusOK {
					t.Errorf("status %d, answer %+v, want the attempt's own 200 beside the failure", fe.Status, resp)
				}
			}
			if got := seen.Load(); got != 2 {
				t.Errorf("the instance saw %d requests for two reads under three retries, want 2", got)
			}
			if got := conditional.Load(); got != 0 {
				t.Errorf("%d requests carried a validator, want 0: a refused body is never cached", got)
			}
			if got := after.Load(); got != 2 {
				t.Errorf("After saw %d answered attempts, want 2", got)
			}
		})
	}
}

// TestABodyAtTheBoundIsAnsweredWhole is the other side of the bound: 100,000
// elements reach the caller and the cache.
func TestABodyAtTheBoundIsAnsweredWhole(t *testing.T) {
	srv, seen, conditional := countingServer(t, http.StatusOK, stringArray(100_000))
	c := openTestConn(t, Config{WebBaseURL: srv.URL})
	for range 2 {
		var into []string
		if _, err := c.Do(Call(t.Context(), "ListRepos"), &Request{Op: "ListRepos", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user/repos", Into: &into}); err != nil {
			t.Fatalf("a body of 100,000 elements = %v, want nil", err)
		}
		if len(into) != 100_000 {
			t.Fatalf("decoded %d elements, want 100,000", len(into))
		}
	}
	if seen.Load() != 2 || conditional.Load() != 1 {
		t.Errorf("requests %d, conditional %d, want 2 and 1: the kept answer is revalidated", seen.Load(), conditional.Load())
	}
}

// TestARefusedBodyIsNotRetriedOnAGatewayStatus holds the retry check to the
// verdict: a 502 whose body the bound refuses is answered again whatever is
// resent, so it is attempted once, and its refusal keeps its status.
func TestARefusedBodyIsNotRetriedOnAGatewayStatus(t *testing.T) {
	srv, seen, _ := countingServer(t, http.StatusBadGateway, `{"message":"a","Message":"b"}`)
	c := openTestConn(t, Config{WebBaseURL: srv.URL}, withRetries(3))
	_, err := c.Do(t.Context(), &Request{Op: "Whoami", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user"})
	var fe *Failure
	if !asError(err, &fe) || fe.Status != http.StatusBadGateway {
		t.Fatalf("a refused 502 = %v, want the 502's own failure", err)
	}
	if got := seen.Load(); got != 1 {
		t.Errorf("the instance saw %d requests, want 1", got)
	}
}

// TestABodyThatIsNotJSONKeepsItsStatusMapping holds the line the validation
// draws: a gateway's HTML page is no refusal of the bound, so the family's
// mapper reads its status with the members empty, never unread, and a 502 is
// retried as before; a refusal whose JSON the bound refuses reaches the mapper
// unread, and its status mapping gives way to the decode refusal.
func TestABodyThatIsNotJSONKeepsItsStatusMapping(t *testing.T) {
	const html = "<html><body>gateway</body></html>"
	for _, test := range []struct {
		name   string
		body   string
		code   string
		status int
		unread bool
		sent   int64
	}{
		{name: "an_HTML_404", body: html, status: http.StatusNotFound, sent: 1},
		{name: "an_HTML_502", body: html, status: http.StatusBadGateway, sent: 3},
		{name: "a_404_repeating_a_member", body: `{"error":"a","Error":"b"}`, code: codes.Validation, status: http.StatusNotFound, unread: true, sent: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			srv, seen, _ := countingServer(t, test.status, test.body)
			var mapped []Member
			family := testOptions()
			family.Mapper = func(op string, status int, header http.Header, member Member) Verdict {
				mapped = append(mapped, member)
				return testMapper(op, status, header, member)
			}
			c := openConnWith(t, Config{WebBaseURL: srv.URL}, family, withRetries(2))
			_, err := c.Do(t.Context(), &Request{Op: "Whoami", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user"})
			var fe *Failure
			if !asError(err, &fe) || fe.Code != test.code || fe.Status != test.status {
				t.Fatalf("a %d refusal = %v, want code %q at its status", test.status, err, test.code)
			}
			if len(mapped) != 1 || mapped[0].Unread != test.unread {
				t.Errorf("the mapper read %+v, want one refusal with Unread %v", mapped, test.unread)
			}
			if got := seen.Load(); got != test.sent {
				t.Errorf("the instance saw %d requests, want %d", got, test.sent)
			}
		})
	}
}
