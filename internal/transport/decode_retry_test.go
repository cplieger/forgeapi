package transport

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/cplieger/forgeapi/v3/internal/codes"
)

// TestADuplicateKeyBodyIsAttemptedOnce holds the classification a permanent
// decode refusal owes a consumer: the same body is refused every time, so an
// attempt spent on it is wasted. Two mechanisms make it final, and the
// instrument for both is the request count the instance saw.
func TestADuplicateKeyBodyIsAttemptedOnce(t *testing.T) {
	seen := &atomic.Int64{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		seen.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if _, err := io.WriteString(w, `{"id":1,"ID":2}`); err != nil {
			t.Errorf("Setup: writing the answer: %v", err)
		}
	}))
	t.Cleanup(srv.Close)

	c := openTestConn(t, Config{WebBaseURL: srv.URL}, withRetries(3))
	var into struct {
		ID int `json:"id"`
	}
	_, err := c.Do(t.Context(), &Request{Op: "Whoami", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user", Into: &into})

	var fe *Failure
	if !asError(err, &fe) {
		t.Fatalf("a duplicate-key body = %v, want a *forgeapi.Error", err)
	}
	if fe.Retryable {
		t.Errorf("Retryable = true, want false: a decode refusal is permanent")
	}
	if fe.Code != codes.Validation || fe.Kind != codes.KindUpstream {
		t.Errorf("code %q, kind %v, want validation, upstream", fe.Code, fe.Kind)
	}
	if got := seen.Load(); got != 1 {
		t.Errorf("the instance saw %d requests, want 1: the retry seam sits below the decode", got)
	}
	if into.ID != 0 {
		t.Errorf("the destination = %+v, want it untouched", into)
	}
}
