package transport

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"testing/iotest"

	"github.com/cplieger/go/httpclient/v2"
)

// costs installs an After that keeps every answer it is told of.
func costs(seen *[]Answered) option {
	return withAttemptHook(AttemptHook{After: func(_ context.Context, _ Attempt, ans Answered) { *seen = append(*seen, ans) }})
}

func checkCost(t *testing.T, got *Answered, billed bool, cost int, known bool) {
	t.Helper()
	if got.Billed != billed || got.Cost != cost || got.CostKnown != known {
		t.Errorf("After was told billed %t, cost %d, known %t, want %t, %d, %t", got.Billed, got.Cost, got.CostKnown, billed, cost, known)
	}
}

// TestEachAnswerStatesWhatItCost: the cost After is told is measured, never an
// estimate; 1 for a billed REST request, 0 for a GitHub 304 to an authorized
// conditional read, a gitlab.com or Gitea 304 still 1, a GitHub query its own
// rateLimit.cost, and a mutation or an attempt no answer arrived for unknown.
func TestEachAnswerStatesWhatItCost(t *testing.T) {
	t.Run("a_not_modified_answer_is_billed_as_the_product_bills_it", func(t *testing.T) {
		for _, test := range []struct {
			name string
			free bool
			cost int
		}{
			{name: "github", free: true, cost: 0},
			{name: "a_product_billing_every_answer", free: false, cost: 1},
		} {
			t.Run(test.name, func(t *testing.T) {
				var seen []Answered
				o := newOrigin(`{"login":"octo"}`, `"v1"`)
				opts := testOptions()
				opts.FreeNotModified = test.free
				c := openConnWith(t, Config{WebBaseURL: serveOrigin(t, o).URL}, opts, costs(&seen))
				for range 2 {
					if _, _, err := read(t, c, nil); err != nil {
						t.Fatal(err)
					}
				}
				if len(seen) != 2 || !seen[1].NotModified {
					t.Fatalf("Setup: After was told %+v, want a 200 then a 304", seen)
				}
				checkCost(t, &seen[0], true, 1, true)
				checkCost(t, &seen[1], test.cost == 1, test.cost, true)
			})
		}
	})
	t.Run("a_github_document", func(t *testing.T) {
		for _, test := range []struct {
			name, body string
			cost       int
			known      bool
		}{
			{name: "a_query_reports_its_cost", body: `{"data":{"viewer":{"login":"octo"},"rateLimit":{"cost":7}}}`, cost: 7, known: true},
			{name: "a_mutation_reports_none", body: `{"data":{"enablePullRequestAutoMerge":{"clientMutationId":null}}}`},
			{name: "an_answer_with_no_data", body: `{"errors":[{"message":"bad"}]}`},
			{name: "a_negative_cost", body: `{"data":{"rateLimit":{"cost":-1}}}`},
		} {
			t.Run(test.name, func(t *testing.T) {
				var seen []Answered
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(test.body))
				}))
				t.Cleanup(srv.Close)
				c := openConnWith(t, Config{WebBaseURL: srv.URL}, pooledOptions(), costs(&seen))
				req := &Request{Op: "Document", Method: http.MethodPost, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/graphql", Document: true, Body: map[string]string{"query": "{viewer{login}}"}}
				_, _ = c.Do(Call(t.Context(), req.Op), req)
				if len(seen) != 1 {
					t.Fatalf("After ran %d time(s), want 1", len(seen))
				}
				checkCost(t, &seen[0], true, test.cost, test.known)
			})
		}
	})
	t.Run("an_attempt_no_answer_arrived_for", func(t *testing.T) {
		var seen []Answered
		// Port 1 is given to nobody.
		c := openConnWith(t, Config{WebBaseURL: "http://127.0.0.1:1"}, pooledOptions(), withRetries(0), costs(&seen))
		if _, _, err := read(t, c, nil); err == nil {
			t.Fatal("Setup: a read of a port nobody listens on succeeded")
		}
		if len(seen) != 1 {
			t.Fatalf("After ran %d time(s), want 1", len(seen))
		}
		checkCost(t, &seen[0], false, 0, false)
	})
}

