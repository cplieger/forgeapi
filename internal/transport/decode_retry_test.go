package transport

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/cplieger/forgeapi/v3/internal/codes"
)

// TestARefusedBodyIsAttemptedOnce holds the classification a permanent decode
// refusal owes a consumer: the same body is refused every time, so an attempt
// spent on it is wasted. Two mechanisms make it final, and the instrument for
// both is the request count the instance saw.
func TestARefusedBodyIsAttemptedOnce(t *testing.T) {
	for _, test := range []struct {
		name string
		body string
	}{
		{name: "a_member_repeated_case_folded", body: `{"id":1,"ID":2}`},
		{name: "invalid_utf8_in_a_value", body: "{\"id\":1,\"name\":\"a\xffb\"}"},
		{name: "invalid_utf8_in_a_name", body: "{\"id\":1,\"n\xffame\":\"a\"}"},
		{name: "a_lone_surrogate_escape", body: `{"id":1,"name":"\ud800"}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			seen := &atomic.Int64{}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				seen.Add(1)
				w.Header().Set("Content-Type", "application/json")
				if _, err := io.WriteString(w, test.body); err != nil {
					t.Errorf("Setup: writing the answer: %v", err)
				}
			}))
			t.Cleanup(srv.Close)

			c := openTestConn(t, Config{WebBaseURL: srv.URL}, withRetries(3))
			var into struct {
				ID   int    `json:"id"`
				Name string `json:"name"`
			}
			_, err := c.Do(t.Context(), &Request{Op: "Whoami", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user", Into: &into})

			var fe *Failure
			if !asError(err, &fe) {
				t.Fatalf("the refused body = %v, want a *forgeapi.Error", err)
			}
			if fe.Retryable {
				t.Errorf("Retryable = true, want false: a decode refusal is permanent")
			}
			if fe.Code != codes.Validation || fe.Kind != codes.KindUpstream {
				t.Errorf("code %q, kind %v, want validation, upstream", fe.Code, fe.Kind)
			}
			if !fe.BodyRefused {
				t.Errorf("BodyRefused = false, want true")
			}
			if got := seen.Load(); got != 1 {
				t.Errorf("the instance saw %d requests, want 1: the retry seam sits below the decode", got)
			}
			if into.ID != 0 || into.Name != "" {
				t.Errorf("the destination = %+v, want it untouched", into)
			}
		})
	}
}

// TestAMapDestinationIsJudgedCaseFolded pins that every answer is judged before
// its destination is known: two names equal case-folded are refused even where
// the destination is a map, whose own decode keeps both
// ([TestDecodeIntoAMapRefusesOnlyAnExactRepeat]).
func TestAMapDestinationIsJudgedCaseFolded(t *testing.T) {
	seen := &atomic.Int64{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		seen.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if _, err := io.WriteString(w, `{"paths":{"/a":{},"/A":{}}}`); err != nil {
			t.Errorf("Setup: writing the answer: %v", err)
		}
	}))
	t.Cleanup(srv.Close)

	c := openTestConn(t, Config{WebBaseURL: srv.URL}, withRetries(3))
	var into struct {
		Paths map[string]struct{} `json:"paths"`
	}
	_, err := c.Do(t.Context(), &Request{Op: "Open", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/swagger.v1.json", Into: &into})

	var fe *Failure
	if !asError(err, &fe) {
		t.Fatalf("a map member repeated case-folded = %v, want a *forgeapi.Error", err)
	}
	if fe.Code != codes.Validation || fe.Retryable || !fe.BodyRefused {
		t.Errorf("code %q, retryable %t, body refused %t, want validation, false, true", fe.Code, fe.Retryable, fe.BodyRefused)
	}
	if got := seen.Load(); got != 1 {
		t.Errorf("the instance saw %d requests, want 1", got)
	}
	if into.Paths != nil {
		t.Errorf("the destination = %+v, want it untouched", into)
	}
}
