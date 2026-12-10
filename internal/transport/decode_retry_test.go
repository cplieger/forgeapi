package transport

import (
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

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

// TestARefusedBodyOutranksItsStatus pins that the decode refusal is read
// before the status is mapped, retried or replayed: a gateway answer the retry
// layer would resend is refused once as the decode refusal, beside its own
// status and stated wait, while a throttle its headers settle keeps its
// limit, sent once, and a 401 a credential source asks to replay is not. A
// text page is no JSON document, so its status maps and retries as answered
// even where its text reads as a number with data after it.
func TestARefusedBodyOutranksItsStatus(t *testing.T) {
	const invalid = "{\"message\":\"a\xffb\"}"
	for _, test := range []struct {
		header      http.Header
		name        string
		body        string
		code        string
		kind        codes.Kind
		status      int
		retryAfter  time.Duration
		limited     int
		sent        int64
		bodyRefused bool
		retryable   bool
	}{
		{
			name: "a_gateway_answer", status: http.StatusServiceUnavailable, header: http.Header{"Retry-After": {"5"}},
			code: codes.Validation, kind: codes.KindUpstream, retryAfter: 5 * time.Second, bodyRefused: true,
		},
		{name: "a_bad_gateway", status: http.StatusBadGateway, code: codes.Validation, kind: codes.KindUpstream, bodyRefused: true},
		{
			name: "a_throttle", status: http.StatusTooManyRequests, header: http.Header{"Retry-After": {"7"}},
			kind: codes.KindRateLimited, retryAfter: 7 * time.Second, limited: 1, retryable: true,
		},
		{
			name: "a_text_page_not_found", status: http.StatusNotFound, body: "404 page not found\n",
			code: codes.RepoOrPRNotVisible, kind: codes.KindNotFound,
		},
		{
			name: "a_text_page_unavailable", status: http.StatusServiceUnavailable, body: "503 Service Unavailable\n",
			kind: codes.KindUpstream, sent: 2, retryable: true,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			seen := &atomic.Int64{}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				seen.Add(1)
				maps.Copy(w.Header(), test.header)
				body, media := invalid, "application/json"
				if test.body != "" {
					body, media = test.body, "text/plain; charset=utf-8"
				}
				w.Header().Set("Content-Type", media)
				w.WriteHeader(test.status)
				if _, err := io.WriteString(w, body); err != nil {
					t.Errorf("Setup: writing the answer: %v", err)
				}
			}))
			t.Cleanup(srv.Close)

			spy := newCounterSpy()
			family := testOptions()
			family.Mapper = func(op string, status int, header http.Header, member Member) Verdict {
				if status == http.StatusNotFound {
					return Verdict{Kind: codes.KindNotFound, Code: codes.RepoOrPRNotVisible}
				}
				return testMapper(op, status, header, member)
			}
			c := openConnWith(t, Config{WebBaseURL: srv.URL}, family, withRetries(1), withCounters(spy.counters()))
			_, err := c.Do(t.Context(), &Request{Op: "Whoami", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user"})

			var fe *Failure
			if !asError(err, &fe) {
				t.Fatalf("the refused body = %v, want a *forgeapi.Error", err)
			}
			if fe.Code != test.code || fe.Kind != test.kind || fe.BodyRefused != test.bodyRefused {
				t.Errorf("code %q, kind %v, body refused %t, want %q, %v, %t", fe.Code, fe.Kind, fe.BodyRefused, test.code, test.kind, test.bodyRefused)
			}
			if fe.Retryable != test.retryable {
				t.Errorf("Retryable = %t, want %t", fe.Retryable, test.retryable)
			}
			if fe.Status != test.status || fe.RetryAfter != test.retryAfter {
				t.Errorf("status %d, retry after %v, want %d, %v", fe.Status, fe.RetryAfter, test.status, test.retryAfter)
			}
			if got := spy.times("RateLimited"); got != test.limited {
				t.Errorf("the RateLimited counter fired %d time(s), want %d", got, test.limited)
			}
			if got, want := seen.Load(), max(test.sent, 1); got != want {
				t.Errorf("the instance saw %d requests, want %d", got, want)
			}
		})
	}
	t.Run("a_401_the_source_asks_to_replay", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			source := &discardingSource{retry: true}
			wire := newScriptedWire(http.StatusUnauthorized)
			wire.body = invalid
			dc := openDiscardCase(t, source, wire)
			_, err := dc.conn.Do(t.Context(), whoami())

			var fe *Failure
			if !asError(err, &fe) {
				t.Fatalf("the refused 401 = %v, want a *forgeapi.Error", err)
			}
			if fe.Code != codes.Validation || fe.Status != http.StatusUnauthorized || !fe.BodyRefused || fe.Retryable {
				t.Errorf("code %q, status %d, body refused %t, retryable %t, want validation, 401, true, false", fe.Code, fe.Status, fe.BodyRefused, fe.Retryable)
			}
			if auth, _ := dc.wire.sent(); len(auth) != 1 {
				t.Errorf("the wire saw %d requests, want 1: a refused body is never replayed", len(auth))
			}
			if got := source.discarded(); len(got) != 0 {
				t.Errorf("Discard was told %d time(s), want none: a refused answer says nothing of the token", len(got))
			}
		})
	})
}