// TestA304IsPricedByTheRequestThatWasSent: a wire of the app's own may send
// another request than it was given, here one without the credential, whose 304
// GitHub bills.
func TestA304IsPricedByTheRequestThatWasSent(t *testing.T) {
	o := newOrigin(`{"login":"octo"}`, `"v1"`)
	var strip atomic.Bool
	wire := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if strip.Load() {
			r = r.Clone(r.Context())
			r.Header.Del("Authorization")
		}
		return http.DefaultTransport.RoundTrip(r)
	})
	var seen []Answered
	opts := testOptions()
	opts.FreeNotModified = true
	c := openConnWith(t, Config{WebBaseURL: serveOrigin(t, o).URL}, opts, costs(&seen), withWireTransport(wire))
	for range 2 {
		if _, _, err := read(t, c, nil); err != nil {
			t.Fatal(err)
		}
		strip.Store(true)
	}
	if len(seen) < 2 || !seen[1].NotModified {
		t.Fatalf("Setup: After was told %+v, want a 200 then a 304", seen)
	}
	checkCost(t, &seen[1], true, 1, true)
}

// TestAnUnreadable304ServesTheHeldAnswerAtOnce: a 304 has no body, so one that
// fails to read is no reason to ask again (RFC 9110 section 15.4.5).
func TestAnUnreadable304ServesTheHeldAnswerAtOnce(t *testing.T) {
	o := newOrigin(`{"login":"octo"}`, `"v1"`)
	wire := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		resp, err := http.DefaultTransport.RoundTrip(r)
		if err == nil && resp.StatusCode == http.StatusNotModified {
			resp.Body = io.NopCloser(iotest.ErrReader(io.ErrUnexpectedEOF))
		}
		return resp, err
	})
	c := openTestConn(t, Config{WebBaseURL: serveOrigin(t, o).URL}, withWireTransport(wire))
	for i := range 2 {
		if got, resp, err := read(t, c, nil); err != nil || got.Login != "octo" || resp.Revalidated != (i == 1) {
			t.Fatalf("read %d = %+v, %v, want the answer, the second time from the cache", i+1, got, err)
		}
	}
	if n := len(o.requests()); n != 2 {
		t.Errorf("the instance saw %d requests, want 2: nothing is asked again", n)
	}
}

// TestA304AfterACutAnswerIsTheAnswer: what the attempt before it met says
// nothing about a 304.
func TestA304AfterACutAnswerIsTheAnswer(t *testing.T) {
	srv, seen := scriptedServer(t,
		answerWith(http.StatusOK, http.Header{"Etag": {`"v1"`}}, `{"login":"octo"}`),
		cutShort,
		func(w http.ResponseWriter) {
			w.Header().Set("Etag", `"v1"`)
			w.WriteHeader(http.StatusNotModified)
		},
	)
	var told []Answered
	c := openTestConn(t, Config{WebBaseURL: srv.URL}, withRetries(3), costs(&told))
	for i := range 2 {
		if got, _, err := read(t, c, nil); err != nil || got.Login != "octo" {
			t.Fatalf("read %d = %+v, %v, want the answer", i+1, got, err)
		}
	}
	if n := seen.Load(); n != 3 {
		t.Errorf("the instance saw %d requests, want 3: the 304 ends the second read", n)
	}
	if last := told[len(told)-1]; !last.NotModified || last.Result != ResultOK {
		t.Errorf("After was told %+v of the 304, want it read as success", last)
	}
}

func TestACallThatNeverLeftCostsNothing(t *testing.T) {
	for name, tc := range map[string]struct {
		opts []option
		cost int
	}{
		"a_port_nobody_listens_on": {},
		// Two connections took this attempt's request before.
		"a_third_connection_not_opened": {cost: 1, opts: []option{withWireTransport(httpclient.WitnessSend(&http.Transport{
			DialContext: func(context.Context, string, string) (net.Conn, error) { return nil, errThirdDial },
		}))}},
	} {
		t.Run(name, func(t *testing.T) {
			// Port 1 is given to nobody.
			c := openTestConn(t, Config{WebBaseURL: "http://127.0.0.1:1"}, append(tc.opts, withRetries(0))...)
			if _, _, err := read(t, c, nil); err == nil {
				t.Fatal("Setup: a read without a connection succeeded")
			}
			if got := c.BudgetState().LastCost; got != tc.cost {
				t.Errorf("LastCost = %d, want %d", got, tc.cost)
			}
		})
	}
}
