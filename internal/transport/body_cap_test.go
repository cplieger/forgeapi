package transport

import (
	"context"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/codes"
)

// scriptedServer answers the nth request with answers[n], the last one again
// after the script runs out, and counts the requests it saw.
func scriptedServer(t *testing.T, answers ...func(http.ResponseWriter)) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	seen := &atomic.Int64{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n := int(seen.Add(1)) - 1
		answers[min(n, len(answers)-1)](w)
	}))
	t.Cleanup(srv.Close)
	return srv, seen
}

func answerWith(status int, header http.Header, body string) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		maps.Copy(w.Header(), header)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

// cutShort promises 100 bytes, writes ten and drops the connection.
func cutShort(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", "100")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, `{"name":"a`)
	w.(http.Flusher).Flush()
	panic(http.ErrAbortHandler)
}

func TestABodyOverItsCapIsAnsweredOnceWithItsFigures(t *testing.T) {
	srv, seen := scriptedServer(t,
		answerWith(http.StatusServiceUnavailable, http.Header{"Retry-After": {"60"}}, `{"message":"`+strings.Repeat("a", 64)+`"}`),
		answerWith(http.StatusOK, nil, `{}`),
	)
	c := openTestConn(t, Config{WebBaseURL: srv.URL}, withRetries(3))
	_, err := c.Do(Call(t.Context(), "ReadRepo"), &Request{Op: "ReadRepo", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/repos/a/b", MaxBytes: 16})
	var fe *Failure
	if !asError(err, &fe) || fe.Code != codes.ResponseTooLarge {
		t.Fatalf("an oversized 503 = %v, want %q", err, codes.ResponseTooLarge)
	}
	if fe.Retryable {
		t.Errorf("Retryable = true, want false: the same answer comes again whatever its status")
	}
	if fe.Status != http.StatusServiceUnavailable || fe.RetryAfter != time.Minute {
		t.Errorf("status %d, wait %v, want the answer's own 503 and its stated minute", fe.Status, fe.RetryAfter)
	}
	if got := seen.Load(); got != 1 {
		t.Errorf("the instance saw %d requests under three retries, want 1: a size refusal is never retried", got)
	}
}

func TestABodyCutShortIsRetriedOnARead(t *testing.T) {
	srv, seen := scriptedServer(t, cutShort, answerWith(http.StatusOK, nil, `{"name":"a"}`))
	c := openTestConn(t, Config{WebBaseURL: srv.URL}, withRetries(2))
	var into struct {
		Name string `json:"name"`
	}
	if _, err := c.Do(Call(t.Context(), "ReadRepo"), &Request{Op: "ReadRepo", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/repos/a/b", Into: &into}); err != nil {
		t.Fatalf("a read whose first body was cut short = %v, want the retry's answer", err)
	}
	if into.Name != "a" || seen.Load() != 2 {
		t.Errorf("decoded %q after %d requests, want %q after 2", into.Name, seen.Load(), "a")
	}
}

func TestAWriteWhoseBodyWasCutShortIsSentOnceAndUnknown(t *testing.T) {
	srv, seen := scriptedServer(t, cutShort, answerWith(http.StatusOK, nil, `{}`))
	var results []Result
	c := openTestConn(t, Config{WebBaseURL: srv.URL}, withMutations(true), withRetries(2), withAttemptHook(AttemptHook{
		After: func(_ context.Context, _ Attempt, ans Answered) { results = append(results, ans.Result) },
	}))
	_, err := c.Do(Call(t.Context(), "Write"), &Request{Op: "Write", Method: http.MethodPost, Exchange: ExchangeWrite, Replay: ReplayOnce, Path: "/repos/a/b/merge", Body: map[string]string{"a": "b"}})
	var fe *Failure
	if !asError(err, &fe) || fe.Code != codes.OutcomeUnknown || fe.Kind != codes.KindTransient || fe.Retryable || fe.Status != http.StatusOK {
		t.Fatalf("a write whose 200 was cut short = %v, want %q, transient, not retryable, carrying the 200", err, codes.OutcomeUnknown)
	}
	if got := seen.Load(); got != 1 {
		t.Errorf("the instance saw %d writes, want 1", got)
	}
	if len(results) != 1 || results[0] != ResultUnknown {
		t.Errorf("After saw %v, want one ResultUnknown: the forge may have acted", results)
	}
}
